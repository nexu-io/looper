package loop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/ledger"
	"restate-looper/internal/patrol"
)

// A patrol rides on a look at the repository. It leaves notes that are read at once, says nothing twice
// within four hours, and does not run if nothing was concluded since.
func TestPatrol(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		l, stop := f.run()
		defer stop()
		var lists []string
		var during func()
		notes, fails := []patrol.Note{{To: []int{8, 7, 99, 7}, Text: "both wait for the same person"}, {To: []int{99}, Text: "nobody there"}}, error(nil)
		ask := func(_ context.Context, _ ledger.Matter, list string) ([]patrol.Note, int64, error) {
			lists = append(lists, list)
			if during != nil {
				during()
			}
			return notes, 5, fails
		}
		l.After = append(l.After, patrol.Patrol{Ledger: f.l, Pay: l.Pay, Wake: l.Wake, Ask: ask}.After)
		other := ledger.Matter{Repo: "o/r", Number: 8}
		look := func(id string) { f.add(l, home, id, "push", "a push"); pass(time.Minute) }

		f.add(l, pr, "c1", "comment", "hello")
		pass(time.Minute)
		look("p1")
		if len(lists) != 0 {
			t.Fatal("one matter alone shares nothing")
		}
		f.add(l, other, "c2", "comment", "hello")
		pass(time.Minute)
		before := f.judgments()
		look("p2")
		if len(lists) != 1 || !strings.Contains(lists[0], "#7 ") || !strings.Contains(lists[0], "#8 ") {
			t.Fatalf("%d lists: %q", len(lists), lists)
		}
		if f.count(pr, kindNote) != 1 || f.count(other, kindNote) != 1 || f.count(ledger.Matter{Repo: "o/r", Number: 99}, kindNote) != 0 || f.count(home, patrol.Kind) != 1 {
			t.Fatal(f.kinds(pr), f.kinds(other), f.kinds(home))
		}
		pass(time.Minute)
		if n := f.judgments() - before; n != 3 {
			t.Fatalf("%d judgments, not one of the repository and one for each note", n)
		}
		for _, m := range []ledger.Matter{pr, other} {
			if p := f.prompts(m); !strings.Contains(p[len(p)-1], "both wait for the same person") {
				t.Fatal("whoever the note is for does not read it")
			}
		}
		look("p3")
		if len(lists) != 1 {
			t.Fatal("too soon")
		}
		pass(patrol.Every)
		fails = errors.New("no answer")
		look("p4")
		fails = nil
		look("p5") // a failed one is made up for
		if len(lists) != 3 || !strings.Contains(lists[2], "at #7, #8: both wait for the same person") {
			t.Fatalf("%d lists, or it does not know what it said: %q", len(lists), lists[len(lists)-1])
		}
		pass(patrol.Every)
		notes = nil
		look("p6") // reads what became of its notes, and has nothing to add
		pass(patrol.Every)
		look("p7")
		if len(lists) != 4 {
			t.Fatalf("%d lists: nothing was concluded since", len(lists))
		}

		f.add(l, pr, "c4", "comment", "more")
		pass(time.Minute)
		during = func() { f.add(l, other, "c5", "comment", "more"); time.Sleep(time.Minute) }
		look("p8")
		pass(time.Minute)
		during = nil
		pass(patrol.Every)
		look("p9")
		if len(lists) != 6 {
			t.Fatalf("%d lists: what was concluded during a patrol is news for the next", len(lists))
		}
	})
}

// The last call of the hour belongs to the look at the repository, not to a patrol, also one that fails.
func TestAPatrolTakesNoCallFromTheLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		l, stop := f.run()
		defer stop()
		l.CallsPerHour = 3
		ask := func(context.Context, ledger.Matter, string) ([]patrol.Note, int64, error) {
			return nil, 0, errors.New("no policy")
		}
		l.After = append(l.After, patrol.Patrol{Ledger: f.l, Pay: l.Pay, Wake: l.Wake, Ask: ask}.After)
		f.add(l, pr, "c1", "comment", "hello")
		f.add(l, ledger.Matter{Repo: "o/r", Number: 8}, "c2", "comment", "hello")
		pass(time.Minute)
		f.add(l, home, "p1", "push", "a push")
		pass(time.Minute)
		if n := len(f.prompts(home)); n != 1 {
			t.Fatalf("%d looks at the repository", n)
		}
	})
}
