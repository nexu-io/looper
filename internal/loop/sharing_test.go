package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/ledger"
	"restate-looper/internal/review"
)

// lastReview is the last one of the commit that is current.
func lastReview(f *fake, m ledger.Matter, now State) (last ledger.Fact, o *codexrpc.Opinion, err error) {
	reviews, err := f.l.Facts(m, kindReview)
	for _, r := range reviews {
		if strings.HasPrefix(r.Commit, now.Head+"@p@") {
			last, o = r, &codexrpc.Opinion{}
			err = json.Unmarshal([]byte(r.Text), o)
		}
	}
	return last, o, err
}

// Two pull requests share a commit with a problem, and only the review of one of them finds it. Whichever
// ends first, the other is looked at again, and nothing is merged on the approval it had.
func TestSharedCommitsAreHeldTogether(t *testing.T) {
	other := ledger.Matter{Repo: "o/r", Number: 8}
	for name, tc := range map[string]struct {
		apart   time.Duration // how much later the review that finds it starts
		shares  bool
		reviews int
		off     bool // they do share, but the policy does not use the plugin
	}{
		"held first":      {-5 * time.Minute, true, 2, false}, // the other one knows from the start
		"held last":       {5 * time.Minute, true, 3, false},
		"at once":         {10 * time.Second, true, 3, false},
		"held just first": {-10 * time.Second, true, 3, false},
		"nothing shared":  {5 * time.Minute, false, 2, false},
		"not used":        {5 * time.Minute, false, 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.plugins, f.shares = []string{"elsewhere"}, tc.shares || tc.off
				if tc.off {
					f.plugins = nil
				}
				f.judge = func(m ledger.Matter, _ int, _ string) (Judgment, error) {
					if m == pr && f.count(pr, kindReview) > 0 && len(f.did()) == 0 {
						return Judgment{Steps: []Step{ask("merge")}}, nil
					}
					return Judgment{}, nil
				}
				l, stop := f.run()
				defer stop()
				var asked []codexrpc.ReviewRequest
				l.Reviews.(*review.Reviews).Run = func(_ context.Context, req codexrpc.ReviewRequest, _ string) (*codexrpc.Opinion, int64, error) {
					f.mu.Lock()
					asked = append(asked, req)
					first := len(asked) == 1
					f.mu.Unlock()
					time.Sleep(time.Minute)
					finds := first == (tc.apart < 0) && !req.Again
					if finds || strings.Contains(req.Evidence, "leaks") {
						return &codexrpc.Opinion{Verdict: "request_changes_advisory", Findings: []codexrpc.ReviewFinding{{Title: "leaks", Blocking: true}, {Title: "typo"}}}, 0, nil
					}
					return clean(), 0, nil
				}
				first, second := pr, other // the one in pr is approved at first
				if tc.apart < 0 {
					first, second = other, pr
				}
				f.add(l, first, "opened", kindOpened, "a change")
				pass(tc.apart.Abs())
				f.add(l, second, "opened", kindOpened, "a change on top")
				pass(20 * time.Minute)

				if len(asked) != tc.reviews {
					t.Fatal(len(asked), f.kinds(pr), f.kinds(other))
				}
				now, _ := f.State(t.Context(), pr)
				_, o, err := lastReview(f, pr, now)
				if err != nil || (o.Verdict == "approve_advisory") != !tc.shares {
					t.Fatal(o, err)
				}
				last := asked[len(asked)-1]
				if tc.shares && (last.Again != (tc.reviews == 3) || !strings.Contains(last.Evidence, "leaks") || strings.Contains(last.Evidence, "typo")) {
					t.Fatalf("%+v", last)
				}
				// An approval that stood when it was judged may have been used before the other one was held.
				if merged := slices.Contains(f.did(), "merge@A"); merged != (tc.apart > 0) {
					t.Fatal(f.did(), f.kinds(pr))
				}
			})
		})
	}
}

// Two are held one after the other while an approved one is looked at again. Those looks do not
// overlap, so the hold stays, whatever the second one would say, and the attempts are counted.
func TestSecondLooksComeOneByOne(t *testing.T) {
	for name, findsIt := range map[string]string{"the first": "eight", "the second": "nine"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.plugins, f.shares = []string{"elsewhere"}, true
				l, stop := f.run()
				defer stop()
				running, most, looks := 0, 0, 0
				l.Reviews.(*review.Reviews).Run = func(_ context.Context, req codexrpc.ReviewRequest, _ string) (*codexrpc.Opinion, int64, error) {
					if !req.Again {
						return clean(), 0, nil
					}
					f.mu.Lock()
					running, looks = running+1, looks+1
					most = max(most, running)
					f.mu.Unlock()
					time.Sleep(time.Minute)
					f.mu.Lock()
					running--
					f.mu.Unlock()
					if strings.Contains(req.Evidence, findsIt) {
						return &codexrpc.Opinion{Verdict: "request_changes_advisory", Findings: []codexrpc.ReviewFinding{{Title: "here too", Blocking: true}}}, 0, nil
					}
					return clean(), 0, nil
				}
				f.add(l, pr, "opened", kindOpened, "a change")
				pass(time.Minute)
				now, _ := f.State(t.Context(), pr)
				commit := now.Head + "@p@" + now.Base
				for i, title := range []string{"eight", "nine"} {
					m := ledger.Matter{Repo: "o/r", Number: 8 + i}
					o := &codexrpc.Opinion{Verdict: "request_changes_advisory", Findings: []codexrpc.ReviewFinding{{Title: title, Blocking: true}}}
					raw, _ := json.Marshal(o)
					if err := l.Ledger.Record(m, ledger.Fact{ID: fmt.Sprintf("%d-r", m.Number), Kind: kindReview, Quiet: true, Commit: commit, Text: string(raw)}); err != nil {
						t.Fatal(err)
					}
					if err := l.Reviews.(*review.Reviews).Follow(t.Context(), m, commit, o); err != nil {
						t.Fatal(err)
					}
					pass(10 * time.Second)
				}
				pass(10 * time.Minute)
				want := map[string]int{"eight": 1, "nine": 2}[findsIt]
				if _, o, err := lastReview(f, pr, now); err != nil || (o.Verdict == "approve_advisory") || most != 1 || looks != want {
					t.Fatal(o, err, most, looks, f.kinds(pr))
				}
			})
		})
	}
}

// GitHub answers so late that the approval it was asked about has been replaced by a hold.
func TestAHoldIsNotLookedAtAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.plugins, f.shares = []string{"elsewhere"}, true
		l, stop := f.run()
		defer stop()
		looks := 0
		l.Reviews.(*review.Reviews).Run = func(_ context.Context, req codexrpc.ReviewRequest, _ string) (*codexrpc.Opinion, int64, error) {
			if looks++; looks == 2 {
				return &codexrpc.Opinion{Verdict: "request_changes_advisory", Findings: []codexrpc.ReviewFinding{{Title: "here too", Blocking: true}}}, 0, nil
			}
			return clean(), 0, nil
		}
		f.add(l, pr, "opened", kindOpened, "a change")
		pass(time.Minute)
		now, _ := f.State(t.Context(), pr)
		first, approval, err := lastReview(f, pr, now)
		if err != nil {
			t.Fatal(err)
		}
		f.add(nil, ledger.Matter{Repo: "o/r", Number: 8}, "8-r", kindReview, `{"verdict":"request_changes_advisory","findings":[{"title":"x","blocking":true}]}`)
		for range 2 { // both decided on the first review
			if err := errors.Join(l.Reviews.(*review.Reviews).Follow(t.Context(), pr, first.Commit, approval), l.Wake(pr)); err != nil {
				t.Fatal(err)
			}
			pass(time.Minute)
		}
		if _, o, err := lastReview(f, pr, now); err != nil || (o.Verdict == "approve_advisory") || looks != 2 {
			t.Fatal(o, err, looks, f.kinds(pr))
		}
	})
}

// The review that holds #8 looks for others only after #1 has found that hold by itself and cleared it.
// The hold is not paid for twice, a new one is, and none after the last request a commit may have.
func TestAHoldIsPaidForOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.plugins, f.shares = []string{"elsewhere"}, true
		f.review = func() (*codexrpc.Opinion, error) { return clean(), nil }
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "opened", kindOpened, "a change")
		pass(time.Minute)
		now, _ := f.State(t.Context(), pr)
		commit := now.Head + "@p@" + now.Base
		held := ledger.Matter{Repo: "o/r", Number: 8}
		text := `{"verdict":"request_changes_advisory","findings":[{"title":"x","blocking":true}]}`
		o := &codexrpc.Opinion{}
		if err := json.Unmarshal([]byte(text), o); err != nil {
			t.Fatal(err)
		}
		scan := func(id string, want int) {
			t.Helper()
			for range 2 {
				if err := l.Reviews.(*review.Reviews).Follow(t.Context(), held, commit, o); err != nil {
					t.Fatal(err)
				}
				pass(time.Minute)
			}
			if n := f.count(pr, kindReview); n != want {
				t.Fatal(id, n, f.kinds(pr))
			}
		}
		f.add(nil, held, "first", kindReview, text)
		_, approval, err := lastReview(f, pr, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(l.Reviews.(*review.Reviews).Follow(t.Context(), pr, commit, approval), l.Wake(pr)); err != nil {
			t.Fatal(err)
		}
		pass(time.Minute)
		scan("first", 2)
		f.add(nil, held, "second", kindReview, text)
		scan("second", 3)
		for i := range review.MaxAttempts - 3 {
			id := fmt.Sprintf("failed-%d", i)
			for _, r := range []ledger.Fact{{ID: id, Kind: kindReviewAsked}, {ID: id + ".result", Kind: kindReviewFailed}} {
				r.Quiet, r.Commit = true, commit
				if _, err := f.l.Add(pr, r); err != nil {
					t.Fatal(err)
				}
			}
		}
		f.add(nil, held, "third", kindReview, text)
		scan("third", 3)
	})
}

// A second look that finds only holds a review already knew of ends without being paid for, and what
// only a failed attempt was told of was not checked.
func TestNothingNewIsNotPaidFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.plugins, f.shares = []string{"elsewhere"}, true
		var asked []codexrpc.ReviewRequest
		l, stop := f.run()
		defer stop()
		l.Reviews.(*review.Reviews).Run = func(_ context.Context, req codexrpc.ReviewRequest, _ string) (*codexrpc.Opinion, int64, error) {
			asked = append(asked, req)
			return clean(), 0, nil
		}
		eight, nine := ledger.Matter{Repo: "o/r", Number: 8}, ledger.Matter{Repo: "o/r", Number: 9}
		text := `{"verdict":"request_changes_advisory","findings":[{"title":"%s","blocking":true}]}`
		f.add(nil, nine, "9-r", kindReview, fmt.Sprintf(text, "nine"))
		f.add(l, pr, "opened", kindOpened, "a change") // told of #9 from the start
		pass(time.Minute)
		now, _ := f.State(t.Context(), pr)
		commit := now.Head + "@p@" + now.Base
		look := func(id string, attempts, failed int) {
			t.Helper()
			if _, err := f.l.Add(pr, ledger.Fact{ID: id, Kind: kindReviewAsked, Commit: commit, Quiet: true}); err != nil {
				t.Fatal(err)
			}
			if err := l.Wake(pr); err != nil {
				t.Fatal(err)
			}
			pass(time.Minute)
			if len(asked) != attempts || f.count(pr, kindReviewFailed) != failed {
				t.Fatal(id, len(asked), f.kinds(pr))
			}
		}
		look("7-again-90", 1, 1) // the hold on #8 it was asked for is gone
		// An attempt that was told of #8 failed, and the one that gave the result was not.
		for _, r := range []ledger.Fact{{ID: "x", Kind: kindReviewAsked}, {ID: "x.run2", Kind: kindReviewRun, Text: "#8/8-r"}, {ID: "x.run3", Kind: kindReviewRun}, {ID: "x.result", Kind: kindReview, Text: `{"verdict":"approve_advisory"}`}} {
			r.Quiet, r.Commit = true, commit
			if _, err := f.l.Add(pr, r); err != nil {
				t.Fatal(err)
			}
		}
		f.add(nil, eight, "8-r", kindReview, fmt.Sprintf(text, "eight"))
		look("7-again-91", 2, 1)
		if e := asked[1].Evidence; !strings.Contains(e, "eight") || strings.Contains(e, "nine") {
			t.Fatal(e)
		}
		look("7-again-92", 2, 2)
	})
}

// A second look is about what others were held for. What the first one left to a person stays with one.
func TestASecondLookLeavesThePersonsDecision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.plugins, f.shares = []string{"elsewhere"}, true
		l, stop := f.run()
		defer stop()
		l.Reviews.(*review.Reviews).Run = func(_ context.Context, req codexrpc.ReviewRequest, _ string) (*codexrpc.Opinion, int64, error) {
			o := clean()
			if !req.Again {
				o.Decider, o.DeciderWhy = "human", "Is this wanted?"
				f.add(nil, ledger.Matter{Repo: "o/r", Number: 8}, "8-r", kindReview, `{"findings":[{"title":"x","blocking":true}]}`)
			}
			return o, 0, nil
		}
		f.add(l, pr, "opened", kindOpened, "a change")
		pass(5 * time.Minute)
		now, _ := f.State(t.Context(), pr)
		_, o, err := lastReview(f, pr, now)
		if err != nil || f.count(pr, kindReview) != 2 || o.Decider != "human" || o.DeciderWhy != "Is this wanted?" {
			t.Fatal(o, err, f.kinds(pr))
		}
		if missing, err := l.Reviews.Missing(t.Context(), pr, now.Status); err != nil || !strings.Contains(missing, "leaves this to a person") {
			t.Fatal(missing, err)
		}
	})
}

// Either look can keep a fork's CI from running, and each can have a question for a person.
func TestASecondLookOnlyAddsDoubts(t *testing.T) {
	for _, c := range []struct{ first, second bool }{{false, true}, {true, false}, {true, true}} {
		synctest.Test(t, func(t *testing.T) {
			f := newFake(t)
			quietRepo(f)
			f.plugins, f.shares = []string{"elsewhere"}, true
			l, stop := f.run()
			defer stop()
			l.Reviews.(*review.Reviews).Run = func(_ context.Context, req codexrpc.ReviewRequest, _ string) (*codexrpc.Opinion, int64, error) {
				o := clean()
				o.Decider, o.DeciderWhy, o.SafeToRun, o.SafeWhy = "human", "First?", c.first, "first why"
				if req.Again {
					o.DeciderWhy, o.SafeToRun, o.SafeWhy = "Second?", c.second, "second why"
				} else {
					f.add(nil, ledger.Matter{Repo: "o/r", Number: 8}, "8-r", kindReview, `{"findings":[{"title":"x","blocking":true}]}`)
				}
				return o, 0, nil
			}
			f.add(l, pr, "opened", kindOpened, "a change")
			pass(5 * time.Minute)
			now, _ := f.State(t.Context(), pr)
			_, o, err := lastReview(f, pr, now)
			if err != nil || f.count(pr, kindReview) != 2 || o.SafeToRun != (c.first && c.second) || o.DeciderWhy != "First?\nSecond?" {
				t.Fatal(c, o, err, f.kinds(pr))
			}
			if !c.first && o.SafeWhy != "first why" {
				t.Fatal(o.SafeWhy)
			}
		})
	}
}

// A review that cannot be read stops no other pull request.
func TestADamagedReviewStopsNobodyElse(t *testing.T) {
	for _, text := range []string{"", "{", "null"} {
		synctest.Test(t, func(t *testing.T) {
			f := newFake(t)
			quietRepo(f)
			f.plugins, f.shares = []string{"elsewhere"}, true
			f.review = func() (*codexrpc.Opinion, error) { return clean(), nil }
			f.add(nil, ledger.Matter{Repo: "o/r", Number: 8}, "r", kindReview, text)
			l, stop := f.run()
			defer stop()
			f.add(l, pr, "opened", kindOpened, "a change")
			pass(5 * time.Minute)
			if f.count(pr, kindReview) != 1 {
				t.Fatalf("%q: %v", text, f.kinds(pr))
			}
		})
	}
}

// Another pull request is held while a trial of a policy stops. Whichever comes first, this one is reviewed
// once more under the ordinary policy, and what it got under the trial counts for nothing.
func TestAHoldWhileATrialStops(t *testing.T) {
	for name, tc := range map[string]struct {
		order string // h: the hold is looked for elsewhere, s: the share becomes 0, t: it is taken back
		read  []string
	}{
		"held first":       {"hst", []string{"try", "try", ""}},
		"held in between":  {"sht", []string{"try", ""}},
		"taken back first": {"sth", []string{"try", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.plugins, f.shares, f.reading = []string{"elsewhere"}, true, 5*time.Minute
				f.trials = []review.Policy{{Dir: "try", Hash: "t", Share: 100}}
				f.review = func() (*codexrpc.Opinion, error) { return clean(), nil }
				l, stop := f.run()
				defer stop()
				f.add(l, pr, "o", kindOpened, "")
				pass(10 * time.Minute)
				held := ledger.Matter{Repo: "o/r", Number: 8} // it goes by the ordinary policy
				text := `{"verdict":"request_changes_advisory","findings":[{"title":"x","blocking":true}]}`
				if _, err := f.l.Add(held, ledger.Fact{ID: "8-r", Kind: kindReview, Commit: "B@p@" + f.base, Text: text}); err != nil {
					t.Fatal(err)
				}
				o := &codexrpc.Opinion{}
				if err := json.Unmarshal([]byte(text), o); err != nil {
					t.Fatal(err)
				}
				now, _ := f.State(t.Context(), pr)
				for _, step := range tc.order {
					var err error
					switch step {
					case 'h':
						err = l.Reviews.(*review.Reviews).Follow(t.Context(), held, "B@p@"+f.base, o)
					case 's':
						f.trials[0].Share = 0
						if missing, err := l.Reviews.Missing(t.Context(), pr, now.Status); err != nil || missing == "" {
							t.Fatal("the approval under the trial still counts", err)
						}
					case 't':
						err = l.Reviews.(*review.Reviews).TakeBack(t.Context(), l.Repos)
					}
					if err != nil {
						t.Fatal(err)
					}
					pass(time.Minute)
				}
				if missing, err := l.Reviews.Missing(t.Context(), pr, now.Status); err != nil || missing == "" {
					t.Fatal("approved before the ordinary review ended", err)
				}
				pass(time.Hour)
				if err := l.Reviews.(*review.Reviews).TakeBack(t.Context(), l.Repos); err != nil {
					t.Fatal(err)
				}
				pass(time.Hour)
				if !slices.Equal(f.read, tc.read) {
					t.Fatalf("reviewed under %q, want %q", f.read, tc.read)
				}
				last, _, err := lastReview(f, pr, now)
				if err != nil || last.Commit != "A@p@"+f.base {
					t.Fatal(last, err)
				}
				if missing, err := l.Reviews.Missing(t.Context(), pr, now.Status); err != nil || missing != "" {
					t.Fatal(missing, err)
				}
			})
		})
	}
}

// What a trial finds after it was stopped costs no other pull request a review. The ordinary review of the
// same commit does, once.
func TestAStoppedTrialHoldsNothingElsewhere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.plugins, f.shares = []string{"elsewhere"}, true
		other := ledger.Matter{Repo: "o/r", Number: 8}
		l, stop := f.run()
		defer stop()
		runs := 0
		l.Reviews.(*review.Reviews).Run = func(context.Context, codexrpc.ReviewRequest, string) (*codexrpc.Opinion, int64, error) {
			f.mu.Lock()
			runs++
			mine := runs == 2 || runs == 3 // of pr, first under the trial
			f.mu.Unlock()
			time.Sleep(5 * time.Minute)
			if mine {
				return &codexrpc.Opinion{Verdict: "request_changes_advisory", Findings: []codexrpc.ReviewFinding{{Title: "x", Blocking: true}}}, 0, nil
			}
			return clean(), 0, nil
		}
		check := func(here, there int) {
			t.Helper()
			pass(30 * time.Minute)
			if a, b := f.count(pr, kindReviewRun), f.count(other, kindReviewRun); a != here || b != there {
				t.Fatal(a, b, "want", here, there)
			}
		}
		f.add(l, other, "o", kindOpened, "")
		check(0, 1)
		f.trials = []review.Policy{{Dir: "try", Hash: "t", Share: 100}}
		f.add(l, pr, "o", kindOpened, "")
		pass(time.Minute)
		f.mu.Lock()
		f.trials[0].Share = 0
		f.mu.Unlock()
		check(1, 1)
		if held, err := (review.Elsewhere{Shares: func(context.Context, string, int, string, string) (bool, error) { return true, nil }}).Evidence(t.Context(), l.Reviews.(*review.Reviews), other, "A@p@"+f.base); err != nil || len(held) != 0 {
			t.Fatal(held, err)
		}
		if err := l.Reviews.(*review.Reviews).TakeBack(t.Context(), l.Repos); err != nil {
			t.Fatal(err)
		}
		check(2, 2)
	})
}

// A review under a policy taken back that has not ended yet keeps no hold from being looked for.
func TestAStoppedReviewStopsNoSecondLook(t *testing.T) {
	f := newFake(t)
	quietRepo(f)
	f.plugins, f.shares = []string{"elsewhere"}, true
	l, stop := f.run()
	defer stop()
	for _, r := range []ledger.Fact{{ID: "try", Kind: kindReviewAsked, Commit: "A@t@" + f.base}, {ID: "x", Kind: kindReviewAsked, Commit: "A@p@" + f.base}, {ID: "x.result", Kind: kindReview, Commit: "A@p@" + f.base, Text: `{"verdict":"approve_advisory"}`}} {
		r.Quiet = true
		if _, err := f.l.Add(pr, r); err != nil {
			t.Fatal(err)
		}
	}
	f.add(nil, ledger.Matter{Repo: "o/r", Number: 8}, "8-r", kindReview, `{"verdict":"request_changes_advisory","findings":[{"title":"x","blocking":true}]}`)
	for range 2 { // the second time one is open already
		if err := l.Reviews.(*review.Reviews).Follow(t.Context(), pr, "A@p@"+f.base, clean()); err != nil || f.count(pr, kindReviewAsked) != 3 {
			t.Fatal(err, f.kinds(pr))
		}
	}
}

// Only some have the plugin while it is on trial. A hold counts for them whoever found it, and the others
// stay as they were.
func TestAPluginOnTrialReachesOnlyItsOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.shares = true
		f.review = func() (*codexrpc.Opinion, error) { return clean(), nil }
		l, stop := f.run()
		defer stop()
		reviews := l.Reviews.(*review.Reviews)
		reviews.Policies = func() ([]review.Policy, error) {
			return []review.Policy{{Hash: "p"}, {Dir: "try", Hash: "t", Share: 0}, {Dir: "on", Hash: "on", Share: 1, Plugins: []string{"elsewhere"}}}, nil
		}
		without, held := ledger.Matter{Repo: "o/r", Number: 8}, ledger.Matter{Repo: "o/r", Number: 9}
		for m, hash := range map[ledger.Matter]string{pr: "on", without: "p"} {
			now, _ := f.State(t.Context(), m)
			commit := now.Head + "@" + hash + "@" + now.Base
			for _, r := range []ledger.Fact{{ID: "x", Kind: kindReviewAsked}, {ID: "x.result", Kind: kindReview, Text: `{"verdict":"approve_advisory"}`}} {
				r.Quiet, r.Commit = true, commit
				if _, err := f.l.Add(m, r); err != nil {
					t.Fatal(err)
				}
			}
		}
		text := `{"verdict":"request_changes_advisory","findings":[{"title":"x","blocking":true}]}`
		if _, err := f.l.Add(held, ledger.Fact{ID: "9-r", Kind: kindReview, Commit: "C@p@" + f.base, Text: text}); err != nil {
			t.Fatal(err)
		}
		o := &codexrpc.Opinion{}
		if err := json.Unmarshal([]byte(text), o); err != nil {
			t.Fatal(err)
		}
		if err := reviews.Follow(t.Context(), held, "C@p@"+f.base, o); err != nil {
			t.Fatal(err)
		}
		pass(5 * time.Minute)
		if a, b := f.count(pr, kindReview), f.count(without, kindReview); a != 2 || b != 1 {
			t.Fatal(a, b, f.kinds(pr), f.kinds(without))
		}
	})
}

// Another pull request is held while this one is being reviewed, and GitHub does not answer when the review ends.
func TestAHoldMeanwhileIsNotLostWhileGitHubIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.plugins, f.shares = []string{"elsewhere"}, true
		l, stop := f.run()
		defer stop()
		looks := 0
		l.Reviews.(*review.Reviews).Run = func(_ context.Context, req codexrpc.ReviewRequest, _ string) (*codexrpc.Opinion, int64, error) {
			if looks++; looks == 1 {
				f.add(nil, ledger.Matter{Repo: "o/r", Number: 8}, "8-r", kindReview, `{"verdict":"request_changes_advisory","findings":[{"title":"x","blocking":true}]}`)
				f.mu.Lock()
				f.down = true
				f.mu.Unlock()
			}
			return clean(), 0, nil
		}
		f.add(l, pr, "opened", kindOpened, "a change")
		pass(30 * time.Minute)
		f.mu.Lock()
		f.down = false
		f.mu.Unlock()
		f.add(l, pr, "c", kindOpened, "later")
		pass(time.Hour)
		now, _ := f.State(t.Context(), pr)
		missing, err := l.Reviews.Missing(t.Context(), pr, now.Status)
		if looks != 2 || missing != "" || err != nil {
			t.Fatal(looks, missing, err, f.kinds(pr))
		}
	})
}
