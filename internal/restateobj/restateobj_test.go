package restateobj

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/restatedev/sdk-go/server"
)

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

func TestRestateServerRegistrationAndDiscovery(t *testing.T) {
	t.Parallel()

	srv := server.NewRestate()
	BindMatters(srv, Matter{Dir: t.TempDir()}, NewRateLimiter())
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

	for _, name := range []string{"Steward", "Matter"} {
		if svcTy[name] != "VIRTUAL_OBJECT" || svcMap[name]["OnEvent"] != "EXCLUSIVE" || svcMap[name]["Think"] != "EXCLUSIVE" || svcMap[name]["GetState"] != "SHARED" {
			t.Fatalf("%s is registered as %q with %v", name, svcTy[name], svcMap[name])
		}
	}
	// A pull request reads the brief while the repository may be thinking.
	if svcMap["Steward"]["Brief"] != "SHARED" {
		t.Fatalf("Steward.Brief is %q", svcMap["Steward"]["Brief"])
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
