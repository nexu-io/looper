package loop

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/ledger"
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
		f.trials = []Policy{{Dir: "try", Hash: "t", Share: 100}}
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
			if err := l.TakeBack(); err != nil {
				t.Fatal(err)
			}
			reviewed("", "", "try", "try", "")
		}
		if hash, err := l.lastPolicy(other); err != nil || hash != "p" {
			t.Fatal(hash, err)
		}
	})
}

// Adopting it changes nothing for those that have it. The rest follow with their next commit.
func TestPolicyAdopted(t *testing.T) {
	f := newFake(t)
	l := f.loop()
	if _, err := f.l.Add(pr, ledger.Fact{ID: "b", Kind: kindReviewAsked, Commit: "A@t@main"}); err != nil {
		t.Fatal(err)
	}
	f.trials = []Policy{{Dir: "try", Hash: "t", Share: 50}}
	before, err := l.covers(pr, "A", "main")
	if err != nil {
		t.Fatal(err)
	}
	l.Review.Policies = func() ([]Policy, error) { return []Policy{{Hash: "t"}}, nil }
	if after, err := l.covers(pr, "A", "main"); err != nil || after != before {
		t.Fatal(before, after, err)
	}
}

func TestDrawIsFairAndApart(t *testing.T) {
	f := newFake(t)
	l := f.loop()
	f.trials = []Policy{{Dir: "a", Hash: "a", Share: 50}, {Dir: "b", Hash: "b", Share: 25}}
	got := map[string]int{}
	for n := range 4000 {
		p, err := l.policy(ledger.Matter{Repo: "o/r", Number: n + 1})
		if err != nil {
			t.Fatal(err)
		}
		got[p.Dir]++
	}
	for dir, want := range map[string]int{"a": 2000, "b": 1000, "": 1000} {
		if got[dir] < want-150 || got[dir] > want+150 {
			t.Errorf("%q got %d of 4000, want about %d", dir, got[dir], want)
		}
	}
}
