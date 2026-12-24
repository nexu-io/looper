package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/fixer"
	"github.com/nexu-io/looper/internal/forge"
	"github.com/nexu-io/looper/internal/loops/failureclass"
	"github.com/nexu-io/looper/internal/reviewer"
	"github.com/nexu-io/looper/internal/storage"
)

func TestForgejoConflictProcessLaunchFailuresPreserveRetryPolicy(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"inspect commits for merge conflict check", "check merge conflicts"} {
		for _, tc := range []struct {
			name     string
			errno    syscall.Errno
			boundary failureclass.Boundary
			kind     failureclass.Kind
		}{
			{"EAGAIN", syscall.EAGAIN, failureclass.BoundaryGitRemote, failureclass.RetryableTransient},
			{"ENOMEM", syscall.ENOMEM, failureclass.BoundaryGitRemote, failureclass.RetryableTransient},
			{"EMFILE", syscall.EMFILE, failureclass.BoundaryGitRemote, failureclass.RetryableTransient},
			{"ENFILE", syscall.ENFILE, failureclass.BoundaryGitRemote, failureclass.RetryableTransient},
			{"ETXTBSY", syscall.ETXTBSY, failureclass.BoundaryGitRemote, failureclass.RetryableTransient},
			{"ENOENT", syscall.ENOENT, failureclass.BoundaryGitLocal, failureclass.NonRetryable},
			{"EACCES", syscall.EACCES, failureclass.BoundaryGitLocal, failureclass.NonRetryable},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				// Match shell.Run's wrapped start error, retaining the underlying
				// errno through the cat-file / merge-tree operation context.
				err := withForgejoConflictBoundary(fmt.Errorf("%s: %w", operation, fmt.Errorf("start command: %w", &os.PathError{Op: "fork/exec", Path: "/configured/git", Err: tc.errno})))
				var boundaryErr *failureclass.BoundaryError
				if !errors.As(err, &boundaryErr) || boundaryErr.Boundary != tc.boundary {
					t.Fatalf("boundary = %v; want %s", err, tc.boundary)
				}
				for _, runner := range []failureclass.RunnerKind{failureclass.RunnerReviewer, failureclass.RunnerFixer} {
					if got := failureclass.Classify(err, failureclass.Context{Runner: runner, Boundary: failureclass.BoundaryGitHubAPI}); got != tc.kind {
						t.Fatalf("%s launch classification = %s, want %s", runner, got, tc.kind)
					}
				}
			})
		}
	}
}

func TestForgejoConflictAdapterFailuresKeepOperationBoundary(t *testing.T) {
	t.Setenv("FORGEJO_CONFLICT_TOKEN", "test-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case strings.HasSuffix(r.URL.Path, "/pulls/42"):
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 42, "state": "open", "mergeable": false, "head": map[string]any{"sha": strings.Repeat("a", 40)}, "base": map[string]any{"sha": strings.Repeat("b", 40)}})
		case strings.HasSuffix(r.URL.Path, ".diff"):
			_, _ = w.Write([]byte("diff --git a/app.go b/app.go\n"))
		case strings.Contains(r.URL.Path, "/commits/") && strings.HasSuffix(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"state":"","total_count":0,"statuses":[]}`))
		case strings.HasSuffix(r.URL.Path, "/actions/runs"):
			_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, script string
		boundary     failureclass.Boundary
		kind         failureclass.Kind
	}{
		{"remote fetch closes", "#!/bin/sh\ncase \"$1\" in\ncat-file) while read object; do echo \"$object missing\"; done;;\nfetch) echo 'Connection closed by 172.16.1.8 port 22' >&2; exit 128;;\n*) exit 129;;\nesac\n", failureclass.BoundaryGitRemote, failureclass.RetryableTransient},
		{"missing configured Git", "", failureclass.BoundaryGitLocal, failureclass.NonRetryable},
		{"unsupported merge-tree", "#!/bin/sh\ncase \"$1\" in\ncat-file) while read object; do echo \"$object commit\"; done;;\nrev-parse) echo false;;\nmerge-tree) echo 'unknown option write-tree' >&2; exit 129;;\n*) exit 129;;\nesac\n", failureclass.BoundaryGitLocal, failureclass.NonRetryable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitPath := filepath.Join(t.TempDir(), "missing-git")
			if tc.script != "" {
				gitPath = forgejoMergeTestWriteFakeGit(t, tc.script)
			}
			cwd := t.TempDir()
			cfg := config.Config{
				Tools:     config.ToolPathsConfig{GitPath: &gitPath},
				Providers: []config.ProviderConfig{{ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_CONFLICT_TOKEN")}},
				Projects:  []config.ProjectRefConfig{{ID: "project", Provider: "forgejo", Repo: "acme/looper", RepoPath: cwd}},
			}
			for _, runner := range []failureclass.RunnerKind{failureclass.RunnerReviewer, failureclass.RunnerFixer} {
				t.Run(string(runner), func(t *testing.T) {
					var err error
					if runner == failureclass.RunnerReviewer {
						_, err = (reviewerGitHubAdapter{config: &cfg}).ViewPullRequest(context.Background(), reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
					} else {
						_, err = (fixerGitHubAdapter{config: &cfg}).ViewPullRequest(context.Background(), fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
					}
					var boundaryErr *failureclass.BoundaryError
					if !errors.As(err, &boundaryErr) || boundaryErr.Boundary != tc.boundary {
						t.Fatalf("adapter error = %v; want explicit %s boundary", err, tc.boundary)
					}
					if got := failureclass.Classify(err, failureclass.Context{Runner: runner, Step: "discover_pr", Boundary: failureclass.BoundaryGitHubAPI}); got != tc.kind {
						t.Fatalf("adapter→failureclass = %s, want %s: %v", got, tc.kind, err)
					}
				})
			}
		})
	}
}

func TestForgejoConflictChecksRespectGitConfigurationAndUnknownState(t *testing.T) {
	t.Parallel()
	cwd, base, head, _ := forgejoConflictRepo(t)
	missingGit := filepath.Join(t.TempDir(), "missing-configured-git")
	cfg := config.Config{Tools: config.ToolPathsConfig{GitPath: &missingGit}, Projects: []config.ProjectRefConfig{{Repo: "acme/looper", RepoPath: cwd}}}
	no, yes := false, true
	for _, mergeable := range []*bool{nil, &yes} {
		got, err := forgejoPullRequestHasConflicts(context.Background(), &cfg, "acme/looper", "", forge.PullRequest{State: "open", Mergeable: mergeable})
		if err != nil || got {
			t.Fatalf("unknown/true mergeability = %v, %v; must not invoke Git", got, err)
		}
	}
	pr := forge.PullRequest{State: "open", Mergeable: &no, Head: forge.BranchRef{SHA: head}, Base: forge.BranchRef{SHA: base}}
	if got, err := forgejoPullRequestHasConflicts(context.Background(), &cfg, "acme/looper", "", pr); err == nil || got || !strings.Contains(err.Error(), missingGit) {
		t.Fatalf("configured Git unavailable = %v, %v; want configured-path error, not conflict", got, err)
	}
	cfg.Tools.GitPath = nil
	if got, err := forgejoPullRequestHasConflicts(context.Background(), &cfg, "acme/looper", "", pr); err != nil || !got {
		t.Fatalf("project CWD fallback = %v, %v; want confirmed conflict", got, err)
	}
}

func TestForgejoListPullRequestsDefersExactConflictChecks(t *testing.T) {
	t.Setenv("FORGEJO_CONFLICT_TOKEN", "test-token")
	missingGit := filepath.Join(t.TempDir(), "missing-configured-git")
	requestedReviewer := map[string]any{"id": 7, "login": "reviewer"}
	draft := map[string]any{
		"number": 1, "title": "WIP", "state": "open", "draft": true, "mergeable": false,
		"head":                map[string]any{"sha": strings.Repeat("a", 40), "ref": "wip"},
		"base":                map[string]any{"sha": strings.Repeat("b", 40), "ref": "main"},
		"user":                map[string]any{"login": "alice"},
		"requested_reviewers": []map[string]any{requestedReviewer},
	}
	ready := map[string]any{
		"number": 2, "title": "Ready", "state": "open", "mergeable": true,
		"head":                map[string]any{"sha": strings.Repeat("c", 40), "ref": "ready"},
		"base":                map[string]any{"sha": strings.Repeat("b", 40), "ref": "main"},
		"user":                map[string]any{"login": "bob"},
		"requested_reviewers": []map[string]any{requestedReviewer},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}},"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls":
			_ = json.NewEncoder(w).Encode([]any{draft, ready})
		default:
			_ = json.NewEncoder(w).Encode([]any{})
		}
	}))
	defer server.Close()
	cwd := t.TempDir()
	cfg := config.Config{
		Tools:     config.ToolPathsConfig{GitPath: &missingGit},
		Providers: []config.ProviderConfig{{ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_CONFLICT_TOKEN")}},
		Projects:  []config.ProjectRefConfig{{ID: "project", Provider: "forgejo", Repo: "acme/looper", RepoPath: cwd}},
	}
	adapter := reviewerGitHubAdapter{config: &cfg}
	ctx := context.Background()
	assertListed := func(t *testing.T, prs []reviewer.PullRequestSummary, err error) {
		t.Helper()
		if err != nil || len(prs) != 2 || prs[0].Number != 1 || !prs[0].IsDraft || prs[1].Number != 2 || prs[0].HasConflicts || prs[1].HasConflicts {
			t.Fatalf("listed = %#v, %v; want both PRs without aborting on the mergeable=false draft", prs, err)
		}
	}
	open, err := adapter.ListOpenPullRequests(ctx, reviewer.ListOpenPullRequestsInput{Repo: "acme/looper", CWD: cwd})
	assertListed(t, open, err)
	requested, err := adapter.ListReviewRequestedPullRequests(ctx, reviewer.ListReviewRequestedPullRequestsInput{Repo: "acme/looper", CWD: cwd, Reviewer: "reviewer"})
	assertListed(t, requested, err)
}

func forgejoConflictRepo(t *testing.T) (cwd, base, conflictedHead, cleanHead string) {
	t.Helper()
	cwd = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = cwd
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(cwd, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "Looper Test")
	git("config", "user.email", "test@example.com")
	git("config", "commit.gpgsign", "false")
	write("README.md", "original\n")
	git("add", ".")
	git("commit", "-m", "initial")
	initial := git("rev-parse", "HEAD")
	git("checkout", "-b", "feature")
	write("README.md", "feature\n")
	git("add", ".")
	git("commit", "-m", "feature")
	conflictedHead = git("rev-parse", "HEAD")
	git("checkout", "-b", "clean", initial)
	write("new.txt", "independent change\n")
	git("add", ".")
	git("commit", "-m", "clean feature")
	cleanHead = git("rev-parse", "HEAD")
	git("checkout", "main")
	write("README.md", "main\n")
	git("add", ".")
	git("commit", "-m", "base advances")
	base = git("rev-parse", "HEAD")
	return cwd, base, conflictedHead, cleanHead
}

func TestForgejoReviewerViewPullRequestSkipsExpensiveReadsOnClosedAndConflictedPRs(t *testing.T) {
	t.Setenv("FORGEJO_FASTPATH_TOKEN", "test-token")

	t.Run("closed PR skips comments, reviews, checks, and git conflict check", func(t *testing.T) {
		var mu sync.Mutex
		counts := map[string]int{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			counts[r.Method+" "+r.URL.Path]++
			mu.Unlock()
			switch r.URL.Path {
			case "/api/v1/repos/acme/looper/pulls/42":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"number": 42, "title": "Closed feature", "body": "PR body", "state": "closed", "mergeable": false,
					"html_url":            "https://forge.test/acme/looper/pulls/42",
					"head":                map[string]any{"ref": "feature", "sha": strings.Repeat("a", 40)},
					"base":                map[string]any{"ref": "main", "sha": strings.Repeat("b", 40)},
					"user":                map[string]any{"id": 1, "login": "alice"},
					"labels":              []map[string]any{{"id": 1, "name": "looper:review"}},
					"requested_reviewers": []map[string]any{{"id": 7, "login": "reviewer"}},
				})
			default:
				t.Errorf("closed PR ViewPullRequest should not call %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
			}
		}))
		defer server.Close()

		missingGit := filepath.Join(t.TempDir(), "missing-git")
		cwd := t.TempDir()
		cfg := config.Config{
			Tools:     config.ToolPathsConfig{GitPath: &missingGit},
			Providers: []config.ProviderConfig{{ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_FASTPATH_TOKEN")}},
			Projects:  []config.ProjectRefConfig{{ID: "project", Provider: "forgejo", Repo: "acme/looper", RepoPath: cwd}},
		}
		adapter := reviewerGitHubAdapter{config: &cfg}
		detail, err := adapter.ViewPullRequest(context.Background(), reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
		if err != nil {
			t.Fatalf("ViewPullRequest() error = %v", err)
		}
		if detail.State != "closed" || detail.HeadSHA != strings.Repeat("a", 40) || detail.BaseSHA != strings.Repeat("b", 40) || detail.HasConflicts {
			t.Fatalf("closed detail = %#v", detail)
		}
		if detail.Author != "alice" || len(detail.Labels) != 1 || detail.Labels[0] != "looper:review" || len(detail.ReviewRequests) != 1 || detail.ReviewRequests[0] != "reviewer" {
			t.Fatalf("closed detail metadata = %#v", detail)
		}
		if detail.Reviews == nil || len(detail.Reviews) != 0 {
			t.Fatalf("closed detail.Reviews = %#v, want non-nil empty slice", detail.Reviews)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(counts) != 1 || counts["GET /api/v1/repos/acme/looper/pulls/42"] != 1 {
			t.Fatalf("closed PR HTTP calls = %#v, want only GET /pulls/42", counts)
		}
	})

	t.Run("conflicted PR skips N+1 reviews and checks while keeping BaseSHA and IssueComments", func(t *testing.T) {
		cwd, baseSHA, conflictedHead, cleanHead := forgejoConflictRepo(t)
		var mu sync.Mutex
		counts := map[string]int{}
		currentHead := conflictedHead
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			counts[r.Method+" "+r.URL.Path]++
			head := currentHead
			mu.Unlock()
			switch r.URL.Path {
			case "/swagger.v1.json":
				_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
			case "/api/v1/repos/acme/looper/pulls/42":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"number": 42, "title": "Conflicted PR", "body": "Body", "state": "open", "mergeable": false,
					"html_url":            "https://forge.test/acme/looper/pulls/42",
					"head":                map[string]any{"ref": "feature", "sha": head},
					"base":                map[string]any{"ref": "main", "sha": baseSHA},
					"user":                map[string]any{"id": 1, "login": "alice"},
					"labels":              []map[string]any{{"id": 1, "name": "looper:review"}},
					"requested_reviewers": []map[string]any{{"id": 7, "login": "reviewer"}},
				})
			case "/api/v1/repos/acme/looper/issues/42/comments":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 50, "body": "<!-- looper:conflict-notice id=existing -->", "user": map[string]any{"login": "reviewer"}},
				})
			case "/api/v1/repos/acme/looper/pulls/42/reviews":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 10, "state": "COMMENT", "body": "prior", "commit_id": head, "comments_count": 1, "user": map[string]any{"login": "reviewer"}},
				})
			case "/api/v1/repos/acme/looper/pulls/42/reviews/10/comments":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 101, "body": "inline", "path": "README.md", "user": map[string]any{"login": "reviewer"}},
				})
			case "/api/v1/repos/acme/looper/commits/" + cleanHead + "/status":
				w.Header().Set("X-Total-Count", "1")
				_ = json.NewEncoder(w).Encode(map[string]any{"state": "success", "total_count": 1, "statuses": []map[string]any{{"id": 1, "context": "ci", "status": "success"}}})
			case "/api/v1/repos/acme/looper/actions/runs":
				_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}, "total_count": 0})
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		cfg := config.Config{
			Providers: []config.ProviderConfig{{ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_FASTPATH_TOKEN")}},
			Projects:  []config.ProjectRefConfig{{ID: "project", Provider: "forgejo", Repo: "acme/looper", RepoPath: cwd}},
		}
		adapter := reviewerGitHubAdapter{config: &cfg}
		detail, err := adapter.ViewPullRequest(context.Background(), reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
		if err != nil {
			t.Fatalf("conflicted ViewPullRequest() error = %v", err)
		}
		if !detail.HasConflicts || detail.State != "open" || detail.HeadSHA != conflictedHead || detail.BaseSHA != baseSHA {
			t.Fatalf("conflicted detail = %#v", detail)
		}
		if len(detail.ReviewRequests) != 1 || detail.ReviewRequests[0] != "reviewer" || len(detail.IssueComments) != 1 {
			t.Fatalf("conflicted detail requests/comments = %#v", detail)
		}
		if detail.Reviews == nil || len(detail.Reviews) != 0 {
			t.Fatalf("conflicted detail.Reviews = %#v, want non-nil empty slice", detail.Reviews)
		}
		mu.Lock()
		if counts["GET /api/v1/repos/acme/looper/pulls/42/reviews"] != 0 ||
			counts["GET /api/v1/repos/acme/looper/pulls/42/reviews/10/comments"] != 0 ||
			counts["GET /api/v1/repos/acme/looper/actions/runs"] != 0 ||
			counts["GET /api/v1/repos/acme/looper/issues/42/comments"] != 1 {
			t.Fatalf("conflicted PR HTTP calls = %#v, want zero reviews/checks and 1 issue comments", counts)
		}
		// Now switch to a clean head with mergeable=false (Forgejo CHECKING/WIP false):
		// ViewPullRequest must load full reviews, inline comments, and commit checks.
		currentHead = cleanHead
		mu.Unlock()

		cleanDetail, err := adapter.ViewPullRequest(context.Background(), reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
		if err != nil {
			t.Fatalf("clean ViewPullRequest() error = %v", err)
		}
		if cleanDetail.HasConflicts || len(cleanDetail.Reviews) != 1 || len(cleanDetail.Comments) != 1 || !strings.Contains(cleanDetail.ChecksSummary, "SUCCESS") {
			t.Fatalf("clean detail = %#v", cleanDetail)
		}
	})
}

func TestForgejoReviewerConflictedHoldOffCommentIntegration(t *testing.T) {
	t.Setenv("FORGEJO_HOLDOFF_TOKEN", "test-token")
	cwd, baseSHA, conflictedHead, _ := forgejoConflictRepo(t)

	var mu sync.Mutex
	counts := map[string]int{}
	postedComments := []map[string]any{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		counts[r.Method+" "+r.URL.Path]++
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "reviewer-bot"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 42, "title": "Conflicted PR", "body": "Body", "state": "open", "mergeable": false,
				"html_url":            "https://forge.test/acme/looper/pulls/42",
				"head":                map[string]any{"ref": "feature", "sha": conflictedHead},
				"base":                map[string]any{"ref": "main", "sha": baseSHA},
				"user":                map[string]any{"id": 1, "login": "alice"},
				"requested_reviewers": []map[string]any{{"id": 7, "login": "reviewer-bot"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/issues/42/comments":
			mu.Lock()
			snapshot := append([]map[string]any(nil), postedComments...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(snapshot)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/issues/42/comments":
			var body struct {
				Body string `json:"body"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode comment body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			id := int64(100 + len(postedComments))
			comment := map[string]any{
				"id":       id,
				"body":     body.Body,
				"html_url": fmt.Sprintf("https://forge.test/acme/looper/issues/42#issuecomment-%d", id),
				"user":     map[string]any{"id": 7, "login": "reviewer-bot"},
			}
			postedComments = append(postedComments, comment)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(comment)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/repos/acme/looper/issues/42/reactions":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("conflicted reviewer run should not call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	cfg := config.Config{
		Providers: []config.ProviderConfig{{ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_HOLDOFF_TOKEN")}},
		Projects:  []config.ProjectRefConfig{{ID: "proj_1", Provider: "forgejo", Repo: "acme/looper", RepoPath: cwd}},
	}
	nowTime := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	nowISO := nowTime.Format(time.RFC3339Nano)

	runConflictedPass := func(t *testing.T, dbName string) reviewer.ProcessResult {
		t.Helper()
		db := openMigratedCoordinator(t, filepath.Join(t.TempDir(), dbName), t.TempDir())
		repos := storage.NewRepositories(db.DB())
		ctx := context.Background()
		if err := repos.Projects.Upsert(ctx, storage.ProjectRecord{
			ID: "proj_1", Name: "acme/looper", RepoPath: cwd, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			t.Fatal(err)
		}
		repo := "acme/looper"
		prNum := int64(42)
		target := "pr:acme/looper:42"
		loopMeta := `{"followUpdates":true,"reviewEngagement":{"enabled":true}}`
		if err := repos.Loops.Upsert(ctx, storage.LoopRecord{
			ID: "loop_1", ProjectID: "proj_1", Type: "reviewer", TargetType: "pull_request", TargetID: &target,
			Repo: &repo, PRNumber: &prNum, Status: "running", MetadataJSON: &loopMeta, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			t.Fatal(err)
		}
		projectID := "proj_1"
		loopID := "loop_1"
		lockKey := storage.PullRequestLockKey(projectID, repo, prNum)
		queueItem := storage.QueueItemRecord{
			ID: "queue_1", ProjectID: &projectID, LoopID: &loopID, Type: "reviewer", TargetType: "pull_request",
			TargetID: target, Repo: &repo, PRNumber: &prNum, DedupeKey: "reviewer:proj_1:loop_1:acme/looper:42",
			Priority: storage.QueuePriorityReviewer, Status: "running", AvailableAt: nowISO, MaxAttempts: 3, LockKey: &lockKey, CreatedAt: nowISO, UpdatedAt: nowISO,
		}
		if err := repos.Queue.Upsert(ctx, queueItem); err != nil {
			t.Fatal(err)
		}
		runner := reviewer.New(reviewer.Options{
			DB:                 db.DB(),
			Repos:              repos,
			GitHub:             reviewerGitHubAdapter{config: &cfg},
			CustomInstructions: &cfg,
			Now:                func() time.Time { return nowTime },
		})
		res, err := runner.ProcessClaimedItem(ctx, queueItem)
		if err != nil {
			t.Fatalf("ProcessClaimedItem() error = %v", err)
		}
		return res
	}

	// Pass 1: fresh DB and no remote notice yet -> skips conflicted and posts 1 hold-off comment,
	// without calling /reviews, /reviews/*/comments, /status, /actions/runs, or re-fetching /pulls/42.
	res1 := runConflictedPass(t, "pass1.sqlite")
	if res1.Status != "skipped" || !strings.Contains(res1.Summary, "Skipped conflicted") {
		t.Fatalf("pass 1 result = %#v, want conflicted skip", res1)
	}
	mu.Lock()
	if len(postedComments) != 1 || !strings.Contains(postedComments[0]["body"].(string), "<!-- looper:conflict-notice id=") {
		t.Fatalf("pass 1 postedComments = %#v, want 1 conflict-notice comment", postedComments)
	}
	if counts["GET /api/v1/repos/acme/looper/pulls/42"] != 1 {
		t.Fatalf("pass 1 GET /pulls/42 = %d, want 1 (engagement backfill must not re-call ViewPullRequest)", counts["GET /api/v1/repos/acme/looper/pulls/42"])
	}
	mu.Unlock()

	// Pass 2: brand-new DB (simulating DB reset or notification pruning) while the first pass's
	// conflict-notice comment exists on Forgejo -> remote IssueComments dedupe prevents duplicate post!
	res2 := runConflictedPass(t, "pass2.sqlite")
	if res2.Status != "skipped" || !strings.Contains(res2.Summary, "Skipped conflicted") {
		t.Fatalf("pass 2 result = %#v, want conflicted skip", res2)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(postedComments) != 1 {
		t.Fatalf("pass 2 postedComments count = %d, want 1 (remote conflict-notice dedupe failed)", len(postedComments))
	}
	if counts["POST /api/v1/repos/acme/looper/issues/42/comments"] != 1 {
		t.Fatalf("POST issue comments = %d, want 1 across both passes", counts["POST /api/v1/repos/acme/looper/issues/42/comments"])
	}
	if counts["GET /api/v1/repos/acme/looper/pulls/42"] != 2 {
		t.Fatalf("total GET /pulls/42 = %d, want 2 (1 per pass)", counts["GET /api/v1/repos/acme/looper/pulls/42"])
	}
}

func TestForgejoReviewerLoadPullRequestReviewsReturnsSubmittedReviewsOnClosedAndConflictedPRs(t *testing.T) {
	t.Setenv("FORGEJO_LOAD_REVIEWS_TOKEN", "test-token")
	cwd, baseSHA, conflictedHead, _ := forgejoConflictRepo(t)
	missingGit := filepath.Join(t.TempDir(), "missing-git")

	for _, tc := range []struct {
		name  string
		state string
	}{
		{name: "closed PR", state: "closed"},
		{name: "conflicted open PR", state: "open"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			counts := map[string]int{}
			marker := "<!-- looper:review id=reviewer:loop_1:" + conflictedHead + " head=" + conflictedHead + " outcome=blocking -->"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				counts[r.Method+" "+r.URL.Path]++
				mu.Unlock()
				switch r.URL.Path {
				case "/swagger.v1.json":
					_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
				case "/api/v1/repos/acme/looper/pulls/42":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"number": 42, "title": "PR", "state": tc.state, "mergeable": false,
						"head": map[string]any{"ref": "feature", "sha": conflictedHead},
						"base": map[string]any{"ref": "main", "sha": baseSHA},
						"user": map[string]any{"id": 1, "login": "alice"},
					})
				case "/api/v1/repos/acme/looper/pulls/42/reviews":
					_ = json.NewEncoder(w).Encode([]map[string]any{
						{"id": 10, "state": "REQUEST_CHANGES", "body": marker, "commit_id": conflictedHead, "comments_count": 2, "user": map[string]any{"login": "reviewer-bot"}},
					})
				default:
					t.Errorf("LoadPullRequestReviews on %s should not call %s %s", tc.name, r.Method, r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			defer server.Close()

			// Missing Git path proves LoadPullRequestReviews does not run git merge-tree either.
			cfg := config.Config{
				Tools:     config.ToolPathsConfig{GitPath: &missingGit},
				Providers: []config.ProviderConfig{{ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_LOAD_REVIEWS_TOKEN")}},
				Projects:  []config.ProjectRefConfig{{ID: "proj", Provider: "forgejo", Repo: "acme/looper", RepoPath: cwd}},
			}
			adapter := reviewerGitHubAdapter{config: &cfg}
			reviews, err := adapter.LoadPullRequestReviews(context.Background(), reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
			if err != nil {
				t.Fatalf("LoadPullRequestReviews() error = %v", err)
			}
			if len(reviews) != 1 {
				t.Fatalf("reviews = %#v, want 1 submitted review", reviews)
			}
			if body, _ := reviews[0]["body"].(string); body != marker {
				t.Fatalf("review body = %q, want %q", body, marker)
			}
			if state, _ := reviews[0]["state"].(string); state != "CHANGES_REQUESTED" {
				t.Fatalf("review state = %q, want CHANGES_REQUESTED", state)
			}
			mu.Lock()
			defer mu.Unlock()
			if counts["GET /api/v1/repos/acme/looper/pulls/42"] != 1 ||
				counts["GET /api/v1/repos/acme/looper/pulls/42/reviews"] != 1 ||
				counts["GET /api/v1/repos/acme/looper/pulls/42/reviews/10/comments"] != 0 ||
				counts["GET /api/v1/repos/acme/looper/actions/runs"] != 0 ||
				counts["GET /api/v1/repos/acme/looper/issues/42/comments"] != 0 {
				t.Fatalf("HTTP calls = %#v, want only /pulls/42 + /reviews (+ swagger)", counts)
			}
		})
	}
}
