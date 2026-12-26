package restatelooper_test

import (
	"context"
	"errors"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

// An update can land in the middle of a decision and change the steps the code takes.
func TestE2EUpgradeDuringADecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	snapshot := func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
		return &ghclient.RepoSnapshot{}, nil
	}
	started := make(chan struct{}, 10)
	stopped := make(chan struct{})
	defer close(stopped)
	older := &restateobj.Steward{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Snapshot: snapshot,
		Decide: func(context.Context, restateobj.DecideInput) (restateobj.Decision, int64, error) {
			started <- struct{}{}
			<-stopped // the process is gone before the model answers
			return restateobj.Decision{}, 0, errors.New("stopped")
		},
	}
	decided := make(chan int, 10)
	newer := &restateobj.Steward{
		Dir: t.TempDir(), Batch: 50 * time.Millisecond, Snapshot: snapshot,
		Manages: func(string) bool { return true }, // one more recorded step than the older build
		Decide: func(_ context.Context, in restateobj.DecideInput) (restateobj.Decision, int64, error) {
			decided <- len(in.Signals)
			return restateobj.Decision{}, 1, nil
		},
	}
	ledger, limiter := approvingLedger(t), restateobj.NewRateLimiter()
	env := startRestateEnv(t, ctx, requireRestateServerBin(t), ledger, limiter, older)
	defer env.stop()
	mustPostJSON(t, ctx, env.ingress+"/Steward/o%2Fr/OnEvent", "1", restateobj.Signal{DeliveryID: "1", Event: "issues"}, nil)
	<-started
	env.stopService()

	n, err := restateobj.RestartUnfinished(ctx, env.admin)
	if err != nil || n != 1 {
		t.Fatalf("restarted %d, err %v", n, err)
	}
	defer serveObjects(t, env.service, ledger, limiter, newer)()
	select {
	case signals := <-decided:
		if signals != 1 {
			t.Fatalf("the event was lost: %d signals", signals)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the interrupted decision never resumed")
	}
}
