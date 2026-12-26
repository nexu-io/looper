package restatelooper_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

// An update can land in the middle of a decision and change the steps the code takes.
func TestE2EUpgradeDuringADecision(t *testing.T) {
	for _, object := range []string{"Steward/o%2Fr", "Matter/o%2Fr%237"} {
		t.Run("restart "+object[:7], func(t *testing.T) { t.Parallel(); testUpgrade(t, object, false) })
	}
	// The first restart died after killing the old work and before starting it over.
	t.Run("restart interrupted", func(t *testing.T) { t.Parallel(); testUpgrade(t, "Steward/o%2Fr", true) })
}

func testUpgrade(t *testing.T, object string, interrupted bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pull := func(_ context.Context, _, _ string, n int) (*ghclient.PRView, error) { return openPR(n, "abc"), nil }
	started := make(chan struct{}, 10)
	stopped := make(chan struct{})
	defer close(stopped)
	older := restateobj.Matter{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Repository: emptyRepo, PullRequest: pull,
		Decide: func(context.Context, restateobj.View) (restateobj.Decision, int64, error) {
			started <- struct{}{}
			<-stopped // the process is gone before the model answers
			return restateobj.Decision{}, 0, errors.New("stopped")
		},
	}
	decided := make(chan int, 10)
	newer := restateobj.Matter{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Repository: emptyRepo, PullRequest: pull,
		Manages: func(string) bool { return true }, // one more recorded step than the older build
		Decide: func(_ context.Context, in restateobj.View) (restateobj.Decision, int64, error) {
			decided <- len(in.Signals)
			return restateobj.Decision{}, 1, nil
		},
	}
	env := startRestateEnv(t, ctx, older)
	defer env.stop()
	mustPostJSON(t, ctx, env.ingress+"/"+object+"/OnEvent", "1", restateobj.Signal{DeliveryID: "1", Event: "issues"}, nil)
	<-started
	env.stopService()

	if interrupted {
		killUnfinished(t, env.admin)
	}
	n, err := restateobj.RestartUnfinished(ctx, env.admin)
	if err != nil || n != 1 {
		t.Fatalf("restarted %d, err %v", n, err)
	}
	if n, err := restateobj.RestartUnfinished(ctx, env.admin); interrupted && (err != nil || n != 0) {
		t.Fatalf("work already started over was restarted again: %d, err %v", n, err)
	}
	defer serveMatters(t, env.service, newer)()
	select {
	case signals := <-decided:
		if signals != 1 {
			t.Fatalf("the event was lost: %d signals", signals)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the interrupted decision never resumed")
	}
}

func killUnfinished(t *testing.T, admin string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, admin+"/query", strings.NewReader(`{"query":"SELECT id FROM sys_invocation WHERE target_handler_name = 'Think' AND status <> 'completed'"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var found struct{ Rows []struct{ ID string } }
	if err := json.NewDecoder(resp.Body).Decode(&found); err != nil || len(found.Rows) != 1 {
		t.Fatalf("found %+v, err %v", found, err)
	}
	req, _ = http.NewRequest(http.MethodPatch, admin+"/invocations/"+found.Rows[0].ID+"/kill", nil)
	done, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = done.Body.Close()
	if done.StatusCode/100 != 2 {
		t.Fatalf("kill: %d", done.StatusCode)
	}
}
