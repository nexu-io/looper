package restatelooper_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

type plainPR struct{}

func (plainPR) FetchPRMetadata(context.Context, string, string, int) (*ghclient.PRMetadata, error) {
	return &ghclient.PRMetadata{HeadRefOID: "abc"}, nil
}

func (plainPR) FetchPRDiff(context.Context, string, string, int) (string, error) { return "", nil }

func TestE2EReviewPaysOncePerAttemptAndRemembers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var mu sync.Mutex
	var seen []restateobj.ReviewInput
	// A file where the output directory should be, so writing the result always fails.
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := restateobj.ItemLedgerConfig{
		Observer: plainPR{}, PolicyHash: "p", ShadowDir: notADir, RateLimitBucket: "b",
		RateLimitRequest: restateobj.AcquireReq{Tokens: 1, Capacity: 10, RefillPerHour: 1},
		ReviewFn: func(_ context.Context, in restateobj.ReviewInput) (*restateobj.ReviewSummary, error) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, in)
			if len(seen) == 1 {
				return nil, errors.New("model unavailable")
			}
			return &restateobj.ReviewSummary{Verdict: "approve_advisory", Summary: "fine", Enough: true}, nil
		},
	}
	ledger := restateobj.NewItemLedger(cfg)
	ingress, stop := startRestateTestEnv(t, ctx, requireRestateServerBin(t), ledger, restateobj.NewRateLimiter(), &restateobj.Steward{Batch: time.Hour})
	defer stop()
	base := ingress + "/ItemLedger/github%3Ao%2Fr%3Apr%237/"
	review := func(id, policy string) {
		mustPostJSON(t, ctx, base+"Review", id, restateobj.GitHubEvent{DeliveryID: id, Owner: "o", Repo: "r", PRNumber: 7, PolicyHash: policy}, nil)
	}
	calls := func() int { mu.Lock(); defer mu.Unlock(); return len(seen) }

	review("1", "p")
	if calls() != 1 {
		t.Fatalf("one quota token paid for %d model calls", calls())
	}
	review("2", "p")
	if calls() != 2 {
		t.Fatalf("a failed file write repeated the review: %d calls", calls())
	}
	var st restateobj.ItemState
	mustPostJSON(t, ctx, base+"GetState", "", nil, &st)
	if st.AttemptsBySHA["abc"] != 2 {
		t.Fatalf("both attempts must count, got %v", st.AttemptsBySHA)
	}

	if err := os.Remove(notADir); err != nil {
		t.Fatal(err)
	}
	review("3", "p")
	mustPostJSON(t, ctx, base+"GetState", "", nil, &st)
	if st.Status != "reviewed" || st.LastReview == nil || !st.LastReview.Enough {
		t.Fatalf("review not stored: %+v", st)
	}

	// Three attempts on one commit is the limit, whatever the reason for asking again.
	review("4", "q")
	mustPostJSON(t, ctx, base+"GetState", "", nil, &st)
	if calls() != 3 || st.Status != "attempts_exhausted" {
		t.Fatalf("a fourth attempt was allowed: %d calls, status %s", calls(), st.Status)
	}
}
