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
