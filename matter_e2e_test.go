package restatelooper_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

func openPR(number int, head string) *ghclient.PRView {
	return &ghclient.PRView{PRState: ghclient.PRState{Number: number, Title: fmt.Sprint("PR ", number), HeadSHA: head, Base: "main"}, State: "open"}
}

func emptyRepo(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
	return &ghclient.RepoSnapshot{}, nil
}

func TestE2ERepositoryBatchesBoundsAndRemembers(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var mu sync.Mutex
	var asked, pulls []restateobj.View
	down, failedCalls := false, 0
	env := startRestateEnv(t, ctx, restateobj.Matter{
		Dir: t.TempDir(), Batch: time.Second, Retry: 2 * time.Second,
		CanAct: func(string) bool { return false },
		Repository: func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
			return &ghclient.RepoSnapshot{OpenIssues: []ghclient.IssueSummary{{Number: 5}}, OpenPRs: []ghclient.PRState{{Number: 7, HeadSHA: "abc"}}}, nil
		},
		PullRequest: func(_ context.Context, _, _ string, n int) (*ghclient.PRView, error) { return openPR(n, "abc"), nil },
		Decide: func(_ context.Context, in restateobj.View) (restateobj.Decision, int64, error) {
			mu.Lock()
			defer mu.Unlock()
			if in.PullRequest != nil {
				pulls = append(pulls, in)
				return restateobj.Decision{}, 1, nil
			}
			if down {
				failedCalls++
				return restateobj.Decision{}, 0, errors.New("model unavailable")
			}
			asked = append(asked, in)
			return restateobj.Decision{Memory: "waiting for ann", Focus: "finish the release", NextCheckMinutes: 60, Steps: []restateobj.Step{
				{Action: "reply", Number: 5}, {Action: "close", Number: 99}, {Action: "follow", Number: 5},
				{Action: "reply", Number: 7}, {Action: "follow", Number: 7, Instructions: "ann depends on this"},
			}}, 1, nil
		},
	})
	defer env.stop()
	repo := client{t, ctx, env.ingress, "Steward/nexu-io%2Flooper"}
	pull := client{t, ctx, env.ingress, "Matter/nexu-io%2Flooper%237"}
	send := func(id string) { repo.send(restateobj.Signal{DeliveryID: id, Event: "issues"}) }

	send("a")
	send("b")
	send("a") // redelivered
	st := repo.waitTurn(1)
	want := []string{"proposed", "rejected: not an open item", "rejected: not a pull request", "rejected: pull requests handle their own steps; use follow", "started"}
	if got := outcomes(st); len(asked[0].Signals) != 2 || !slices.Equal(got, want) {
		t.Fatalf("%d signals, outcomes %q", len(asked[0].Signals), got)
	}

	// The pull request hears the note and reads the brief; the repository only records its answer.
	pull.waitTurn(1)
	st = repo.waitFor("the pull request's latest state", func(st restateobj.MatterState) bool { return len(st.Followed) == 1 })
	mu.Lock()
	if v := pulls[0]; v.Signals[0].Text != "ann depends on this" || v.Brief.Focus != "finish the release" || v.Brief.Turn != 1 {
		t.Fatalf("the pull request saw %+v, brief %+v", v.Signals, v.Brief)
	}
	if len(st.Pending) != 0 || st.Turn != 1 {
		t.Fatalf("routine progress woke the repository: %+v", st)
	}
	down = true
	mu.Unlock()

	send("c")
	if st = repo.waitTurn(2); len(st.Pending) != 1 || len(st.Journal) != 1 {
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
	st = repo.waitTurn(3)
	mu.Lock()
	defer mu.Unlock()
	last := asked[len(asked)-1]
	if len(last.Signals) != 2 || last.Memory != "waiting for ann" || len(last.Recent) != 1 || len(last.Followed) != 1 || len(st.Pending) != 0 {
		t.Fatalf("expected both kept signals plus memory and history: %+v", last)
	}
}

func TestE2EPullRequestWaitsReportsAndEnds(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var mu sync.Mutex
	pr := openPR(7, "abc")
	pr.Neighbours = []ghclient.PRNeighbour{{Number: 8, OnTopOfThis: true}, {Number: 9}}
	var next restateobj.Decision
	var repoViews []restateobj.View
	pullCalls := 0
	set := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	env := startRestateEnv(t, ctx, restateobj.Matter{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Repository: emptyRepo,
		PullRequest: func(context.Context, string, string, int) (*ghclient.PRView, error) {
			mu.Lock()
			defer mu.Unlock()
			v := *pr
			return &v, nil
		},
		Decide: func(_ context.Context, in restateobj.View) (restateobj.Decision, int64, error) {
			mu.Lock()
			defer mu.Unlock()
			if in.PullRequest == nil {
				repoViews = append(repoViews, in)
				return restateobj.Decision{}, 1, nil
			}
			pullCalls++
			return next, 1, nil
		},
	})
	defer env.stop()
	repo := client{t, ctx, env.ingress, "Steward/o%2Fr"}
	pull := client{t, ctx, env.ingress, "Matter/o%2Fr%237"}

	set(func() {
		next = restateobj.Decision{Assessment: "waiting for CI", WaitingFor: []string{"ci_passed"}}
	})
	pull.send(restateobj.Signal{DeliveryID: "open", Event: "pull_request"})
	pull.waitTurn(1)
	pull.send(restateobj.Signal{DeliveryID: "run", Event: "check_run", Kind: "ci_progress"})
	pull.send(restateobj.Signal{DeliveryID: "red", Event: "check_run", Kind: "ci_failed"})
	time.Sleep(time.Second)
	if st := pull.state(); st.Turn != 1 || len(st.Pending) != 2 {
		t.Fatalf("CI it does not wait for must be kept without waking it: %+v", st)
	}
	set(func() {
		next = restateobj.Decision{Assessment: "needs an order", Report: &restateobj.Report{DecisionWanted: "merge 7 or 9 first?"}}
	})
	pull.send(restateobj.Signal{DeliveryID: "green", Event: "check_suite", Kind: "ci_passed"})
	if st := pull.waitTurn(2); len(st.Journal[1].Signals) != 3 {
		t.Fatalf("kept signals were lost: %+v", st.Journal[1].Signals)
	}
	repo.waitTurn(1)
	mu.Lock()
	if v := repoViews[0]; len(v.Signals) != 1 || v.Signals[0].Event != "pull_request_report" || !strings.Contains(v.Signals[0].Text, "merge 7 or 9 first?") || v.Followed[7].Assessment != "needs an order" {
		t.Fatalf("the repository saw %+v, following %+v", v.Signals, v.Followed)
	}
	pr.State = "merged"
	calls := pullCalls
	mu.Unlock()

	pull.send(restateobj.Signal{DeliveryID: "merge", Event: "pull_request", Action: "closed"})
	st := repo.waitTurn(2)
	mu.Lock()
	sig := repoViews[1].Signals[0]
	if pullCalls != calls || len(st.Followed) != 0 || sig.Event != "pull_request_ended" || !strings.Contains(sig.Text, "merged. #8 is built on its branch. Last assessment: needs an order") {
		t.Fatalf("%d model calls for the ending, following %+v, signal %+v", pullCalls-calls, st.Followed, sig)
	}
	mu.Unlock()

	// Someone still talks there: the repository hears it, and the ending is not told twice.
	pull.send(restateobj.Signal{DeliveryID: "late-ci", Event: "check_suite", Kind: "ci_passed"})
	pull.send(restateobj.Signal{DeliveryID: "talk", Event: "issue_comment", Text: "this broke my build"})
	repo.waitTurn(3)
	mu.Lock()
	if got := repoViews[2].Signals; pullCalls != calls || len(got) != 1 || got[0].Text != "this broke my build" {
		t.Fatalf("%d model calls after the end, the repository saw %+v", pullCalls-calls, got)
	}
	mu.Unlock()

	// Reopened: it is followed again, and can end again.
	set(func() { pr.State = "open"; next = restateobj.Decision{Assessment: "back"} })
	pull.send(restateobj.Signal{DeliveryID: "reopen", Event: "pull_request", Action: "reopened"})
	repo.waitFor("the reopened pull request", func(st restateobj.MatterState) bool { return st.Followed[7].Assessment == "back" })
	set(func() { pr.State = "closed" })
	pull.send(restateobj.Signal{DeliveryID: "close", Event: "pull_request", Action: "closed"})
	repo.waitTurn(4)
}

func TestE2ERepositoryStopsWhenRemoved(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var managed atomic.Bool
	var decisions atomic.Int32
	managed.Store(true)
	env := startRestateEnv(t, ctx, restateobj.Matter{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Retry: 50 * time.Millisecond, Repository: emptyRepo,
		Manages: func(string) bool { return managed.Load() },
		// A failed decision schedules the next one after Retry, so timers fire quickly here.
		Decide: func(context.Context, restateobj.View) (restateobj.Decision, int64, error) {
			decisions.Add(1)
			return restateobj.Decision{}, 0, errors.New("not now")
		},
	})
	defer env.stop()
	c := client{t, ctx, env.ingress, "Steward/o%2Fr"}
	waitPast := func(n int32) {
		for decisions.Load() <= n {
			if ctx.Err() != nil {
				t.Fatalf("still at %d decisions", decisions.Load())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	c.send(restateobj.Signal{DeliveryID: "1", Event: "issues"})
	waitPast(2)
	managed.Store(false)
	time.Sleep(500 * time.Millisecond) // let a decision already under way finish
	before := decisions.Load()
	time.Sleep(time.Second)
	if got := decisions.Load(); got != before {
		t.Fatalf("a removed repository kept deciding: %d -> %d", before, got)
	}
	managed.Store(true)
	c.send(restateobj.Signal{DeliveryID: "2", Event: "issues"})
	waitPast(before)
}

func TestE2EActsInPublic(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var mu sync.Mutex
	var acted []string
	var fail, off, offMidway atomic.Bool
	env := startRestateEnv(t, ctx, restateobj.Matter{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Login: "bot[bot]",
		CanAct: func(repo string) bool { return repo == "o/r" && !off.Load() },
		Repository: func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
			return &ghclient.RepoSnapshot{OpenIssues: []ghclient.IssueSummary{{Number: 5}}}, nil
		},
		PullRequest: func(_ context.Context, _, _ string, n int) (*ghclient.PRView, error) { return openPR(n, "abc"), nil },
		Decide: func(_ context.Context, in restateobj.View) (restateobj.Decision, int64, error) {
			off.Store(offMidway.Load())
			if in.PullRequest != nil { // it names another item, but only its own can be meant
				return restateobj.Decision{Steps: []restateobj.Step{{Action: "reply", Number: 99}, {Action: "label"}, {Action: "fix"}}}, 1, nil
			}
			return restateobj.Decision{Steps: []restateobj.Step{
				{Action: "reply", Number: 5}, {Action: "label", Number: 5}, {Action: "close", Number: 5}, {Action: "reply", Number: 99}, {Action: "reply"},
			}}, 1, nil
		},
		Act: func(_ context.Context, owner, repo, key string, step restateobj.Step) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			acted = append(acted, fmt.Sprintf("%s/%s#%d %s", owner, repo, step.Number, key))
			if fail.Load() {
				return "", errors.New("github is down")
			}
			return "done", nil
		},
	})
	defer env.stop()
	run := func(object, id string, turn int) []string {
		c := client{t, ctx, env.ingress, object}
		c.send(restateobj.Signal{DeliveryID: id})
		return outcomes(c.waitTurn(turn))
	}
	const repo, pull = "Steward/o%2Fr", "Matter/o%2Fr%237"
	want := []string{"done", "done", "proposed", "rejected: not an open item", "proposed"}
	if got := run(repo, "1", 1); !slices.Equal(got, want) {
		t.Fatalf("outcomes %q", got)
	}
	if got := run("Steward/o%2Fother", "2", 1); got[0] != "proposed" || got[1] != "proposed" {
		t.Fatalf("acted in a repository that did not allow it: %q", got)
	}
	if got := run(pull, "3", 1); !slices.Equal(got, []string{"done", "done", "proposed"}) {
		t.Fatalf("pull request outcomes %q", got)
	}
	mu.Lock()
	if !slices.Equal(acted, []string{"o/r#5 0-5-reply", "o/r#5 0-5-label", "o/r#7 0-7-reply", "o/r#7 0-7-label"}) {
		t.Fatalf("acted %q", acted)
	}
	mu.Unlock()
	fail.Store(true)
	if got := run(repo, "4", 2); !strings.HasPrefix(got[0], "failed: ") {
		t.Fatalf("a failed action must be visible to the model: %q", got)
	}
	fail.Store(false)
	offMidway.Store(true)
	if got := run(repo, "5", 3); !strings.HasPrefix(got[0], "not done: public") {
		t.Fatalf("acted after permission was withdrawn: %q", got)
	}
	offMidway.Store(false)
	off.Store(false)
	// Eight of thirty are used. The repository and its pull requests share the rest.
	for turn := 4; turn <= 14; turn++ {
		run(repo, fmt.Sprint("n", turn), turn)
	}
	if got := run(pull, "last", 2); !strings.HasPrefix(got[0], "not done: daily limit") {
		t.Fatalf("no daily limit: %q", got)
	}
	// Used up means used up: nothing comes back later the same day.
	var bucket restateobj.BucketState
	mustPostJSON(t, ctx, env.ingress+"/RateLimiter/"+url.PathEscape("public:o/r:"+(client{t, ctx, env.ingress, pull}).state().Day)+"/GetBucket", "", nil, &bucket)
	if bucket.TotalAllowed != 30 || bucket.RefillPerHour != 0 {
		t.Fatalf("daily bucket: %+v", bucket)
	}
}
