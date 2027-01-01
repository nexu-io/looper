// Package review has one commit judged by a model that does not see what the first one thinks.
package review

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

// Kinds of facts written here.
const (
	Asked  = "review-asked"
	Paid   = "review-run" // written before paying for it
	Done   = "review"
	Failed = "review-failed"
)

// Loop is what a review needs of whoever looks after the matters.
type Loop interface {
	Now(ctx context.Context, m ledger.Matter) (ghclient.Status, error)
	Outside(m ledger.Matter, base string) bool                        // it goes into a branch that is not looked after
	Room(kind string) (bool, error)                                   // for paying, as it is now
	Pay(m ledger.Matter, f ledger.Fact) (bool, error)                 // records a model call, if there is room for it
	Slot(ctx context.Context) (free func(), ok bool)                  // one of those for calls at the same time
	Hold(ctx context.Context, m ledger.Matter) (free func(), ok bool) // keeps the matter from being looked at
	Go(f func()) bool                                                 // unless it is shutting down
	Pause(ctx context.Context)                                        // after a failure
	WakeOrRetry(m ledger.Matter)
}

// Reviews are independent judgments of one commit each. They get the material and their own last
// review, not what the matter's model thinks.
type Reviews struct {
	Loop     Loop
	Ledger   *ledger.Ledger
	Report   func(error)
	Observer interface { // reads a pull request
		FetchPR(ctx context.Context, owner, repo string, number int) (*ghclient.PR, error)
	}
	// Agreed says whether a person approves merging this commit, after a review left it to one.
	Agreed func(ctx context.Context, m ledger.Matter, head string, since time.Time) (bool, error)
	// Checkout puts one commit of a pull request into a folder.
	Checkout  func(ctx context.Context, slug string, number int, sha, base string) (dir string, remove func(), err error)
	ForPeople func(ctx context.Context, slug string, number int, sha string) (paths []string, err error) // where a checked-out commit changes what only a person may agree to
	Run       func(ctx context.Context, req codexrpc.ReviewRequest, policy string) (o *codexrpc.Opinion, tokens int64, err error)
	Policies  func() ([]Policy, error) // the ordinary one first, then those on trial
	Plugins   map[string]Plugin        // by the name that a policy uses

	asking  sync.Mutex // finding that there is no request and recording one are one step
	mu      sync.Mutex
	running map[string]context.CancelFunc // by matter and the ID of the fact that asked
}

// Cost is how many model calls a kind of fact stands for.
func (r *Reviews) Cost(kind string) int { return map[string]int{Paid: 3}[kind] }

// Ended says whether a kind of fact is the result of a review.
func (r *Reviews) Ended(kind string) bool { return kind == Done || kind == Failed }

// Policy is one version of what reviews go by.
type Policy struct {
	Dir   string
	Hash  string // a new one makes old commits reviewable again
	Share int    // on trial: percent of the new pull requests that get it; 0 takes it back from those that have it

	Plugins []string // part of the hash
}

// MaxAttempts bounds the reviews of one commit that may fail, paid or not.
const MaxAttempts = 100

// policy is what the reviews of a pull request go by. The first one draws it and the later ones keep
// it, because each goes on from the one before.
func (r *Reviews) policy(m ledger.Matter) (Policy, error) {
	all, err := r.Policies()
	if err != nil {
		return Policy{}, err
	}
	last, err := r.lastPolicy(m)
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
func (r *Reviews) lastPolicy(m ledger.Matter) (string, error) {
	asked, err := r.Ledger.Facts(m, Asked)
	if err != nil || len(asked) == 0 {
		return "", err
	}
	return policyOf(asked[len(asked)-1].Commit), nil
}

// covers names what a review was about: a commit and the branch it goes into, which together make
// the diff, read under one version of the policy.
func (r *Reviews) covers(m ledger.Matter, head, base string) (string, error) {
	p, err := r.policy(m)
	return head + "@" + p.Hash + "@" + base, err
}

// TakeBack reviews open pull requests again whose policy was on trial and is no longer wanted.
func (r *Reviews) TakeBack(ctx context.Context, repos []string) error {
	all, err := r.Policies()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(all[1:], func(p Policy) bool { return takenBack(all, p.Hash) }) {
		return nil
	}
	for _, repo := range repos {
		matters, err := r.Ledger.Matters(repo)
		if err != nil {
			return err
		}
		for _, m := range matters {
			last, err := r.lastPolicy(m)
			if err == nil && takenBack(all, last) {
				free, ok := r.Loop.Hold(ctx, m) // a look can ask for the same review
				if !ok {
					return ctx.Err()
				}
				err = r.Now(ctx, m)
				free()
			}
			if err != nil { // one that cannot be read must not stop the rest
				r.Report(fmt.Errorf("take back the policy of %s: %w", m, err))
			}
		}
	}
	return nil
}

// open lists requests without a result.
func open(entries []ledger.Entry) (out []ledger.Entry) {
	for _, e := range entries {
		if e.Kind == Asked && !slices.ContainsFunc(entries, func(r ledger.Entry) bool { return r.ID == e.ID+".result" }) {
			out = append(out, e)
		}
	}
	return out
}

func notDone(format string, a ...any) ledger.Fact {
	return ledger.Fact{Kind: ledger.NotDone, Text: fmt.Sprintf(format, a...)}
}

// Ask is the outcome of asking for a review. Resume starts it once it is recorded, now or after a restart.
func (r *Reviews) Ask(m ledger.Matter, now ghclient.Status) (ledger.Fact, error) {
	if !now.Pull {
		return notDone("only a pull request has code to review"), nil
	}
	subject, err := r.covers(m, now.Head, now.Base)
	if err != nil {
		return ledger.Fact{}, err
	}
	earlier, err := r.Ledger.Facts(m, Asked, Paid)
	if err != nil {
		return ledger.Fact{}, err
	}
	asked, runs := 0, 0
	for _, f := range earlier {
		if f.Commit != subject {
			continue
		}
		if f.Kind == Paid {
			runs++
			continue
		}
		asked++
		if failed, err := r.failed(m, f.ID); err != nil {
			return ledger.Fact{}, err
		} else if !failed {
			return notDone("this commit was already reviewed, or is being reviewed"), nil
		}
	}
	if n := max(asked, runs); n >= MaxAttempts {
		return notDone("reviewing this commit already failed %d times", n), nil
	}
	return ledger.Fact{Kind: Asked, Commit: subject, Text: "started for commit " + now.Head}, nil
}

// of finds the last independent review of this commit, or nil.
func (r *Reviews) of(m ledger.Matter, now ghclient.Status) (f ledger.Fact, o *codexrpc.Opinion, err error) {
	subject, err := r.covers(m, now.Head, now.Base)
	if err != nil {
		return f, nil, err
	}
	reviews, err := r.Ledger.Facts(m, Done)
	for _, f := range slices.Backward(reviews) {
		if f.Commit == subject {
			err := json.Unmarshal([]byte(f.Text), &o)
			return f, o, err
		}
	}
	return f, nil, err
}

// Of is the last independent review of this commit, as it is shown to a model. Empty if there is none.
func (r *Reviews) Of(m ledger.Matter, now ghclient.Status) (string, error) {
	f, _, err := r.of(m, now)
	return f.Text, err
}

// SafeToRun says whether a review found that this commit can be run.
func (r *Reviews) SafeToRun(m ledger.Matter, now ghclient.Status) (bool, error) {
	_, o, err := r.of(m, now)
	return o != nil && o.SafeToRun, err
}

// Missing says what the independent review of this commit lacks for approving or merging it.
func (r *Reviews) Missing(ctx context.Context, m ledger.Matter, now ghclient.Status) (string, error) {
	entries, err := r.Ledger.Entries(m) // before the review is read, or a second look could end in between
	if err != nil {
		return "", err
	}
	f, o, err := r.of(m, now)
	if err != nil {
		return "", err
	}
	if o == nil {
		return "this commit has no independent review yet", nil
	}
	if !approves(o) {
		return "the independent review does not approve this commit", nil
	}
	if slices.ContainsFunc(open(entries), func(e ledger.Entry) bool { return strings.Contains(e.ID, again) }) {
		return "this commit is being looked at again, because there is new evidence about it", nil
	}
	if o.Decider != "looper" {
		if ok, err := r.Agreed(ctx, m, now.Head, f.At); err != nil || !ok {
			return "the independent review leaves this to a person, and none with write access has approved this commit on GitHub or, as its author, answered in a comment since", err
		}
	}
	return "", nil
}

// failed reports whether a requested review ended without an opinion.
func (r *Reviews) failed(m ledger.Matter, askedID string) (bool, error) {
	entries, err := r.Ledger.Entries(m)
	return slices.ContainsFunc(entries, func(e ledger.Entry) bool { return e.ID == askedID+".result" && e.Kind == Failed }), err
}

// Now has the current commit reviewed, unless it was or is a draft.
func (r *Reviews) Now(ctx context.Context, m ledger.Matter) error {
	now, err := r.Loop.Now(ctx, m)
	if err != nil || !now.Open || !now.Pull || now.Draft || r.Loop.Outside(m, now.Base) {
		return err
	}
	if asked, err := r.askNow(m, now); err != nil || !asked {
		return err
	}
	entries, err := r.Ledger.Entries(m)
	if err != nil {
		return err
	}
	return r.Resume(ctx, m, entries)
}

// askNow does not overlap with lookAgain, which could otherwise have the last word under a policy just taken back.
func (r *Reviews) askNow(m ledger.Matter, now ghclient.Status) (bool, error) {
	r.asking.Lock()
	defer r.asking.Unlock()
	f, err := r.Ask(m, now)
	if err != nil || f.Kind != Asked {
		return false, err
	}
	entries, err := r.Ledger.Entries(m)
	if err != nil {
		return false, err
	}
	f.ID, f.Quiet = fmt.Sprintf("%d-new-code-%d", m.Number, len(entries)), true
	return true, r.Ledger.Record(m, f)
}

// Resume starts the reviews that were asked for and stops those of code that was replaced.
func (r *Reviews) Resume(ctx context.Context, m ledger.Matter, entries []ledger.Entry) error {
	open := open(entries)
	if len(open) == 0 {
		return nil
	}
	pushes, err := r.Ledger.Facts(m, ledger.Pushed)
	if err != nil {
		return err
	}
	last, err := r.Ledger.Read(m, open[len(open)-1])
	if err != nil {
		return err
	}
	for _, e := range open {
		asked, err := r.Ledger.Read(m, e)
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
		r.start(ctx, m, e, replaced || again)
	}
	return nil
}

func (r *Reviews) start(all context.Context, m ledger.Matter, asked ledger.Entry, replaced bool) {
	key := m.String() + " " + asked.ID
	r.mu.Lock()
	defer r.mu.Unlock()
	if stop, running := r.running[key]; running {
		if replaced {
			stop()
		}
		return
	}
	ctx, stop := context.WithCancel(all)
	if replaced {
		stop()
	}
	if r.running == nil {
		r.running = map[string]context.CancelFunc{}
	}
	if !r.Loop.Go(func() {
		defer stop()
		err := r.review(ctx, all, m, asked)
		if err != nil && ctx.Err() == nil {
			r.Report(fmt.Errorf("review of %s: %w", m, err))
			r.Loop.Pause(ctx) // the request is still open
		}
		if err != nil && ctx.Err() != nil && all.Err() == nil {
			// Quiet: the push that replaced the code wakes the matter.
			err = r.Ledger.Record(m, ledger.Fact{ID: asked.ID + ".result", Kind: Failed, Quiet: true, Text: "stopped: new commits arrived, or the policy or target branch changed"})
			if err != nil {
				r.Report(fmt.Errorf("review of %s: %w", m, err))
			}
		}
		r.mu.Lock()
		delete(r.running, key)
		r.mu.Unlock()
		if all.Err() == nil {
			r.Loop.WakeOrRetry(m)
		}
	}) {
		stop()
		return
	}
	r.running[key] = stop
}

// review runs one requested review and records the result, whatever it is. An error means there
// is no result yet and it is tried again later. ctx ends when the code is replaced, all at shutdown.
func (r *Reviews) review(ctx, all context.Context, m ledger.Matter, entry ledger.Entry) error {
	if done, err := r.Ledger.Has(m, entry.ID+".result"); err != nil || done {
		return err // finished since Wake read the ledger
	}
	asked, err := r.Ledger.Read(m, entry)
	if err != nil {
		return err
	}
	head, _, _ := strings.Cut(asked.Commit, "@")
	var tokens int64
	result := func(kind, text string) error {
		if ctx.Err() != nil {
			return ctx.Err() // shutting down, or the code was replaced
		}
		return r.Ledger.Record(m, ledger.Fact{ID: asked.ID + ".result", Kind: kind, Commit: asked.Commit, Tokens: tokens, Text: text})
	}
	runs, err := r.Ledger.Facts(m, Paid, Done)
	if err != nil {
		return err
	}
	paid, req := 0, codexrpc.ReviewRequest{}
	for _, f := range runs {
		if f.Kind == Done { // the last one wins
			req.Previous = f.Text
			req.PreviousSHA, _, _ = strings.Cut(f.Commit, "@")
		} else if f.Commit == asked.Commit {
			paid++
		}
	}
	if paid >= MaxAttempts {
		return result(Failed, fmt.Sprintf("commit %s already had %d attempts", head, paid))
	}
	if req.Instructions, err = r.instructions(m, asked.ID); err != nil {
		return err
	}
	if room, err := r.Loop.Room(Paid); err != nil || !room {
		return errors.Join(err, errNoCalls) // cheaper to find out before preparing
	}
	free, ok := r.Loop.Slot(ctx)
	if !ok {
		return ctx.Err()
	}
	defer free()

	// Everything that can fail without the model comes before paying for it.
	stale, cleanup, err := r.prepare(ctx, m, head, &req)
	defer cleanup()
	if stale != "" {
		return result(Failed, stale)
	}
	if err != nil {
		if errors.Is(err, ghclient.ErrFinal) {
			return result(Failed, "could not prepare the review: "+err.Error())
		}
		return err
	}
	forPeople, err := r.ForPeople(ctx, m.Repo, m.Number, head)
	if err != nil {
		return err
	}
	req.Again = strings.Contains(asked.ID, again)
	evidence, ids, err := r.evidence(ctx, m, asked.Commit, req.Again)
	if err != nil {
		return err
	}
	if req.Evidence = evidence; req.Again && evidence == "" {
		return result(Failed, "nothing new is left to check: the evidence is gone, or a review knew of it")
	}
	policy, err := r.policy(m) // last, because finding evidence takes a while
	if err != nil {
		return err
	}
	if r.Loop.Outside(m, req.BaseRef) || head+"@"+policy.Hash+"@"+req.BaseRef != asked.Commit {
		return result(Failed, "the review policy or the target branch changed before the review started")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	run := fmt.Sprintf("%s.run%d", asked.ID, paid+1)
	ok, err = r.Loop.Pay(m, ledger.Fact{ID: run, Kind: Paid, Commit: asked.Commit, Text: strings.Join(ids, " ")}) // read by knew
	if err != nil {
		return err
	}
	if !ok {
		return errNoCalls
	}
	opinion, tokens, err := r.run(codexrpc.Traced(ctx, r.Ledger.Trace(m, run)), req, policy.Dir)
	if err != nil {
		return err // like a failed judgment, tried again after a while
	}
	if req.Again {
		keepDoubts(req.Previous, opinion)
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
	if err := result(Done, string(raw)); err != nil {
		return err
	}
	if err := r.Follow(all, m, asked.Commit, opinion); err != nil {
		r.Report(fmt.Errorf("after the review of %s: %w", m, err)) // the review itself is done
	}
	return nil
}

var errNoCalls = errors.New("no model calls left this hour")

// instructions finds the step that asked for a review.
func (r *Reviews) instructions(m ledger.Matter, askedID string) (string, error) {
	id, i, _ := strings.Cut(askedID, ".")
	entries, err := r.Ledger.Entries(m)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.ID == id && e.Kind == ledger.Judgment {
			f, err := r.Ledger.Read(m, e)
			if err != nil {
				return "", err
			}
			var j struct{ Steps []struct{ Text string } }
			if err := json.Unmarshal([]byte(f.Text), &j); err != nil {
				return "", fmt.Errorf("%s: %w", e.Name, err)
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
func (r *Reviews) prepare(ctx context.Context, m ledger.Matter, head string, req *codexrpc.ReviewRequest) (stale string, cleanup func(), err error) {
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
func (r *Reviews) run(ctx context.Context, req codexrpc.ReviewRequest, policy string) (o *codexrpc.Opinion, tokens int64, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return r.Run(ctx, req, policy)
}
