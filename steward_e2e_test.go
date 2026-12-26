package restatelooper_test

import (
	"context"
	"errors"
	"sync"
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
	down := false
	steward := &restateobj.Steward{
		Dir:   t.TempDir(),
		Batch: time.Second,
		Snapshot: func(context.Context, string, string) (*ghclient.RepoSnapshot, error) {
			return &ghclient.RepoSnapshot{OpenIssues: []ghclient.IssueSummary{{Number: 5}}, OpenPRs: []ghclient.PRState{{Number: 7, HeadSHA: "abc"}}}, nil
		},
		Decide: func(_ context.Context, in restateobj.DecideInput) (restateobj.Decision, int64, error) {
			mu.Lock()
			defer mu.Unlock()
			if down {
				return restateobj.Decision{}, 0, errors.New("model unavailable")
			}
			asked = append(asked, in)
			return restateobj.Decision{Memory: "waiting for ann", NextCheckMinutes: 60, Steps: []restateobj.Step{
				{Action: "reply", Number: 5}, {Action: "close", Number: 99}, {Action: "review_pr", Number: 5}, {Action: "review_pr", Number: 7},
			}}, 1, nil
		},
	}
	ledger := restateobj.NewItemLedger(restateobj.ItemLedgerConfig{Observer: workflowPR{}, PolicyHash: "p"})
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
	down = false
	mu.Unlock()
	send("d")
	st = waitTurn(4)
	last := asked[len(asked)-1]
	if len(last.Signals) != 2 || last.Memory != "waiting for ann" || len(last.Recent) != 2 || len(st.Pending) != 0 {
		t.Fatalf("expected both kept signals plus memory and history: %+v", last)
	}
}

// workflowPR is a PR the charter refuses to review, so its result is known without a model.
type workflowPR struct{}

func (workflowPR) FetchPRMetadata(context.Context, string, string, int) (*ghclient.PRMetadata, error) {
	return &ghclient.PRMetadata{HeadRefOID: "abc", Files: []ghclient.ChangedFile{{Filename: ".github/workflows/ci.yml"}}}, nil
}

func (workflowPR) FetchPRDiff(context.Context, string, string, int) (string, error) { return "", nil }
