package restatelooper_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

func TestE2EStewardBatchesBoundsAndRemembers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var mu sync.Mutex
	var asked []restateobj.DecideInput
	down, failedCalls := false, 0
	steward := &restateobj.Steward{
		Dir:   t.TempDir(),
		Batch: time.Second,
		Retry: 2 * time.Second,
		Snapshot: func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
			return &ghclient.RepoSnapshot{OpenIssues: []ghclient.IssueSummary{{Number: 5}}, OpenPRs: []ghclient.PRState{{Number: 7, HeadSHA: "abc"}}}, nil
		},
		Decide: func(_ context.Context, in restateobj.DecideInput) (restateobj.Decision, int64, error) {
			mu.Lock()
			defer mu.Unlock()
			if down {
				failedCalls++
				return restateobj.Decision{}, 0, errors.New("model unavailable")
			}
			asked = append(asked, in)
			return restateobj.Decision{Memory: "waiting for ann", NextCheckMinutes: 60, Steps: []restateobj.Step{
				{Action: "reply", Number: 5}, {Action: "close", Number: 99}, {Action: "review_pr", Number: 5}, {Action: "review_pr", Number: 7},
			}}, 1, nil
		},
	}
	ledger := approvingLedger(t)
	ingress, stop := startRestateTestEnv(t, ctx, requireRestateServerBin(t), ledger, restateobj.NewRateLimiter(), steward)
	defer stop()
	base := ingress + "/Steward/nexu-io%2Flooper/"
	send := func(id string) { mustPostJSON(t, ctx, base+"OnEvent", id, restateobj.Signal{DeliveryID: id}, nil) }
	state := func() (st restateobj.StewardState) { mustPostJSON(t, ctx, base+"GetState", "", nil, &st); return }
	waitTurn := func(n int) restateobj.StewardState {
		for ctx.Err() == nil {
			if st := state(); st.Turn >= n {
				return st
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("turn %d never happened", n)
		return restateobj.StewardState{}
	}

	send("a")
	send("b")
	send("a")         // redelivered
	st := waitTurn(2) // the review result comes back and causes a second decision
	if len(asked) != 2 || len(asked[0].Signals) != 2 || asked[1].Signals[0].Event != "review_finished" || asked[1].Signals[0].Number != 7 {
		t.Fatalf("expected one decision over two signals, got %+v", asked)
	}
	steps := st.Journal[0].Decision.Steps
	if steps[0].Outcome != "proposed" || steps[1].Outcome != "rejected: not an open item" || steps[2].Outcome != "rejected: not a pull request" || steps[3].Outcome != "started" {
		t.Fatalf("boundaries not applied: %+v", steps)
	}

	mu.Lock()
	down = true
	mu.Unlock()
	send("c")
	if st = waitTurn(3); len(st.Pending) != 1 || len(st.Journal) != 2 {
		t.Fatalf("a failed decision must keep its signals: %+v", st)
	}
	mu.Lock()
	calls := failedCalls
	down = false
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("one counted decision made %d model calls", calls)
	}
	send("d")
	st = waitTurn(4)
	mu.Lock()
	defer mu.Unlock()
	last := asked[len(asked)-1]
	if len(last.Signals) != 2 || last.Memory != "waiting for ann" || len(last.Recent) != 2 || len(st.Pending) != 0 {
		t.Fatalf("expected both kept signals plus memory and history: %+v", last)
	}
}

func TestE2EStewardLateResultForOldCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var mu sync.Mutex
	head := "abc"
	steward := &restateobj.Steward{
		Dir: t.TempDir(), Batch: 200 * time.Millisecond,
		Snapshot: func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
			mu.Lock()
			defer mu.Unlock()
			return &ghclient.RepoSnapshot{OpenPRs: []ghclient.PRState{{Number: 7, HeadSHA: head}}}, nil
		},
		Decide: func(context.Context, restateobj.DecideInput) (restateobj.Decision, int64, error) {
			return restateobj.Decision{Steps: []restateobj.Step{{Action: "review_pr", Number: 7}}}, 1, nil
		},
	}
	ledger := approvingLedger(t)
	ingress, stop := startRestateTestEnv(t, ctx, requireRestateServerBin(t), ledger, restateobj.NewRateLimiter(), steward)
	defer stop()
	base := ingress + "/Steward/nexu-io%2Flooper/"
	state := func() (st restateobj.StewardState) { mustPostJSON(t, ctx, base+"GetState", "", nil, &st); return }
	send := func(sig restateobj.Signal) { mustPostJSON(t, ctx, base+"OnEvent", sig.DeliveryID, sig, nil) }
	waitTurn := func(n int) restateobj.StewardState {
		for ctx.Err() == nil {
			if st := state(); st.Turn >= n {
				return st
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("turn %d never happened", n)
		return restateobj.StewardState{}
	}
	// Reviewing "abc" is done once and finished: not retryable.
	send(restateobj.Signal{DeliveryID: "push", Event: "pull_request"})
	if st := waitTurn(2); st.Reviews[7] != "abc@" {
		t.Fatalf("review of abc not recorded: %v", st.Reviews)
	}
	send(restateobj.Signal{DeliveryID: "late", Event: "review_finished", Action: "failed", Number: 7, HeadSHA: "old"})
	st := waitTurn(3)
	if got := st.Journal[len(st.Journal)-1].Decision.Steps[0].Outcome; st.Reviews[7] != "abc@" || got != "skipped: this commit was already sent for review" {
		t.Fatalf("late result for an old commit reopened the new one: reviews=%v outcome=%q", st.Reviews, got)
	}
	// The steward saw "moved" but the PR is really at "abc": the ledger must refuse, and allow another try.
	mu.Lock()
	head = "moved"
	mu.Unlock()
	send(restateobj.Signal{DeliveryID: "push2", Event: "pull_request"})
	for ctx.Err() == nil {
		for _, r := range state().Journal {
			for _, sig := range r.Signals {
				if sig.Action == "stale" && sig.HeadSHA == "moved" {
					return
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("a review for a commit that is no longer the head was not reported as stale")
}

func TestE2EStewardStopsForRemovedRepo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var managed atomic.Bool
	var decisions atomic.Int32
	steward := &restateobj.Steward{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Retry: 50 * time.Millisecond,
		Manages: func(string) bool { return managed.Load() },
		Snapshot: func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
			return &ghclient.RepoSnapshot{}, nil
		},
		// A failed decision schedules the next one after Retry, so timers fire quickly here.
		Decide: func(context.Context, restateobj.DecideInput) (restateobj.Decision, int64, error) {
			decisions.Add(1)
			return restateobj.Decision{}, 0, errors.New("not now")
		},
	}
	managed.Store(true)
	ingress, stop := startRestateTestEnv(t, ctx, requireRestateServerBin(t), approvingLedger(t), restateobj.NewRateLimiter(), steward)
	defer stop()
	send := func(id string) {
		mustPostJSON(t, ctx, ingress+"/Steward/o%2Fr/OnEvent", id, restateobj.Signal{DeliveryID: id, Event: "issues"}, nil)
	}
	waitPast := func(n int32) {
		for decisions.Load() <= n {
			if ctx.Err() != nil {
				t.Fatalf("still at %d decisions", decisions.Load())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	send("1")
	waitPast(2)
	managed.Store(false)
	time.Sleep(500 * time.Millisecond) // let a decision already under way finish
	before := decisions.Load()
	time.Sleep(time.Second)
	if got := decisions.Load(); got != before {
		t.Fatalf("a removed repository kept deciding: %d -> %d", before, got)
	}
	managed.Store(true)
	send("2")
	waitPast(before)
}

func TestE2EStewardActsInPublic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var mu sync.Mutex
	var acted []string
	var fail, off, offMidway atomic.Bool
	steward := &restateobj.Steward{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Login: "bot[bot]",
		CanAct: func(repo string) bool { return repo == "o/r" && !off.Load() },
		Snapshot: func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
			return &ghclient.RepoSnapshot{OpenIssues: []ghclient.IssueSummary{{Number: 5}}}, nil
		},
		Decide: func(_ context.Context, in restateobj.DecideInput) (restateobj.Decision, int64, error) {
			off.Store(offMidway.Load())
			return restateobj.Decision{Steps: []restateobj.Step{
				{Action: "reply", Number: 5}, {Action: "label", Number: 5}, {Action: "close", Number: 5}, {Action: "reply", Number: 99}, {Action: "reply"},
			}}, 1, nil
		},
		Act: func(_ context.Context, owner, repo, key string, step restateobj.Step) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			acted = append(acted, owner+"/"+repo+" "+key)
			if fail.Load() {
				return "", errors.New("github is down")
			}
			return "done", nil
		},
	}
	ingress, stop := startRestateTestEnv(t, ctx, requireRestateServerBin(t), approvingLedger(t), restateobj.NewRateLimiter(), steward)
	defer stop()
	outcomes := func(repo, id string, turn int) (out []string) {
		base := ingress + "/Steward/o%2F" + repo + "/"
		mustPostJSON(t, ctx, base+"OnEvent", id, restateobj.Signal{DeliveryID: id}, nil)
		for ctx.Err() == nil {
			var st restateobj.StewardState
			mustPostJSON(t, ctx, base+"GetState", "", nil, &st)
			if st.Turn >= turn {
				for _, s := range st.Journal[len(st.Journal)-1].Decision.Steps {
					out = append(out, s.Outcome)
				}
				return out
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("no decision")
		return nil
	}
	want := []string{"done", "done", "proposed", "rejected: not an open item", "proposed"}
	if got := outcomes("r", "1", 1); !slices.Equal(got, want) {
		t.Fatalf("outcomes %q", got)
	}
	if got := outcomes("other", "2", 1); got[0] != "proposed" || got[1] != "proposed" {
		t.Fatalf("acted in a repository that did not allow it: %q", got)
	}
	mu.Lock()
	if !slices.Equal(acted, []string{"o/r 0-5-reply", "o/r 0-5-label"}) {
		t.Fatalf("acted %q", acted)
	}
	mu.Unlock()
	fail.Store(true)
	if got := outcomes("r", "3", 2); !strings.HasPrefix(got[0], "failed: ") {
		t.Fatalf("a failed action must be visible to the model: %q", got)
	}
	fail.Store(false)
	offMidway.Store(true)
	if got := outcomes("r", "4", 3); !strings.HasPrefix(got[0], "not done: ") {
		t.Fatalf("acted after permission was withdrawn: %q", got)
	}
	offMidway.Store(false)
	off.Store(false)
	for turn := 4; turn <= 16; turn++ {
		outcomes("r", fmt.Sprint("n", turn), turn)
	}
	if got := outcomes("r", "last", 17); !strings.HasPrefix(got[0], "not done: daily limit") {
		t.Fatalf("no daily limit: %q", got)
	}
}

// approvingLedger reviews a PR whose head is always "abc" and approves it.
func approvingLedger(t *testing.T) *restateobj.ItemLedger {
	return restateobj.NewItemLedger(restateobj.ItemLedgerConfig{
		Observer: plainPR{}, PolicyHash: "p", ShadowDir: t.TempDir(), RateLimitBucket: "b",
		RateLimitRequest: restateobj.AcquireReq{Tokens: 1, Capacity: 10, RefillPerHour: 1},
		ReviewFn: func(context.Context, restateobj.ReviewInput) (*restateobj.ReviewSummary, error) {
			return &restateobj.ReviewSummary{Verdict: "approve_advisory", Summary: "fine"}, nil
		},
	})
}
