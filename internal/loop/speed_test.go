package loop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/ledger"
)

func clean() *codexrpc.Opinion {
	return &codexrpc.Opinion{Verdict: "approve_advisory", Enough: true, Decider: "looper"}
}

func after(path string) Step { s := ask(path); s.AfterReview = true; return s }

// approveAndMerge decides once, before the review has ended.
func approveAndMerge(_ ledger.Matter, n int, _ string) (Judgment, error) {
	time.Sleep(10 * time.Second)
	if n > 1 {
		return Judgment{}, nil
	}
	return Judgment{Steps: []Step{after("approve"), after("merge")}}, nil
}

func (f *fake) did() []string { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.acted) }

func (f *fake) reviewing() int { f.mu.Lock(); defer f.mu.Unlock(); return f.readers }

func (f *fake) push(l *Loop, head string) {
	f.t.Helper()
	f.mu.Lock()
	f.head = head
	f.mu.Unlock()
	if _, err := f.l.Add(pr, ledger.Fact{ID: "push-" + head, Kind: kindPushed, By: "ann", At: time.Now(), Commit: head}); err != nil {
		f.t.Fatal(err)
	}
	if err := l.Wake(pr); err != nil {
		f.t.Fatal(err)
	}
}

// Nothing but the review itself stands between new code and its merge.
func TestJudgingAndReviewingHappenTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.reading, f.review, f.judge = 30*time.Second, func() (*codexrpc.Opinion, error) { return clean(), nil }, approveAndMerge
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "opened", kindOpened, "a change")
		pass(32 * time.Second)
		if len(f.did()) != 0 {
			t.Fatal("did not wait for the review", f.did())
		}
		pass(2 * time.Second)
		if got := f.did(); !slices.Equal(got, []string{"approve@A", "merge@A"}) || f.reviews() != 1 {
			t.Fatal(got, f.reviews(), f.kinds(pr))
		}
	})
}

func TestADecisionMadeEarlyNeedsACleanReview(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*codexrpc.Opinion)
		during func(*fake, *Loop)
	}{
		"finding":     {change: func(o *codexrpc.Opinion) { o.Findings = []codexrpc.ReviewFinding{{Title: "x"}} }},
		"human":       {change: func(o *codexrpc.Opinion) { o.Decider = "human" }},
		"not enough":  {change: func(o *codexrpc.Opinion) { o.Enough = false }},
		"not approve": {change: func(o *codexrpc.Opinion) { o.Verdict = "comment" }},
		"a failed check nobody waits for": {during: func(f *fake, l *Loop) {
			if _, err := f.l.Add(pr, ledger.Fact{ID: "ci", Kind: "ci-failed", At: time.Now(), Commit: "A"}); err != nil {
				f.t.Fatal(err)
			}
		}},
		"a comment not reported yet": {during: func(f *fake, _ *Loop) { f.mu.Lock(); defer f.mu.Unlock(); f.updated = time.Now() }},
		"a comment":                  {during: func(f *fake, l *Loop) { f.add(l, pr, "c", "comment", "wait, do not merge") }},
		"a comment at the last moment": {during: func(f *fake, l *Loop) {
			time.Sleep(14*time.Second + 999*time.Millisecond)
			f.add(l, pr, "c", "comment", "wait, do not merge")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.reading, f.judge = 30*time.Second, approveAndMerge
				f.review = func() (*codexrpc.Opinion, error) {
					o := clean()
					if c.change != nil {
						c.change(o)
					}
					return o, nil
				}
				l, stop := f.run()
				defer stop()
				f.add(l, pr, "opened", kindOpened, "a change")
				pass(18 * time.Second)
				if c.during != nil {
					c.during(f, l)
				}
				pass(10 * time.Minute)
				p := f.prompts(pr)
				if len(f.did()) != 0 || len(p) < 2 || !strings.Contains(p[len(p)-1], "not-done by looper") {
					t.Fatal(f.did(), len(p), f.kinds(pr))
				}
				if n := f.count(pr, kindNotDone); n != 2 {
					t.Fatal("steps without an outcome", n, f.kinds(pr))
				}
			})
		})
	}
}

func TestOnlyTheNewestCodeIsReviewed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.reading, f.review = time.Minute, func() (*codexrpc.Opinion, error) { return clean(), nil }
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "opened", kindOpened, "a change")
		pass(3 * time.Hour)

		// One push after a long time is looked at right away.
		start := f.reviews()
		f.push(l, "B")
		pass(4 * time.Second)
		if f.reviews() != start+1 {
			t.Fatal("waited for nothing", f.kinds(pr))
		}
		// More pushes soon after stop that, and are looked at once they end.
		for _, head := range []string{"C", "D", "E"} {
			pass(10 * time.Second)
			f.push(l, head)
		}
		pass(19 * time.Second)
		if f.reviews() != start+1 || f.reviewing() != 0 {
			t.Fatal("did not wait or did not stop", f.reviews(), f.reviewing(), f.kinds(pr))
		}
		pass(5 * time.Minute)
		if f.reviews() != start+2 || f.most != 1 || f.count(pr, kindReview) != 2 || f.count(pr, kindReviewFailed) != 1 {
			t.Fatal(f.reviews(), f.most, f.kinds(pr))
		}
	})
}

// Between approving and merging Looper can be interrupted, by a restart or by GitHub, and somebody can object.
func TestAnObjectionBetweenApprovingAndMerging(t *testing.T) {
	for name, restart := range map[string]bool{"restart": true, "GitHub is down": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.review, f.judge = func() (*codexrpc.Opinion, error) { return clean(), nil }, approveAndMerge
				write := f.l.Write
				var l *Loop
				var stop func()
				f.l.Write = func(path string, raw []byte) error {
					err := write(path, raw)
					if strings.Contains(path, "_did-github_") {
						if restart {
							go stop()
							time.Sleep(time.Second)
						} else {
							f.setDown(true)
						}
					}
					return err
				}
				l, stop = f.run()
				f.add(l, pr, "opened", kindOpened, "a change")
				pass(15 * time.Second)
				f.l.Write = write
				if restart {
					l.Wait()
					time.Sleep(5 * time.Minute)
					f.mu.Lock()
					f.updated = time.Now() // said, but not reported yet
					f.mu.Unlock()
					_, stop = f.run()
				} else {
					f.add(l, pr, "c", "comment", "wait, do not merge")
					f.setDown(false)
				}
				pass(30 * time.Minute)
				stop()
				if got := f.did(); !slices.Equal(got, []string{"approve@A"}) {
					t.Fatal(got, f.kinds(pr))
				}
			})
		})
	}
}

func TestPushesReportedInTheWrongOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		f.reading, f.review = time.Minute, func() (*codexrpc.Opinion, error) { return clean(), nil }
		l, stop := f.run()
		defer stop()
		before := time.Now()
		pass(time.Second)
		f.push(l, "C")
		pass(5 * time.Second)
		if _, err := f.l.Add(pr, ledger.Fact{ID: "late", Kind: kindPushed, At: before, Commit: "B"}); err != nil {
			t.Fatal(err)
		}
		if err := l.Wake(pr); err != nil {
			t.Fatal(err)
		}
		pass(5 * time.Minute)
		if f.reviews() != 1 || f.count(pr, kindReview) != 1 {
			t.Fatal(f.reviews(), f.kinds(pr))
		}
	})
}

// Pushing all the time puts the review off, but not forever.
func TestPushingAllTheTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		quietRepo(f)
		l, stop := f.run()
		defer stop()
		for i := range 20 {
			f.push(l, fmt.Sprint("h", i))
			pass(15 * time.Second)
		}
		if n := f.reviews(); n < 3 || n > 5 {
			t.Fatal(n, f.kinds(pr))
		}
	})
}

func TestADraftIsReviewedOnceItIsReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(t)
		f.draft = true
		quietRepo(f)
		l, stop := f.run()
		defer stop()
		f.add(l, pr, "opened", kindOpened, "a change")
		pass(time.Minute)
		if f.reviews() != 0 {
			t.Fatal("reviewed a draft")
		}
		f.mu.Lock()
		f.draft = false
		f.mu.Unlock()
		f.add(l, pr, "ready", kindReady, "")
		pass(time.Minute)
		if f.reviews() != 1 {
			t.Fatal(f.reviews(), f.kinds(pr))
		}
	})
}

// Like TestPowerCutAnywhere, for steps that wait for a review.
func TestPowerCutWhileWaitingForAReview(t *testing.T) {
	for at := 1; ; at++ {
		finished := false
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.reading, f.review = 30*time.Second, func() (*codexrpc.Opinion, error) { return clean(), nil }
				f.judge = func(ledger.Matter, int, string) (Judgment, error) {
					var j Judgment
					for _, path := range []string{"approve", "merge"} {
						if !slices.Contains(f.did(), path+"@A") {
							s := ask(path)
							s.AfterReview = f.count(pr, kindReview) == 0
							j.Steps = append(j.Steps, s)
						}
					}
					return j, nil
				}
				f.add(nil, pr, "opened", kindOpened, "a change")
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
				if got := f.did(); !slices.Equal(got, []string{"approve@A", "merge@A"}) {
					t.Errorf("%v %v", got, f.kinds(pr))
				}
				if f.count(pr, kindReview) != 1 || f.reviews() > 2 || f.count(pr, kindJudgment) > 5 {
					t.Errorf("paid %d, %v", f.reviews(), f.kinds(pr))
				}
			})
		})
		if finished || t.Failed() {
			t.Logf("%d places to cut", at-1)
			return
		}
	}
}
