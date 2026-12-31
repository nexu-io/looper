package loop

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/ledger"
	"restate-looper/internal/review"
)

func TestPolicyOnTrial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		l, stop := f.run()
		defer stop()
		reviewed := func(want ...string) {
			t.Helper()
			pass(time.Hour)
			if !slices.Equal(f.read, want) {
				t.Fatalf("reviewed under %q, want %q", f.read, want)
			}
		}
		push := func(id, head string) {
			t.Helper()
			f.head = head
			f.add(l, pr, id, kindPushed, "")
		}
		// It began under the ordinary policy, so a trial of everything new leaves it alone.
		f.add(l, pr, "o", kindOpened, "")
		reviewed("")
		f.trials = []review.Policy{{Dir: "try", Hash: "t", Share: 100}}
		push("p1", "B")
		reviewed("", "")

		other := ledger.Matter{Repo: "o/r", Number: 8}
		f.add(l, other, "o", kindOpened, "")
		reviewed("", "", "try")
		// A smaller share is for new pull requests only.
		f.trials[0].Share = 1
		f.head = "C"
		f.add(l, other, "p1", kindPushed, "")
		reviewed("", "", "try", "try")

		// Stopped: only the one that had it is reviewed again, once, at the same commit.
		f.trials[0].Share = 0
		for range 2 {
			if err := l.Reviews.(*review.Reviews).TakeBack(t.Context(), l.Repos); err != nil {
				t.Fatal(err)
			}
			reviewed("", "", "try", "try", "")
		}
		if asked, err := l.Ledger.Facts(other, kindReviewAsked); err != nil || !strings.HasPrefix(asked[len(asked)-1].Commit, "C@p@") {
			t.Fatal(asked, err)
		}
	})
}

// Stopping a trial while the matter is being looked at, and while its review under the trial still runs.
func TestTrialStoppedMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.reading = 20 * time.Minute
		f.trials = []review.Policy{{Dir: "try", Hash: "t", Share: 100}}
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "o", kindOpened, "")
		pass(time.Minute) // the review under the trial is running
		f.trials[0].Share = 0
		f.judge = func(m ledger.Matter, _ int, _ string) (Judgment, error) {
			if m != pr {
				return Judgment{}, nil
			}
			time.Sleep(time.Minute)
			return askFor(""), nil // the look asks for the same review
		}
		f.add(l, pr, "c", "comment", "")
		time.Sleep(10 * time.Second) // it is thinking
		start := time.Now()
		if err := l.Reviews.(*review.Reviews).TakeBack(t.Context(), l.Repos); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) < 45*time.Second {
			t.Error("it did not wait for the look, which can ask in between")
		}
		pass(2 * time.Hour)
		if !slices.Equal(f.read, []string{"try", ""}) {
			t.Fatalf("reviewed under %q", f.read)
		}
		done, err := l.Ledger.Facts(pr, kindReview)
		if err != nil || len(done) != 1 || done[0].Commit != "A@p@"+f.base {
			t.Fatal(done, err)
		}
	})
}
