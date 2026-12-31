package loop

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

// PRObserver reads a pull request (implemented by *github.Client).
type PRObserver interface {
	FetchPR(ctx context.Context, owner, repo string, number int) (*ghclient.PR, error)
}

// Reviewer gives an independent judgment of one commit. It gets the material and its own last
// review, not what the matter's model thinks.
type Reviewer struct {
	Observer PRObserver
	// Checkout puts one commit of a pull request into a folder.
	Checkout  func(ctx context.Context, slug string, number int, sha, base string) (dir string, remove func(), err error)
	ForPeople func(ctx context.Context, slug string, number int, sha string) (paths []string, err error) // where a checked-out commit changes what only a person may agree to
	Shares    func(ctx context.Context, slug string, number int, sha, other string) (bool, error)        // whether a reviewed commit and another one have new commits in common
	Run       func(ctx context.Context, req codexrpc.ReviewRequest, policy string) (o *codexrpc.Opinion, tokens int64, err error)
	Policies  func() ([]Policy, error) // the ordinary one first, then those on trial
}

// Policy is one version of what reviews go by.
type Policy struct {
	Dir   string
	Hash  string // a new one makes old commits reviewable again
	Share int    // on trial: percent of the new pull requests that get it; 0 takes it back from those that have it
}

// maxAttempts bounds the reviews of one commit that may fail, paid or not.
const maxAttempts = 100

// policy is what the reviews of a pull request go by. The first one draws it and the later ones keep
// it, because each goes on from the one before.
func (l *Loop) policy(m ledger.Matter) (Policy, error) {
	all, err := l.Review.Policies()
	if err != nil {
		return Policy{}, err
	}
	last, err := l.lastPolicy(m)
	if err != nil {
		return Policy{}, err
	}
	sum := sha256.Sum256([]byte(m.String()))
	draw := int(binary.BigEndian.Uint32(sum[:]) % 100)
	for _, p := range all[1:] {
		if last == p.Hash && p.Share > 0 || last == "" && 0 <= draw && draw < p.Share {
			return p, nil
		}
		draw -= p.Share
	}
	return all[0], nil
}

// takenBack says whether a policy was on trial and is no longer wanted.
func takenBack(all []Policy, hash string) bool {
	return hash != all[0].Hash && slices.ContainsFunc(all[1:], func(p Policy) bool { return p.Hash == hash && p.Share == 0 })
}

// policyOf is the hash in what a review was about.
func policyOf(commit string) string {
	_, rest, _ := strings.Cut(commit, "@")
	hash, _, _ := strings.Cut(rest, "@")
	return hash
}

// lastPolicy is the hash that the latest review of a pull request was asked for with, if any was.
func (l *Loop) lastPolicy(m ledger.Matter) (string, error) {
	asked, err := l.facts(m, kindReviewAsked)
	if err != nil || len(asked) == 0 {
		return "", err
	}
	return policyOf(asked[len(asked)-1].Commit), nil
}

// covers names what a review was about: a commit and the branch it goes into, which together make
// the diff, read under one version of the policy.
func (l *Loop) covers(m ledger.Matter, head, base string) (string, error) {
	p, err := l.policy(m)
	return head + "@" + p.Hash + "@" + base, err
}

// TakeBack reviews open pull requests again whose policy was on trial and is no longer wanted.
func (l *Loop) TakeBack() error {
	all, err := l.Review.Policies()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(all[1:], func(p Policy) bool { return takenBack(all, p.Hash) }) {
		return nil
	}
	for _, repo := range l.Repos {
		matters, err := l.Ledger.Matters(repo)
		if err != nil {
			return err
		}
		for _, m := range matters {
			last, err := l.lastPolicy(m)
			if err == nil && takenBack(all, last) {
				l.mu.Lock()
				busy := l.lockOf(m) // a look can ask for the same review
				l.mu.Unlock()
				if !busy.take(l.ctx) {
					return l.ctx.Err()
				}
				err = l.reviewNow(m)
				busy.free()
			}
			if err != nil { // one that cannot be read must not stop the rest
				l.Report(fmt.Errorf("take back the policy of %s: %w", m, err))
			}
		}
	}
	return nil
}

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
	subject, err := l.covers(m, now.Head, now.Base)
	if err != nil {
		return ledger.Fact{}, err
	}
	earlier, err := l.facts(m, kindReviewAsked, kindReviewRun)
	if err != nil {
		return ledger.Fact{}, err
	}
	asked, runs := 0, 0
	for _, f := range earlier {
		if f.Commit != subject {
			continue
		}
		if f.Kind == kindReviewRun {
			runs++
			continue
		}
		asked++
		if failed, err := l.failed(m, f.ID); err != nil {
			return ledger.Fact{}, err
		} else if !failed {
			return notDone("this commit was already reviewed, or is being reviewed"), nil
		}
	}
	if n := max(asked, runs); n >= maxAttempts {
		return notDone("reviewing this commit already failed %d times", n), nil
	}
	return ledger.Fact{Kind: kindReviewAsked, Commit: subject, Text: "started for commit " + now.Head}, nil
}

// reviewOf finds the last independent review of this commit, or nil.
func (l *Loop) reviewOf(m ledger.Matter, now State) (f ledger.Fact, o *codexrpc.Opinion, err error) {
	subject, err := l.covers(m, now.Head, now.Base)
	if err != nil {
		return f, nil, err
	}
	reviews, err := l.facts(m, kindReview)
	for _, f := range slices.Backward(reviews) {
		if f.Commit == subject {
			err := json.Unmarshal([]byte(f.Text), &o)
			return f, o, err
		}
	}
	return f, nil, err
}

// reviewMissing says what the independent review of this commit lacks for approving or merging it.
func (l *Loop) reviewMissing(m ledger.Matter, now State) (string, error) {
	st, err := l.load(m) // before the review is read, or a second look could end in between
	if err != nil {
		return "", err
	}
	f, o, err := l.reviewOf(m, now)
	if err != nil {
		return "", err
	}
	if o == nil {
		return "this commit has no independent review yet", nil
	}
	if !approves(o) {
		return "the independent review does not approve this commit", nil
	}
	if len(st.openReviews()) > 0 {
		return "this commit is being looked at again, because another pull request with some of the same commits was held", nil
	}
	if o.Decider != "looper" {
		if ok, err := l.World.Agreed(l.ctx, m, now.Head, f.At); err != nil || !ok {
			return "the independent review leaves this to a person, and none with write access has approved this commit on GitHub or, as its author, answered in a comment since", err
		}
	}
	return "", nil
}

func isBlocking(f codexrpc.ReviewFinding) bool { return f.Blocking }

func approves(o *codexrpc.Opinion) bool {
	return o.Verdict == "approve_advisory" && !slices.ContainsFunc(o.Findings, isBlocking)
}

type reviewed struct {
	ledger.Fact
	*codexrpc.Opinion
}

// lastReviews is the last review of every other pull request in the repository. One that cannot be
// read is reported and left out: it must not stop the others. One under a policy that was taken back
// counts for nothing.
func (l *Loop) lastReviews(m ledger.Matter) (map[ledger.Matter]reviewed, error) {
	out := map[ledger.Matter]reviewed{}
	policies, err := l.Review.Policies()
	if err != nil {
		return nil, err
	}
	matters, err := l.Ledger.Matters(m.Repo)
	for _, other := range matters {
		if other == m {
			continue
		}
		reviews, err := l.facts(other, kindReview)
		if err == nil && len(reviews) == 0 {
			continue
		}
		last := reviewed{Opinion: &codexrpc.Opinion{}}
		if err == nil {
			last.Fact = reviews[len(reviews)-1]
			err = json.Unmarshal([]byte(last.Text), last.Opinion)
		}
		if err != nil {
			l.Report(fmt.Errorf("the last review of %s: %w", other, err))
			continue
		}
		if !takenBack(policies, policyOf(last.Commit)) {
			out[other] = last
		}
	}
	return out, err
}

// shares says whether both commits bring the same new ones. A commit can be gone, which is no reason
// to do without the review.
func (l *Loop) shares(m ledger.Matter, commit, other string) bool {
	head, _, _ := strings.Cut(commit, "@")
	other, _, _ = strings.Cut(other, "@")
	ok, err := l.Review.Shares(l.ctx, m.Repo, m.Number, head, other)
	if err != nil && l.ctx.Err() == nil {
		l.Report(fmt.Errorf("compare the commits of %s with %s: %w", m, other, err))
	}
	return ok
}

// held finds what other pull requests with some of the same commits are held for: the problems by
// the hold, which is that review.
func (l *Loop) held(m ledger.Matter, commit string) (map[string]string, error) {
	others, err := l.lastReviews(m)
	out := map[string]string{}
	for other, o := range others {
		problems := slices.DeleteFunc(o.Findings, func(f codexrpc.ReviewFinding) bool { return !f.Blocking })
		if len(problems) == 0 || !l.shares(m, commit, o.Commit) {
			continue
		}
		raw, err := json.MarshalIndent(problems, "", " ")
		if err != nil {
			return nil, err
		}
		out[hold(other, o.ID)] = fmt.Sprintf("#%d:\n%s", other.Number, raw)
	}
	return out, err
}

func hold(m ledger.Matter, review string) string { return fmt.Sprintf("#%d/%s", m.Number, review) }

// knew finds the holds that the finished reviews of this commit were told of. Only the last attempt of
// each counts: it is the one that gave the result.
func (l *Loop) knew(m ledger.Matter, commit string) (map[string]bool, error) {
	facts, err := l.facts(m, kindReviewRun, kindReview)
	told, out := map[string]string{}, map[string]bool{}
	for _, f := range facts {
		if f.Commit != commit {
			continue
		}
		if f.Kind == kindReviewRun {
			told[f.ID[:strings.LastIndex(f.ID, ".run")]] = f.Text
			continue
		}
		for _, h := range strings.Fields(told[strings.TrimSuffix(f.ID, ".result")]) {
			out[h] = true
		}
	}
	return out, err
}

const again = "-again-" // in the ID of a request to look once more at a commit that was approved

// askAgain asks for one more look after a review that approved, if that is still the last one and no
// finished review of this commit knew of one of the holds. One at a time is enough: when it ends in
// approval, lookAgain finds what came up meanwhile. So a late approval never follows a hold, no two
// spend the same attempt, and no hold is paid for twice.
func (l *Loop) askAgain(m ledger.Matter, approval, commit string, holds ...string) error {
	l.asking.Lock()
	defer l.asking.Unlock()
	st, err := l.load(m)
	if err != nil {
		return err
	}
	// A policy that was taken back since is not gone by again. The new one has the commit reviewed anyway.
	policy, err := l.policy(m)
	if err != nil || policyOf(commit) != policy.Hash {
		return err
	}
	last, asked := "", 0
	for _, e := range st.entries {
		if e.Kind == kindReview {
			last = e.ID
		}
	}
	requests, err := l.facts(m, kindReviewAsked)
	if err != nil {
		return err
	}
	for _, f := range requests {
		if !st.has(f.ID+".result") && policyOf(f.Commit) == policy.Hash { // one under a policy taken back is being stopped
			return nil
		}
		if f.Commit == commit {
			asked++
		}
	}
	knew, err := l.knew(m, commit)
	if err != nil {
		return err
	}
	if last != approval || asked >= maxAttempts || !slices.ContainsFunc(holds, func(h string) bool { return !knew[h] }) {
		return nil
	}
	return l.record(m, ledger.Fact{ID: fmt.Sprintf("%d%s%d", m.Number, again, len(st.entries)), Kind: kindReviewAsked, Commit: commit, Quiet: true, Text: "approved before; another pull request with some of the same commits was held since"})
}

// lookAgain follows every review. If this one holds the pull request, approved ones with some of the
// same commits are checked for that. If it approves, and another was held meanwhile, it is checked itself.
func (l *Loop) lookAgain(m ledger.Matter, review, commit string, o *codexrpc.Opinion) error {
	if approves(o) {
		held, err := l.held(m, commit)
		if err != nil {
			return err
		}
		return l.askAgain(m, review, commit, slices.Collect(maps.Keys(held))...) // one look is enough for all of them
	}
	policies, err := l.Review.Policies()
	if err != nil || takenBack(policies, policyOf(commit)) || !slices.ContainsFunc(o.Findings, isBlocking) {
		return err
	}
	others, err := l.lastReviews(m)
	if err != nil {
		return err
	}
	for other, its := range others {
		if !approves(its.Opinion) || !l.shares(other, its.Commit, commit) {
			continue
		}
		now, err := try(l, func() (State, error) { return l.World.State(l.ctx, other) })
		subject := ""
		if err == nil && now.Open {
			subject, err = l.covers(other, now.Head, now.Base)
		}
		if err == nil && its.Commit == subject {
			if err = l.askAgain(other, its.ID, its.Commit, hold(m, review)); err == nil {
				err = l.Wake(other)
			}
		}
		if err != nil {
			l.Report(fmt.Errorf("%s: %w", other, err))
		}
	}
	return nil
}

// failed reports whether a requested review ended without an opinion.
func (l *Loop) failed(m ledger.Matter, askedID string) (bool, error) {
	entries, err := l.Ledger.Entries(m)
	return slices.ContainsFunc(entries, func(e ledger.Entry) bool { return e.ID == askedID+".result" && e.Kind == kindReviewFailed }), err
}

// reviewNewCode asks for a review of new code before the model has looked at it: it would nearly
// always ask, and this way both read at the same time. Drafts are left to the model.
func (l *Loop) reviewNewCode(m ledger.Matter, st *state) error {
	if m.Number == 0 || !slices.ContainsFunc(st.news, func(f ledger.Fact) bool {
		return slices.Contains([]string{kindOpened, kindReopened, kindPushed, kindReady}, f.Kind)
	}) {
		return nil
	}
	return l.reviewNow(m)
}

// reviewNow has the current commit reviewed, unless it was or is a draft.
func (l *Loop) reviewNow(m ledger.Matter) error {
	now, err := l.World.State(l.ctx, m)
	if err != nil || !now.Open || !now.Pull || now.Draft || l.outside(m, now.Base) {
		return err
	}
	if asked, err := l.askNow(m, now); err != nil || !asked {
		return err
	}
	st, err := l.load(m)
	if err != nil {
		return err
	}
	return l.runReviews(m, st)
}

// askNow does not overlap with askAgain, which could otherwise have the last word under a policy just taken back.
func (l *Loop) askNow(m ledger.Matter, now State) (bool, error) {
	l.asking.Lock()
	defer l.asking.Unlock()
	f, err := l.askReview(m, now)
	if err != nil || f.Kind != kindReviewAsked {
		return false, err
	}
	st, err := l.load(m)
	if err != nil {
		return false, err
	}
	f.ID, f.Quiet = fmt.Sprintf("%d-new-code-%d", m.Number, len(st.entries)), true
	return true, l.record(m, f)
}

// runReviews starts the reviews that were asked for and stops those of code that was replaced.
func (l *Loop) runReviews(m ledger.Matter, st *state) error {
	open := st.openReviews()
	if len(open) == 0 {
		return nil
	}
	pushes, err := l.facts(m, kindPushed)
	if err != nil {
		return err
	}
	last, err := l.Ledger.Read(m, open[len(open)-1])
	if err != nil {
		return err
	}
	for _, e := range open {
		asked, err := l.Ledger.Read(m, e)
		if err != nil {
			return err
		}
		head, _, _ := strings.Cut(asked.Commit, "@")
		// The review may have been asked for before the push it is about was reported, and pushes
		// can be reported in the wrong order.
		replaced := false
		if len(pushes) > 0 {
			last := slices.MaxFunc(pushes, func(a, b ledger.Fact) int { return a.At.Compare(b.At) })
			replaced = last.Seen.After(e.Seen) && last.Commit != head
		}
		// The same commit is being reviewed under another policy, whose result must be the last word.
		again := strings.HasPrefix(last.Commit, head+"@") && last.Commit != asked.Commit
		l.startReview(m, e, replaced || again)
	}
	return nil
}

func (l *Loop) startReview(m ledger.Matter, asked ledger.Entry, replaced bool) {
	key := m.String() + " " + asked.ID
	l.mu.Lock()
	stop, running := l.reviews[key]
	ctx := l.ctx
	if !running {
		ctx, stop = context.WithCancel(l.ctx)
		l.reviews[key] = stop
	}
	l.mu.Unlock()
	if replaced {
		stop()
	}
	if running {
		return
	}
	l.goDo(func() {
		defer stop()
		err := l.review(ctx, m, asked)
		if err != nil && ctx.Err() == nil {
			l.Report(fmt.Errorf("review of %s: %w", m, err))
			select { // the request is still open
			case <-time.After(l.Retry):
			case <-ctx.Done():
			}
		}
		if err != nil && ctx.Err() != nil && l.ctx.Err() == nil {
			// Quiet: the push that replaced the code wakes the matter.
			err = l.record(m, ledger.Fact{ID: asked.ID + ".result", Kind: kindReviewFailed, Quiet: true, Text: "stopped: new commits arrived, or the policy or target branch changed"})
			if err != nil {
				l.Report(fmt.Errorf("review of %s: %w", m, err))
			}
		}
		l.mu.Lock()
		delete(l.reviews, key)
		l.mu.Unlock()
		if l.ctx.Err() == nil {
			if err := l.Wake(m); err != nil {
				l.Report(fmt.Errorf("%s: %w", m, err))
				l.alarm(m, time.Now().Add(l.Retry))
			}
		}
	})
}

// review runs one requested review and records the result, whatever it is. An error means there
// is no result yet and it is tried again later.
func (l *Loop) review(ctx context.Context, m ledger.Matter, entry ledger.Entry) error {
	if done, err := l.Ledger.Has(m, entry.ID+".result"); err != nil || done {
		return err // finished since Wake read the ledger
	}
	asked, err := l.Ledger.Read(m, entry)
	if err != nil {
		return err
	}
	head, _, _ := strings.Cut(asked.Commit, "@")
	var tokens int64
	result := func(kind, text string) error {
		if ctx.Err() != nil {
			return ctx.Err() // shutting down, or the code was replaced
		}
		return l.record(m, ledger.Fact{ID: asked.ID + ".result", Kind: kind, Commit: asked.Commit, Tokens: tokens, Text: text})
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
	if req.Instructions, err = l.instructions(m, asked.ID); err != nil {
		return err
	}
	if used, err := l.spent(); err != nil || used+callCost(kindReviewRun) > l.CallsPerHour {
		return errors.Join(err, errNoCalls) // cheaper to find out before preparing
	}
	if !l.slots.take(ctx) {
		return ctx.Err()
	}
	defer l.slots.free()

	// Everything that can fail without the model comes before paying for it.
	stale, cleanup, err := l.Review.prepare(ctx, m, head, &req)
	defer cleanup()
	if stale != "" {
		return result(kindReviewFailed, stale)
	}
	if err != nil {
		if errors.Is(err, ErrFinal) {
			return result(kindReviewFailed, "could not prepare the review: "+err.Error())
		}
		return err
	}
	forPeople, err := l.Review.ForPeople(ctx, m.Repo, m.Number, head)
	if err != nil {
		return err
	}
	held, err := l.held(m, asked.Commit)
	if err != nil {
		return err
	}
	if req.Again = strings.Contains(asked.ID, again); req.Again {
		knew, err := l.knew(m, asked.Commit)
		if err != nil {
			return err
		}
		maps.DeleteFunc(held, func(h, _ string) bool { return knew[h] })
	}
	req.Elsewhere = strings.Join(slices.Sorted(maps.Values(held)), "\n\n")
	if req.Again && req.Elsewhere == "" {
		return result(kindReviewFailed, "nothing new is left to check: the other pull request is no longer held, or a review knew of it")
	}
	policy, err := l.policy(m) // last, because comparing commits takes a while
	if err != nil {
		return err
	}
	if l.outside(m, req.BaseRef) || head+"@"+policy.Hash+"@"+req.BaseRef != asked.Commit {
		return result(kindReviewFailed, "the review policy or the target branch changed before the review started")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	run := fmt.Sprintf("%s.run%d", asked.ID, paid+1)
	ok, err := l.payFor(m, ledger.Fact{ID: run, Kind: kindReviewRun, Commit: asked.Commit, Text: strings.Join(append([]string{"holds elsewhere that it knows of:"}, slices.Sorted(maps.Keys(held))...), " ")}) // read by knew
	if err != nil {
		return err
	}
	if !ok {
		return errNoCalls
	}
	opinion, tokens, err := l.Review.run(codexrpc.Traced(ctx, l.Ledger.Trace(m, run)), req, policy.Dir)
	if err != nil {
		return err // like a failed judgment, tried again after a while
	}
	if before := (codexrpc.Opinion{}); req.Again && json.Unmarshal([]byte(req.Previous), &before) == nil {
		// It was asked about something else, so what the review before it left to a person or would not run still stands.
		if before.Decider == "human" {
			if opinion.Decider == "human" && !strings.Contains(before.DeciderWhy, opinion.DeciderWhy) {
				before.DeciderWhy += "\n" + opinion.DeciderWhy
			}
			opinion.Decider, opinion.DeciderWhy = "human", before.DeciderWhy
		}
		if !before.SafeToRun {
			opinion.SafeToRun, opinion.SafeWhy = false, before.SafeWhy
		}
	}
	if len(forPeople) > 0 { // whatever the reviewer thinks
		why := "The operator keeps changes to these files for a person to agree to, however good they are: " + strings.Join(forPeople, ", ")
		if opinion.Decider == "human" { // it has a question of its own
			why = opinion.DeciderWhy + "\n" + why
		}
		opinion.Decider, opinion.DeciderWhy = "human", why
	}
	raw, err := json.MarshalIndent(opinion, "", " ")
	if err != nil {
		return err
	}
	fmt.Printf("[loop] %s: reviewed %s, %d tokens\n", m, head, tokens)
	if err := result(kindReview, string(raw)); err != nil {
		return err
	}
	if err := l.lookAgain(m, asked.ID+".result", asked.Commit, opinion); err != nil {
		l.Report(fmt.Errorf("look again after the review of %s: %w", m, err)) // the review itself is done
	}
	return nil
}

var errNoCalls = errors.New("no model calls left this hour")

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

// prepare reads the pull request and checks it out. stale says why a review no longer makes sense.
func (r Reviewer) prepare(ctx context.Context, m ledger.Matter, head string, req *codexrpc.ReviewRequest) (stale string, cleanup func(), err error) {
	cleanup = func() {}
	owner, repo, _ := strings.Cut(m.Repo, "/")
	pr, err := r.Observer.FetchPR(ctx, owner, repo, m.Number)
	if err != nil {
		return "", cleanup, err
	}
	if pr.State != "open" {
		return "the pull request ended before the review started", cleanup, nil
	}
	if pr.HeadSHA != head {
		return fmt.Sprintf("the head moved from %s to %s before the review started", head, pr.HeadSHA), cleanup, nil
	}
	req.Repo, req.PRNumber, req.Title, req.Body, req.Author = m.Repo, pr.Number, pr.Title, pr.Body, pr.Author
	req.HeadSHA, req.BaseRef, req.AskedFor = head, pr.Base, pr.AskedFor
	dir, remove, err := r.Checkout(ctx, m.Repo, m.Number, head, pr.Base)
	if err != nil {
		return "", cleanup, err
	}
	diff, err := os.Open(filepath.Join(dir, ghclient.DiffFile))
	if err != nil {
		return "", remove, err
	}
	defer diff.Close()
	start, err := io.ReadAll(io.LimitReader(diff, 1<<20)) // more than the prompt has room for
	req.WorktreePath, req.Diff = dir, string(start)
	return "", remove, err
}

// run turns a panic into an error, like judge.
func (r Reviewer) run(ctx context.Context, req codexrpc.ReviewRequest, policy string) (o *codexrpc.Opinion, tokens int64, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return r.Run(ctx, req, policy)
}
