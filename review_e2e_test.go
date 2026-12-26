package restatelooper_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

// headPR is a pull request whose current commit and state are whatever the function says.
type headPR func() (head, state string)

func (h headPR) FetchPRMetadata(_ context.Context, _, _ string, n int) (*ghclient.PRMetadata, error) {
	head, state := h()
	return &ghclient.PRMetadata{Number: n, State: state, HeadRefOID: head}, nil
}

func (headPR) FetchPRDiff(context.Context, string, string, int) (string, error) { return "", nil }

func TestE2EReviewsPayOncePerAttemptAndRemember(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var mu sync.Mutex
	var seen []codexrpc.ReviewRequest
	view, real, broken := "abc", "abc", true
	openReads := -1 // the pull request ends after this many reads; negative means never
	set := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	calls := func() int { mu.Lock(); defer mu.Unlock(); return len(seen) }
	// A file where the output directory should be, so writing the result always fails.
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := startRestateEnv(t, ctx, restateobj.Matter{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, LimitBucket: "b", Repository: emptyRepo,
		PullRequest: func(_ context.Context, _, _ string, n int) (*ghclient.PRView, error) {
			mu.Lock()
			defer mu.Unlock()
			return openPR(n, view), nil
		},
		// Asks for a review whenever something other than a review result happened.
		Decide: func(_ context.Context, in restateobj.View) (restateobj.Decision, int64, error) {
			if in.PullRequest == nil || in.Signals[len(in.Signals)-1].Event == "review_finished" {
				return restateobj.Decision{}, 1, nil
			}
			return restateobj.Decision{Steps: []restateobj.Step{{Action: "review", Instructions: "look at the lock"}}}, 1, nil
		},
		Reviewer: restateobj.Reviewer{
			Observer: headPR(func() (string, string) {
				mu.Lock()
				defer mu.Unlock()
				if openReads == 0 {
					return real, "closed"
				}
				openReads--
				return real, "open"
			}), PolicyHash: "p", Dir: notADir, Limit: &restateobj.AcquireReq{Tokens: 1, Capacity: 10, RefillPerHour: 1},
			Review: func(_ context.Context, req codexrpc.ReviewRequest) (*codexrpc.ReviewReport, error) {
				mu.Lock()
				defer mu.Unlock()
				seen = append(seen, req)
				if broken {
					return nil, errors.New("model unavailable")
				}
				return &codexrpc.ReviewReport{Opinion: codexrpc.Opinion{Verdict: "approve_advisory", Summary: "fine", Enough: true}}, nil
			},
		},
	})
	defer env.stop()
	c := client{t, ctx, env.ingress, "Matter/o%2Fr%237"}
	// ask causes one decision and returns the state after the review result was read.
	n := 0
	ask := func(result string) restateobj.MatterState {
		t.Helper()
		n++
		turn := c.state().Turn
		c.send(restateobj.Signal{DeliveryID: fmt.Sprint("ask", n), Event: "issue_comment"})
		st := c.waitFor(result, func(st restateobj.MatterState) bool {
			if st.Turn < turn+2 {
				return false
			}
			last := st.Journal[len(st.Journal)-1].Signals
			return last[len(last)-1].Event == "review_finished"
		})
		last := st.Journal[len(st.Journal)-1].Signals
		if got := last[len(last)-1].Action; got != result {
			t.Fatalf("review %d ended as %q, want %q", n, got, result)
		}
		return st
	}

	st := ask("failed")
	if calls() != 1 || st.Review.Attempts["abc"] != 1 {
		t.Fatalf("one attempt made %d model calls and counted %v", calls(), st.Review.Attempts)
	}
	set(func() { broken = false })
	st = ask("reviewed") // although the file cannot be written
	if calls() != 2 || st.Review.LastSHA != "abc" || !st.Review.Last.Enough {
		t.Fatalf("%d calls, review %+v", calls(), st.Review)
	}

	// The same commit is not reviewed again.
	c.send(restateobj.Signal{DeliveryID: "again", Event: "issue_comment"})
	if got := outcomes(c.waitTurn(st.Turn + 1)); !strings.HasPrefix(got[0], "skipped") || calls() != 2 {
		t.Fatalf("outcomes %q, %d calls", got, calls())
	}

	// The decision saw a commit that is no longer the head: nothing is paid, and it may ask again.
	set(func() { view = "old"; real = "new" })
	if st = ask("stale"); calls() != 2 || st.Review.Asked != "" {
		t.Fatalf("%d calls, review %+v", calls(), st.Review)
	}
	// Back at the reviewed commit: the stale answer in between must not make it pay again.
	set(func() { view, real = "abc", "abc" })
	c.send(restateobj.Signal{DeliveryID: "back", Event: "issue_comment"})
	if got := outcomes(c.waitTurn(st.Turn + 1)); !strings.HasPrefix(got[0], "skipped") || calls() != 2 {
		t.Fatalf("outcomes %q, %d calls", got, calls())
	}
	set(func() { view, real = "new", "new" })
	ask("reviewed")
	mu.Lock()
	if last := seen[len(seen)-1]; last.HeadSHA != "new" || last.PreviousSHA != "abc" || !strings.Contains(last.Previous, "fine") || last.Instructions != "look at the lock" {
		t.Fatalf("the reviewer was given %+v", last)
	}
	view, real = "abc", "abc"
	mu.Unlock()

	// Back again after the newer commit got its own review: still paid for once.
	turn, before := c.state().Turn, calls()
	c.send(restateobj.Signal{DeliveryID: "back2", Event: "issue_comment"})
	if got := outcomes(c.waitTurn(turn + 1)); !strings.HasPrefix(got[0], "skipped") || calls() != before {
		t.Fatalf("outcomes %q, %d calls", got, calls()-before)
	}

	// It ended, at the same commit, while the review was reading it.
	set(func() { view, real, openReads = "late", "late", 1 })
	if ask("stale"); calls() != before {
		t.Fatal("paid for a review of an ended pull request")
	}
	set(func() { view, real, broken, openReads = "bad", "bad", true, -1 })

	// Three failures on one commit are the limit, however often it asks.
	ask("failed")
	ask("failed")
	ask("failed")
	before = calls()
	if ask("attempts_exhausted"); calls() != before {
		t.Fatal("a fourth attempt was paid for")
	}
}
