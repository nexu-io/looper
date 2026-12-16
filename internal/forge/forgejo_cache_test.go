package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/config"
)

func setForgejoTestClock(t *testing.T, now *time.Time, mu *sync.Mutex) {
	t.Helper()
	forgejoCacheNowMu.Lock()
	prev := forgejoCacheNowFn
	forgejoCacheNowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return *now
	}
	forgejoCacheNowMu.Unlock()
	t.Cleanup(func() {
		forgejoCacheNowMu.Lock()
		forgejoCacheNowFn = prev
		forgejoCacheNowMu.Unlock()
		resetForgejoCachesForTest()
	})
}

func TestForgejoCapabilityCacheReusesSwaggerAcrossClientsAndTTL(t *testing.T) {
	resetForgejoCachesForTest()
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	setForgejoTestClock(t, &now, &clockMu)

	var swaggerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			swaggerCalls.Add(1)
			_, _ = w.Write([]byte(`{"paths":{` +
				`"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}},` +
				`"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},` +
				`"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/7/reviews":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	// Create brand-new ForgejoClient instances (mirroring per-tick adapter creation).
	for i := 0; i < 4; i++ {
		client := newForgejoTestClient(t, server.URL)
		if _, err := client.ListReviewRequestedPullRequests(context.Background(), "reviewer", 10); err != nil {
			t.Fatalf("call %d ListReviewRequestedPullRequests() error = %v", i, err)
		}
		if _, err := client.ListPullRequestReviews(context.Background(), 7); err != nil {
			t.Fatalf("call %d ListPullRequestReviews() error = %v", i, err)
		}
	}
	if got := swaggerCalls.Load(); got != 1 {
		t.Fatalf("swagger.v1.json calls = %d, want 1 across multiple clients within TTL", got)
	}

	// Advance past TTL and verify a fresh client re-fetches swagger.v1.json.
	clockMu.Lock()
	now = now.Add(defaultForgejoOpenAPICacheTTL + time.Minute)
	clockMu.Unlock()

	clientAfterTTL := newForgejoTestClient(t, server.URL)
	if err := clientAfterTTL.CheckReviewRequestCapability(context.Background()); err != nil {
		t.Fatalf("CheckReviewRequestCapability() after TTL error = %v", err)
	}
	if got := swaggerCalls.Load(); got != 2 {
		t.Fatalf("swagger.v1.json calls after TTL = %d, want 2", got)
	}
}

func TestForgejoCapabilityCacheCoalescesConcurrentRequests(t *testing.T) {
	resetForgejoCachesForTest()

	var swaggerCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/swagger.v1.json" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if swaggerCalls.Add(1) == 1 {
			close(started)
			<-release
		}
		_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}}}}`))
	}))
	defer server.Close()

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client := newForgejoTestClient(t, server.URL)
			errs <- client.CheckReviewRequestCapability(context.Background())
		}()
	}

	<-started
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent CheckReviewRequestCapability() error = %v", err)
		}
	}
	if got := swaggerCalls.Load(); got != 1 {
		t.Fatalf("concurrent swagger.v1.json calls = %d, want 1", got)
	}
}

func TestForgejoCapabilityCacheDoesNotCacheTransientErrors(t *testing.T) {
	resetForgejoCachesForTest()

	var swaggerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/swagger.v1.json" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if swaggerCalls.Add(1) == 1 {
			http.Error(w, "temporary error", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}}}}`))
	}))
	defer server.Close()

	client1 := newForgejoTestClient(t, server.URL)
	if err := client1.CheckReviewRequestCapability(context.Background()); err == nil {
		t.Fatalf("first CheckReviewRequestCapability() = nil, want 500 error")
	}

	client2 := newForgejoTestClient(t, server.URL)
	if err := client2.CheckReviewRequestCapability(context.Background()); err != nil {
		t.Fatalf("second CheckReviewRequestCapability() error = %v, want recovery", err)
	}

	client3 := newForgejoTestClient(t, server.URL)
	if err := client3.CheckReviewRequestCapability(context.Background()); err != nil {
		t.Fatalf("third CheckReviewRequestCapability() error = %v", err)
	}
	if got := swaggerCalls.Load(); got != 2 {
		t.Fatalf("swagger.v1.json calls = %d, want 2 (1 failed + 1 cached success)", got)
	}
}

func TestForgejoCapabilityCacheCaches404UnsupportedWithShortTTL(t *testing.T) {
	resetForgejoCachesForTest()
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	setForgejoTestClock(t, &now, &clockMu)

	var swaggerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/swagger.v1.json" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		swaggerCalls.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()

	for i := 0; i < 3; i++ {
		client := newForgejoTestClient(t, server.URL)
		err := client.CheckReviewRequestCapability(context.Background())
		var capErr *UnsupportedCapabilityError
		if !errors.As(err, &capErr) || capErr.State != ProbeStateUnsupported {
			t.Fatalf("call %d error = %v, want UnsupportedCapabilityError(unsupported)", i, err)
		}
	}
	if got := swaggerCalls.Load(); got != 1 {
		t.Fatalf("swagger.v1.json 404 calls = %d, want 1 within unsupported TTL", got)
	}

	clockMu.Lock()
	now = now.Add(defaultForgejoOpenAPIUnsupportedTTL + time.Second)
	clockMu.Unlock()

	client := newForgejoTestClient(t, server.URL)
	_ = client.CheckReviewRequestCapability(context.Background())
	if got := swaggerCalls.Load(); got != 2 {
		t.Fatalf("swagger.v1.json calls after unsupported TTL = %d, want 2", got)
	}
}

func TestProbeForgejoProviderReusesCapabilityCacheAndInvalidatesOnVersionChange(t *testing.T) {
	resetForgejoCachesForTest()
	t.Setenv("FORGEJO_HEALTH_CACHE_TOKEN", "secret")
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	setForgejoTestClock(t, &now, &clockMu)

	var versionMu sync.Mutex
	serverVersion := "14.0.2+gitea-1.22.0"
	includeResolve := false
	var versionCalls, swaggerCalls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			versionCalls.Add(1)
			versionMu.Lock()
			v := serverVersion
			versionMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"version": v})
		case "/swagger.v1.json":
			swaggerCalls.Add(1)
			versionMu.Lock()
			withResolve := includeResolve
			versionMu.Unlock()
			if withResolve {
				_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/comments/{id}/resolve":{"post":{}}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"paths":{}}`))
		case "/api/v1/user":
			_, _ = w.Write([]byte(`{"id":7,"login":"forge-bot"}`))
		case "/api/v1/repos/acme/looper":
			_, _ = w.Write([]byte(`{"permissions":{"pull":true,"push":true}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	provider := forgejoProviderConfig(server.URL, "FORGEJO_HEALTH_CACHE_TOKEN")
	projects := []ForgejoProbeProject{{ID: "looper", Repo: "acme/looper"}}

	h1 := ProbeForgejoProvider(context.Background(), provider, projects, WithHTTPClient(server.Client()))
	if h1.Capabilities["reviewCommentResolve"].Observed != ProbeStateUnsupported {
		t.Fatalf("h1 reviewCommentResolve = %#v, want unsupported", h1.Capabilities["reviewCommentResolve"])
	}
	h2 := ProbeForgejoProvider(context.Background(), provider, projects, WithHTTPClient(server.Client()))
	if h2.Capabilities["reviewCommentResolve"].Observed != ProbeStateUnsupported {
		t.Fatalf("h2 reviewCommentResolve = %#v, want unsupported", h2.Capabilities["reviewCommentResolve"])
	}
	if got := swaggerCalls.Load(); got != 1 {
		t.Fatalf("swaggerCalls after 2 probes = %d, want 1", got)
	}

	// Even past TTL, an unchanged /api/v1/version renews the cached capabilities
	// without re-downloading /swagger.v1.json.
	clockMu.Lock()
	now = now.Add(defaultForgejoOpenAPICacheTTL + 10*time.Minute)
	clockMu.Unlock()

	_ = ProbeForgejoProvider(context.Background(), provider, projects, WithHTTPClient(server.Client()))
	if got := swaggerCalls.Load(); got != 1 {
		t.Fatalf("swaggerCalls after TTL with matching version = %d, want 1", got)
	}
	if got := versionCalls.Load(); got != 3 {
		t.Fatalf("versionCalls = %d, want 3", got)
	}

	// When Forgejo upgrades and /api/v1/version changes, swagger.v1.json is
	// re-fetched immediately and new capabilities become visible.
	versionMu.Lock()
	serverVersion = "15.0.4+gitea-1.24.6"
	includeResolve = true
	versionMu.Unlock()

	h4 := ProbeForgejoProvider(context.Background(), provider, projects, WithHTTPClient(server.Client()))
	if h4.Capabilities["reviewCommentResolve"].Observed != ProbeStateSupported {
		t.Fatalf("h4 reviewCommentResolve = %#v, want supported after version upgrade", h4.Capabilities["reviewCommentResolve"])
	}
	if got := swaggerCalls.Load(); got != 2 {
		t.Fatalf("swaggerCalls after version change = %d, want 2", got)
	}
}

func TestProbeForgejoProviderDoesNotFalseReachableFromCache(t *testing.T) {
	resetForgejoCachesForTest()
	t.Setenv("FORGEJO_HEALTH_DOWN_TOKEN", "secret")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			_, _ = w.Write([]byte(`{"version":"15.0.4"}`))
		case "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/comments/{id}/resolve":{"post":{}}}}`))
		case "/api/v1/user":
			_, _ = w.Write([]byte(`{"id":7,"login":"forge-bot"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	baseURL := server.URL
	provider := forgejoProviderConfig(baseURL, "FORGEJO_HEALTH_DOWN_TOKEN")

	h1 := ProbeForgejoProvider(context.Background(), provider, nil, WithHTTPClient(server.Client()))
	if h1.Reachability != ReachabilityReachable {
		t.Fatalf("h1 reachability = %s, want reachable", h1.Reachability)
	}

	server.Close()

	h2 := ProbeForgejoProvider(context.Background(), provider, nil, WithTimeout(100*time.Millisecond))
	if h2.Reachability != ReachabilityUnreachable {
		t.Fatalf("h2 reachability after server shutdown = %s, want unreachable", h2.Reachability)
	}
}

func TestForgejoUserCacheReusesIdentityPerTokenAndInvalidatesOn401(t *testing.T) {
	resetForgejoCachesForTest()
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	setForgejoTestClock(t, &now, &clockMu)

	var userCalls atomic.Int32
	var rejectTokenA atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if r.URL.Path == "/api/v1/user" {
			userCalls.Add(1)
			switch auth {
			case "token token-a":
				if rejectTokenA.Load() {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "login": "alice"})
			case "token token-b":
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 20, "login": "bob"})
			default:
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			}
			return
		}
		if r.URL.Path == "/api/v1/repos/acme/looper/pulls/1" {
			if rejectTokenA.Load() {
				http.Error(w, "token revoked", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 1, "state": "open"})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	newClient := func(tok string) *ForgejoClient {
		c, err := NewForgejoClient(RepositoryRef{ProviderID: "fj", Kind: ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, tok, WithHTTPClient(server.Client()))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Multiple fresh clients with token-a share a single /api/v1/user call.
	for i := 0; i < 3; i++ {
		id, err := newClient("token-a").CurrentUser(context.Background())
		if err != nil || id.Login != "alice" || id.ID != 10 {
			t.Fatalf("token-a CurrentUser #%d = %#v, %v", i, id, err)
		}
	}
	if got := userCalls.Load(); got != 1 {
		t.Fatalf("userCalls after 3 token-a lookups = %d, want 1", got)
	}

	// Distinct token uses a distinct cache key.
	idB, err := newClient("token-b").CurrentUser(context.Background())
	if err != nil || idB.Login != "bob" || idB.ID != 20 {
		t.Fatalf("token-b CurrentUser = %#v, %v", idB, err)
	}
	if got := userCalls.Load(); got != 2 {
		t.Fatalf("userCalls after token-b = %d, want 2", got)
	}

	// Verify raw token is not stored in cache keys.
	defaultForgejoIdentityPool.mu.Lock()
	for key := range defaultForgejoIdentityPool.entries {
		if key == "token-a" || key == "token-b" || len(key) > 0 && (containsSubstring(key, "token-a") || containsSubstring(key, "token-b")) {
			defaultForgejoIdentityPool.mu.Unlock()
			t.Fatalf("raw token leaked into user cache key: %q", key)
		}
	}
	defaultForgejoIdentityPool.mu.Unlock()

	// 401 on any API request invalidates token-a's cached identity immediately.
	rejectTokenA.Store(true)
	if _, err := newClient("token-a").ViewPullRequest(context.Background(), 1); err == nil {
		t.Fatalf("ViewPullRequest with revoked token-a = nil, want 401")
	}
	if _, err := newClient("token-a").CurrentUser(context.Background()); err == nil {
		t.Fatalf("CurrentUser after 401 invalidation = nil, want 401")
	}
	if got := userCalls.Load(); got != 3 {
		t.Fatalf("userCalls after 401 invalidation = %d, want 3", got)
	}

	// Advancing past TTL refreshes token-b.
	clockMu.Lock()
	now = now.Add(defaultForgejoUserCacheTTL + time.Second)
	clockMu.Unlock()

	if idB2, err := newClient("token-b").CurrentUser(context.Background()); err != nil || idB2.Login != "bob" {
		t.Fatalf("token-b after TTL = %#v, %v", idB2, err)
	}
	if got := userCalls.Load(); got != 4 {
		t.Fatalf("userCalls after TTL = %d, want 4", got)
	}
}

func TestForgejoCachesTeaScopeSharingAndIsolation(t *testing.T) {
	resetForgejoCachesForTest()

	const (
		swagger = "GET https://code.tea-cache.example/swagger.v1.json"
		user    = "GET /user"
	)
	runnerA := &recordingTeaRunner{
		loginsJSON: mustJSON(t, []TeaLogin{{Name: "bot", URL: "https://code.tea-cache.example"}}),
		apiHandlers: map[string]teaAPIResponse{
			swagger: {Stderr: "HTTP/1.1 200 OK\n\n", Stdout: `{"paths":{"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}}}}`},
			user:    {Stderr: "HTTP/1.1 200 OK\n\n", Stdout: `{"id":9,"login":"tea-bot-a"}`},
		},
	}
	runnerB := &recordingTeaRunner{
		loginsJSON: mustJSON(t, []TeaLogin{{Name: "bot", URL: "https://code.tea-cache.example"}}),
		apiHandlers: map[string]teaAPIResponse{
			swagger: {Stderr: "HTTP/1.1 200 OK\n\n", Stdout: `{"paths":{}}`},
			user:    {Stderr: "HTTP/1.1 200 OK\n\n", Stdout: `{"id":10,"login":"tea-bot-b"}`},
		},
	}
	provider := config.ProviderConfig{
		ID: "fj", Kind: config.ProviderKindForgejo, BaseURL: "https://code.tea-cache.example",
		Auth: config.ProviderAuthTea, TeaLogin: stringPtr("bot"),
	}

	c1, err := NewForgejoClientFromConfig(provider, "acme/looper", WithTeaRunner(runnerA), WithLookPath(fakeTeaLookPath))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := NewForgejoClientFromConfig(provider, "acme/looper", WithTeaRunner(runnerA), WithLookPath(fakeTeaLookPath))
	if err != nil {
		t.Fatal(err)
	}
	if err := c1.CheckReviewRequestCapability(context.Background()); err != nil {
		t.Fatalf("c1 capability error = %v", err)
	}
	if err := c2.CheckReviewRequestCapability(context.Background()); err != nil {
		t.Fatalf("c2 capability error = %v", err)
	}
	if id, err := c1.CurrentUser(context.Background()); err != nil || id.Login != "tea-bot-a" {
		t.Fatalf("c1 CurrentUser = %#v, %v", id, err)
	}
	if id, err := c2.CurrentUser(context.Background()); err != nil || id.Login != "tea-bot-a" {
		t.Fatalf("c2 CurrentUser = %#v, %v", id, err)
	}

	swaggerCount := 0
	userCount := 0
	for _, call := range runnerA.calls {
		if len(call.Args) >= 2 && call.Args[0] == "api" {
			joined := ""
			for _, arg := range call.Args {
				joined += arg + " "
			}
			if containsSubstring(joined, "swagger.v1.json") {
				swaggerCount++
			}
			if containsSubstring(joined, " /user ") {
				userCount++
			}
		}
	}
	if swaggerCount != 1 || userCount != 1 {
		t.Fatalf("runnerA counts: swagger=%d user=%d, want 1 and 1", swaggerCount, userCount)
	}

	// Different injected teaRunner is isolated and sees its own responses.
	cB, err := NewForgejoClientFromConfig(provider, "acme/looper", WithTeaRunner(runnerB), WithLookPath(fakeTeaLookPath))
	if err != nil {
		t.Fatal(err)
	}
	var capErr *UnsupportedCapabilityError
	if err := cB.CheckReviewRequestCapability(context.Background()); !errors.As(err, &capErr) {
		t.Fatalf("cB capability error = %v, want UnsupportedCapabilityError", err)
	}
	if id, err := cB.CurrentUser(context.Background()); err != nil || id.Login != "tea-bot-b" {
		t.Fatalf("cB CurrentUser = %#v, %v", id, err)
	}
}

func containsSubstring(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
