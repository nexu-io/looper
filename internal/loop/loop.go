// Package loop wakes a model when a matter needs a look, and carries out what it decides.
//
//	new fact, or time is up -> model judges -> the gate acts -> both are recorded as facts
//
// A repository, a pull request and an issue are all matters and run through the same code.
// Everything here is worked out from the ledger, so a restart only has to read it again.
package loop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

// Step is one thing the model wants done.
type Step struct {
	Action string `json:"action"`
	To     string `json:"to,omitempty"` // for note: "repo" or a number
	Why    string `json:"why"`
	Text   string `json:"text"`

	Request *ghclient.Request `json:"request,omitempty"` // for github
}

// Judgment is the model's answer each time it looks at a matter.
type Judgment struct {
	Assessment       string   `json:"assessment"`
	Steps            []Step   `json:"steps"`
	WaitingFor       []string `json:"waitingFor"`       // CI results worth waking up for; everything else always wakes
	NextCheckMinutes int      `json:"nextCheckMinutes"` // 0 is never, for a matter with nothing left to learn from
	Head             string   `json:"head,omitempty"`   // set by code: the commit it was looking at
	Through          string   `json:"through"`          // set by code: the last fact it could know of
	Instructions     string   `json:"-"`                // set by code: the looper.md used for this judgment
	Tokens           int64    `json:"tokens"`           // set by code
}

// Kinds of facts written here. The rest come from channels.
const (
	kindJudging  = ledger.Judging
	kindJudgment = ledger.Judgment
	kindFailed   = "judgment-failed"
	kindNote     = ledger.Note
	kindNotDone  = ledger.NotDone
	kindRefused  = ledger.Refused
	kindMovedOn  = "moved-on" // overtaken by events, unanswered or declined; the matter is judged again
	kindActing   = "acting"   // written before a step the public can see
)

// Kinds of facts from channels that say there is code to read.
const (
	kindOpened   = ledger.Opened
	kindReopened = ledger.Reopened
	kindPushed   = ledger.Pushed
	kindReady    = ledger.Ready
)

// Loop looks after every matter of the listed repositories.
type Loop struct {
	Ledger  *ledger.Ledger
	Repos   []string          // lowercase owner/repo
	Bases   map[string]string // the one branch it looks after there; empty means all
	World   World
	Judge   func(ctx context.Context, m ledger.Matter, prompt string) (Judgment, int64, error)
	Tell    func(ctx context.Context, key, text string) error
	Reviews Reviews
	// What Looper can do beyond hearing, judging and acting on GitHub. The loop knows nothing else about it.
	Abilities map[string]Ability                                 // by the action that a step asks for it with
	After     []func(ctx context.Context, m ledger.Matter) error // each gets a turn after a look at a matter
	Report    func(error)                                        // told about every failure of Looper itself

	Batch        time.Duration // lets a burst of events become one judgment
	Retry        time.Duration // wait after a failure
	CallsPerHour int           // model calls for all matters together; a judgment counts once; reviews and abilities say for themselves
	AtOnce       int           // matters judged or reviewed at the same time
	PublicPerDay int           // public steps per repository and UTC day

	ctx    context.Context
	mu     sync.Mutex
	alarms map[ledger.Matter]*time.Timer
	busy   map[ledger.Matter]lock
	waking sync.Mutex
	budget sync.Mutex // counting and reserving are one step, for model calls and public steps
	slots  lock
	work   sync.WaitGroup
}

// Reviews judge the code of one commit, without knowing what the matter's model thinks. The gate asks
// them before it approves, merges or lets CI run.
type Reviews interface {
	Now(ctx context.Context, m ledger.Matter) error                                    // has the current commit reviewed, unless it was
	Resume(ctx context.Context, m ledger.Matter, entries []ledger.Entry) error         // starts those asked for, stops those of replaced code
	Ask(m ledger.Matter, now ghclient.Status) (ledger.Fact, error)                     // the outcome of the step "review"
	Missing(ctx context.Context, m ledger.Matter, now ghclient.Status) (string, error) // what this commit lacks for a merge
	SafeToRun(m ledger.Matter, now ghclient.Status) (bool, error)                      // CI may run on this commit
	Of(m ledger.Matter, now ghclient.Status) (string, error)                           // the review itself, for whoever goes on from it
	Cost(kind string) int                                                              // model calls that a kind of fact stands for
	Ended(kind string) bool                                                            // a kind of fact that is the result of one
}

// Ability is a step the model can ask for that costs model calls. The gate checks the matter's current
// state first, pays for it, does it once, whatever comes of it, and records the outcome.
type Ability struct {
	Paid   string   // the kind of fact that is written before paying for it
	Calls  int      // how many model calls it counts as
	Hidden []string // kinds of facts it writes that the model is not shown
	// Do gets what the step asked for and the review of the current commit, if there is one. done is
	// false if nothing changed; result says what came of it.
	Do func(ctx context.Context, m ledger.Matter, now State, asked, review string) (done bool, result string, err error)
}

// lock lets as many in as it has room for. Waiting for it ends with ctx.
type lock chan struct{}

func (l lock) take(ctx context.Context) bool {
	select {
	case l <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (l lock) free() { <-l }

const (
	minCheck   = 30           // minutes
	maxCheck   = 30 * 24 * 60 // minutes
	staleAfter = time.Hour    // a step this old is judged again instead of carried out late

	// Someone who pushes again this soon is probably not done, so wait until they stop, but not forever.
	pushAgain = 2 * time.Minute
	pushCalm  = 20 * time.Second
	pushLimit = 2 * time.Minute
)

// Start picks up everything the ledger says is unfinished. Work stops when ctx ends; Wait
// returns when it has.
func (l *Loop) Start(ctx context.Context) error {
	l.ctx = ctx
	l.alarms, l.busy = map[ledger.Matter]*time.Timer{}, map[ledger.Matter]lock{}
	l.slots = make(lock, l.AtOnce)
	for _, repo := range l.Repos {
		matters, err := l.Ledger.Matters(repo)
		if err != nil {
			return err
		}
		for _, m := range matters {
			if err := l.Wake(m); err != nil { // one damaged folder must not stop the rest
				l.Report(fmt.Errorf("%s: %w", m, err))
			}
		}
	}
	return nil
}

func (l *Loop) Wait() {
	l.mu.Lock() // whoever got past the check in Go has been counted
	l.mu.Unlock()
	l.work.Wait()
}

// Wake sets the matter's alarm from its facts. Call it whenever a fact was added.
func (l *Loop) Wake(m ledger.Matter) error {
	l.waking.Lock() // otherwise an older reading could replace a newer alarm
	defer l.waking.Unlock()
	st, err := l.load(m)
	if err != nil {
		return err
	}
	if err := l.Reviews.Resume(l.ctx, m, st.entries); err != nil {
		return err
	}
	l.alarm(m, l.due(m, st))
	return nil
}

func (l *Loop) alarm(m ledger.Matter, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.alarms[m]; t != nil {
		t.Stop()
		delete(l.alarms, m)
	}
	if at.IsZero() || l.ctx.Err() != nil {
		return
	}
	busy := l.lockOf(m)
	l.alarms[m] = time.AfterFunc(time.Until(at), func() {
		l.Go(func() {
			if !busy.take(l.ctx) {
				return
			}
			again, err := l.look(m)
			busy.free()
			if err != nil && l.ctx.Err() == nil {
				l.Report(fmt.Errorf("%s: %w", m, err))
				again = time.Now().Add(l.Retry)
			}
			if !again.IsZero() {
				l.alarm(m, again)
			} else {
				l.WakeOrRetry(m)
			}
		})
	})
}

// WakeOrRetry is Wake for whoever cannot do anything about an error.
func (l *Loop) WakeOrRetry(m ledger.Matter) {
	if err := l.Wake(m); err != nil {
		l.Report(fmt.Errorf("%s: %w", m, err))
		l.alarm(m, time.Now().Add(l.Retry))
	}
}

// lockOf is held by whoever looks at the matter. The caller holds l.mu.
func (l *Loop) lockOf(m ledger.Matter) lock {
	if l.busy[m] == nil {
		l.busy[m] = make(lock, 1)
	}
	return l.busy[m]
}

// Go runs f, unless it is shutting down. Wait waits for it.
func (l *Loop) Go(f func()) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx.Err() != nil {
		return false
	}
	l.work.Add(1)
	go func() { defer l.work.Done(); f() }()
	return true
}

// Now is how the matter is on GitHub.
func (l *Loop) Now(ctx context.Context, m ledger.Matter) (ghclient.Status, error) {
	now, err := try(l, func() (State, error) { return l.World.State(ctx, m) })
	return now.Status, err
}

// Slot waits for one of the places for model calls at the same time.
func (l *Loop) Slot(ctx context.Context) (free func(), ok bool) {
	return l.slots.free, l.slots.take(ctx)
}

// Hold keeps the matter from being looked at.
func (l *Loop) Hold(ctx context.Context, m ledger.Matter) (free func(), ok bool) {
	l.mu.Lock()
	busy := l.lockOf(m)
	l.mu.Unlock()
	return busy.free, busy.take(ctx)
}

// Pause waits as long as after any failure.
func (l *Loop) Pause(ctx context.Context) {
	select {
	case <-time.After(l.Retry):
	case <-ctx.Done():
	}
}

// state is what the ledger says about one matter.
type state struct {
	entries []ledger.Entry
	last    *Judgment
	lastAt  ledger.Entry
	news    []ledger.Fact // recorded since the last judgment looked
	failed  time.Time     // the latest failed judgment since then
}

func (l *Loop) load(m ledger.Matter) (*state, error) {
	entries, err := l.Ledger.Entries(m)
	if err != nil {
		return nil, err
	}
	st := &state{entries: entries}
	from := 0
	for i, e := range slices.Backward(entries) {
		if e.Kind != kindJudgment {
			continue
		}
		if st.last, err = l.readJudgment(m, e); err != nil {
			return nil, err
		}
		st.lastAt = e
		// Facts recorded while it was thinking come before it, but it did not see them.
		from = i
		for from > 0 && entries[from-1].Name > st.last.Through {
			from--
		}
		break
	}
	for _, e := range entries[from:] {
		if e.Kind == kindFailed {
			st.failed = e.Seen
			continue
		}
		f, err := l.Ledger.Read(m, e)
		if err != nil {
			return nil, err
		}
		if !f.Quiet {
			st.news = append(st.news, f)
		}
	}
	return st, nil
}

func (l *Loop) readJudgment(m ledger.Matter, e ledger.Entry) (*Judgment, error) {
	f, err := l.Ledger.Read(m, e)
	if err != nil {
		return nil, err
	}
	j := &Judgment{}
	if err := json.Unmarshal([]byte(f.Text), j); err != nil {
		return nil, fmt.Errorf("%s: %w", e.Name, err)
	}
	return j, nil
}

func (st *state) has(id string) bool {
	return slices.ContainsFunc(st.entries, func(e ledger.Entry) bool { return e.ID == id })
}

func stepID(judgment string, i int) string { return fmt.Sprintf("%s.%d", judgment, i) }

// unfinished lists the last judgment's steps without a recorded outcome.
func (st *state) unfinished() (out []int) {
	if st.last != nil {
		for i := range st.last.Steps {
			if !st.has(stepID(st.lastAt.ID, i)) {
				out = append(out, i)
			}
		}
	}
	return out
}

func isCI(kind string) bool { return strings.HasPrefix(kind, "ci-") }

// wakes says whether a fact is worth a judgment now. Only CI results can be waited out.
func (st *state) wakes(f ledger.Fact) bool {
	return st.last == nil || !isCI(f.Kind) || slices.Contains(st.last.WaitingFor, f.Kind)
}

// due is when the matter needs the model next; zero is never.
func (l *Loop) due(m ledger.Matter, st *state) time.Time {
	if open := st.unfinished(); len(open) > 0 {
		return l.goOn(m, st, open[0])
	}
	var at time.Time
	if m.Number == 0 && st.last == nil {
		at = time.Now() // a repository nobody has looked at yet
	}
	if at.IsZero() {
		at = l.settled(st)
	}
	if st.last != nil && st.last.NextCheckMinutes > 0 {
		check := st.lastAt.Seen.Add(time.Duration(min(max(st.last.NextCheckMinutes, minCheck), maxCheck)) * time.Minute)
		if at.IsZero() || check.Before(at) {
			at = check
		}
	}
	if again := st.failed.Add(l.Retry); !st.failed.IsZero() && !at.IsZero() && again.After(at) {
		at = again
	}
	return at
}

// goOn is when to carry out a step: now, unless it was sent and got no answer. GitHub may need a
// moment to show what it did. Taking a merge back does not wait.
func (l *Loop) goOn(m ledger.Matter, st *state, i int) time.Time {
	now := time.Now()
	for _, e := range slices.Backward(st.entries) {
		if !strings.HasPrefix(e.ID, stepID(st.lastAt.ID, i)+".act.") {
			continue
		}
		if needs, err := l.World.Needs(m, st.last.Steps[i]); err != nil || needs == ghclient.Branch {
			return now
		}
		if at := e.Seen.Add(l.Retry); at.After(now) {
			return at
		}
		return now
	}
	return now
}

// settled is when the news is worth a judgment: at once for the result of a review, which comes
// alone, and otherwise after a moment, because one push is reported as several events.
func (l *Loop) settled(st *state) (at time.Time) {
	var first time.Time
	pushed := false
	for _, f := range st.news {
		if !st.wakes(f) {
			continue
		}
		pushed = pushed || f.Kind == kindPushed
		if first.IsZero() {
			first = f.Seen
		}
		t := f.Seen.Add(l.Batch)
		if l.Reviews.Ended(f.Kind) {
			t = f.Seen
		}
		if at.IsZero() || t.Before(at) {
			at = t
		}
	}
	if !pushed {
		return at
	}
	var last, before time.Time
	for _, e := range st.entries {
		if e.Kind == kindPushed || e.Kind == kindOpened {
			before, last = last, e.Seen
		}
	}
	if calm := last.Add(pushCalm); !before.IsZero() && last.Sub(before) < pushAgain && calm.After(at) {
		at = calm
		if limit := first.Add(pushLimit); limit.Before(at) {
			at = limit
		}
	}
	return at
}

// Outside says whether base is another branch than the one Looper looks after there.
func (l *Loop) Outside(m ledger.Matter, base string) bool {
	return l.Bases[m.Repo] != "" && base != l.Bases[m.Repo]
}

// look finishes what was left over and then, if it is time, takes one judgment. A time means
// come back then whatever the ledger says.
func (l *Loop) look(m ledger.Matter) (again time.Time, err error) {
	st, err := l.load(m)
	if err != nil {
		return again, err
	}
	if at := l.due(m, st); at.IsZero() || at.After(time.Now()) {
		return again, nil
	}
	if len(st.unfinished()) > 0 {
		return again, l.finish(m)
	}
	if !l.slots.take(l.ctx) {
		return again, l.ctx.Err()
	}
	defer l.slots.free()
	if l.Bases[m.Repo] != "" && m.Number != 0 {
		if now, err := l.World.State(l.ctx, m); err != nil {
			return again, err
		} else if l.Outside(m, now.Base) { // no model until it comes back, which an event says at once
			return time.Now().Add(24 * time.Hour), nil
		}
	}
	// The model would nearly always ask for a review of new code, and this way both read at the same
	// time. Drafts are left to it.
	if m.Number != 0 && slices.ContainsFunc(st.news, func(f ledger.Fact) bool {
		return slices.Contains([]string{kindOpened, kindReopened, kindPushed, kindReady}, f.Kind)
	}) {
		if err := l.Reviews.Now(l.ctx, m); err != nil {
			return again, err
		}
	}
	if st, err = l.load(m); err != nil {
		return again, err
	}
	var through string
	if n := len(st.entries); n > 0 {
		through = st.entries[n-1].Name
	}
	prompt, present, err := l.prompt(m, st)
	if err != nil {
		return again, err // GitHub could not be read; nothing was spent
	}
	// The number of facts only grows, so two judgments of a matter never share an ID, whatever the
	// clock says. The matter is part of it because notes and comments carry the ID elsewhere.
	id := fmt.Sprintf("%d-%s-%d", m.Number, strconv.FormatInt(time.Now().Unix(), 36), len(st.entries))
	if ok, err := l.Pay(m, ledger.Fact{ID: id + ".call", Kind: kindJudging}); err != nil || !ok {
		return time.Now().Add(l.Retry), err
	}
	j, tokens, err := l.judge(codexrpc.Traced(l.ctx, l.Ledger.Trace(m, id)), m, prompt)
	if l.ctx.Err() != nil {
		return again, l.ctx.Err() // shutting down is not a failure of the model
	}
	if err != nil {
		l.Report(fmt.Errorf("%s: judgment failed: %w", m, err))
		return again, l.Ledger.Record(m, ledger.Fact{ID: id, Kind: kindFailed, Quiet: true, Text: err.Error()})
	}
	if m.Number == 0 && j.NextCheckMinutes <= 0 {
		j.NextCheckMinutes = 24 * 60 // a repository is never over
	}
	j.Through, j.Tokens, j.Head = through, tokens, present.Head
	raw, err := json.MarshalIndent(j, "", " ")
	if err != nil {
		return again, err
	}
	policy := fingerprint(j.Instructions) + "@" + fingerprint(present.Goals)
	if err := l.Ledger.Record(m, ledger.Fact{ID: id, Kind: kindJudgment, Quiet: true, Policy: policy, Text: string(raw)}); err != nil {
		return again, err
	}
	fmt.Printf("[loop] %s: %d new facts -> %d steps, %d tokens\n", m, len(st.news), len(j.Steps), tokens)
	err = l.finish(m)
	for _, after := range l.After { // last, so they take nothing from the look itself
		if err := after(l.ctx, m); err != nil && l.ctx.Err() == nil {
			l.Report(fmt.Errorf("%s: %w", m, err))
		}
	}
	return again, err
}

func fingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum[:8])
}

// judge turns a panic into an error, so one bad answer cannot restart the process forever.
func (l *Loop) judge(ctx context.Context, m ledger.Matter, prompt string) (j Judgment, tokens int64, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return l.Judge(ctx, m, prompt)
}

// count adds up the facts of the given kinds recorded since then.
func (l *Loop) count(repos []string, since time.Time, weight func(kind string) int) (n int, err error) {
	for _, repo := range repos {
		matters, err := l.Ledger.Matters(repo)
		if err != nil {
			return 0, err
		}
		for _, m := range matters {
			entries, err := l.Ledger.Entries(m)
			if err != nil {
				return 0, err
			}
			for _, e := range slices.Backward(entries) {
				if e.Seen.Before(since) {
					break
				}
				n += weight(e.Kind)
			}
		}
	}
	return n, nil
}

func (l *Loop) callCost(kind string) int {
	for _, a := range l.Abilities {
		if a.Paid == kind {
			return a.Calls
		}
	}
	if kind == kindJudging {
		return 1
	}
	return l.Reviews.Cost(kind)
}

// Room says whether a call of this kind could be paid for now.
func (l *Loop) Room(kind string) (bool, error) {
	used, err := l.spent()
	return used+l.callCost(kind) <= l.CallsPerHour, err
}

// spent is the number of model calls in the last hour.
func (l *Loop) spent() (int, error) {
	return l.count(l.Repos, time.Now().Add(-time.Hour), l.callCost)
}

// Pay records a model call before it is made, if the hourly budget has room for it.
func (l *Loop) Pay(m ledger.Matter, f ledger.Fact) (bool, error) {
	return l.reserve(m, f, l.Repos, time.Now().Add(-time.Hour), l.CallsPerHour, l.callCost)
}

// reserve records f unless that would take the total since then above the limit.
func (l *Loop) reserve(m ledger.Matter, f ledger.Fact, repos []string, since time.Time, limit int, cost func(kind string) int) (bool, error) {
	l.budget.Lock()
	defer l.budget.Unlock()
	used, err := l.count(repos, since, cost)
	if err != nil || used+cost(f.Kind) > limit {
		return false, err
	}
	f.Quiet = true
	return true, l.Ledger.Record(m, f)
}
