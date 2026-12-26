package loop

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/ledger"
)

// updating is a branch update whose outcome was lost.
func updating(at func() time.Time) func(*fake) {
	return func(f *fake) {
		if _, err := f.l.Add(pr, ledger.Fact{ID: "u.0.act.x", Kind: kindActing, At: at(), Quiet: true, Text: `{"request":{"method":"PUT","path":"pulls/7/update-branch"}}`}); err != nil {
			f.t.Error(err)
		}
	}
}

// Approving and merging rest on an independent review of exactly this commit.
func TestMergingNeedsAReviewThatAllowsIt(t *testing.T) {
	good := codexrpc.Opinion{Verdict: "approve_advisory", Decider: "looper", Findings: []codexrpc.ReviewFinding{{Severity: "low"}}}
	blocked, person, unsure := good, good, good
	blocked.Findings = []codexrpc.ReviewFinding{{Blocking: true}}
	person.Decider = "human"
	unsure.Verdict = "comment"
	for _, c := range []struct {
		name    string
		opinion codexrpc.Opinion
		after   func(*fake) // between the review and the merge
		action  string
		acted   []string
		want    string
	}{
		{"merge", good, nil, "merge", []string{"merge@A"}, "github: done"},
		{"approve", good, nil, "approve", []string{"approve@A"}, "github: done"},
		{"blocking finding", blocked, nil, "merge", nil, "does not approve"},
		{"blocking finding, approve", blocked, nil, "approve", nil, "does not approve"},
		{"no verdict", unsure, nil, "merge", nil, "does not approve"},
		{"left to a person", person, nil, "merge", nil, "leaves this to a person"},
		{"left to a person, approve", person, nil, "approve", nil, "leaves this to a person"},
		{"they agree", person, func(f *fake) { f.agreed = "A" }, "merge", []string{"merge@A"}, "github: done"},
		{"they agreed to other code", person, func(f *fake) { f.agreed = "B" }, "merge", nil, "leaves this to a person"},
		{"agreeing does not lift a blocking finding", blocked, func(f *fake) { f.agreed = "A" }, "merge", nil, "does not approve"},
		{"new commit", good, func(f *fake) { f.head = "B" }, "merge", nil, "no independent review"},
		{"new review policy", good, func(f *fake) { f.policy = "2" }, "merge", nil, "no independent review"},
		{"new target branch", good, func(f *fake) { f.base = "v3" }, "merge", nil, "no independent review"},
		{"an update may still arrive", good, updating(time.Now), "merge", nil, "may still change"},
		{"an update that never came", good, updating(func() time.Time { return time.Now().Add(-time.Hour) }), "merge", []string{"merge@A"}, "github: done"},
		{"other branch", good, func(f *fake) { f.noMerge = true }, "merge", nil, "people merge"},
		{"taking it back needs no review", blocked, nil, "cancel", []string{"cancel@A"}, "done"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.review = func() (*codexrpc.Opinion, error) { return &c.opinion, nil }
				merge := false
				f.judge = func(m ledger.Matter, _ int, _ string) (Judgment, error) {
					if m == home {
						return Judgment{}, nil
					}
					f.mu.Lock()
					defer f.mu.Unlock()
					if merge {
						return Judgment{Steps: []Step{ask(c.action)}}, nil
					}
					return Judgment{Steps: []Step{{Action: "review"}}}, nil
				}
				l, stop := f.run()
				defer stop()
				f.add(l, pr, "c", "comment", "")
				pass(time.Minute)
				f.mu.Lock()
				merge = true
				if c.after != nil {
					c.after(f)
				}
				f.mu.Unlock()
				f.add(l, pr, "d", "comment", "")
				pass(time.Minute)
				es, _ := f.l.Entries(pr)
				last, err := f.l.Read(pr, es[len(es)-1])
				f.mu.Lock()
				defer f.mu.Unlock()
				if err != nil || !slices.Equal(f.acted, c.acted) || !strings.Contains(last.Text, c.want) {
					t.Fatalf("%v, %q %v", f.acted, last.Text, err)
				}
			})
		})
	}
}

// Whoever asks to wait after the decision, but before it is carried out, is heard first.
func TestNoMergeOverNews(t *testing.T) {
	for name, want := range map[string][]string{"while deciding": nil, "while GitHub is down": nil, "during a slow check": nil, "not reported yet": nil, "draft": nil, "after approving": {"approve@A"}, "after approving, not reported yet": {"approve@A"}, "never": {"approve@A", "merge@A"}} {
		synctest.Test(t, func(t *testing.T) {
			f := newFake(t)
			quietRepo(f)
			f.review = func() (*codexrpc.Opinion, error) {
				return &codexrpc.Opinion{Verdict: "approve_advisory", Decider: "looper"}, nil
			}
			l := f.loop()
			wait := func() { f.add(l, pr, "wait", "comment", "please wait") }
			w := &interrupted{fake: f}
			switch name {
			case "after approving":
				w.after = wait
			case "after approving, not reported yet":
				w.after = func() { f.says("please wait") }
			}
			l.World = w
			f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
				switch n {
				case 1:
					return review(""), nil
				case 2:
					switch name {
					case "while deciding":
						wait()
					case "while GitHub is down":
						w.down = wait
					case "during a slow check":
						w.slow = wait
					case "not reported yet":
						f.says("please wait")
					case "draft":
						f.mu.Lock()
						f.draft = true
						f.mu.Unlock()
					}
					return Judgment{Steps: []Step{ask("approve"), ask("merge")}}, nil
				}
				return Judgment{}, nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer func() { cancel(); l.Wait() }()
			if err := l.Start(ctx); err != nil {
				t.Fatal(err)
			}
			f.add(l, pr, "c", "comment", "")
			pass(time.Hour)
			f.mu.Lock()
			defer f.mu.Unlock()
			if !slices.Equal(f.acted, want) {
				t.Errorf("%s: %v", name, f.acted)
			}
		})
	}
}

type interrupted struct {
	*fake
	after, down, slow func()
}

func (w *interrupted) State(ctx context.Context, m ledger.Matter) (State, error) {
	if w.down != nil {
		w.down()
		w.down = nil
		return State{}, errors.New("no answer")
	}
	st, err := w.fake.State(ctx, m)
	if w.slow != nil {
		w.slow()
		w.slow = nil
	}
	return st, err
}

func (w *interrupted) Act(ctx context.Context, m ledger.Matter, now State, s Step) (string, error) {
	did, err := w.fake.Act(ctx, m, now, s)
	if w.after != nil {
		w.after()
		w.after = nil
	}
	return did, err
}

// The daily limit bounds what Looper starts, not what it takes back.
func TestTakingAMergeBackIsNeverOverTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.judge = func(ledger.Matter, int, string) (Judgment, error) {
			return Judgment{Steps: []Step{say("one"), say("two"), ask("cancel")}}, nil
		}
		l := f.loop()
		l.PublicPerDay = 1
		ctx, cancel := context.WithCancel(t.Context())
		defer func() { cancel(); l.Wait() }()
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		f.add(l, pr, "c", "comment", "")
		pass(time.Minute)
		if got := f.did(); !slices.Equal(got, []string{"comments@A", "cancel@A"}) {
			t.Error(got)
		}
	})
}
