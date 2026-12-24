package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/fixer"
	"github.com/nexu-io/looper/internal/reviewer"
)

func TestForgejoAdaptersExposeConflictsChecksAndNativeReviewHandoff(t *testing.T) {
	for _, shallow := range []bool{false, true} {
		name := "full history"
		if shallow {
			name = "shallow history"
		}
		t.Run(name, func(t *testing.T) { testForgejoAdaptersExposeConflictsChecksAndNativeReviewHandoff(t, shallow) })
	}
}

func testForgejoAdaptersExposeConflictsChecksAndNativeReviewHandoff(t *testing.T, shallow bool) {
	t.Setenv("FORGEJO_TOKEN", "secret")
	cwd, baseSHA, headSHA, cleanSHA := forgejoConflictRepo(t)
	if shallow {
		source := cwd
		cwd = filepath.Join(t.TempDir(), "caller")
		forgejoMergeTestRunGit(t, source, "clone", "--depth=1", "--no-single-branch", "file://"+source, cwd)
		for _, sha := range []string{baseSHA, headSHA, cleanSHA} {
			forgejoMergeTestRunGit(t, cwd, "cat-file", "-e", sha+"^{commit}")
		}
	}
	forgejoMergeTestWriteFile(t, filepath.Join(cwd, "README.md"), "staged local work\n")
	forgejoMergeTestRunGit(t, cwd, "add", "README.md")
	forgejoMergeTestWriteFile(t, filepath.Join(cwd, "README.md"), "unstaged local work\n")
	forgejoMergeTestWriteFile(t, filepath.Join(cwd, "untracked.txt"), "keep me\n")
	forgejoMergeTestWriteFile(t, filepath.Join(cwd, ".git", "FETCH_HEAD"), "keep fetch marker\n")
	before := mergeConflictCallerSnapshot(t, cwd)
	t.Cleanup(func() {
		if after := mergeConflictCallerSnapshot(t, cwd); after != before {
			t.Fatalf("adapter conflict inspection changed caller: before=%s, after=%s", before, after)
		}
	})
	inlineReads := 0
	requested := false
	dismissed := false
	marker := "<!-- looper:review id=reviewer:loop:" + headSHA + " head=" + headSHA + " outcome=blocking -->"
	pr := map[string]any{
		"number": 42, "title": "Fix me", "state": "open", "mergeable": false,
		"html_url": "https://forge.test/acme/looper/pulls/42",
		"head":     map[string]any{"sha": headSHA, "ref": "feature"}, "base": map[string]any{"sha": baseSHA, "ref": "main"},
		"user": map[string]any{"login": "author"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}},"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42":
			_ = json.NewEncoder(w).Encode(pr)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls":
			_ = json.NewEncoder(w).Encode([]any{pr})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42.diff":
			_, _ = w.Write([]byte("diff --git a/app.go b/app.go\n"))
		case r.URL.Path == "/api/v1/repos/acme/looper/issues/42/comments":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 8, "state": "REQUEST_CHANGES", "body": marker, "commit_id": headSHA, "comments_count": 1, "user": map[string]any{"login": "reviewer"}},
				{"id": 9, "state": "COMMENT", "body": "Follow-up", "comments_count": 0, "user": map[string]any{"login": "reviewer"}},
				{"id": 10, "state": "APPROVED", "dismissed": true, "comments_count": 0, "user": map[string]any{"login": "another-reviewer"}},
			})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews/8/comments":
			inlineReads++
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 101, "body": "Fix discount", "path": "app.go", "diff_hunk": "@@ -1 +1 @@", "updated_at": "2026-09-06T00:00:00Z", "user": map[string]any{"login": "reviewer"}, "resolver": nil}})
		case strings.HasPrefix(r.URL.Path, "/api/v1/repos/acme/looper/commits/") && strings.HasSuffix(r.URL.Path, "/status"):
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "failure", "total_count": 1, "statuses": []map[string]any{{"id": 1, "context": "unit", "status": "failure", "description": "price expected 80, got 20", "target_url": "https://ci.test/unit"}}})
		case r.URL.Path == "/api/v1/repos/acme/looper/actions/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/requested_reviewers":
			var body struct {
				Reviewers []string `json:"reviewers"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Reviewers) != 1 || body.Reviewers[0] != "reviewer" {
				t.Errorf("review request body = %#v, %v", body, err)
			}
			requested = true
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews/8/dismissals":
			var body struct {
				Message string `json:"message"`
				Priors  bool   `json:"priors"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Message != "Finding withdrawn" || body.Priors {
				t.Errorf("dismissal body = %#v, %v", body, err)
			}
			dismissed = true
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 8, "dismissed": true})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	cfg := config.Config{
		Providers: []config.ProviderConfig{{ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: server.URL, TokenEnv: stringPtr("FORGEJO_TOKEN")}},
		Projects:  []config.ProjectRefConfig{{ID: "project", Provider: "forgejo", Repo: "acme/looper", RepoPath: cwd}},
	}
	ctx := context.Background()
	reviewerAdapter := reviewerGitHubAdapter{config: &cfg}
	review, err := reviewerAdapter.ViewPullRequest(ctx, reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
	if err != nil || !review.HasConflicts || review.URL != pr["html_url"] || review.HeadSHA != headSHA || review.BaseSHA != baseSHA || inlineReads != 0 {
		t.Fatalf("conflicted review detail = %#v, %v; inlineReads = %d, want conflict fast-path without inline review reads", review, err, inlineReads)
	}
	prs, err := reviewerAdapter.ListOpenPullRequests(ctx, reviewer.ListOpenPullRequestsInput{Repo: "acme/looper", CWD: cwd})
	if err != nil || len(prs) != 1 || prs[0].HasConflicts || inlineReads != 0 {
		t.Fatalf("discovery = %#v, %v; inline reads = %d, want listed PR without list-time conflict check", prs, err, inlineReads)
	}
	fixerAdapter := fixerGitHubAdapter{config: &cfg}
	fix, err := fixerAdapter.ViewPullRequest(ctx, fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
	if err != nil || !fix.HasConflicts || fix.URL != pr["html_url"] || len(fix.Checks) != 1 || fix.Checks[0]["state"] != "FAILURE" || fix.Checks[0]["url"] != "https://ci.test/unit" || fix.Checks[0]["description"] != "price expected 80, got 20" {
		t.Fatalf("fix detail = %#v, %v", fix, err)
	}
	comments, err := fixerAdapter.ListNativeReviewComments(ctx, fixer.ListNativeReviewCommentsInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
	if err != nil || len(comments) != 1 || comments[0].ReviewBody != marker || comments[0].ReviewState != "CHANGES_REQUESTED" || comments[0].ReviewAuthor != "reviewer" || comments[0].ReviewCommitID != headSHA || comments[0].IsResolved {
		t.Fatalf("native comments = %#v, %v", comments, err)
	}
	reviews, err := fixerAdapter.ListPullRequestReviews(ctx, fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
	if err != nil || len(reviews) != 3 || reviews[2].State != "DISMISSED" || inlineReads != 1 {
		t.Fatalf("reviews = %#v, %v; inline reads = %d", reviews, err, inlineReads)
	}
	if err := fixerAdapter.AddPullRequestReviewers(ctx, fixer.PullRequestReviewersInput{Repo: "acme/looper", PRNumber: 42, Reviewers: []string{"reviewer"}, CWD: cwd}); err != nil || !requested {
		t.Fatalf("re-request = %v, requested = %v", err, requested)
	}
	if err := fixerAdapter.DismissReview(ctx, fixer.DismissReviewInput{Repo: "acme/looper", PRNumber: 42, ReviewID: 8, Message: "Finding withdrawn", CWD: cwd}); err != nil || !dismissed {
		t.Fatalf("dismiss = %v, dismissed = %v", err, dismissed)
	}
	// The same remote false can mean CHECKING, ERROR or WIP. When the exact
	// commits merge cleanly neither runner should advertise a conflict, and the
	// reviewer adapter loads checks, review decision, and inline comments.
	pr["head"] = map[string]any{"sha": cleanSHA, "ref": "clean"}
	cleanReview, err := reviewerAdapter.ViewPullRequest(ctx, reviewer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
	if err != nil || cleanReview.HasConflicts || !strings.Contains(cleanReview.ChecksSummary, "FAILURE") || cleanReview.URL != pr["html_url"] || cleanReview.ReviewDecision != "CHANGES_REQUESTED" || len(cleanReview.Comments) != 1 || inlineReads != 2 {
		t.Fatalf("false mergeability on clean reviewer PR = %#v, %v; inlineReads = %d", cleanReview, err, inlineReads)
	}
	cleanFix, err := fixerAdapter.ViewPullRequest(ctx, fixer.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: cwd})
	if err != nil || cleanFix.HasConflicts {
		t.Fatalf("false mergeability on clean fixer PR = %#v, %v", cleanFix, err)
	}

}
