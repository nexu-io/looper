package loop

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/ledger"
)

// Two pull requests share a commit with a problem, and only the review of one of them finds it. Whichever
// ends first, the other is looked at again, and nothing is merged on the approval it had.
func TestSharedCommitsAreHeldTogether(t *testing.T) {
	other := ledger.Matter{Repo: "o/r", Number: 8}
	for name, tc := range map[string]struct {
		apart   time.Duration // how much later the review that finds it starts
		shares  bool
		reviews int
	}{
		"held first":      {-5 * time.Minute, true, 2}, // the other one knows from the start
		"held last":       {5 * time.Minute, true, 3},
		"at once":         {10 * time.Second, true, 3},
		"held just first": {-10 * time.Second, true, 3},
		"nothing shared":  {5 * time.Minute, false, 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.shares = tc.shares
				f.judge = func(m ledger.Matter, _ int, _ string) (Judgment, error) {
					if m == pr && f.count(pr, kindReview) > 0 && len(f.did()) == 0 {
						return Judgment{Steps: []Step{ask("merge")}}, nil
					}
					return Judgment{}, nil
				}
				l, stop := f.run()
				defer stop()
				var asked []codexrpc.ReviewRequest
				l.Review.Run = func(_ context.Context, req codexrpc.ReviewRequest) (*codexrpc.Opinion, int64, error) {
					f.mu.Lock()
					asked = append(asked, req)
					first := len(asked) == 1
					f.mu.Unlock()
					time.Sleep(time.Minute)
					finds := first == (tc.apart < 0) && !req.Again
					if finds || strings.Contains(req.Elsewhere, "leaks") {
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
				_, o, err := l.reviewOf(pr, now)
				if err != nil || approves(o) != !tc.shares {
					t.Fatal(o, err)
				}
				last := asked[len(asked)-1]
				if tc.shares && (last.Again != (tc.reviews == 3) || !strings.Contains(last.Elsewhere, "leaks") || strings.Contains(last.Elsewhere, "typo")) {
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
