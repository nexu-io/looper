package loop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

var (
	home = ledger.Matter{Repo: "o/r"}
	pr   = ledger.Matter{Repo: "o/r", Number: 7}
)

// fake is GitHub and the model. What it did survives a restart of the loop.
type fake struct {
	t              *testing.T
	l              *ledger.Ledger
	mu             sync.Mutex
	open           bool
	head           string
	actOff         bool
	base           string
	draft          bool
	issue          bool          // it is no pull request
	unheard        []ledger.Fact // on GitHub, but no event has told it yet
	agreed         string        // the commit a person approves
	forPeople      []string      // files in it that only a person may agree to
	noMerge        bool          // people merge into this branch
	mayFix, shared bool          // a change can be written for it
	conflict       bool
	acted          []string       // path@commit
	posted         map[string]int // matter and text -> how often
	paid           int            // reviews that were run
	reading        time.Duration  // how long a review takes
	readers        int            // reviews running now
	most           int            // reviews that ran at the same time
	asked          map[ledger.Matter][]string
	judge          func(m ledger.Matter, nth int, prompt string) (Judgment, error)
	review         func() (*codexrpc.Opinion, error)
	during         func() // while the pull request is being read
	approve        func() // while a merge approves, before it is submitted
	down           bool   // GitHub does not answer
	policy         string
	trials         []Policy
	read           []string // the policy of each review that was run
	goals          string
	cut            func() error
}

func newFake(t *testing.T) *fake {
	l, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &fake{t: t, l: l, goals: "be good", open: true, head: "A", posted: map[string]int{}, asked: map[ledger.Matter][]string{},
		cut: func() error { return nil }}
}

func (f *fake) Present(context.Context, ledger.Matter, []string) (Present, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Present{Goals: f.goals, Now: "now", Head: f.head}, nil
}

func (f *fake) Hear(_ context.Context, m ledger.Matter, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errors.New("502")
	}
	for _, x := range f.unheard {
		if _, err := f.l.Add(m, x); err != nil {
			return err
		}
	}
	return nil
}
func (f *fake) State(context.Context, ledger.Matter) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return State{}, errors.New("502")
	}
	return State{Status: ghclient.Status{Open: f.open, Pull: !f.issue, Head: f.head, Base: f.base, Draft: f.draft, Shared: f.shared, Conflict: f.conflict}, MayMerge: !f.noMerge, MayFix: f.mayFix}, nil
}
func (f *fake) checkout(_ context.Context, _ string, _ int, sha, _ string) (string, func(), error) {
	dir := f.t.TempDir()
	return dir, func() {}, os.WriteFile(filepath.Join(dir, ghclient.DiffFile), []byte("changes of "+sha), 0o600)
}
func (f *fake) Agreed(_ context.Context, _ ledger.Matter, head string, since time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.agreed == head && since.Before(time.Now()), nil
}
func (f *fake) CanAct(string) bool { return !f.actOff }
func (f *fake) Before(_ context.Context, _ ledger.Matter, s Step) (string, error) {
	return "as it was before " + s.Text, f.cut()
}
func (f *fake) Needs(_ ledger.Matter, s Step) (ghclient.Needs, error) {
	switch s.Request.Path {
	case "merge":
		return ghclient.Reviewed, nil
	case "cancel":
		return ghclient.Branch, nil
	case "run":
		return ghclient.Harmless, nil
	case "impossible":
		return ghclient.Nothing, errors.New("no rule allows it")
	}
	return ghclient.Nothing, nil
}
func (f *fake) Act(_ context.Context, m ledger.Matter, now State, s Step, still func() error) (string, error) {
	if err := f.cut(); err != nil {
		return "", err
	}
	if s.Request.Path == "merge" {
		if f.approve != nil {
			f.approve()
		}
		if err := still(); err != nil {
			return "", err
		}
	}
	f.mu.Lock()
	f.acted = append(f.acted, s.Request.Path+"@"+now.Head)
	f.posted[m.String()+" "+s.Text]++
	f.mu.Unlock()
	return "done", f.cut()
}
func (f *fake) FetchPR(context.Context, string, string, int) (*ghclient.PR, error) {
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("502")
	}
	state := "closed"
	if f.open {
		state = "open"
	}
	return &ghclient.PR{State: state, AskedFor: "why " + f.head, PRState: ghclient.PRState{Number: 7, HeadSHA: f.head, Base: f.base}}, nil
}

func (f *fake) setDown(down bool) { f.mu.Lock(); defer f.mu.Unlock(); f.down = down }

func (f *fake) loop() *Loop {
	return &Loop{Ledger: f.l, Repos: []string{"o/r"}, World: f, Batch: 3 * time.Second, Retry: 10 * time.Minute, CallsPerHour: 60, AtOnce: 4, PublicPerDay: 30, Report: func(error) {},
		Judge: func(_ context.Context, m ledger.Matter, prompt string) (Judgment, int64, error) {
			if err := f.cut(); err != nil {
				return Judgment{}, 0, err
			}
			f.mu.Lock()
			f.asked[m] = append(f.asked[m], prompt)
			n := len(f.asked[m])
			f.mu.Unlock()
			if f.judge == nil {
				return Judgment{}, 1, nil
			}
			j, err := f.judge(m, n, prompt)
			return j, 1, err
		},
		Review: Reviewer{Observer: f, Checkout: f.checkout, ForPeople: func(context.Context, string, int, string) ([]string, error) { return f.forPeople, nil }, Policies: func() ([]Policy, error) { return append([]Policy{{Hash: "p" + f.policy}}, f.trials...), nil }, Run: func(ctx context.Context, req codexrpc.ReviewRequest, policy string) (*codexrpc.Opinion, int64, error) {
			if req.Diff != "changes of "+req.HeadSHA || req.AskedFor != "why "+req.HeadSHA {
				f.t.Errorf("%q, %q for %s", req.Diff, req.AskedFor, req.HeadSHA)
			}
			if err := f.cut(); err != nil {
				return nil, 0, err
			}
			f.mu.Lock()
			f.paid++
			f.read = append(f.read, policy)
			f.readers++
			f.most = max(f.most, f.readers)
			f.mu.Unlock()
			select {
			case <-time.After(f.reading):
			case <-ctx.Done():
			}
			f.mu.Lock()
			f.readers--
			f.mu.Unlock()
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			if f.review == nil {
				return &codexrpc.Opinion{Verdict: "approve"}, 123, nil
			}
			o, err := f.review()
			return o, 0, err
		}},
	}
}

func (f *fake) add(l *Loop, m ledger.Matter, id, kind, text string) {
	f.t.Helper()
	if _, err := f.l.Add(m, ledger.Fact{ID: id, Kind: kind, By: "ann", At: time.Now(), Text: text}); err != nil {
		f.t.Fatal(err)
	}
	if l != nil {
		if err := l.Wake(m); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fake) kinds(m ledger.Matter) (out []string) {
	es, err := f.l.Entries(m)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return out
}

func (f *fake) count(m ledger.Matter, kind string) (n int) {
	for _, k := range f.kinds(m) {
		if k == kind {
			n++
		}
	}
	return n
}

// run starts a loop in fake time and returns what stops it.
func (f *fake) run() (*Loop, func()) {
	l := f.loop()
	ctx, cancel := context.WithCancel(context.Background())
	if err := l.Start(ctx); err != nil {
		f.t.Fatal(err)
	}
	return l, func() { cancel(); l.Wait() }
}

func pass(d time.Duration) { time.Sleep(d); synctest.Wait() }

// says puts a comment on GitHub that no event reports.
func (f *fake) says(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unheard = append(f.unheard, ledger.Fact{ID: "comment-" + text, Kind: "comment", By: "ann", At: time.Now(), Text: text})
}

// quietRepo marks the repository as looked at, so only the pull request moves.
func quietRepo(f *fake) {
	if _, err := f.l.Add(home, ledger.Fact{ID: "j0", Kind: kindJudgment, Quiet: true, Text: `{"through":""}`}); err != nil {
		f.t.Fatal(err)
	}
}

// ask is a request to GitHub; say is one that posts text.
func ask(path string) Step { return Step{Action: "github", Request: &ghclient.Request{Path: path}} }
func say(text string) Step {
	return Step{Action: "github", Text: text, Request: &ghclient.Request{Path: "comments"}}
}

func review(text string) Judgment { return Judgment{Steps: []Step{{Action: "review", Text: text}}} }

func (f *fake) prompts(m ledger.Matter) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked[m])
}

func (f *fake) judgments() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.asked {
		n += len(p)
	}
	return n
}
func (f *fake) lookedAt() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.asked) }
func (f *fake) public() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, times := range f.posted {
		n += times
	}
	return n
}
func (f *fake) reviews() int { f.mu.Lock(); defer f.mu.Unlock(); return f.paid }

// The power can go at any write and around any call to the outside. Whatever the moment, after
// a restart everything happens, and nothing public happens twice.
func TestPowerCutAnywhere(t *testing.T) {
	for at := 1; ; at++ {
		finished := false
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				f.judge = func(m ledger.Matter, _ int, prompt string) (Judgment, error) {
					switch {
					case m == home:
						return Judgment{Assessment: "ok"}, nil
					case strings.Contains(prompt, "GitHub gave no answer"): // so look what is missing
						var j Judgment
						f.mu.Lock()
						defer f.mu.Unlock()
						for _, text := range []string{"hi", "bye"} {
							if f.posted[pr.String()+" "+text] == 0 {
								j.Steps = append(j.Steps, say(text))
							}
						}
						return j, nil
					case strings.Contains(prompt, `"verdict": "approve"`):
						return Judgment{Assessment: "ready"}, nil
					}
					return Judgment{Steps: []Step{say("hi"), {Action: "note", To: "repo", Text: "look"}, {Action: "review", Text: "focus"}, say("bye")}}, nil
				}
				quietRepo(f)
				f.add(nil, pr, "c1", "comment", "please look")

				write, points, dead := f.l.Write, 0, false
				ctx, pull := context.WithCancel(context.Background())
				var mu sync.Mutex
				f.cut = func() error {
					mu.Lock()
					defer mu.Unlock()
					if points++; points == at {
						dead = true
						pull()
					}
					if dead {
						return errors.New("no power")
					}
					return nil
				}
				f.l.Write = func(path string, raw []byte) error {
					if err := f.cut(); err != nil {
						return err
					}
					if err := write(path, raw); err != nil {
						return err
					}
					return f.cut()
				}
				l := f.loop()
				if err := l.Start(ctx); err != nil {
					t.Fatal(err)
				}
				pass(5 * time.Minute)
				finished = !dead
				pull()
				l.Wait()

				f.l.Write, f.cut = write, func() error { return nil }
				_, stop := f.run()
				pass(30 * time.Minute)
				stop()
				if f.public() != 2 || len(f.posted) != 2 {
					t.Errorf("public steps: %v", f.posted)
				}
				if f.count(home, kindNote) != 1 || f.count(home, kindJudgment) != 2 {
					t.Errorf("repository: %v", f.kinds(home))
				}
				if f.count(pr, kindReview) != 1 || f.count(pr, kindReviewFailed) != 0 || f.reviews() > 2 {
					t.Errorf("reviews: paid %d, %v", f.reviews(), f.kinds(pr))
				}
				if n := f.count(pr, kindJudgment); n < 2 || n > 4 || f.count(pr, kindFailed) != 0 {
					t.Errorf("pull request: %v", f.kinds(pr))
				}
			})
		})
		if finished || t.Failed() {
			t.Logf("%d places to cut", at-1)
			return
		}
	}
}

func TestOnlyWhatItWaitsForWakesIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		f.draft = true // nobody reviews it unasked
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			return Judgment{WaitingFor: []string{"ci-failed"}, NextCheckMinutes: 600}, nil
		}
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "opened", "opened", "a change")
		f.add(l, pr, "c0", "comment", "a burst is one judgment")
		pass(time.Minute)
		f.add(l, pr, "c1", "ci-progress", "")
		f.add(l, pr, "c2", "ci-passed", "suite passed")
		pass(time.Hour)
		if n := len(f.prompts(pr)); n != 1 {
			t.Fatalf("CI nobody waits for woke it: %d", n)
		}
		f.add(l, pr, "c3", "ci-failed", "lint failed")
		pass(time.Minute)
		if n := len(f.prompts(pr)); n != 2 || !strings.Contains(f.prompts(pr)[1], "suite passed") || !strings.Contains(f.prompts(pr)[1], "lint failed") {
			t.Fatalf("%d %v", n, f.prompts(pr))
		}
		pass(9 * time.Hour)
		if n := len(f.prompts(pr)); n != 2 {
			t.Fatal("too early", n)
		}
		pass(2 * time.Hour)
		if n := len(f.prompts(pr)); n != 3 {
			t.Fatal("missed the time it picked", n)
		}
	})
}

// A matter that is over is looked at once more on the day it picked, also after a restart, and
// then left alone. A number too large to be a time is not a reason to look all the time.
func TestLookingBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const day = 24 * time.Hour
		f := newFake(t)
		f.open = false
		quietRepo(f)
		f.judge = func(m ledger.Matter, n int, _ string) (Judgment, error) {
			switch {
			case m.Number == 8:
				return Judgment{NextCheckMinutes: 1 << 40}, nil
			case n == 1:
				return Judgment{Assessment: "the timeouts should stop", NextCheckMinutes: 10 * 24 * 60}, nil
			}
			return Judgment{}, nil
		}
		l, stop := f.run()
		huge := ledger.Matter{Repo: "o/r", Number: 8}
		f.add(l, pr, "ended", "merged", "a change")
		f.add(l, huge, "ended", "merged", "another change")
		pass(5 * day)
		stop()
		_, stop = f.run()
		defer func() { stop() }()
		pass(5*day - time.Hour)
		if a, b := len(f.prompts(pr)), len(f.prompts(huge)); a != 1 || b != 1 {
			t.Fatal("too early", a, b)
		}
		pass(2 * time.Hour)
		if p := f.prompts(pr); len(p) != 2 || !strings.Contains(p[1], "the timeouts should stop") {
			t.Fatalf("%d %v", len(p), p)
		}
		pass(100 * day)
		if n := len(f.prompts(pr)); n != 2 {
			t.Fatal("it does not stop looking back", n)
		}
	})
}

func TestAFailedJudgmentLosesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, prompt string) (Judgment, error) {
			switch n {
			case 1:
				return Judgment{}, errors.New("model process ended")
			case 2:
				panic("bad answer")
			}
			return Judgment{}, nil
		}
		l, stop := f.run()
		f.add(l, pr, "c1", "comment", "do not lose me")
		pass(time.Minute)
		stop() // the wait survives a restart too
		if _, stop = f.run(); len(f.prompts(pr)) != 1 {
			t.Fatal("did not wait")
		}
		pass(15 * time.Minute)
		if len(f.prompts(pr)) != 2 {
			t.Fatal(len(f.prompts(pr)))
		}
		pass(time.Hour)
		stop()
		if n := len(f.prompts(pr)); n != 3 || !strings.Contains(f.prompts(pr)[2], "NEW") || !strings.Contains(f.prompts(pr)[2], "do not lose me") {
			t.Fatal(n)
		}
	})
}

func TestLookingInVainIsSaid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			j := Judgment{NextCheckMinutes: 30}
			if n == 6 {
				j.Steps = []Step{{Action: "note", To: "repo", Text: "found out why"}}
			}
			return j, nil
		}
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c1", "comment", "waiting for the checks")
		pass(3*time.Hour + 15*time.Minute) // looks 1 to 7, the sixth with a step
		f.add(l, pr, "c2", "comment", "still waiting")
		pass(time.Minute)
		var said []int
		for i, p := range f.prompts(pr) {
			if strings.Contains(p, "in a row with nothing new") {
				said = append(said, i+1)
			}
		}
		if n := len(f.prompts(pr)); n != 8 || !slices.Equal(said, []int{3, 4, 5, 6}) || !strings.Contains(f.prompts(pr)[2], "This is look number 2 in a row") {
			t.Fatal(n, said)
		}
	})
}

func TestALookThatMissedAFactIsNotInVain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		var l *Loop
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n == 1 {
				f.add(l, pr, "late", "comment", "one more thing")
				time.Sleep(time.Minute)
			}
			return Judgment{NextCheckMinutes: 30}, nil
		}
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c1", "comment", "hello")
		pass(80 * time.Minute) // the second look sees it, the third is the first in vain
		p := f.prompts(pr)
		if len(p) != 4 || strings.Contains(p[2], "in a row with nothing new") || !strings.Contains(p[3], "This is look number 2 in a row") {
			t.Fatal(len(p))
		}
	})
}

func TestWhatArrivesWhileThinkingIsSeenNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		var l *Loop
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n == 1 {
				f.add(l, pr, "late", "comment", "one more thing")
				time.Sleep(time.Minute)
			}
			return Judgment{}, nil
		}
		var stop func()
		l, stop = f.run()
		defer stop()
		f.add(l, pr, "c1", "comment", "first")
		pass(time.Hour)
		if n := len(f.prompts(pr)); n != 2 || !strings.Contains(f.prompts(pr)[1], "NEW 2000-01-01 00:00 comment by ann\none more thing") {
			t.Fatalf("%d\n%s", n, f.prompts(pr)[n-1])
		}
	})
}

func TestACommitIsReviewedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, _ int, prompt string) (Judgment, error) {
			if i := strings.LastIndex(prompt, "## NEW"); strings.Contains(prompt[i:], "push") {
				return review(""), nil
			}
			return Judgment{}, nil
		}
		l, stop := f.run()
		defer stop()
		for i, head := range []string{"A", "B", "A"} { // back to a commit that was reviewed before the last one
			f.mu.Lock()
			f.head = head
			f.mu.Unlock()
			f.add(l, pr, fmt.Sprint("s", i), "synchronize", "push")
			pass(5 * time.Minute)
		}
		if f.reviews() != 2 {
			t.Fatalf("paid %d: %v", f.reviews(), f.kinds(pr))
		}
	})
}

func TestReviewsStopAfterTooManyPaidFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.review = func() (*codexrpc.Opinion, error) { return nil, errors.New("model process ended") }
		f.judge = func(ledger.Matter, int, string) (Judgment, error) { return review(""), nil }
		l, stop := f.run()
		defer stop()
		for i := range maxAttempts - 3 { // it failed this often before
			for _, r := range []ledger.Fact{{ID: "", Kind: kindReviewAsked}, {ID: ".run1", Kind: kindReviewRun}, {ID: ".result", Kind: kindReviewFailed}} {
				r.ID, r.Commit, r.Quiet = fmt.Sprintf("old.%d%s", i, r.ID), "A@p@"+f.base, true
				if _, err := f.l.Add(pr, r); err != nil {
					t.Fatal(err)
				}
			}
		}
		f.add(l, pr, "c", "comment", "")
		pass(6 * time.Hour)
		if f.reviews() != 3 || len(f.prompts(pr)) != 2 {
			t.Fatalf("paid %d, asked %d %v", f.reviews(), len(f.prompts(pr)), f.kinds(pr))
		}
	})
}

// The present is read again before paying.
func TestNoReviewForWhatHasMovedOn(t *testing.T) {
	for name, change := range map[string]func(*fake){
		"closed while reading, same commit": func(f *fake) { f.open = false },
		"new commit":                        func(f *fake) { f.head = "B" },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.during = func() { f.mu.Lock(); defer f.mu.Unlock(); change(f) }
				f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
					if n == 1 {
						return review(""), nil
					}
					return Judgment{}, nil
				}
				l, stop := f.run()
				defer stop()
				f.add(l, pr, "c", "comment", "")
				pass(time.Hour)
				if f.reviews() != 0 || f.count(pr, kindReviewFailed) != 1 || len(f.prompts(pr)) != 2 {
					t.Fatalf("paid %d %v", f.reviews(), f.kinds(pr))
				}
			})
		})
	}
}

func TestTheGate(t *testing.T) {
	reply := say("hi")
	for _, c := range []struct {
		name   string
		m      ledger.Matter
		setup  func(*fake)
		step   Step
		posted int
		want   string
	}{
		{"reply", pr, nil, reply, 1, "github: done"},
		{"repository", home, nil, reply, 1, "github: done"},
		{"no rule", pr, nil, ask("impossible"), 0, "no rule allows it"},
		{"what ended can still be tidied", pr, func(f *fake) { f.open = false }, reply, 1, "github: done"},
		{"not allowed here", pr, func(f *fake) { f.actOff = true }, reply, 0, "proposal"},
		{"review of ended", pr, func(f *fake) { f.open = false }, Step{Action: "review"}, 0, "no longer open"},
		{"unknown", pr, nil, Step{Action: "fly"}, 0, "proposal"},
		{"the repository has no code", home, nil, Step{Action: "review"}, 0, "leave a note"},
		{"note to an unknown number", pr, nil, Step{Action: "note", To: "99"}, 0, "nothing is known"},
		{"note outside the repository", pr, nil, Step{Action: "note", To: "../x"}, 0, "neither"},
		{"note to itself", pr, nil, Step{Action: "note", To: "#7"}, 0, "another matter"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				if c.setup != nil {
					c.setup(f)
				}
				quietRepo(f)
				f.judge = func(ledger.Matter, int, string) (Judgment, error) { return Judgment{Steps: []Step{c.step}}, nil }
				l, stop := f.run()
				defer stop()
				f.add(l, c.m, "c", "comment", "")
				pass(time.Minute)
				es, _ := f.l.Entries(c.m)
				last, err := f.l.Read(c.m, es[len(es)-1])
				if err != nil || f.public() != c.posted || !strings.Contains(last.Text, c.want) {
					t.Fatalf("%d posted, %q %v", f.public(), last.Text, err)
				}
			})
		})
	}
}

// All matters of a repository share one limit, counted on the UTC day a step is carried out.
// A fix is paid for once, whatever comes of it, and only for an open issue.
func TestAFixIsWrittenOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		pull, closed, off bool
		calls, judged     int
		result            func() (bool, string, error)
		runs              int
		want              string
	}{
		"opened":     {calls: 60, result: func() (bool, string, error) { return true, "opened #9", nil }, runs: 1, judged: 1, want: "did-fix"},
		"added to":   {calls: 60, pull: true, result: func() (bool, string, error) { return true, "added commit c2", nil }, runs: 1, judged: 2, want: "did-fix"},
		"declined":   {calls: 60, pull: true, result: func() (bool, string, error) { return false, "no change: not mine", nil }, runs: 1, judged: 3, want: kindMovedOn},
		"failed":     {calls: 60, result: func() (bool, string, error) { return false, "", errors.New("502") }, runs: 1, judged: 2, want: kindRefused},
		"no calls":   {calls: 3, judged: 1, want: kindNotDone},
		"closed":     {calls: 60, closed: true, judged: 1, want: kindNotDone},
		"turned off": {calls: 60, off: true, judged: 1, want: kindNotDone},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				f.issue, f.open, f.mayFix = !tc.pull, !tc.closed, !tc.off
				f.judge = func(_ ledger.Matter, nth int, _ string) (Judgment, error) {
					if tc.pull { // only a review says what to go on with
						if nth--; nth == 0 {
							return Judgment{Steps: []Step{{Action: "review"}}}, nil
						}
					}
					if nth > 1 {
						return Judgment{}, nil
					}
					return Judgment{Steps: []Step{{Action: "fix", Text: "the brief"}}}, nil
				}
				l, runs := f.loop(), 0
				l.CallsPerHour = tc.calls
				l.Fix = func(_ context.Context, m ledger.Matter, now State, brief, review string) (bool, string, error) {
					if runs++; brief != "the brief" || m != pr || now.Pull != tc.pull || strings.Contains(review, "verdict") != tc.pull {
						t.Errorf("%s: %q %q", m, brief, review)
					}
					return tc.result()
				}
				quietRepo(f)
				ctx, cancel := context.WithCancel(t.Context())
				if err := l.Start(ctx); err != nil {
					t.Fatal(err)
				}
				f.add(l, pr, "c1", "comment", "it is broken")
				time.Sleep(time.Hour / 2)
				cancel()
				l.Wait()
				if runs != tc.runs || f.judgments() != tc.judged || f.count(pr, tc.want) != 1 {
					t.Errorf("ran %d times: %v", runs, f.kinds(pr))
				}
			})
		})
	}
}

// A fix that keeps failing is paid for twice, not for ever, even if the error reads differently each time.
func TestAFixThatKeepsFailing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		f.issue, f.mayFix = true, true
		quietRepo(f)
		f.judge = func(ledger.Matter, int, string) (Judgment, error) {
			return Judgment{Steps: []Step{{Action: "fix"}}}, nil
		}
		l, runs := f.loop(), 0
		l.Fix = func(context.Context, ledger.Matter, State, string, string) (bool, string, error) {
			runs++
			return false, "", fmt.Errorf("502 for request %d", runs)
		}
		ctx, cancel := context.WithCancel(t.Context())
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		f.add(l, pr, "c1", "comment", "it is broken")
		time.Sleep(24 * time.Hour)
		cancel()
		l.Wait()
		if runs != 2 || f.judgments() != 2 {
			t.Errorf("ran %d times: %v", runs, f.kinds(pr))
		}
	})
}

// Nobody finds a commit in their branch that they were not told about.
func TestTheAuthorIsToldBeforeAFix(t *testing.T) {
	comment := func(method, path string) Step {
		return Step{Action: "github", Text: "I finish this", Request: &ghclient.Request{Method: method, Path: path}}
	}
	tell := comment("POST", "issues/7/comments")
	for name, tc := range map[string]struct {
		theirs, conflict bool
		perDay           int
		before           Step
		silent           bool // GitHub gives no answer
		runs             int
	}{
		"told":                    {theirs: true, perDay: 5, before: tell, runs: 1},
		"told, with slashes":      {theirs: true, perDay: 5, before: comment("POST", "/issues/7/comments/"), runs: 1},
		"a label taken off":       {theirs: true, perDay: 5, before: comment("DELETE", "issues/7/labels/needs-comments")},
		"refused":                 {theirs: true, perDay: 5, before: ask("impossible")},
		"no more steps today":     {theirs: true, before: tell},
		"left out":                {theirs: true, perDay: 5, before: Step{Action: "note", To: "repo"}},
		"only something else":     {theirs: true, perDay: 5, before: ask("labels")},
		"no answer":               {theirs: true, perDay: 5, before: tell, silent: true},
		"conflict after tell":     {theirs: true, conflict: true, perDay: 5, before: Step{Action: "tell", Text: "private"}, runs: 1},
		"a conflict, untold":      {theirs: true, conflict: true, perDay: 5, before: Step{Action: "note", To: "repo"}, runs: 1},
		"Looper's own, untold":    {perDay: 5, before: ask("impossible"), runs: 1},
		"Looper's own, no answer": {perDay: 5, before: tell, silent: true, runs: 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.mayFix, f.shared, f.conflict = true, tc.theirs, tc.conflict
				f.judge = func(_ ledger.Matter, nth int, _ string) (Judgment, error) {
					if nth > 1 {
						return Judgment{}, nil
					}
					return Judgment{Steps: []Step{tc.before, {Action: "fix"}}}, nil
				}
				l, runs := f.loop(), 0
				if tc.silent {
					l.World = &unsure{fake: f}
				}
				l.PublicPerDay = tc.perDay
				l.Fix = func(context.Context, ledger.Matter, State, string, string) (bool, string, error) {
					runs++
					return true, "added", nil
				}
				for i := range 2 { // a restart in between changes nothing
					ctx, cancel := context.WithCancel(t.Context())
					if err := l.Start(ctx); err != nil {
						t.Fatal(err)
					}
					if i == 0 {
						f.add(l, pr, "c1", "comment", "")
					}
					time.Sleep(time.Duration(1+i*30) * time.Minute)
					cancel()
					l.Wait()
				}
				if runs != tc.runs {
					t.Errorf("ran %d times: %v", runs, f.kinds(pr))
				}
			})
		})
	}
}

func TestPublicStepsPerDay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		var slow time.Duration
		f.judge = func(ledger.Matter, int, string) (Judgment, error) {
			time.Sleep(slow)
			return Judgment{Steps: slices.Repeat([]Step{say("")}, 5)}, nil
		}
		l, stop := f.run()
		defer stop()
		for n := range 10 {
			f.add(l, ledger.Matter{Repo: "o/r", Number: n + 1}, "c", "comment", "")
		}
		pass(23*time.Hour + 50*time.Minute)
		if f.public() != 30 {
			t.Fatal(f.public())
		}
		slow = 20 * time.Minute // decided before midnight, carried out after
		f.add(l, pr, "d", "comment", "")
		pass(time.Hour)
		if f.public() != 35 {
			t.Fatal(f.public())
		}
	})
}

func TestModelCallsPerHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, _ int, prompt string) (Judgment, error) {
			time.Sleep(10 * time.Second)
			if strings.Contains(prompt, "verdict") {
				return Judgment{}, nil
			}
			return review(""), nil
		}
		l := f.loop()
		l.CallsPerHour = 5
		ctx, cancel := context.WithCancel(context.Background())
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		for n := range 10 {
			f.add(l, ledger.Matter{Repo: "o/r", Number: n + 1}, "c", "comment", "")
		}
		spent := func() int { return f.judgments() + 2*f.reviews() }
		pass(50 * time.Minute)
		if spent() != 5 {
			t.Fatal("not exactly the limit", spent())
		}
		pass(12 * time.Hour)
		cancel()
		l.Wait()
		if f.reviews() != 10 || f.judgments() != 20 {
			t.Fatal("some were forgotten", f.reviews(), f.judgments())
		}
	})
}

// A model that never gives a usable answer is asked again, and that counts: with room for three calls
// in an hour, no more than three start, for however many matters.
func TestAskingAgainCountsAsCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		l := f.loop()
		l.CallsPerHour = 3
		var mu sync.Mutex
		var turns []time.Time
		ask := func(ctx context.Context) error { // as codexrpc does with an answer in the wrong shape
			for try := 1; ; try++ {
				mu.Lock()
				turns = append(turns, time.Now())
				mu.Unlock()
				time.Sleep(time.Second)
				if try == 3 {
					return errors.New("wrong shape")
				}
				if err := codexrpc.Again(ctx); err != nil {
					return err
				}
			}
		}
		l.Judge = func(ctx context.Context, _ ledger.Matter, _ string) (Judgment, int64, error) {
			return Judgment{}, 0, ask(ctx)
		}
		ctx, cancel := context.WithCancel(context.Background())
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		for n := range 4 {
			f.add(l, ledger.Matter{Repo: "o/r", Number: n + 1}, "c", "comment", "")
		}
		pass(5 * time.Hour)
		cancel()
		l.Wait()
		for i := range turns {
			if i >= 3 && turns[i].Sub(turns[i-3]) < time.Hour {
				t.Fatalf("four turns within an hour: %v", turns[i-3:i+1])
			}
		}
		if len(turns) < 12 {
			t.Fatalf("only %d turns in five hours", len(turns))
		}
	})
}

// Two pull requests can be judged in the same second and look exactly alike.
func TestTwinsDoNotShareAnything(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(m ledger.Matter, n int, _ string) (Judgment, error) {
			if m == home || n > 1 {
				return Judgment{}, nil
			}
			return Judgment{Steps: []Step{{Action: "note", To: "repo", Text: "x"}, {Action: "review"}}}, nil
		}
		f.review = func() (*codexrpc.Opinion, error) { time.Sleep(time.Minute); return &codexrpc.Opinion{}, nil }
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c", "comment", "")
		f.add(l, ledger.Matter{Repo: "o/r", Number: 8}, "c", "comment", "")
		pass(10 * time.Minute)
		if f.count(home, kindNote) != 2 || f.reviews() != 2 {
			t.Fatal(f.kinds(home), f.reviews())
		}
	})
}

func TestACrashMakesNoRoomForMorePublicSteps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, _ int, prompt string) (Judgment, error) {
			if strings.Contains(prompt, "Check whether it happened") {
				return Judgment{}, nil
			}
			return Judgment{Steps: []Step{say("")}}, nil
		}
		l := f.loop()
		l.PublicPerDay = 1
		ctx, cancel := context.WithCancel(context.Background())
		write := f.l.Write
		f.l.Write = func(path string, raw []byte) error {
			if strings.Contains(path, "_did-github_") {
				cancel()
				return errors.New("no power")
			}
			return write(path, raw)
		}
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		f.add(l, pr, "c", "comment", "")
		pass(time.Minute)
		l.Wait()
		f.l.Write = write
		time.Sleep(2 * time.Hour)
		l = f.loop()
		l.PublicPerDay = 1
		ctx, cancel = context.WithCancel(context.Background())
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		f.add(l, ledger.Matter{Repo: "o/r", Number: 8}, "c", "comment", "")
		pass(time.Hour)
		cancel()
		l.Wait()
		if f.public() != 1 {
			t.Fatal(f.public())
		}
	})
}

// While GitHub is down nothing is given up and no model call is wasted.
func TestAnOutageDelaysAndDropsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n == 1 {
				f.setDown(true)
				return Judgment{Steps: []Step{{Action: "review"}, say("")}}, nil
			}
			return Judgment{}, nil
		}
		f.during = func() { f.mu.Lock(); defer f.mu.Unlock(); f.down = time.Now().Minute() < 45 }
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c", "comment", "")
		pass(25 * time.Minute)
		if f.public() != 0 || f.judgments() != 1 {
			t.Fatal(f.public(), f.judgments())
		}
		f.setDown(false)
		pass(time.Hour)
		if f.public() != 1 || f.reviews() != 1 || f.judgments() != 2 || f.count(pr, kindReviewFailed) != 0 {
			t.Fatal(f.public(), f.reviews(), f.judgments(), f.kinds(pr))
		}
	})
}

func TestStepsBelongToTheCommitTheyWereDecidedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n > 1 {
				return Judgment{}, nil
			}
			f.mu.Lock()
			f.head = "B" // pushed while the model was thinking about A
			f.mu.Unlock()
			return Judgment{Steps: []Step{{Action: "review"}, say("")}}, nil
		}
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c", "comment", "")
		pass(time.Hour)
		if f.public() != 0 || f.reviews() != 0 || f.count(pr, kindMovedOn) != 2 || f.judgments() != 2 {
			t.Fatal(f.public(), f.reviews(), f.kinds(pr))
		}
	})
}

func TestALongOutageDoesNotUseUpTheAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n == 1 {
				return review(""), nil
			}
			return Judgment{}, nil
		}
		start := time.Now()
		f.during = func() { f.setDown(time.Since(start) < 5*time.Hour) }
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c", "comment", "")
		pass(6 * time.Hour)
		if f.reviews() != 1 || f.judgments() != 2 {
			t.Fatal(f.reviews(), f.judgments(), f.kinds(pr))
		}
	})
}

// A step tried before midnight and done after it uses up the new day's room.
func TestAStepCountsOnTheDayItHappens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(ledger.Matter, int, string) (Judgment, error) {
			return Judgment{Steps: []Step{say("")}}, nil
		}
		l, stop := f.run()
		defer stop()
		l.PublicPerDay = 1
		pass(23*time.Hour + 55*time.Minute)
		f.cut = func() error {
			if time.Now().UTC().Day() == 1 {
				return errors.New("502")
			}
			return nil
		}
		// The fake uses cut for the model as well; judge first, then lose GitHub.
		judged := l.Judge
		l.Judge = func(ctx context.Context, m ledger.Matter, p string) (Judgment, int64, error) {
			cut := f.cut
			f.cut = func() error { return nil }
			defer func() { f.cut = cut }()
			return judged(ctx, m, p)
		}
		f.add(l, pr, "c", "comment", "")
		pass(30 * time.Minute)
		if f.public() != 1 {
			t.Fatal("not recovered", f.kinds(pr))
		}
		f.add(l, ledger.Matter{Repo: "o/r", Number: 8}, "c", "comment", "")
		pass(time.Hour)
		if f.public() != 1 {
			t.Fatal(f.public())
		}
	})
}

func TestJudgmentPolicy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		var instructions string
		f.judge = func(ledger.Matter, int, string) (Judgment, error) {
			return Judgment{Instructions: instructions}, nil
		}
		l, stop := f.run()
		defer stop()
		for i, tc := range []struct{ policy, goals, want string }{
			{"one", " be good\n", "7692c3ad3540bb80@b92ea8b341999534"},
			{"two", "be good", "3fc4ccfe745870e2@b92ea8b341999534"},
			{"two", "new goals", "3fc4ccfe745870e2@e3bf0f6fb7b95b72"},
		} {
			instructions, f.goals = tc.policy, tc.goals
			f.add(l, pr, fmt.Sprint(i), "comment", "look")
			pass(time.Minute)
			facts, err := l.facts(pr, kindJudgment)
			if err != nil || len(facts) != i+1 || facts[i].Policy != tc.want || facts[i].Tokens != 0 {
				t.Fatalf("judgment %d: %+v, %v", i, facts, err)
			}
			for _, fact := range facts {
				for _, hash := range strings.Split(fact.Policy, "@") {
					if strings.Contains(f.prompts(pr)[i], hash) || strings.Contains(fact.Text, hash) {
						t.Fatalf("policy hash %s leaked into prompt or judgment", hash)
					}
				}
			}
		}
	})
}

func TestANewPolicyStartsNoOldReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		if _, err := f.l.Add(pr, ledger.Fact{ID: "j.0", Kind: kindReviewAsked, Quiet: true, Commit: "A@older"}); err != nil {
			t.Fatal(err)
		}
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n == 1 {
				return review(""), nil
			}
			return Judgment{}, nil
		}
		l, stop := f.run()
		defer stop()
		pass(time.Hour)
		if f.reviews() != 1 || f.count(pr, kindReviewFailed) != 1 || f.count(pr, kindReview) != 1 {
			t.Fatal(f.reviews(), f.kinds(pr))
		}
		reviews, err := l.facts(pr, kindReview)
		if err != nil || len(reviews) != 1 || reviews[0].Tokens != 123 || reviews[0].Policy != "" {
			t.Fatalf("review: %+v, %v", reviews, err)
		}
	})
}

func TestStepsLeftOverForLongAreJudgedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		if _, err := f.l.Add(pr, ledger.Fact{ID: "j", Kind: kindJudgment, Quiet: true, Text: `{"steps":[{"action":"github","text":"old"}]}`}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Hour)
		_, stop := f.run()
		defer stop()
		pass(time.Hour)
		if f.public() != 0 || len(f.prompts(pr)) != 1 || !strings.Contains(f.prompts(pr)[0], "Check whether it happened") {
			t.Fatal(f.posted, f.prompts(pr))
		}
	})
}

func TestThePromptNeverDropsNewWords(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		for i := range 40 {
			f.add(nil, pr, fmt.Sprint("ci", i), "ci-failed", strings.Repeat("x", 5000))
			f.add(nil, pr, fmt.Sprint("c", i), "comment", fmt.Sprintf("word%d. %s", i, strings.Repeat("y", 5000)))
		}
		if _, err := f.l.Add(pr, ledger.Fact{ID: "j.0.cause", Kind: KindCause, Quiet: true, Text: "only for people"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.l.Add(ledger.Matter{Repo: "o/r", Number: 3}, ledger.Fact{ID: "opened", Kind: "opened", Quiet: true, Text: "An old title\n\nbody"}); err != nil {
			t.Fatal(err)
		}
		_, stop := f.run()
		pass(time.Minute)
		stop()
		p := f.prompts(pr)[0]
		for i := range 40 {
			if !strings.Contains(p, fmt.Sprintf("word%d.", i)) {
				t.Fatal("lost", i)
			}
		}
		if strings.Contains(p, "only for people") {
			t.Fatal("the cause was shown")
		}
		if strings.Count(p, "xxxxx") > 40*1000 && len(p) > 300_000 {
			t.Fatal("old CI results were kept", len(p))
		}
		index, err := os.ReadFile(f.l.RepoDir("o/r") + "/index.md")
		if err != nil || !strings.Contains(string(index), "#3 0001-01-01 open | An old title | 1 facts") {
			t.Fatalf("%s %v", index, err)
		}
	})
}

// How it was is on record before anything changes.
func TestARequestCanBeUndone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(ledger.Matter, int, string) (Judgment, error) { return Judgment{Steps: []Step{say("new")}}, nil }
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c", "comment", "")
		pass(time.Minute)
		acting, err := l.facts(pr, kindActing)
		if err != nil || len(acting) != 1 || acting[0].Text != "as it was before new" {
			t.Fatal(acting, err)
		}
	})
}

// A failure of the model is reported, and so is a failed review.
func TestFailuresAreReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			switch n {
			case 1:
				return Judgment{}, errors.New("EOF")
			case 2:
				return review(""), nil
			}
			return Judgment{}, nil
		}
		f.review = func() (*codexrpc.Opinion, error) { return nil, errors.New("no answer") }
		l := f.loop()
		var reported []string
		l.Report = func(err error) { reported = append(reported, err.Error()) }
		ctx, cancel := context.WithCancel(t.Context())
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		f.add(l, pr, "c", "comment", "")
		pass(time.Hour)
		cancel()
		l.Wait()
		// The judgment is tried again after ten minutes, and then the review every ten minutes.
		if len(reported) != 6 || f.reviews() != 5 || !strings.HasSuffix(reported[0], "EOF") || !strings.HasSuffix(reported[5], "no answer") {
			t.Fatal(f.reviews(), reported)
		}
	})
}

// GitHub may have done it, now or later, and people may have changed it since. So the model looks
// again, not at once, and nothing is repeated blindly. Not a merge
// either: a maintainer may have taken it out of the queue. Only taking a merge back is repeated.
func TestAnUnansweredRequest(t *testing.T) {
	for path, want := range map[string]struct{ first, tries, judged, movedOn int }{"comments": {1, 1, 2, 1}, "merge": {2, 1, 3, 1}, "cancel": {1, 2, 1, 0}} {
		synctest.Test(t, func(t *testing.T) {
			f := newFake(t)
			quietRepo(f)
			f.review = func() (*codexrpc.Opinion, error) {
				return &codexrpc.Opinion{Verdict: "approve_advisory", Decider: "looper"}, nil
			}
			f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
				switch {
				case n < want.first:
					return review(""), nil
				case n == want.first:
					return Judgment{Steps: []Step{ask(path)}}, nil
				}
				return Judgment{}, nil
			}
			l, w := f.loop(), &unsure{fake: f}
			l.World = w
			ctx, cancel := context.WithCancel(t.Context())
			defer func() { cancel(); l.Wait() }()
			if err := l.Start(ctx); err != nil {
				t.Fatal(err)
			}
			f.add(l, pr, "c", "comment", "")
			pass(5 * time.Minute)
			if w.tries.Load() != 1 || len(f.prompts(pr)) != want.first {
				t.Fatal(path, "asked again at once", f.kinds(pr))
			}
			f.mu.Lock()
			f.open = false // whatever has become of it
			f.mu.Unlock()
			pass(time.Hour)
			if int(w.tries.Load()) != want.tries || len(f.prompts(pr)) != want.judged || f.count(pr, kindMovedOn) != want.movedOn {
				t.Fatal(path, w.tries.Load(), f.kinds(pr))
			}
		})
	}
}

// An approval after an update without an answer could be for the commit before it.
func TestNothingFollowsAnUnclearStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n > 1 {
				return Judgment{}, nil
			}
			return Judgment{Steps: []Step{ask("update"), say("updated")}}, nil
		}
		l, w := f.loop(), &unsure{fake: f}
		l.World = w
		ctx, cancel := context.WithCancel(t.Context())
		defer func() { cancel(); l.Wait() }()
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		f.add(l, pr, "c", "comment", "")
		pass(time.Hour)
		if w.tries.Load() != 1 || f.count(pr, kindMovedOn) != 2 || len(f.prompts(pr)) != 2 {
			t.Fatal(w.tries.Load(), f.kinds(pr))
		}
	})
}

// GitHub did it, the answer was lost, and GitHub shows it late. Whatever happens before the time to
// look again, nothing is sent twice, not even into the next day, when there is room for nothing.
func TestAnAcceptedRequestIsNotSentAgain(t *testing.T) {
	for _, path := range []string{"comments", "labels/{label}", "merge"} {
		for _, between := range []string{"nothing", "restart", "news", "restart and news", "midnight", "midnight and restart"} {
			t.Run(path+" "+between, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newFake(t)
					quietRepo(f)
					f.review = func() (*codexrpc.Opinion, error) {
						return &codexrpc.Opinion{Verdict: "approve_advisory", Decider: "looper"}, nil
					}
					var sent, looked time.Time
					again := 0
					f.judge = func(m ledger.Matter, n int, prompt string) (Judgment, error) {
						switch {
						case m != pr: // somebody else wants something too
							return Judgment{Steps: []Step{say("new")}}, nil
						case n == 1:
							return review(""), nil
						case n == 2:
							return Judgment{Steps: []Step{ask(path)}}, nil
						case !strings.Contains(prompt, "GitHub gave no answer") || !strings.Contains(prompt, path):
							t.Error("does not know that it may have happened, or what")
						case looked.IsZero():
							looked = time.Now()
							return Judgment{NextCheckMinutes: 30}, nil // GitHub does not show it yet
						default:
							again++
						}
						return Judgment{}, nil
					}
					w := &unsure{fake: f}
					start := func() (*Loop, func()) {
						l := f.loop()
						l.World, l.PublicPerDay = w, 1
						ctx, cancel := context.WithCancel(t.Context())
						if err := l.Start(ctx); err != nil {
							t.Fatal(err)
						}
						return l, func() { cancel(); l.Wait() }
					}
					l, stop := start()
					if strings.Contains(between, "midnight") {
						pass(23*time.Hour + 57*time.Minute)
					}
					f.add(l, pr, "c", "comment", "")
					pass(time.Minute)
					es, _ := f.l.Entries(pr)
					for _, e := range es {
						if e.Kind == kindActing {
							sent = e.Seen
							if before, err := f.l.Read(pr, e); err != nil || !strings.HasPrefix(before.Text, "as it was") {
								t.Error(before.Text, err)
							}
						}
					}
					if w.tries.Load() != 1 || sent.IsZero() {
						t.Fatal("not sent", f.kinds(pr))
					}
					if strings.Contains(between, "midnight") {
						pass(3 * time.Minute)
						f.add(l, ledger.Matter{Repo: "o/r", Number: 8}, "c", "comment", "") // uses up the new day
						pass(time.Minute)
					}
					if strings.Contains(between, "restart") {
						stop()
						l, stop = start()
						pass(time.Second)
					}
					if strings.Contains(between, "news") {
						f.add(l, pr, "d", "comment", "by the way")
						pass(time.Minute)
					}
					pass(time.Hour)
					stop()
					if again == 0 {
						t.Error("did not look a second time")
					}
					if looked.Before(sent.Add(l.Retry)) {
						t.Errorf("looked again after %s", looked.Sub(sent))
					}
					others := 0
					if strings.Contains(between, "midnight") {
						others = 1 // the other one's own step
					}
					if int(w.tries.Load()) != 1+others || f.count(pr, kindActing) != 1 || f.count(pr, kindMovedOn) != 1 {
						t.Error(w.tries.Load(), f.kinds(pr))
					}
				})
			})
		}
	}
}

type unsure struct {
	*fake
	tries atomic.Int32
}

func (u *unsure) Act(ctx context.Context, m ledger.Matter, now State, s Step, still func() error) (string, error) {
	if u.tries.Add(1) == 1 {
		return "", errors.New("timeout")
	}
	return u.fake.Act(ctx, m, now, s, still)
}

// A refused request is judged again, so it can be put right, but the same refusal only once.
func TestARefusalIsReadOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		fixed := false
		f.judge = func(_ ledger.Matter, _ int, prompt string) (Judgment, error) {
			if fixed && strings.Contains(prompt, "no rule allows it") {
				return Judgment{Steps: []Step{say("hi")}}, nil
			}
			return Judgment{Steps: []Step{ask("impossible")}}, nil
		}
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "c1", "comment", "")
		pass(24 * time.Hour)
		if f.count(pr, kindRefused) != 2 || f.judgments() != 2 || f.public() != 0 {
			t.Fatal(f.kinds(pr))
		}
		fixed = true
		f.add(l, pr, "c2", "comment", "")
		pass(24 * time.Hour)
		if f.judgments() != 3 || f.public() != 1 {
			t.Fatal(f.kinds(pr))
		}
	})
}

func TestTell(t *testing.T) {
	l := newFake(t).loop()
	l.ctx = t.Context()
	step := Step{Action: "tell", Text: "private"}
	if f, err := l.do(home, nil, "id", step); err != nil || f.Kind != kindNotDone || f.Text != "only recorded as a proposal" {
		t.Fatal(f, err)
	}
	l.Tell = func(_ context.Context, key, text string) error {
		switch strings.TrimPrefix(key, fingerprint("o/r")+"-") {
		case "j.0":
			if text != "o/r#7\nprivate" {
				t.Fatal(text)
			}
			return errors.New(text)
		case "j.1":
			if text != "o/r#7\nnext" {
				t.Fatal(text)
			}
		case "id":
			if text != "o/r\nprivate" {
				t.Fatal(text)
			}
		default:
			t.Fatal(key)
		}
		return nil
	}
	if f, err := l.do(home, nil, "id", step); err != nil || f.Kind != "did-tell" {
		t.Fatal(f, err)
	}
	if f, err := l.do(home, nil, "empty", Step{Action: "tell"}); err != nil || f.Kind != kindRefused {
		t.Fatal(f, err)
	}
	if err := l.record(pr, ledger.Fact{Kind: kindJudgment, ID: "j", Text: `{"steps":[{"action":"tell","text":"private"},{"action":"tell","text":"next"}]}`}); err != nil {
		t.Fatal(err)
	}
	if err := l.finish(pr); err != nil {
		t.Fatal(err)
	}
	got, err := l.facts(pr, kindRefused, "did-tell")
	if err != nil || len(got) != 2 || got[0].Kind != kindRefused || strings.Contains(got[0].Text, "o/r#7") || got[1].Kind != "did-tell" {
		t.Fatal(got, err)
	}
}
