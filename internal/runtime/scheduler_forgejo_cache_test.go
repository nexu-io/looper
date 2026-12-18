package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/fixer"
	"github.com/nexu-io/looper/internal/hostingidentity"
	"github.com/nexu-io/looper/internal/reviewer"
)

func TestForgejoTickSnapshotDeduplicatesOpenPRsAndSkipsSinglePRView(t *testing.T) {
	t.Setenv("FORGEJO_CACHE_TICK_TOKEN", "tick-secret")

	var mu sync.Mutex
	counts := map[string]int{}
	record := func(path string) {
		mu.Lock()
		counts[path]++
		mu.Unlock()
	}

	prUpdatedAt := "2026-12-16T10:00:00Z"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record(r.Method + " " + r.URL.Path)
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{` +
				`"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}},` +
				`"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},` +
				`"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "bot"})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"number": 42, "title": "Feature", "body": "Body", "state": "open", "updated_at": prUpdatedAt,
				"html_url":            serverURL(r) + "/acme/looper/pulls/42",
				"user":                map[string]any{"id": 7, "login": "bot"},
				"head":                map[string]any{"ref": "feat", "sha": "sha-42"},
				"base":                map[string]any{"ref": "main", "sha": "base-1"},
				"labels":              []map[string]any{{"id": 1, "name": "looper:spec-reviewing"}},
				"requested_reviewers": []map[string]any{{"id": 7, "login": "bot"}},
				"mergeable":           true,
			}})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/99":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 99, "title": "Closed PR", "state": "closed", "updated_at": prUpdatedAt,
				"user": map[string]any{"id": 8, "login": "alice"},
				"head": map[string]any{"ref": "old", "sha": "sha-99"},
				"base": map[string]any{"ref": "main", "sha": "base-1"},
			})
		case r.URL.Path == "/api/v1/repos/acme/looper/issues/42/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 10, "state": "COMMENT", "body": "note", "commit_id": "sha-42", "comments_count": 1, "user": map[string]any{"id": 9, "login": "alice"}},
			})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews/10/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 100, "body": "fix this", "path": "main.go", "user": map[string]any{"id": 9, "login": "alice"}},
			})
		case r.URL.Path == "/api/v1/repos/acme/looper/commits/sha-42/status":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "success", "total_count": 1, "statuses": []map[string]any{{"id": 1, "context": "ci/test", "status": "success"}}})
		case r.URL.Path == "/api/v1/repos/acme/looper/actions/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}, "total_count": 0})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	repoPath := filepath.Join(t.TempDir(), "repo")
	cfg := config.Config{
		Providers: []config.ProviderConfig{{ID: "fj", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_CACHE_TICK_TOKEN")}},
		Projects:  []config.ProjectRefConfig{{ID: "proj", Provider: "fj", Repo: "acme/looper", RepoPath: repoPath}},
	}
	nowTime := time.Date(2026, 12, 16, 10, 5, 0, 0, time.UTC)
	pollCache := newForgejoPollCache(func() time.Time { return nowTime })
	revAdapter := reviewerGitHubAdapter{config: &cfg, forgejoPollCache: pollCache}
	fixAdapter := fixerGitHubAdapter{config: &cfg, forgejoPollCache: pollCache}

	ctx := withForgejoTickSnapshot(context.Background(), newForgejoTickSnapshot(pollCache, func() time.Time { return nowTime }))

	// Reviewer: requested PRs + spec-reviewing label list + full PR view
	if _, err := revAdapter.GetCurrentUserLogin(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	if prs, err := revAdapter.ListReviewRequestedPullRequests(ctx, reviewer.ListReviewRequestedPullRequestsInput{Repo: "acme/looper", CWD: repoPath, Reviewer: "bot", Limit: 30}); err != nil || len(prs) != 1 {
		t.Fatalf("ListReviewRequestedPullRequests = %#v, %v", prs, err)
	}
	if prs, err := revAdapter.ListOpenPullRequests(ctx, reviewer.ListOpenPullRequestsInput{Repo: "acme/looper", CWD: repoPath, Label: "looper:spec-reviewing", Limit: 30}); err != nil || len(prs) != 1 {
		t.Fatalf("reviewer ListOpenPullRequests(spec-reviewing) = %#v, %v", prs, err)
	}
	if detail, err := revAdapter.ViewPullRequest(ctx, reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: repoPath}); err != nil || detail.Number != 42 {
		t.Fatalf("reviewer ViewPullRequest(42) = %#v, %v", detail, err)
	}

	// Fixer in the same tick: open PRs + ViewPullRequest(42) + ListNativeReviewComments(42) + GetCurrentUserLogin
	if _, err := fixAdapter.GetCurrentUserLogin(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	if prs, err := fixAdapter.ListOpenPullRequests(ctx, fixer.ListOpenPullRequestsInput{Repo: "acme/looper", CWD: repoPath, Author: "bot", Limit: 30}); err != nil || len(prs) != 1 {
		t.Fatalf("fixer ListOpenPullRequests = %#v, %v", prs, err)
	}
	if detail, err := fixAdapter.ViewPullRequest(ctx, fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: repoPath}); err != nil || detail.Number != 42 {
		t.Fatalf("fixer ViewPullRequest(42) = %#v, %v", detail, err)
	}
	if comments, err := fixAdapter.ListNativeReviewComments(ctx, fixer.ListNativeReviewCommentsInput{Repo: "acme/looper", PRNumber: 42, CWD: repoPath}); err != nil || len(comments) != 1 || comments[0].Body != "fix this" {
		t.Fatalf("fixer ListNativeReviewComments(42) = %#v, %v", comments, err)
	}

	// Closed PR #99 (absent from open PR list) must still fall through to live GET /pulls/99.
	if author, err := fixAdapter.GetPullRequestAuthor(ctx, fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 99, CWD: repoPath}); err != nil || author != "alice" {
		t.Fatalf("GetPullRequestAuthor(99) = %q, %v", author, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if got := counts["GET /swagger.v1.json"]; got != 1 {
		t.Errorf("GET /swagger.v1.json = %d, want 1", got)
	}
	if got := counts["GET /api/v1/user"]; got != 1 {
		t.Errorf("GET /api/v1/user = %d, want 1", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/pulls"]; got != 1 {
		t.Errorf("GET /pulls = %d, want 1 across reviewer+spec+fixer", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/pulls/42"]; got != 0 {
		t.Errorf("GET /pulls/42 = %d, want 0 (served from /pulls list)", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/pulls/99"]; got != 1 {
		t.Errorf("GET /pulls/99 = %d, want 1 (closed PR not in open list)", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/issues/42/comments"]; got != 1 {
		t.Errorf("GET /issues/42/comments = %d, want 1", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/commits/sha-42/status"]; got != 1 {
		t.Errorf("GET /commits/sha-42/status = %d, want 1", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/pulls/42/reviews/10/comments"]; got != 1 {
		t.Errorf("GET /reviews/10/comments = %d, want 1 (reused by fixer)", got)
	}
}

func TestForgejoPollCacheSkipsUnchangedAndReactsToUpdatesAndTTLs(t *testing.T) {
	t.Setenv("FORGEJO_POLL_CACHE_TOKEN", "poll-secret")

	var mu sync.Mutex
	counts := map[string]int{}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	prUpdatedAt := now.Add(-10 * time.Second).Format(time.RFC3339)
	headSHA := "sha-1"
	reviewCount := 1
	commentBody := "initial comment"
	checkStatus := "success"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		counts[r.Method+" "+r.URL.Path]++
		curUpdatedAt := prUpdatedAt
		curHeadSHA := headSHA
		curReviewCount := reviewCount
		curCommentBody := commentBody
		curCheckStatus := checkStatus
		mu.Unlock()

		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{` +
				`"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}},` +
				`"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},` +
				`"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"number": 42, "title": "Feature", "state": "open", "updated_at": curUpdatedAt,
				"user":                map[string]any{"id": 7, "login": "bot"},
				"head":                map[string]any{"ref": "feat", "sha": curHeadSHA},
				"base":                map[string]any{"ref": "main", "sha": "base-1"},
				"requested_reviewers": []map[string]any{{"id": 7, "login": "bot"}},
				"mergeable":           true,
			}})
		case r.URL.Path == "/api/v1/repos/acme/looper/issues/42/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 5, "body": curCommentBody, "user": map[string]any{"login": "alice"}}})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			revs := make([]map[string]any, 0, curReviewCount)
			for i := 1; i <= curReviewCount; i++ {
				revs = append(revs, map[string]any{"id": i, "state": "COMMENT", "body": "rev", "commit_id": curHeadSHA, "comments_count": 1, "user": map[string]any{"login": "alice"}})
			}
			_ = json.NewEncoder(w).Encode(revs)
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews/1/comments" || r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews/2/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 100, "body": "inline", "path": "a.go", "user": map[string]any{"login": "alice"}}})
		case r.URL.Path == "/api/v1/repos/acme/looper/commits/sha-1/status" || r.URL.Path == "/api/v1/repos/acme/looper/commits/sha-2/status":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode(map[string]any{"state": curCheckStatus, "total_count": 1, "statuses": []map[string]any{{"id": 1, "context": "ci", "status": curCheckStatus}}})
		case r.URL.Path == "/api/v1/repos/acme/looper/actions/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}, "total_count": 0})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	repoPath := filepath.Join(t.TempDir(), "repo")
	cfg := config.Config{
		Providers: []config.ProviderConfig{{ID: "fj", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_POLL_CACHE_TOKEN")}},
		Projects:  []config.ProjectRefConfig{{ID: "proj", Provider: "fj", Repo: "acme/looper", RepoPath: repoPath}},
	}
	getNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	pollCache := newForgejoPollCache(getNow)
	revAdapter := reviewerGitHubAdapter{config: &cfg, forgejoPollCache: pollCache}
	fixAdapter := fixerGitHubAdapter{config: &cfg, forgejoPollCache: pollCache}

	runTick := func() (int, int) {
		ctx := withForgejoTickSnapshot(context.Background(), newForgejoTickSnapshot(pollCache, getNow))
		prs, err := revAdapter.ListReviewRequestedPullRequests(ctx, reviewer.ListReviewRequestedPullRequestsInput{Repo: "acme/looper", CWD: repoPath, Reviewer: "bot", Limit: 30})
		if err != nil || len(prs) != 1 {
			t.Fatalf("ListReviewRequestedPullRequests = %#v, %v", prs, err)
		}
		detail, err := fixAdapter.ViewPullRequest(ctx, fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: repoPath})
		if err != nil {
			t.Fatalf("fixer ViewPullRequest = %v", err)
		}
		native, err := fixAdapter.ListNativeReviewComments(ctx, fixer.ListNativeReviewCommentsInput{Repo: "acme/looper", PRNumber: 42, CWD: repoPath})
		if err != nil {
			t.Fatalf("ListNativeReviewComments = %v", err)
		}
		return len(prs[0].Reviews), len(native) + len(detail.IssueComments)
	}

	// Tick 1: cold cache populates summaries, comments, checks, and native review comments.
	revs1, items1 := runTick()
	if revs1 != 1 || items1 != 2 {
		t.Fatalf("tick 1 = (%d, %d), want (1, 2)", revs1, items1)
	}
	mu.Lock()
	snap1Reviews := counts["GET /api/v1/repos/acme/looper/pulls/42/reviews"]
	snap1Comments := counts["GET /api/v1/repos/acme/looper/issues/42/comments"]
	snap1Statuses := counts["GET /api/v1/repos/acme/looper/commits/sha-1/status"]
	mu.Unlock()

	// Tick 2 (+30s): nothing changed -> ONLY /pulls is called!
	mu.Lock()
	now = now.Add(30 * time.Second)
	mu.Unlock()
	revs2, items2 := runTick()
	if revs2 != 1 || items2 != 2 {
		t.Fatalf("tick 2 = (%d, %d), want (1, 2)", revs2, items2)
	}
	mu.Lock()
	if counts["GET /api/v1/repos/acme/looper/pulls/42/reviews"] != snap1Reviews ||
		counts["GET /api/v1/repos/acme/looper/issues/42/comments"] != snap1Comments ||
		counts["GET /api/v1/repos/acme/looper/commits/sha-1/status"] != snap1Statuses {
		t.Fatalf("tick 2 made redundant subresource calls: %#v", counts)
	}
	mu.Unlock()

	// Tick 3 (+60s): new review submitted -> updated_at advances -> immediately detected!
	// Terminal commit checks for unchanged sha-1 remain cached.
	mu.Lock()
	now = now.Add(30 * time.Second)
	prUpdatedAt = now.Add(-10 * time.Second).Format(time.RFC3339)
	reviewCount = 2
	mu.Unlock()
	revs3, items3 := runTick()
	if revs3 != 2 || items3 != 3 {
		t.Fatalf("tick 3 after new review = (%d, %d), want (2, 3)", revs3, items3)
	}
	mu.Lock()
	if counts["GET /api/v1/repos/acme/looper/commits/sha-1/status"] != snap1Statuses {
		t.Fatalf("tick 3 refetched terminal statuses for unchanged head SHA: %#v", counts)
	}
	mu.Unlock()

	// Tick 4 (+90s): new commit pushed -> head.sha changes to sha-2 -> statuses immediately fetched.
	mu.Lock()
	now = now.Add(30 * time.Second)
	prUpdatedAt = now.Add(-10 * time.Second).Format(time.RFC3339)
	headSHA = "sha-2"
	mu.Unlock()
	_, _ = runTick()
	mu.Lock()
	if counts["GET /api/v1/repos/acme/looper/commits/sha-2/status"] != 1 {
		t.Fatalf("tick 4 commits/sha-2/status = %d, want 1", counts["GET /api/v1/repos/acme/looper/commits/sha-2/status"])
	}
	beforeTTLComments := counts["GET /api/v1/repos/acme/looper/issues/42/comments"]
	beforeTTLStatuses := counts["GET /api/v1/repos/acme/looper/commits/sha-2/status"]
	mu.Unlock()

	// Tick 5 (+6m): safety-net TTL expires even though updated_at/head.sha are unchanged.
	mu.Lock()
	now = now.Add(6 * time.Minute)
	commentBody = "edited without bumping updated_at"
	mu.Unlock()
	_, _ = runTick()
	mu.Lock()
	if counts["GET /api/v1/repos/acme/looper/issues/42/comments"] <= beforeTTLComments {
		t.Fatalf("tick 5 did not refresh comments after safety-net TTL")
	}
	if counts["GET /api/v1/repos/acme/looper/commits/sha-2/status"] <= beforeTTLStatuses {
		t.Fatalf("tick 5 did not refresh statuses after safety-net TTL")
	}
	mu.Unlock()
}

func TestForgejoPollCacheGuardrailsPendingCISameSecondWriteInvalidationAndIdentity(t *testing.T) {
	t.Setenv("FORGEJO_GUARD_TOKEN", "guard-secret")

	var mu sync.Mutex
	counts := map[string]int{}
	now := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	// Within the 2-second stability window of `now` -> must NOT cross-tick cache reviews/comments.
	prUpdatedAt := now.Add(-1 * time.Second).Format(time.RFC3339)
	checkStatus := "pending"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		counts[r.Method+" "+r.URL.Path]++
		curUpdatedAt := prUpdatedAt
		curCheckStatus := checkStatus
		mu.Unlock()

		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "bot", "full_name": "Bot", "email": "bot@example.test"})
		case r.URL.Path == "/api/v1/repos/acme/looper":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "acme/looper"})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"number": 42, "title": "Feature", "state": "open", "updated_at": curUpdatedAt,
				"user":      map[string]any{"id": 7, "login": "bot"},
				"head":      map[string]any{"ref": "feat", "sha": "sha-guard"},
				"base":      map[string]any{"ref": "main", "sha": "base-1"},
				"mergeable": true,
			}})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 42, "title": "Feature", "state": "open", "updated_at": curUpdatedAt,
				"user":      map[string]any{"id": 7, "login": "bot"},
				"head":      map[string]any{"ref": "feat", "sha": "sha-guard"},
				"base":      map[string]any{"ref": "main", "sha": "base-1"},
				"mergeable": true,
			})
		case r.URL.Path == "/api/v1/repos/acme/looper/issues/42/comments":
			if r.Method == http.MethodPost {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 9, "body": "posted", "user": map[string]any{"login": "bot"}})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.URL.Path == "/api/v1/repos/acme/looper/commits/sha-guard/status":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode(map[string]any{"state": curCheckStatus, "total_count": 1, "statuses": []map[string]any{{"id": 1, "context": "ci", "status": curCheckStatus}}})
		case r.URL.Path == "/api/v1/repos/acme/looper/actions/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}, "total_count": 0})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	repoPath := filepath.Join(t.TempDir(), "repo")
	cfg := config.Config{
		Providers: []config.ProviderConfig{{ID: "fj", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_GUARD_TOKEN")}},
		Projects:  []config.ProjectRefConfig{{ID: "proj", Provider: "fj", Repo: "acme/looper", RepoPath: repoPath}},
	}
	getNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	pollCache := newForgejoPollCache(getNow)
	fixAdapter := fixerGitHubAdapter{config: &cfg, forgejoPollCache: pollCache}

	runFixerView := func(baseCtx context.Context) {
		ctx := withForgejoTickSnapshot(baseCtx, newForgejoTickSnapshot(pollCache, getNow))
		if _, err := fixAdapter.ListOpenPullRequests(ctx, fixer.ListOpenPullRequestsInput{Repo: "acme/looper", CWD: repoPath}); err != nil {
			t.Fatal(err)
		}
		if _, err := fixAdapter.ViewPullRequest(ctx, fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: repoPath}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Pending CI + fresh updated_at (< 2s): neither comments nor statuses cache across ticks.
	runFixerView(context.Background())
	runFixerView(context.Background())
	mu.Lock()
	if got := counts["GET /api/v1/repos/acme/looper/issues/42/comments"]; got != 2 {
		t.Fatalf("comments count within 2s stability window = %d, want 2", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/commits/sha-guard/status"]; got != 2 {
		t.Fatalf("pending CI statuses count = %d, want 2", got)
	}

	// 2. Stabilize updated_at (> 2s old) and mark CI terminal -> tick caches both.
	now = now.Add(30 * time.Second)
	checkStatus = "success"
	mu.Unlock()

	runFixerView(context.Background())
	runFixerView(context.Background())
	mu.Lock()
	if got := counts["GET /api/v1/repos/acme/looper/issues/42/comments"]; got != 3 {
		t.Fatalf("comments count after stabilize = %d, want 3 (cached on 4th call)", got)
	}
	if got := counts["GET /api/v1/repos/acme/looper/commits/sha-guard/status"]; got != 3 {
		t.Fatalf("terminal statuses count = %d, want 3 (cached on 4th call)", got)
	}
	mu.Unlock()

	// 3. Write mutation via adapter invalidates the PR cache immediately.
	if _, err := fixAdapter.CreateIssueComment(context.Background(), fixer.IssueCommentInput{Repo: "acme/looper", IssueNumber: 42, Body: "fixed", CWD: repoPath}); err != nil {
		t.Fatal(err)
	}
	runFixerView(context.Background())
	mu.Lock()
	if got := counts["GET /api/v1/repos/acme/looper/issues/42/comments"]; got != 4 {
		t.Fatalf("comments count after write invalidation = %d, want 4", got)
	}
	mu.Unlock()

	// 4. Direct call without discovery tick snapshot (e.g. webhook / run execution) always reads live.
	if _, err := fixAdapter.ViewPullRequest(context.Background(), fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: repoPath}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if got := counts["GET /api/v1/repos/acme/looper/pulls/42"]; got != 1 {
		t.Fatalf("direct ViewPullRequest without tick snapshot GET /pulls/42 = %d, want 1", got)
	}
	mu.Unlock()

	// 5. Hosting identity sessions are isolated from legacy cache entries.
	mgr := hostingidentity.NewManager(hostingidentity.Options{
		HTTPClient: server.Client(),
		LookupEnv:  func(string) (string, bool) { return "session-tok", true },
	})
	sessionCtx, err := hostingidentity.BindResolved(hostingidentity.WithManager(context.Background(), mgr), config.ResolvedHostingIdentity{
		Name:       "bot-fixer",
		Definition: config.HostingIdentityConfig{Kind: config.HostingIdentityForgejoToken, BaseURL: server.URL, TokenEnv: "SESSION_TOK"},
		Target:     config.RepositoryIdentity{Kind: config.ProviderKindForgejo, ProviderID: "fj", BaseURL: server.URL, Repo: "acme/looper"},
		ProjectID:  "proj",
		Role:       "fixer",
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	commentsBeforeSession := counts["GET /api/v1/repos/acme/looper/issues/42/comments"]
	mu.Unlock()
	runFixerView(sessionCtx)
	mu.Lock()
	if counts["GET /api/v1/repos/acme/looper/issues/42/comments"] != commentsBeforeSession+1 {
		t.Fatalf("session-bound discovery reused legacy cache entry")
	}
	mu.Unlock()
}
