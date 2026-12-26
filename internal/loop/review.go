package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

// PRObserver reads a pull request (implemented by *github.Client).
type PRObserver interface {
	FetchPRMetadata(ctx context.Context, owner, repo string, prNum int) (*ghclient.PRMetadata, error)
	FetchPRDiff(ctx context.Context, owner, repo string, prNum int) (string, error)
}

// WorktreePreparer checks out a pull request read-only (implemented by *github.MirrorManager).
type WorktreePreparer interface {
	PreparePRWorktree(ctx context.Context, owner, repo string, prNum int, expectedSHA string) (*ghclient.MaterializedWorktree, error)
}

// Reviewer gives an independent judgment of one commit. It gets the material and its own last
// review, not what the matter's model thinks.
type Reviewer struct {
	Observer   PRObserver
	Worktrees  WorktreePreparer // nil skips the checkout
	Run        func(ctx context.Context, req codexrpc.ReviewRequest) (*codexrpc.ReviewReport, error)
	PolicyHash string // a new review policy makes old commits reviewable again
}

// maxAttempts bounds paid reviews of one commit.
const maxAttempts = 3

// covers names what a review was about: a commit, read under one version of the policy.
func (r Reviewer) covers(head string) string { return head + "@" + r.PolicyHash }

// openReviews lists requests without a result.
func (st *state) openReviews() (out []ledger.Entry) {
	for _, e := range st.entries {
		if e.Kind == kindReviewAsked && !st.has(e.ID+".result") {
			out = append(out, e)
		}
	}
	return out
}

func (l *Loop) facts(m ledger.Matter, kinds ...string) (out []ledger.Fact, err error) {
	entries, err := l.Ledger.Entries(m)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if slices.Contains(kinds, e.Kind) {
			f, err := l.Ledger.Read(m, e)
			if err != nil {
				return nil, err
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// askReview records that a review is wanted. Wake starts it, now or after a restart.
func (l *Loop) askReview(m ledger.Matter, now State) (ledger.Fact, error) {
	if !now.Pull {
		return notDone("only a pull request has code to review"), nil
	}
	subject := l.Review.covers(now.Head)
	facts, err := l.facts(m, kindReviewAsked, kindReview, kindReviewFailed, kindReviewRun)
	if err != nil {
		return ledger.Fact{}, err
	}
	paid, open := 0, map[string]bool{}
	for _, f := range facts {
		if f.Commit != subject {
			continue
		}
		switch f.Kind {
		case kindReview:
			return notDone("this commit was already reviewed"), nil
		case kindReviewRun:
			paid++
		case kindReviewAsked:
			open[f.ID+".result"] = true
		case kindReviewFailed:
			delete(open, f.ID)
		}
	}
	if len(open) > 0 {
		return notDone("this commit is already being reviewed"), nil
	}
	if paid >= maxAttempts {
		return notDone("reviewing this commit already failed %d times", paid), nil
	}
	return ledger.Fact{Kind: kindReviewAsked, Commit: subject, Text: "started for commit " + now.Head}, nil
}

func (l *Loop) startReview(m ledger.Matter, asked ledger.Entry) {
	l.mu.Lock()
	running := l.reviews[asked.ID]
	l.reviews[asked.ID] = true
	l.mu.Unlock()
	if running {
		return
	}
	l.goDo(func() {
		err := l.review(m, asked)
		if err != nil && l.ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "[loop] review of %s: %v\n", m, err)
			select { // the ledger could not be read or written; the request is still open
			case <-time.After(l.Retry):
			case <-l.ctx.Done():
			}
		}
		l.mu.Lock()
		delete(l.reviews, asked.ID)
		l.mu.Unlock()
		if l.ctx.Err() == nil {
			if err := l.Wake(m); err != nil {
				fmt.Fprintf(os.Stderr, "[loop] %s: %v\n", m, err)
				l.alarm(m, time.Now().Add(l.Retry))
			}
		}
	})
}

// review runs one requested review and records the result, whatever it is.
func (l *Loop) review(m ledger.Matter, entry ledger.Entry) error {
	entries, err := l.Ledger.Entries(m)
	if err != nil {
		return err
	}
	if (&state{entries: entries}).has(entry.ID + ".result") {
		return nil // finished since Wake read the ledger
	}
	asked, err := l.Ledger.Read(m, entry)
	if err != nil {
		return err
	}
	head, _, _ := strings.Cut(asked.Commit, "@")
	result := func(kind, text string) error {
		if l.ctx.Err() != nil {
			return l.ctx.Err() // shutting down: the request stays open
		}
		return l.record(m, ledger.Fact{ID: asked.ID + ".result", Kind: kind, Commit: asked.Commit, Text: text})
	}
	runs, err := l.facts(m, kindReviewRun, kindReview)
	if err != nil {
		return err
	}
	paid, req := 0, codexrpc.ReviewRequest{}
	for _, f := range runs {
		if f.Kind == kindReview { // the last one wins
			req.Previous = f.Text
			req.PreviousSHA, _, _ = strings.Cut(f.Commit, "@")
		} else if f.Commit == asked.Commit {
			paid++
		}
	}
	if paid >= maxAttempts {
		return result(kindReviewFailed, fmt.Sprintf("commit %s already had %d attempts", head, paid))
	}
	for {
		ok, err := l.affordable(2)
		if err != nil {
			return err
		}
		if ok {
			break
		}
		select {
		case <-time.After(time.Minute):
		case <-l.ctx.Done():
			return l.ctx.Err()
		}
	}
	if !l.slots.take(l.ctx) {
		return l.ctx.Err()
	}
	defer l.slots.free()
	req.Instructions, err = l.instructions(m, asked.ID)
	if err != nil {
		return err
	}
	owner, repo, _ := strings.Cut(m.Repo, "/")
	meta, err := try(l, func() (*ghclient.PRMetadata, error) {
		meta, diff, err := l.Review.observe(l.ctx, owner, repo, m.Number)
		req.Diff = diff
		return meta, err
	})
	if err != nil {
		return result(kindReviewFailed, err.Error())
	}
	if meta.State != "open" {
		return result(kindReviewFailed, "the pull request ended before the review started")
	}
	if meta.HeadRefOID != head {
		return result(kindReviewFailed, fmt.Sprintf("the head moved from %s to %s before the review started", head, meta.HeadRefOID))
	}
	if err := l.record(m, ledger.Fact{ID: fmt.Sprintf("%s.run%d", asked.ID, paid+1), Kind: kindReviewRun, Commit: asked.Commit, Quiet: true}); err != nil {
		return err
	}
	report, err := l.Review.run(l.ctx, owner+"/"+repo, meta, req)
	if err != nil {
		return result(kindReviewFailed, err.Error())
	}
	raw, err := json.MarshalIndent(report.Opinion, "", " ")
	if err != nil {
		return err
	}
	fmt.Printf("[loop] %s: reviewed %s, %d tokens\n", m, head, report.TotalTokens)
	return result(kindReview, string(raw))
}

// instructions finds the step that asked for a review.
func (l *Loop) instructions(m ledger.Matter, askedID string) (string, error) {
	id, i, _ := strings.Cut(askedID, ".")
	entries, err := l.Ledger.Entries(m)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.ID == id && e.Kind == kindJudgment {
			j, err := l.readJudgment(m, e)
			if err != nil {
				return "", err
			}
			for n, s := range j.Steps {
				if fmt.Sprint(n) == i {
					return s.Text, nil
				}
			}
		}
	}
	return "", nil
}

func (r Reviewer) observe(ctx context.Context, owner, repo string, number int) (*ghclient.PRMetadata, string, error) {
	meta, err := r.Observer.FetchPRMetadata(ctx, owner, repo, number)
	if err != nil {
		return nil, "", err
	}
	diff, err := r.Observer.FetchPRDiff(ctx, owner, repo, number)
	if err != nil {
		return nil, "", err
	}
	// The diff is fetched by PR number. If someone pushed in between, look again.
	again, err := r.Observer.FetchPRMetadata(ctx, owner, repo, number)
	if err != nil {
		return nil, "", err
	}
	if again.HeadRefOID != meta.HeadRefOID {
		return nil, "", fmt.Errorf("the head moved from %s to %s while reading it", meta.HeadRefOID, again.HeadRefOID)
	}
	return again, diff, nil
}

func (r Reviewer) run(ctx context.Context, slug string, meta *ghclient.PRMetadata, req codexrpc.ReviewRequest) (report *codexrpc.ReviewReport, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	req.Repo, req.PRNumber, req.Title, req.Body, req.Author = slug, meta.Number, meta.Title, meta.Body, meta.Author
	req.HeadSHA, req.BaseRef = meta.HeadRefOID, meta.BaseRefName
	for _, f := range meta.Files {
		req.ChangedFiles = append(req.ChangedFiles, f.Filename)
	}
	if r.Worktrees != nil {
		owner, repo, _ := strings.Cut(slug, "/")
		wt, err := r.Worktrees.PreparePRWorktree(ctx, owner, repo, meta.Number, meta.HeadRefOID)
		if err != nil {
			return nil, err
		}
		defer func() { _ = wt.Cleanup() }()
		if wt.HeadSHA != meta.HeadRefOID {
			return nil, fmt.Errorf("checked out %s instead of %s", wt.HeadSHA, meta.HeadRefOID)
		}
		req.WorktreePath = wt.WorktreePath
	}
	return r.Run(ctx, req)
}
