package restateobj

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/restatedev/sdk-go/server"
)

func TestCharterGuard(t *testing.T) {
	t.Parallel()

	cfg := DefaultCharterConfig()

	t.Run("allows safe read-only shadow review", func(t *testing.T) {
		dec := EvaluateCharter(cfg, CharterCheckInput{
			Action:         "synchronize",
			HeadSHA:        "abc123",
			AttemptsForSHA: 2,
			SpentMicros:    4_999_999,
			ChangedPaths:   []string{"internal/reviewer/runner.go", "internal/config/reviewer_retry.go"},
		})
		if !dec.Allowed || dec.Code != "ok" {
			t.Fatalf("expected allowed, got %+v", dec)
		}
	})

	t.Run("blocks mutating actions in shadow mode", func(t *testing.T) {
		for _, act := range []string{"merge", "auto_merge", "close", "push", "comment", "approve", "commit"} {
			dec := EvaluateCharter(cfg, CharterCheckInput{
				Action:  act,
				HeadSHA: "abc123",
			})
			if dec.Allowed || dec.Code != "shadow_boundary_violation" {
				t.Fatalf("action %q: expected shadow_boundary_violation, got %+v", act, dec)
			}
		}
		dec := EvaluateCharter(cfg, CharterCheckInput{
			Action:         "opened",
			HeadSHA:        "abc123",
			RequestedWrite: true,
		})
		if dec.Allowed || dec.Code != "shadow_boundary_violation" {
			t.Fatalf("requestedWrite=true: expected shadow_boundary_violation, got %+v", dec)
		}
	})

	t.Run("enforces max attempts per SHA", func(t *testing.T) {
		dec := EvaluateCharter(cfg, CharterCheckInput{
			Action:         "opened",
			HeadSHA:        "abc123",
			AttemptsForSHA: 3,
		})
		if dec.Allowed || dec.Code != "max_attempts_exceeded" {
			t.Fatalf("expected max_attempts_exceeded, got %+v", dec)
		}
	})

	t.Run("enforces global budget cap", func(t *testing.T) {
		dec := EvaluateCharter(cfg, CharterCheckInput{
			Action:      "opened",
			HeadSHA:     "abc123",
			SpentMicros: 5_000_000,
		})
		if dec.Allowed || dec.Code != "budget_exceeded" {
			t.Fatalf("expected budget_exceeded, got %+v", dec)
		}
	})

	t.Run("blocks forbidden workflow paths including traversal normalization", func(t *testing.T) {
		cases := [][]string{
			{".github/workflows/ci.yml"},
			{"/.github/workflows/release.yaml"},
			{"foo/../.github/workflows/deploy.yml"},
			{".github/actions/custom/action.yml"},
		}
		for _, paths := range cases {
			dec := EvaluateCharter(cfg, CharterCheckInput{
				Action:       "synchronize",
				HeadSHA:      "abc123",
				ChangedPaths: paths,
			})
			if dec.Allowed || dec.Code != "forbidden_path_touched" || len(dec.MatchedPaths) != 1 {
				t.Fatalf("paths %v: expected forbidden_path_touched, got %+v", paths, dec)
			}
		}
	})
}

func TestRateLimiterTokenBucketMath(t *testing.T) {
	t.Parallel()

	t.Run("enforces exact 500/hr GitHub write limit and exact retry-after refill", func(t *testing.T) {
		req := AcquireReq{
			Tokens:        1,
			Capacity:      500,
			RefillPerHour: 500,
		}
		now := int64(1_700_000_000_000)
		var state *BucketState

		// Consume all 500 tokens cleanly.
		for i := 0; i < 500; i++ {
			next, allowed, retryMs := EvaluateTokenBucket("github-write:nexu-io/looper", state, req, now)
			if !allowed || retryMs != 0 {
				t.Fatalf("call %d: expected allowed, got allowed=%v retryMs=%d", i, allowed, retryMs)
			}
			state = &next
		}
		if state.Tokens != 0 || state.TotalAllowed != 500 {
			t.Fatalf("expected 0 remaining / 500 allowed, got %+v", state)
		}

		// 501st call at same timestamp must be denied with exact retryAfterMs = 3,600,000 / 500 = 7200 ms.
		denied, allowed, retryMs := EvaluateTokenBucket("github-write:nexu-io/looper", state, req, now)
		if allowed || retryMs != 7200 {
			t.Fatalf("501st call: expected denied with retryAfterMs=7200, got allowed=%v retryMs=%d", allowed, retryMs)
		}
		if denied.TotalDenied != 1 {
			t.Fatalf("expected TotalDenied=1, got %d", denied.TotalDenied)
		}

		// Advance clock by 7199ms -> still denied with 1ms left.
		_, allowedEarly, retryEarly := EvaluateTokenBucket("github-write:nexu-io/looper", &denied, req, now+7199)
		if allowedEarly || retryEarly < 1 {
			t.Fatalf("at +7199ms: expected denied, got allowed=%v retryMs=%d", allowedEarly, retryEarly)
		}

		// Advance clock by 7200ms -> exactly 1 token refilled -> allowed!
		afterRefill, allowedNow, retryNow := EvaluateTokenBucket("github-write:nexu-io/looper", &denied, req, now+7200)
		if !allowedNow || retryNow != 0 {
			t.Fatalf("at +7200ms: expected allowed, got allowed=%v retryMs=%d", allowedNow, retryNow)
		}
		if afterRefill.TotalAllowed != 501 {
			t.Fatalf("expected TotalAllowed=501, got %d", afterRefill.TotalAllowed)
		}
	})

	t.Run("caps refill at capacity after long idle", func(t *testing.T) {
		req := AcquireReq{Tokens: 2, Capacity: 5, RefillPerHour: 100}
		now := int64(1_700_000_000_000)
		s1, ok, _ := EvaluateTokenBucket("llm-global", nil, req, now)
		if !ok || s1.Tokens != 3 {
			t.Fatalf("expected 3 remaining, got ok=%v tokens=%v", ok, s1.Tokens)
		}
		// 24 hours later, bucket refills to Capacity=5 (never exceeds 5), then consumes 2 -> 3 left.
		s2, ok, _ := EvaluateTokenBucket("llm-global", &s1, req, now+24*3_600_000)
		if !ok || s2.Tokens != 3 {
			t.Fatalf("expected capped refill to 5 then consume 2 => 3, got ok=%v tokens=%v", ok, s2.Tokens)
		}
	})

	t.Run("enforces hard zero-refill dollar budget", func(t *testing.T) {
		now := int64(1_700_000_000_000)
		s1, ok, _ := EvaluateTokenBucket("llm-budget:global", nil, AcquireReq{
			Tokens: 3.0, Capacity: 5.0, RefillPerHour: 0,
		}, now)
		if !ok || s1.Tokens != 2.0 {
			t.Fatalf("expected 2.0 remaining, got ok=%v tokens=%v", ok, s1.Tokens)
		}
		_, ok, retryMs := EvaluateTokenBucket("llm-budget:global", &s1, AcquireReq{
			Tokens: 2.5, Capacity: 5.0, RefillPerHour: 0,
		}, now+3_600_000)
		if ok || retryMs != -1 {
			t.Fatalf("expected hard budget denial (retryAfterMs=-1), got ok=%v retryMs=%d", ok, retryMs)
		}
	})
}

func TestItemLedgerNoOpAndShadowArtifact(t *testing.T) {
	t.Parallel()

	if key := BuildEntityKey("nexu-io", "looper", 719); key != "github:nexu-io/looper:pr#719" {
		t.Fatalf("unexpected entity key: %q", key)
	}

	state := ItemState{
		EntityKey:       "github:nexu-io/looper:pr#719",
		LastReviewedSHA: "sha-1",
		PolicyHash:      "pol-v1",
		LastReview:      &ReviewSummary{Verdict: "comment_shadow"},
	}
	if !ShouldSkipNoOp(state, "sha-1", "pol-v1") {
		t.Fatalf("expected no-op skip for matching HeadSHA and PolicyHash")
	}
	if ShouldSkipNoOp(state, "sha-2", "pol-v1") {
		t.Fatalf("must not skip when HeadSHA changed")
	}
	if ShouldSkipNoOp(state, "sha-1", "pol-v2") {
		t.Fatalf("must not skip when PolicyHash changed")
	}

	shadowDir := filepath.Join(t.TempDir(), ".restate-looper", "shadow")
	writtenPath, err := WriteShadowArtifact(shadowDir, ShadowArtifact{
		SchemaVersion: "1.0",
		ShadowMode:    true,
		EntityKey:     "github:nexu-io/looper:pr#719",
		DeliveryID:    "gh-delivery-pr719-1",
		Owner:         "nexu-io",
		Repo:          "looper",
		PRNumber:      719,
		HeadSHA:       "sha-1",
		PolicyHash:    "pol-v1",
		Review: &ReviewSummary{
			Verdict:  "comment_shadow",
			Summary:  "Looks clean.",
			Executor: "dry-run",
		},
		WrittenAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("WriteShadowArtifact: %v", err)
	}
	wantPath := filepath.Join(shadowDir, "nexu-io__looper", "pr-719", "review.json")
	if writtenPath != wantPath {
		t.Fatalf("expected shadow artifact path %q, got %q", wantPath, writtenPath)
	}
	raw, err := os.ReadFile(writtenPath)
	if err != nil {
		t.Fatalf("read shadow artifact: %v", err)
	}
	var decoded ShadowArtifact
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal shadow artifact: %v", err)
	}
	if !decoded.ShadowMode || decoded.PRNumber != 719 || decoded.Review == nil || decoded.Review.Verdict != "comment_shadow" {
		t.Fatalf("unexpected decoded shadow artifact: %+v", decoded)
	}
}

func TestRestateServerRegistrationAndDiscovery(t *testing.T) {
	t.Parallel()

	ledger := NewItemLedger(ItemLedgerConfig{
		ShadowDir: t.TempDir(),
	})
	limiter := NewRateLimiter()

	srv := BindObjects(server.NewRestate(), ledger, limiter)
	handler, err := srv.Handler()
	if err != nil {
		t.Fatalf("srv.Handler(): %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/discover", nil)
	req.Header.Set("Accept", "application/vnd.restate.endpointmanifest.v4+json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /discover returned status %d: %s", rec.Code, rec.Body.String())
	}

	var manifest struct {
		Services []struct {
			Name     string `json:"name"`
			Ty       string `json:"ty"`
			Handlers []struct {
				Name string `json:"name"`
				Ty   string `json:"ty"`
			} `json:"handlers"`
		} `json:"services"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("decode endpoint manifest: %v (body=%s)", err, rec.Body.String())
	}

	svcMap := make(map[string]map[string]string)
	svcTy := make(map[string]string)
	for _, svc := range manifest.Services {
		svcTy[svc.Name] = svc.Ty
		hMap := make(map[string]string)
		for _, h := range svc.Handlers {
			hMap[h.Name] = h.Ty
		}
		svcMap[svc.Name] = hMap
	}

	if svcTy["ItemLedger"] != "VIRTUAL_OBJECT" {
		t.Fatalf("expected ItemLedger VIRTUAL_OBJECT, got %q (manifest=%s)", svcTy["ItemLedger"], rec.Body.String())
	}
	if svcMap["ItemLedger"]["OnGitHubEvent"] != "EXCLUSIVE" {
		t.Fatalf("expected ItemLedger.OnGitHubEvent EXCLUSIVE, got %q", svcMap["ItemLedger"]["OnGitHubEvent"])
	}
	if svcMap["ItemLedger"]["GetState"] != "SHARED" {
		t.Fatalf("expected ItemLedger.GetState SHARED, got %q", svcMap["ItemLedger"]["GetState"])
	}

	if svcTy["RateLimiter"] != "VIRTUAL_OBJECT" {
		t.Fatalf("expected RateLimiter VIRTUAL_OBJECT, got %q", svcTy["RateLimiter"])
	}
	if svcMap["RateLimiter"]["Acquire"] != "EXCLUSIVE" {
		t.Fatalf("expected RateLimiter.Acquire EXCLUSIVE, got %q", svcMap["RateLimiter"]["Acquire"])
	}
	if svcMap["RateLimiter"]["GetBucket"] != "SHARED" {
		t.Fatalf("expected RateLimiter.GetBucket SHARED, got %q", svcMap["RateLimiter"]["GetBucket"])
	}
	if svcMap["RateLimiter"]["Reset"] != "EXCLUSIVE" {
		t.Fatalf("expected RateLimiter.Reset EXCLUSIVE, got %q", svcMap["RateLimiter"]["Reset"])
	}
}
