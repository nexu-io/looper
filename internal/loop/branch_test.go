package loop

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/ledger"
)

type branchWorld struct {
	*fake
	reads atomic.Int32
}

func (w *branchWorld) State(ctx context.Context, m ledger.Matter) (State, error) {
	w.reads.Add(1)
	return w.fake.State(ctx, m)
}

func watchBranch(t *testing.T, f *fake) (*Loop, *branchWorld, func()) {
	t.Helper()
	quietRepo(f)
	w := &branchWorld{fake: f}
	l := f.loop()
	l.Bases = map[string]string{pr.Repo: "next"}
	l.World = w
	ctx, cancel := context.WithCancel(t.Context())
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return l, w, func() { cancel(); l.Wait() }
}

func TestBranchSleepsUntilItReturns(t *testing.T) {
	for _, kind := range []string{kindOpened, "comment"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				f.base = "main"
				f.add(nil, pr, "before", kind, "")
				l, w, stop := watchBranch(t, f)
				defer stop()
				pass(time.Minute)
				reads := w.reads.Load()
				pass(4 * l.Retry)
				if reads == 0 || w.reads.Load() != reads || len(f.prompts(pr))+f.reviews()+len(f.did()) != 0 || len(f.kinds(pr)) != 1 {
					t.Fatal(reads, w.reads.Load(), f.kinds(pr))
				}
				f.base = "next"
				f.add(l, pr, "back", "edited", "")
				pass(time.Minute)
				if len(f.prompts(pr)) == 0 || (kind == kindOpened && f.reviews() != 1) {
					t.Fatal(f.kinds(pr))
				}
			})
		})
	}
}

func TestBranchPendingReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		f.base = "main"
		if _, err := f.l.Add(pr, ledger.Fact{ID: "old", Kind: kindReviewAsked, Commit: "A@p@main", Quiet: true}); err != nil {
			t.Fatal(err)
		}
		l, w, stop := watchBranch(t, f)
		defer stop()
		pass(time.Minute)
		reads := w.reads.Load()
		pass(3 * l.Retry)
		if reads == 0 || w.reads.Load() != reads || f.reviews() != 0 || f.count(pr, kindReviewFailed) != 1 || len(f.prompts(pr)) != 0 {
			t.Fatal(reads, w.reads.Load(), f.kinds(pr))
		}
	})
}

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
			return Judgment{Steps: []Step{say("no"), {Action: "review"}, {Action: "fix"}, {Action: "note", To: "repo"}}}, nil
		}
		l, _, stop := watchBranch(t, f)
		defer stop()
		l.Fix = func(context.Context, ledger.Matter, State, string, string) (bool, string, error) {
			t.Error("started a fix")
			return true, "", nil
		}
		f.add(l, pr, "first", "comment", "")
		pass(time.Hour)
		out, err := l.facts(pr, kindNotDone)
		if err != nil || len(out) != 4 || len(f.prompts(pr)) != 1 || len(f.did())+f.reviews()+f.count(pr, kindFixRun)+f.count(pr, kindReviewAsked)+f.count(home, kindNote) != 0 {
			t.Fatal(f.kinds(pr), f.did(), err)
		}
		for _, fact := range out {
			if !fact.Quiet || !strings.Contains(fact.Text, "main") || !strings.Contains(fact.Text, "next") {
				t.Fatal(fact)
			}
		}
	})
}
