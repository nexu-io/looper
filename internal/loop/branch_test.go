package loop

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/ledger"
)

func TestBranchGate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		f.base, f.mayFix = "next", true
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n != 1 {
				return Judgment{}, nil
			}
			f.mu.Lock()
			f.base = "main" // same head, after reading the prompt
			f.mu.Unlock()
			return Judgment{Steps: []Step{say("no"), {Action: "review"}, {Action: "fix"}}}, nil
		}
		quietRepo(f)
		l := f.loop()
		l.Bases = map[string]string{pr.Repo: "next"}
		ctx, cancel := context.WithCancel(t.Context())
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); l.Wait() }()
		l.Fix = func(context.Context, ledger.Matter, State, string, string) (bool, string, error) {
			t.Error("started a fix")
			return true, "", nil
		}
		f.add(l, pr, "first", "comment", "")
		pass(time.Hour)
		out, err := l.facts(pr, kindNotDone)
		if err != nil || len(out) != 3 || len(f.prompts(pr)) != 1 || len(f.did())+f.reviews()+f.count(pr, kindFixRun)+f.count(pr, kindReviewAsked) != 0 {
			t.Fatal(f.kinds(pr), f.did(), err)
		}
		for _, fact := range out {
			if !fact.Quiet || !strings.Contains(fact.Text, "main") || !strings.Contains(fact.Text, "next") {
				t.Fatal(fact)
			}
		}
	})
}

func TestBranchAsleepWhileOutside(t *testing.T) {
	for _, kind := range []string{kindOpened, kindPushed, "comment"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.base = "next"
				f.judge = func(ledger.Matter, int, string) (Judgment, error) { return Judgment{NextCheckMinutes: 30}, nil }
				l := f.loop()
				l.Bases = map[string]string{pr.Repo: "next"}
				ctx, cancel := context.WithCancel(t.Context())
				if err := l.Start(ctx); err != nil {
					t.Fatal(err)
				}
				defer func() { cancel(); l.Wait() }()
				move := func(base string) { f.mu.Lock(); f.base = base; f.mu.Unlock() }
				f.add(l, pr, "first", "comment", "")
				pass(time.Minute)
				if len(f.prompts(pr)) != 1 { // and it asked to come back in half an hour
					t.Fatal(f.kinds(pr))
				}
				f.add(l, pr, "second", kind, "")
				move("main")
				pass(48 * time.Hour)
				if len(f.prompts(pr)) != 1 || f.reviews() != 0 {
					t.Fatal(f.reviews(), f.kinds(pr))
				}
				move("next")
				f.add(l, pr, "back", "edited", "")
				pass(time.Minute)
				if len(f.prompts(pr)) < 2 || (f.reviews() == 1) != (kind != "comment") {
					t.Fatal(f.reviews(), f.kinds(pr))
				}
			})
		})
	}
}

// It moves while another matter has the only slot.
func TestBranchMovesWhileWaitingForASlot(t *testing.T) {
	for _, kind := range []string{kindOpened, kindPushed, "comment"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.base = "next"
				l := f.loop()
				l.AtOnce, l.Bases = 1, map[string]string{pr.Repo: "next"}
				ctx, cancel := context.WithCancel(t.Context())
				if err := l.Start(ctx); err != nil {
					t.Fatal(err)
				}
				defer func() { cancel(); l.Wait() }()
				l.slots.take(ctx)
				f.add(l, pr, "first", kind, "")
				pass(time.Minute)
				f.mu.Lock()
				f.base = "main"
				f.mu.Unlock()
				l.slots.free()
				pass(time.Hour)
				if len(f.prompts(pr))+f.reviews() != 0 {
					t.Fatal(f.reviews(), f.kinds(pr))
				}
			})
		})
	}
}

// A review asked for before a restart runs only if it is still about the watched branch.
func TestBranchPendingReview(t *testing.T) {
	for _, base := range []string{"main", "next"} {
		t.Run(base, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.base = base
				if _, err := f.l.Add(pr, ledger.Fact{ID: "old", Kind: kindReviewAsked, Commit: "A@p@" + base, Quiet: true}); err != nil {
					t.Fatal(err)
				}
				l := f.loop()
				l.Bases = map[string]string{pr.Repo: "next"}
				ctx, cancel := context.WithCancel(t.Context())
				if err := l.Start(ctx); err != nil {
					t.Fatal(err)
				}
				defer func() { cancel(); l.Wait() }()
				pass(time.Hour)
				if (f.reviews() == 1) != (base == "next") || (f.count(pr, kindReviewRun) == 1) != (base == "next") || (f.count(pr, kindReviewFailed) == 1) != (base == "main") {
					t.Fatal(f.reviews(), f.kinds(pr))
				}
			})
		})
	}
}

// An issue belongs to no branch, so it is looked after, and may get a fix.
func TestBranchIssue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.issue, f.base, f.mayFix = true, "", true
		f.judge = func(_ ledger.Matter, n int, _ string) (Judgment, error) {
			if n != 1 {
				return Judgment{}, nil
			}
			return Judgment{Steps: []Step{{Action: "fix", Text: "please"}}}, nil
		}
		l := f.loop()
		l.Bases = map[string]string{pr.Repo: "next"}
		fixes := 0
		l.Fix = func(context.Context, ledger.Matter, State, string, string) (bool, string, error) {
			fixes++
			return true, "opened", nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); l.Wait() }()
		f.add(l, pr, "first", "comment", "")
		pass(time.Hour)
		if len(f.prompts(pr)) != 0 {
			t.Fatal("judged before all that was said is there")
		}
		if _, err := f.l.Add(pr, ledger.Fact{ID: "opened", Kind: kindOpened, Quiet: true}); err != nil {
			t.Fatal(err)
		}
		if err := l.Wake(pr); err != nil {
			t.Fatal(err)
		}
		pass(time.Hour)
		if len(f.prompts(pr)) == 0 || fixes != 1 {
			t.Fatal(fixes, f.kinds(pr))
		}
	})
}
