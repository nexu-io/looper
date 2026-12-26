package restateobj

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	restate "github.com/restatedev/sdk-go"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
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

// Reviewer gives an independent judgment of one commit. It gets the material and its own
// last review, not the matter's memory.
type Reviewer struct {
	Observer   PRObserver
	Worktrees  WorktreePreparer // nil skips the checkout
	Review     func(ctx context.Context, req codexrpc.ReviewRequest) (*codexrpc.ReviewReport, error)
	PolicyHash string // a new review policy makes old commits reviewable again
	Dir        string // review files for humans
	Limit      *AcquireReq
}

// id names what a review covers: a commit, read under one version of the policy.
func (r Reviewer) id(head string) string { return head + "@" + r.PolicyHash }

// maxAttempts bounds failed reviews of one commit.
const maxAttempts = 3

// ReviewState is the only record of what was reviewed.
type ReviewState struct {
	Asked    string            `json:"asked,omitempty"` // Reviewer.id of the last commit sent for review
	Done     []string          `json:"done,omitempty"`  // Reviewer.id of every commit that got a review
	Attempts map[string]int    `json:"attempts,omitempty"`
	LastSHA  string            `json:"lastSha,omitempty"`
	Last     *codexrpc.Opinion `json:"last,omitempty"`
}

// covers says whether this was reviewed already, or is about to be.
func (r ReviewState) covers(id string) bool { return r.Asked == id || slices.Contains(r.Done, id) }

// ReviewOrder asks for a review of exactly this commit.
type ReviewOrder struct {
	HeadSHA      string `json:"headSha"`
	Instructions string `json:"instructions"`
}

type observedPR struct {
	Metadata *ghclient.PRMetadata `json:"metadata"`
	Diff     string               `json:"diff"`
}

// Review runs one review and hands the result to the matter as a signal, whatever it is.
func (m *Matter) Review(ctx restate.ObjectContext, order ReviewOrder) error {
	st, err := restate.Get[MatterState](ctx, stateKey)
	if err != nil {
		return err
	}
	_, owner, repo, number, err := m.parse(restate.Key(ctx))
	if err != nil {
		return err
	}
	if !m.pull || st.Review.Asked != m.Reviewer.id(order.HeadSHA) {
		return nil // superseded
	}
	finish := func(result, text string) restate.TerminalError {
		if result == "failed" || result == "rate_limited" || result == "stale" {
			st.Review.Asked = "" // may be asked again
		}
		st.Pending = appendSignal(st.Pending, Signal{Event: "review_finished", Action: result, Number: number, HeadSHA: order.HeadSHA, Sender: "looper", Text: text})
		m.soon(ctx, &st, min(m.batch(), time.Second))
		restate.Set(ctx, stateKey, st)
		return nil
	}
	if n := st.Review.Attempts[order.HeadSHA]; n >= maxAttempts {
		return finish("attempts_exhausted", fmt.Sprintf("this commit already had %d review attempts", n))
	}

	obs, err := restate.Run(ctx, func(rc restate.RunContext) (observedPR, error) { return m.Reviewer.observe(rc, owner, repo, number) },
		restate.WithName("observe"), restate.WithMaxRetryAttempts(5))
	if err != nil {
		return finish("failed", err.Error())
	}
	if obs.Metadata.State != "open" {
		return finish("stale", "the pull request ended before the review started")
	}
	if head := obs.Metadata.HeadRefOID; head != order.HeadSHA {
		return finish("stale", fmt.Sprintf("the head moved from %s to %s before the review started", order.HeadSHA, head))
	}
	if m.Reviewer.Limit != nil {
		got, err := restate.Object[AcquireResp](ctx, "RateLimiter", m.LimitBucket, "Acquire").Request(*m.Reviewer.Limit)
		if err != nil {
			return err
		}
		if !got.Allowed {
			return finish("rate_limited", fmt.Sprintf("model quota used up; try again in %s", time.Duration(got.RetryAfterMs)*time.Millisecond))
		}
	}
	// Count the attempt before paying for it, so failures count too.
	if st.Review.Attempts == nil {
		st.Review.Attempts = map[string]int{}
	}
	st.Review.Attempts[order.HeadSHA]++
	restate.Set(ctx, stateKey, st)

	report, err := restate.Run(ctx, func(rc restate.RunContext) (*codexrpc.ReviewReport, error) {
		return m.Reviewer.run(rc, owner, repo, order, obs, st.Review)
	}, restate.WithName("review"), restate.WithMaxRetryAttempts(1)) // never repeat a paid review on the same quota
	if err != nil {
		return finish("failed", err.Error())
	}
	// Writing the file is separate, so a full disk never repeats the review.
	if _, err := restate.Run(ctx, func(restate.RunContext) (restate.Void, error) {
		return restate.Void{}, writeReview(m.Reviewer.Dir, owner, repo, number, report)
	}, restate.WithName("write-review"), restate.WithMaxRetryAttempts(3)); err != nil {
		fmt.Fprintf(os.Stderr, "[review] file write failed: %v\n", err)
	}
	st.Review.Last, st.Review.LastSHA = &report.Opinion, order.HeadSHA
	st.Review.Done = append(st.Review.Done, m.Reviewer.id(order.HeadSHA))
	raw, _ := json.Marshal(st.Review.Last) // plain strings and numbers cannot fail
	return finish("reviewed", fmt.Sprintf("commit %s: %s", order.HeadSHA, raw))
}

func (r Reviewer) observe(ctx context.Context, owner, repo string, number int) (observedPR, error) {
	meta, err := r.Observer.FetchPRMetadata(ctx, owner, repo, number)
	if err != nil {
		return observedPR{}, err
	}
	diff, err := r.Observer.FetchPRDiff(ctx, owner, repo, number)
	if err != nil {
		return observedPR{}, err
	}
	// The diff is fetched by PR number. If someone pushed in between, look again.
	again, err := r.Observer.FetchPRMetadata(ctx, owner, repo, number)
	if err != nil {
		return observedPR{}, err
	}
	if again.HeadRefOID != meta.HeadRefOID {
		return observedPR{}, fmt.Errorf("PR head moved from %s to %s while reading it", meta.HeadRefOID, again.HeadRefOID)
	}
	return observedPR{Metadata: again, Diff: diff}, nil
}

func (r Reviewer) run(ctx context.Context, owner, repo string, order ReviewOrder, obs observedPR, prev ReviewState) (*codexrpc.ReviewReport, error) {
	meta := obs.Metadata
	req := codexrpc.ReviewRequest{
		Repo: owner + "/" + repo, PRNumber: meta.Number, Title: meta.Title, Body: meta.Body, Author: meta.Author,
		HeadSHA: order.HeadSHA, BaseRef: meta.BaseRefName, Diff: obs.Diff, Instructions: order.Instructions,
	}
	for _, f := range meta.Files {
		req.ChangedFiles = append(req.ChangedFiles, f.Filename)
	}
	if prev.Last != nil {
		raw, err := json.MarshalIndent(prev.Last, "", "  ")
		if err != nil {
			return nil, err
		}
		req.Previous, req.PreviousSHA = string(raw), prev.LastSHA
	}
	if r.Worktrees != nil {
		wt, err := r.Worktrees.PreparePRWorktree(ctx, owner, repo, meta.Number, order.HeadSHA)
		if err != nil {
			return nil, err
		}
		defer func() { _ = wt.Cleanup() }()
		if wt.HeadSHA != order.HeadSHA {
			return nil, fmt.Errorf("checked out %s instead of %s", wt.HeadSHA, order.HeadSHA)
		}
		req.WorktreePath = wt.WorktreePath
	}
	return r.Review(ctx, req)
}

// writeReview keeps the full latest review of a pull request on disk, replacing it atomically.
func writeReview(dir, owner, repo string, number int, report *codexrpc.ReviewReport) error {
	dir = filepath.Join(dir, strings.ToLower(owner+"__"+repo), fmt.Sprintf("pr-%d", number))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "review.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "review.json"))
}
