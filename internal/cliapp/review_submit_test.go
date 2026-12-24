package cliapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/diffanchor"
	"github.com/nexu-io/looper/internal/disclosure"
	"github.com/nexu-io/looper/internal/domain"
	"github.com/nexu-io/looper/internal/forge"
	githubinfra "github.com/nexu-io/looper/internal/infra/github"
	"github.com/nexu-io/looper/internal/infra/shell"
	"github.com/nexu-io/looper/internal/outboundguard"
	"github.com/nexu-io/looper/internal/reviewengagement"
	"github.com/nexu-io/looper/internal/storage"
	"github.com/spf13/cobra"
)

var commentOnlyReviewPolicy = config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventComment, Blocking: config.ReviewerReviewEventComment}
var decisionReviewPolicy = config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventApprove, Blocking: config.ReviewerReviewEventRequestChanges}

func TestValidateExpectedBaseCommit(t *testing.T) {
	t.Parallel()
	if err := validateExpectedBaseCommit("abc123", "ABC123"); err != nil {
		t.Fatalf("validateExpectedBaseCommit() error = %v", err)
	}
	if err := validateExpectedBaseCommit("", "abc123"); err != nil {
		t.Fatalf("validateExpectedBaseCommit(empty expected) error = %v, want nil", err)
	}
	if err := validateExpectedBaseCommit("abc123", "def456"); err == nil || !strings.Contains(err.Error(), "expected base commit") {
		t.Fatalf("validateExpectedBaseCommit(mismatch) error = %v, want base drift failure", err)
	}
}

func TestForgejoReviewSubmitGatewayReusesMatchingNativeReviewMarker(t *testing.T) {
	t.Parallel()
	marker := "<!-- looper:review id=reviewer:loop:head head=head outcome=blocking -->"
	reviews := []map[string]any{}
	publishCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "reviewer"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			_ = json.NewEncoder(w).Encode(reviews)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments"):
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			publishCalls++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode review payload: %v", err)
			}
			review := map[string]any{"id": 9, "state": "REQUEST_CHANGES", "body": payload["body"], "commit_id": "head", "user": map[string]any{"login": "reviewer"}}
			reviews = append(reviews, review)
			_ = json.NewEncoder(w).Encode(review)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := forge.NewForgejoClient(forge.RepositoryRef{ProviderID: "forgejo", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
	if err != nil {
		t.Fatalf("NewForgejoClient() error = %v", err)
	}
	gateway := forgejoReviewSubmitGateway{client: client, stamper: disclosure.FromConfig(config.Config{})}
	input := githubinfra.SubmitReviewInput{PRNumber: 42, Event: "REQUEST_CHANGES", Body: "Blocking issue\n\n" + marker, CommitID: "head"}
	if err := gateway.SubmitReview(context.Background(), input); err != nil {
		t.Fatalf("first SubmitReview() error = %v", err)
	}
	if err := gateway.SubmitReview(context.Background(), input); err != nil {
		t.Fatalf("retry SubmitReview() error = %v", err)
	}
	if publishCalls != 1 {
		t.Fatalf("publish calls = %d, want one native review", publishCalls)
	}
}

func TestForgejoReviewSubmitGatewayDoesNotReuseOtherAuthorsMatchingMarker(t *testing.T) {
	t.Parallel()
	marker := "<!-- looper:review id=reviewer:loop:head head=head outcome=blocking -->"
	reviews := []map[string]any{
		{"id": 8, "state": "REQUEST_CHANGES", "body": "Blocking issue\n\n" + marker, "commit_id": "head", "user": map[string]any{"login": "other-bot"}},
	}
	publishCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "reviewer"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			_ = json.NewEncoder(w).Encode(reviews)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments"):
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			publishCalls++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode review payload: %v", err)
			}
			review := map[string]any{"id": 9, "state": "REQUEST_CHANGES", "body": payload["body"], "commit_id": "head", "user": map[string]any{"login": "reviewer"}}
			reviews = append(reviews, review)
			_ = json.NewEncoder(w).Encode(review)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := forge.NewForgejoClient(forge.RepositoryRef{ProviderID: "forgejo", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
	if err != nil {
		t.Fatalf("NewForgejoClient() error = %v", err)
	}
	gateway := forgejoReviewSubmitGateway{client: client, stamper: disclosure.FromConfig(config.Config{})}
	input := githubinfra.SubmitReviewInput{PRNumber: 42, Event: "REQUEST_CHANGES", Body: "Blocking issue\n\n" + marker, CommitID: "head"}
	if err := gateway.SubmitReview(context.Background(), input); err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if publishCalls != 1 {
		t.Fatalf("publish calls = %d, want one native review for the current author", publishCalls)
	}
}

func TestForgejoReviewSubmitGatewayNormalizesInvalidAnchorsBeforePublish(t *testing.T) {
	t.Parallel()
	var published map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "reviewer"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			if err := json.NewDecoder(r.Body).Decode(&published); err != nil {
				t.Fatalf("decode review payload: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 9, "state": "COMMENT", "body": published["body"], "commit_id": "head", "user": map[string]any{"login": "reviewer"}})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := forge.NewForgejoClient(forge.RepositoryRef{ProviderID: "forgejo", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
	if err != nil {
		t.Fatalf("NewForgejoClient() error = %v", err)
	}
	diff := "diff --git a/app.go b/app.go\n@@ -1,1 +1,1 @@\n-old\n+new\n"
	anchors := diffanchor.Parse(diff)
	gateway := forgejoReviewSubmitGateway{client: client, stamper: disclosure.FromConfig(config.Config{})}
	err = gateway.SubmitReview(context.Background(), githubinfra.SubmitReviewInput{
		PRNumber: 42,
		Event:    "COMMENT",
		Body:     "Needs work\n<!-- looper:review id=reviewer:loop:head head=head outcome=non_blocking -->",
		CommitID: "head",
		Comments: []githubinfra.ReviewComment{
			{Body: "Valid inline", Path: "app.go", Line: 1, Side: "RIGHT"},
			{Body: "Invalid inline", Path: "missing.go", Line: 99, Side: "RIGHT"},
		},
		Anchors: &anchors,
	})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if published == nil {
		t.Fatal("expected Forgejo review payload")
	}
	comments, _ := published["comments"].([]any)
	if len(comments) != 1 {
		t.Fatalf("published comments = %#v, want only the valid anchor", published["comments"])
	}
	valid, _ := comments[0].(map[string]any)
	if path, _ := valid["path"].(string); path != "app.go" {
		t.Fatalf("valid comment path = %#v, want app.go", valid)
	}
	body, _ := published["body"].(string)
	if !strings.Contains(body, "Invalid inline") || !strings.Contains(body, "missing.go") {
		t.Fatalf("body = %q, want downgraded invalid anchor preserved at top level", body)
	}
}

func TestValidateExpectedHeadCommit(t *testing.T) {
	t.Parallel()

	if err := validateExpectedHeadCommit("abc123", "ABC123"); err != nil {
		t.Fatalf("validateExpectedHeadCommit() error = %v", err)
	}
	if err := validateExpectedHeadCommit("", "abc123"); err == nil || !strings.Contains(err.Error(), "requires --commit-id") {
		t.Fatalf("validateExpectedHeadCommit(empty) error = %v, want commit-id requirement", err)
	}
	if err := validateExpectedHeadCommit("abc123", "def456"); err == nil || !strings.Contains(err.Error(), "expected head commit abc123 but PR head is def456") {
		t.Fatalf("validateExpectedHeadCommit(stale) error = %v, want stale head failure", err)
	}
}

func TestTrustedManualReviewerRunRequiresMatchingManualLoop(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), filepath.Join(root, "looper.sqlite"), storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("MigrationRunner.RunPending() error = %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-04-11T12:00:00.000Z"
	repo := "acme/looper"
	prNumber := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{ID: "project_1", Name: "Project", RepoPath: "/tmp/project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Projects.Upsert(project_1) error = %v", err)
	}
	manualMetadata := `{"manual":true}`
	autoMetadata := `{"manual":false}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_manual", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &manualMetadata, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(loop_manual) error = %v", err)
	}
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_auto", Seq: 2, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &autoMetadata, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(loop_auto) error = %v", err)
	}
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_old_manual", Seq: 3, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "completed", MetadataJSON: &manualMetadata, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(loop_old_manual) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{ID: "run_manual", LoopID: "loop_manual", Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Runs.Upsert(run_manual) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{ID: "run_auto", LoopID: "loop_auto", Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Runs.Upsert(run_auto) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{ID: "run_old_manual", LoopID: "loop_old_manual", Status: "success", StartedAt: now, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Runs.Upsert(run_old_manual) error = %v", err)
	}

	trusted, err := trustedManualReviewerRun(context.Background(), repos, repo, prNumber, "run_manual")
	if err != nil || !trusted {
		t.Fatalf("trustedManualReviewerRun(manual) = %v, %v; want true, nil", trusted, err)
	}
	trusted, err = trustedManualReviewerRun(context.Background(), repos, repo, prNumber, "run_auto")
	if err != nil || trusted {
		t.Fatalf("trustedManualReviewerRun(auto) = %v, %v; want false, nil", trusted, err)
	}
	trusted, err = trustedManualReviewerRun(context.Background(), repos, repo, prNumber, "run_old_manual")
	if err != nil || trusted {
		t.Fatalf("trustedManualReviewerRun(old manual) = %v, %v; want false, nil", trusted, err)
	}
	trusted, err = trustedManualReviewerRun(context.Background(), repos, repo, 99, "run_manual")
	if err != nil || trusted {
		t.Fatalf("trustedManualReviewerRun(wrong PR) = %v, %v; want false, nil", trusted, err)
	}

	later := "2026-04-11T12:01:00.000Z"
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_newer_auto", Seq: 4, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &autoMetadata, CreatedAt: later, UpdatedAt: later}); err != nil {
		t.Fatalf("Loops.Upsert(loop_newer_auto) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{ID: "run_newer_auto", LoopID: "loop_newer_auto", Status: "running", StartedAt: later, CreatedAt: later, UpdatedAt: later}); err != nil {
		t.Fatalf("Runs.Upsert(run_newer_auto) error = %v", err)
	}
	trusted, err = trustedManualReviewerRun(context.Background(), repos, repo, prNumber, "run_manual")
	if err != nil || trusted {
		t.Fatalf("trustedManualReviewerRun(stale current manual) = %v, %v; want false, nil", trusted, err)
	}
}

func TestValidateForgejoReviewRequestManualRequiresCallerProof(t *testing.T) {
	t.Parallel()

	// When bypass is false, requireReviewRequest=true, and no trigger labels match,
	// the gateway must check requested reviewers (and fail when none match).
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/requested_reviewers":{"post":{}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "reviewer-bot"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 42, "state": "open", "user": map[string]any{"login": "alice"},
				"requested_reviewers": []any{},
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)

	client, err := forge.NewForgejoClient(forge.RepositoryRef{ProviderID: "forgejo", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
	if err != nil {
		t.Fatalf("NewForgejoClient() error = %v", err)
	}
	gateway := forgejoReviewSubmitGateway{
		client:               client,
		stamper:              disclosure.FromConfig(config.Config{}),
		requireReviewRequest: true,
		labels:               []string{"looper:review"},
		labelMode:            config.LabelModeAll,
	}

	// Agent-controlled bypass=true without proven metadata would previously skip
	// this check. Callers must pass bypass only after trusted run/loop proof
	// (manual loop or follow-up on a new head).
	if err := gateway.validateReviewRequest(context.Background(), 42, nil, false); err == nil || !strings.Contains(err.Error(), "review request removed before publish") {
		t.Fatalf("validateReviewRequest(auto) = %v, want review request removed", err)
	}
	if err := gateway.validateReviewRequest(context.Background(), 42, nil, true); err != nil {
		t.Fatalf("validateReviewRequest(proven bypass) error = %v, want nil", err)
	}
}

func TestReviewSubmitFollowUpHasNewHead(t *testing.T) {
	t.Parallel()

	followUpMeta := `{"followUpdates":true,"lastPublishedHeadSha":"old-head","loop":{"enabled":true}}`
	if !reviewSubmitFollowUpHasNewHead(&followUpMeta, "new-head") {
		t.Fatal("reviewSubmitFollowUpHasNewHead(follow-up new head) = false, want true")
	}
	if reviewSubmitFollowUpHasNewHead(&followUpMeta, "old-head") {
		t.Fatal("reviewSubmitFollowUpHasNewHead(same head) = true, want false")
	}
	disabledFollow := `{"followUpdates":false,"lastPublishedHeadSha":"old-head","loop":{"enabled":true}}`
	if reviewSubmitFollowUpHasNewHead(&disabledFollow, "new-head") {
		t.Fatal("reviewSubmitFollowUpHasNewHead(followUpdates false) = true, want false")
	}
	loopDisabled := `{"followUpdates":true,"lastPublishedHeadSha":"old-head","loop":{"enabled":false}}`
	if reviewSubmitFollowUpHasNewHead(&loopDisabled, "new-head") {
		t.Fatal("reviewSubmitFollowUpHasNewHead(loop.enabled false) = true, want false")
	}
	noPublished := `{"followUpdates":true,"loop":{"enabled":true}}`
	if reviewSubmitFollowUpHasNewHead(&noPublished, "new-head") {
		t.Fatal("reviewSubmitFollowUpHasNewHead(no lastPublishedHeadSha) = true, want false")
	}
}

func TestTrustedFollowUpNewHeadReviewRequestBypass(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), filepath.Join(root, "looper.sqlite"), storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("MigrationRunner.RunPending() error = %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-04-11T12:00:00.000Z"
	repo := "acme/looper"
	prNumber := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{ID: "project_1", Name: "Project", RepoPath: "/tmp/project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Projects.Upsert(project_1) error = %v", err)
	}
	followUpMeta := `{"followUpdates":true,"lastPublishedHeadSha":"old-head","loop":{"enabled":true}}`
	sameHeadMeta := `{"followUpdates":true,"lastPublishedHeadSha":"new-head","loop":{"enabled":true}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_followup", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &followUpMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(loop_followup) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{ID: "run_followup", LoopID: "loop_followup", Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Runs.Upsert(run_followup) error = %v", err)
	}

	requestedHead := "new-head"
	resolve := func(loop storage.LoopRecord) (bool, error) {
		previous, err := reviewengagement.Resolve(loop.MetadataJSON, requestedHead, func() (string, error) { t.Fatal("stored publication must avoid recovery"); return "", nil })
		return previous != "" && previous != requestedHead, err
	}
	// Automatic follow-up prompts do not pass --reviewer-run-id; resolve via current run.
	requestedHead = "new-head"
	bypass, err := trustedCurrentFollowUpNewHeadReviewerBypass(context.Background(), repos, repo, prNumber, resolve)
	if err != nil || !bypass {
		t.Fatalf("trustedCurrentFollowUpNewHeadReviewerBypass(new head) = %v, %v; want true, nil", bypass, err)
	}
	requestedHead = "old-head"
	bypass, err = trustedCurrentFollowUpNewHeadReviewerBypass(context.Background(), repos, repo, prNumber, resolve)
	if err != nil || bypass {
		t.Fatalf("trustedCurrentFollowUpNewHeadReviewerBypass(same head) = %v, %v; want false, nil", bypass, err)
	}

	// Explicit run-id path must also honor follow-up new-head.
	requestedHead = "new-head"
	bypass, err = trustedFollowUpNewHeadReviewerRun(context.Background(), repos, repo, prNumber, "run_followup", resolve)
	if err != nil || !bypass {
		t.Fatalf("trustedFollowUpNewHeadReviewerRun(new head) = %v, %v; want true, nil", bypass, err)
	}
	requestedHead = "old-head"
	bypass, err = trustedFollowUpNewHeadReviewerRun(context.Background(), repos, repo, prNumber, "run_followup", resolve)
	if err != nil || bypass {
		t.Fatalf("trustedFollowUpNewHeadReviewerRun(same head) = %v, %v; want false, nil", bypass, err)
	}
	requestedHead = "new-head"
	bypass, err = trustedFollowUpNewHeadReviewerRun(context.Background(), repos, repo, prNumber, "missing_run", resolve)
	if err != nil || bypass {
		t.Fatalf("trustedFollowUpNewHeadReviewerRun(missing run) = %v, %v; want false, nil", bypass, err)
	}

	// Same published head must not bypass even when followUpdates is enabled.
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_followup", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &sameHeadMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(same head) error = %v", err)
	}
	requestedHead = "new-head"
	bypass, err = trustedCurrentFollowUpNewHeadReviewerBypass(context.Background(), repos, repo, prNumber, resolve)
	if err != nil || bypass {
		t.Fatalf("trustedCurrentFollowUpNewHeadReviewerBypass(same published head) = %v, %v; want false, nil", bypass, err)
	}
}

func TestRefuseReviewSubmitBudgetAgainstRepos(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), filepath.Join(root, "looper.sqlite"), storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("MigrationRunner.RunPending() error = %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-04-11T12:00:00.000Z"
	repo := "acme/looper"
	prNumber := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{ID: "project_1", Name: "Project", RepoPath: "/tmp/project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Projects.Upsert(project_1) error = %v", err)
	}

	cfg, err := config.DefaultConfig(root)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Roles.Reviewer.Behavior.Loop.MaxPublishesPerPR = 3

	seedSubmittingRun := func(loopID, runID string) {
		t.Helper()
		if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
			ID: runID, LoopID: loopID, Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("Runs.Upsert(%s) error = %v", runID, err)
		}
	}

	// Exhausted submitting loop blocks submit.
	exhaustedMeta := `{"loop":{"iterationCount":3}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_exhausted", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &exhaustedMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(exhausted) error = %v", err)
	}
	seedSubmittingRun("loop_exhausted", "run_exhausted")
	err = refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_exhausted")
	if err == nil || !strings.Contains(err.Error(), "publish budget exhausted") {
		t.Fatalf("exhausted count error = %v, want publish budget exhausted", err)
	}
	// Same via current running run (no --reviewer-run-id).
	err = refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "")
	if err == nil || !strings.Contains(err.Error(), "publish budget exhausted") {
		t.Fatalf("exhausted via current run error = %v, want publish budget exhausted", err)
	}

	// Held loop without a resolvable submitting run skips (optional authority).
	holdMeta := `{"loop":{"iterationCount":0},"reviewFixBudget":{"siblingOf":"fixer","pauseReason":"sibling_review_fix_budget"},"pauseReason":"sibling_review_fix_budget"}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_exhausted", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "paused", MetadataJSON: &holdMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(hold) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
		ID: "run_exhausted", LoopID: "loop_exhausted", Status: "completed", StartedAt: now, EndedAt: &now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Runs.Upsert(complete exhausted) error = %v", err)
	}
	if err := refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, ""); err != nil {
		t.Fatalf("held without submitting run error = %v, want nil (skip)", err)
	}

	// Under-cap participating submitting loop allows submit (no error).
	underMeta := `{"loop":{"iterationCount":1}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_under", Seq: 10, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &underMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(under) error = %v", err)
	}
	seedSubmittingRun("loop_under", "run_under")
	if err := refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_under"); err != nil {
		t.Fatalf("under-cap error = %v, want nil", err)
	}

	// One-shot manual submitting loop is exempt even when count is at cap.
	manualMeta := `{"manual":true,"loop":{"iterationCount":9}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_manual_cap", Seq: 11, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &manualMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(manual) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
		ID: "run_under", LoopID: "loop_under", Status: "completed", StartedAt: now, EndedAt: &now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Runs.Upsert(complete under) error = %v", err)
	}
	seedSubmittingRun("loop_manual_cap", "run_manual")
	if err := refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_manual"); err != nil {
		t.Fatalf("one-shot manual error = %v, want nil", err)
	}

	// Exhausted automatic must not block a one-shot manual submitting loop.
	autoExhausted := `{"loop":{"iterationCount":3}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_auto_exhausted", Seq: 2, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "paused", MetadataJSON: &autoExhausted, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(auto exhausted) error = %v", err)
	}
	oneShotMeta := `{"manual":true,"loop":{"iterationCount":0}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_oneshot_submit", Seq: 3, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &oneShotMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(oneshot) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
		ID: "run_manual", LoopID: "loop_manual_cap", Status: "completed", StartedAt: now, EndedAt: &now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Runs.Upsert(complete manual) error = %v", err)
	}
	seedSubmittingRun("loop_oneshot_submit", "run_oneshot")
	if err := refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_oneshot"); err != nil {
		t.Fatalf("oneshot with exhausted automatic error = %v, want nil", err)
	}

	// Held automatic must not block a different-lane continuous_manual under-cap submit.
	holdAutoMeta := `{"loop":{"iterationCount":0},"reviewFixBudget":{"siblingOf":"fixer","pauseReason":"sibling_review_fix_budget"},"pauseReason":"sibling_review_fix_budget"}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_auto_held", Seq: 4, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "paused", MetadataJSON: &holdAutoMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(auto held) error = %v", err)
	}
	cmMeta := `{"manual":true,"followUpdates":true,"loop":{"iterationCount":1}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_cm_submit", Seq: 5, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &cmMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(continuous manual) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
		ID: "run_oneshot", LoopID: "loop_oneshot_submit", Status: "completed", StartedAt: now, EndedAt: &now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Runs.Upsert(complete oneshot) error = %v", err)
	}
	seedSubmittingRun("loop_cm_submit", "run_cm")
	if err := refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_cm"); err != nil {
		t.Fatalf("continuous_manual under-cap with held automatic error = %v, want nil", err)
	}

	// Exhausted continuous_manual submitting loop still blocks.
	cmExhausted := `{"manual":true,"followUpdates":true,"loop":{"iterationCount":3}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_cm_submit", Seq: 5, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &cmExhausted, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(cm exhausted) error = %v", err)
	}
	err = refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_cm")
	if err == nil || !strings.Contains(err.Error(), "publish budget exhausted") {
		t.Fatalf("exhausted continuous_manual error = %v, want publish budget exhausted", err)
	}
}

func TestRefuseReviewSubmitBudgetAgainstReposPausedSubmittingRun(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), filepath.Join(root, "looper.sqlite"), storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("MigrationRunner.RunPending() error = %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-04-11T12:00:00.000Z"
	repo := "acme/looper"
	prNumber := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{ID: "project_1", Name: "Project", RepoPath: "/tmp/project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Projects.Upsert(project_1) error = %v", err)
	}

	cfg, err := config.DefaultConfig(root)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Roles.Reviewer.Behavior.Loop.MaxPublishesPerPR = 3

	holdMeta := `{"loop":{"iterationCount":0},"reviewFixBudget":{"siblingOf":"fixer","pauseReason":"sibling_review_fix_budget"},"pauseReason":"sibling_review_fix_budget"}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_paused_submit", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "paused", MetadataJSON: &holdMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(paused) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
		ID: "run_paused_submit", LoopID: "loop_paused_submit", Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Runs.Upsert(paused submit) error = %v", err)
	}

	err = refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_paused_submit")
	if err == nil || !strings.Contains(err.Error(), "review-fix budget is held") {
		t.Fatalf("paused submitting run via run id error = %v, want held", err)
	}
	err = refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "")
	if err == nil || !strings.Contains(err.Error(), "review-fix budget is held") {
		t.Fatalf("paused submitting run via current run error = %v, want held", err)
	}
}

func TestRefuseReviewSubmitBudgetFailsClosedOnMultipleRunningRuns(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), filepath.Join(root, "looper.sqlite"), storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("MigrationRunner.RunPending() error = %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-04-11T12:00:00.000Z"
	repo := "acme/looper"
	prNumber := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{ID: "project_1", Name: "Project", RepoPath: "/tmp/project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Projects.Upsert(project_1) error = %v", err)
	}

	cfg, err := config.DefaultConfig(root)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Roles.Reviewer.Behavior.Loop.MaxPublishesPerPR = 3

	heldMeta := `{"loop":{"iterationCount":3},"reviewFixBudget":{"exhaustedBy":"reviewer","pauseReason":"review_fix_budget_exhausted"},"pauseReason":"review_fix_budget_exhausted"}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_auto_held", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "paused", MetadataJSON: &heldMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(auto held) error = %v", err)
	}
	cmMeta := `{"manual":true,"followUpdates":true,"loop":{"iterationCount":1}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_cm_live", Seq: 2, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &cmMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(continuous manual) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{ID: "run_auto_held", LoopID: "loop_auto_held", Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Runs.Upsert(auto) error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{ID: "run_cm_live", LoopID: "loop_cm_live", Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Runs.Upsert(cm) error = %v", err)
	}

	err = refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "")
	if err == nil || !strings.Contains(err.Error(), "pass --reviewer-run-id") {
		t.Fatalf("multiple running runs without run id error = %v, want fail-closed", err)
	}
	if err := refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_auto_held"); err == nil || !strings.Contains(err.Error(), "review-fix budget is held") {
		t.Fatalf("held automatic via run id error = %v, want held", err)
	}
	if err := refuseReviewSubmitBudgetAgainstRepos(context.Background(), repos, cfg, repo, prNumber, "run_cm_live"); err != nil {
		t.Fatalf("continuous_manual via run id error = %v, want nil", err)
	}
}

func TestSubmitReviewWithAnchorsRefusesBudgetBeforeSubmit(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	dbPath := filepath.Join(root, "looper.sqlite")
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), dbPath, storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("MigrationRunner.RunPending() error = %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-04-11T12:00:00.000Z"
	repo := "acme/looper"
	prNumber := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{ID: "project_1", Name: "Project", RepoPath: "/tmp/project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Projects.Upsert error = %v", err)
	}
	exhaustedMeta := `{"loop":{"iterationCount":3}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_budget", Seq: 7, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &exhaustedMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert error = %v", err)
	}
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
		ID: "run_budget", LoopID: "loop_budget", Status: "running", StartedAt: now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Runs.Upsert error = %v", err)
	}

	cfg, err := config.DefaultConfig(root)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Storage.DBPath = dbPath
	cfg.Roles.Reviewer.Behavior.Loop.MaxPublishesPerPR = 3

	var submitCalls int
	gateway := &budgetGateSubmitGateway{onSubmit: func() { submitCalls++ }}
	var stdout, stderr bytes.Buffer
	cmd := newReviewSubmitTestCommand(&stdout, &stderr)
	cmd.SetContext(context.Background())
	if err := cmd.Flags().Set("reviewer-run-id", "run_budget"); err != nil {
		t.Fatalf("set reviewer-run-id: %v", err)
	}
	runtime := &commandRuntime{}
	payload := reviewSubmitPayload{Body: "ok\n<!-- looper:review id=a head=head outcome=clean -->"}
	err = submitReviewWithAnchors(cmd, runtime, cfg, gateway, repo, prNumber, "COMMENT", payload, "head", root, cfg.Disclosure, nil)
	if err == nil || !strings.Contains(err.Error(), "publish budget exhausted") {
		t.Fatalf("submitReviewWithAnchors() error = %v, want budget exhausted", err)
	}
	if submitCalls != 0 {
		t.Fatalf("SubmitReview calls = %d, want 0 (refused before mutation)", submitCalls)
	}

	// Under-cap still reaches mock gateway.
	underMeta := `{"loop":{"iterationCount":1}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{ID: "loop_budget", Seq: 7, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &underMeta, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Loops.Upsert(under) error = %v", err)
	}
	err = submitReviewWithAnchors(cmd, runtime, cfg, gateway, repo, prNumber, "COMMENT", payload, "head", root, cfg.Disclosure, nil)
	if err != nil {
		t.Fatalf("under-cap submit error = %v", err)
	}
	if submitCalls != 1 {
		t.Fatalf("SubmitReview calls = %d, want 1", submitCalls)
	}
}

type budgetGateSubmitGateway struct {
	onSubmit func()
}

func (g *budgetGateSubmitGateway) ViewPullRequest(context.Context, githubinfra.ViewPullRequestInput) (githubinfra.PullRequestDetail, error) {
	return githubinfra.PullRequestDetail{}, nil
}
func (g *budgetGateSubmitGateway) GetCurrentUserLogin(context.Context, string) (string, error) {
	return "reviewer", nil
}
func (g *budgetGateSubmitGateway) BuildReviewAnchorIndex(context.Context, githubinfra.BuildReviewAnchorIndexInput) (*diffanchor.Index, string, error) {
	return nil, "", nil
}
func (g *budgetGateSubmitGateway) SubmitReview(context.Context, githubinfra.SubmitReviewInput) error {
	if g.onSubmit != nil {
		g.onSubmit()
	}
	return nil
}

func TestValidateReviewSubmitEventAcceptsRequestChanges(t *testing.T) {
	t.Parallel()

	if event, err := validateReviewSubmitEvent("comment"); err != nil || event != "COMMENT" {
		t.Fatalf("validateReviewSubmitEvent(comment) = %q, %v; want COMMENT, nil", event, err)
	}
	if event, err := validateReviewSubmitEvent("APPROVE"); err != nil || event != "APPROVE" {
		t.Fatalf("validateReviewSubmitEvent(APPROVE) = %q, %v; want APPROVE, nil", event, err)
	}
	if event, err := validateReviewSubmitEvent("REQUEST_CHANGES"); err != nil || event != "REQUEST_CHANGES" {
		t.Fatalf("validateReviewSubmitEvent(REQUEST_CHANGES) = %q, %v; want REQUEST_CHANGES, nil", event, err)
	}
}

func TestValidateReviewSubmitBodyRequiresSingleMatchingMarker(t *testing.T) {
	t.Parallel()
	body := "Review body\n<!-- looper:review id=abc head=def outcome=actionable -->"
	// Actionable COMMENT requires inline comments (no body-only smuggling).
	if err := validateReviewSubmitBody(body, []reviewSubmitComment{{Body: "fix", Path: "main.go", Line: 1, Side: "RIGHT"}}, "def", "COMMENT", commentOnlyReviewPolicy, "octocat"); err != nil {
		t.Fatalf("validateReviewSubmitBody() error = %v", err)
	}
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "missing", body: "Review body", want: "exactly one"},
		{name: "multiple", body: body + "\n<!-- looper:review id=abc head=def outcome=actionable -->", want: "exactly one"},
		{name: "malformed", body: "<!-- looper:review id=abc head=def -->", want: "exactly one"},
		{name: "stale", body: body, want: "does not match --commit-id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commitID := "def"
			if tc.name == "stale" {
				commitID = "new"
			}
			err := validateReviewSubmitBody(tc.body, nil, commitID, "COMMENT", commentOnlyReviewPolicy, "octocat")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateReviewSubmitBody() error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestValidateReviewSubmitBodyRejectsApproveActionableMismatch(t *testing.T) {
	t.Parallel()
	body := "<!-- looper:review id=abc head=def outcome=actionable -->"
	if err := validateReviewSubmitBody(body, nil, "def", "APPROVE", decisionReviewPolicy, "octocat"); err == nil || !strings.Contains(err.Error(), "does not match APPROVE") {
		t.Fatalf("validateReviewSubmitBody(APPROVE actionable) error = %v, want mismatch", err)
	}
}

func TestValidateReviewSubmitBodyAllowsRequestChangesOnlyForBlocking(t *testing.T) {
	t.Parallel()
	body := "<!-- looper:review id=abc head=def outcome=blocking -->"
	if err := validateReviewSubmitBody(body, []reviewSubmitComment{{Body: "blocking", Path: "main.go", Line: 10, Side: "RIGHT"}}, "def", "REQUEST_CHANGES", decisionReviewPolicy, "octocat"); err != nil {
		t.Fatalf("validateReviewSubmitBody(REQUEST_CHANGES blocking) error = %v", err)
	}
	nonBlocking := "<!-- looper:review id=abc head=def outcome=non_blocking -->"
	if err := validateReviewSubmitBody(nonBlocking, nil, "def", "REQUEST_CHANGES", decisionReviewPolicy, "octocat"); err == nil || !strings.Contains(err.Error(), "does not match REQUEST_CHANGES") {
		t.Fatalf("validateReviewSubmitBody(REQUEST_CHANGES non_blocking) error = %v, want mismatch", err)
	}
}

func TestValidateReviewSubmitBodyRejectsActionableBodyOnly(t *testing.T) {
	t.Parallel()
	blocking := "<!-- looper:review id=abc head=def outcome=blocking -->"
	if err := validateReviewSubmitBody(blocking, nil, "def", "REQUEST_CHANGES", decisionReviewPolicy, "octocat"); err == nil || !strings.Contains(err.Error(), "at least one inline comment") {
		t.Fatalf("REQUEST_CHANGES body-only error = %v, want inline comment requirement", err)
	}
	actionable := "<!-- looper:review id=abc head=def outcome=non_blocking -->"
	if err := validateReviewSubmitBody(actionable, nil, "def", "COMMENT", commentOnlyReviewPolicy, "octocat"); err == nil || !strings.Contains(err.Error(), "at least one inline comment") {
		t.Fatalf("actionable COMMENT body-only error = %v, want inline comment requirement", err)
	}
	// Clean body-only COMMENT remains allowed.
	clean := "<!-- looper:review id=abc head=def outcome=clean -->"
	if err := validateReviewSubmitBody(clean, nil, "def", "COMMENT", commentOnlyReviewPolicy, "octocat"); err != nil {
		t.Fatalf("clean COMMENT body-only error = %v", err)
	}
}

func TestValidateReviewSubmitBodyRejectsCleanApproveWithInlineComments(t *testing.T) {
	t.Parallel()
	body := "<!-- looper:review id=abc head=def outcome=clean -->"
	err := validateReviewSubmitBody(body, []reviewSubmitComment{{Body: "inline", Path: "main.go", Line: 10, Side: "RIGHT"}}, "def", "APPROVE", decisionReviewPolicy, "octocat")
	if err == nil || !strings.Contains(err.Error(), "without inline comments") {
		t.Fatalf("validateReviewSubmitBody(APPROVE with comments) error = %v, want inline rejection", err)
	}
}

func TestValidateReviewSubmitBodyRejectsCleanCommentWithInlineComments(t *testing.T) {
	t.Parallel()
	body := "<!-- looper:review id=abc head=def outcome=clean -->"
	// Clean COMMENT must reject any inline comments (same as APPROVE).
	err := validateReviewSubmitBody(body, []reviewSubmitComment{{
		Body: "must_fix smuggled", Path: "main.go", Line: 10, Side: "RIGHT",
		Disposition: "must_fix", ScopeBasis: "required_invariant", ScopeEvidence: "rule",
	}}, "def", "COMMENT", commentOnlyReviewPolicy, "octocat")
	if err == nil || !strings.Contains(err.Error(), "without inline comments") {
		t.Fatalf("validateReviewSubmitBody(clean COMMENT with comments) error = %v, want inline rejection", err)
	}
	// Clean body-only COMMENT remains allowed.
	if err := validateReviewSubmitBody(body, nil, "def", "COMMENT", commentOnlyReviewPolicy, "octocat"); err != nil {
		t.Fatalf("validateReviewSubmitBody(clean COMMENT body-only) error = %v", err)
	}
	// Actionable COMMENT still requires ≥1 inline comment (must_fix enforced separately).
	actionable := "<!-- looper:review id=abc head=def outcome=non_blocking -->"
	if err := validateReviewSubmitBody(actionable, nil, "def", "COMMENT", commentOnlyReviewPolicy, "octocat"); err == nil || !strings.Contains(err.Error(), "at least one inline comment") {
		t.Fatalf("actionable COMMENT body-only error = %v, want inline comment requirement", err)
	}
}

func TestValidateReviewSubmitBodyRejectsSuppressedFindings(t *testing.T) {
	t.Parallel()

	comments := []reviewSubmitComment{{
		Body: "must_fix", Path: "main.go", Line: 1, Side: "RIGHT",
		Disposition: "must_fix", ScopeBasis: "introduced_regression", ScopeEvidence: "nil deref",
	}}
	ok := "Must-fix only: guard the nil pointer.\n<!-- looper:review id=abc head=def outcome=actionable -->"
	if err := validateReviewSubmitBody(ok, comments, "def", "COMMENT", commentOnlyReviewPolicy, "octocat"); err != nil {
		t.Fatalf("must_fix summary body error = %v", err)
	}
	hidden := "<!-- follow_up: rename helper -->\nMust-fix only.\n<!-- looper:review id=abc head=def outcome=actionable -->"
	if err := validateReviewSubmitBody(hidden, comments, "def", "COMMENT", commentOnlyReviewPolicy, "octocat"); err != nil {
		t.Fatalf("suppressed token only in HTML comment error = %v", err)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "follow_up prose", body: "Also a follow_up rename later.\n<!-- looper:review id=abc head=def outcome=actionable -->"},
		{name: "needs_human prose", body: "This needs_human because scope is unclear.\n<!-- looper:review id=abc head=def outcome=actionable -->"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateReviewSubmitBody(tc.body, comments, "def", "COMMENT", commentOnlyReviewPolicy, "octocat")
			if err == nil || !strings.Contains(err.Error(), "follow_up or needs_human") {
				t.Fatalf("error = %v, want suppressed-finding rejection", err)
			}
		})
	}
}

func TestValidateReviewSubmitBodyRequiresHumanCleanApproveBody(t *testing.T) {
	t.Parallel()
	marker := "<!-- looper:review id=abc head=def outcome=clean -->"
	stamp := "<!-- looper:stamp v=1 -->\n<sub>Generated by Looper 0.0.0-dev · runner=reviewer · agent=opencode</sub>"
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "marker only", body: marker, want: "must start with an @mention"},
		{name: "disclosure only", body: marker + "\n\n" + stamp, want: "must start with an @mention"},
		{name: "wrong author", body: "@someone Thanks for the thoughtful update with clear safe changes and encouraging maintainable implementation.\n\n" + marker, want: "must start with an @mention"},
		{name: "too terse", body: "@octocat Nice work.\n\n" + marker, want: "short human summary"},
		{name: "hidden html filler", body: "@octocat <!-- these hidden filler words should not count toward the human summary requirement -->\n\n" + marker, want: "short human summary"},
		{name: "reference definition filler", body: "@octocat\n\n[hidden]:https://example.com\n  these hidden filler words should not count toward the human summary requirement\n\n" + marker, want: "short human summary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateReviewSubmitBody(tc.body, nil, "def", "APPROVE", decisionReviewPolicy, "octocat")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateReviewSubmitBody() error = %v, want %q", err, tc.want)
			}
		})
	}

	body := strings.Join([]string{
		"@octocat Thanks for the thoughtful update — the changes are clear and well scoped.",
		"Summary: this keeps the approval flow safe while preserving the intended reviewer behavior.",
		"Nice work tightening this up; this should be easier to maintain going forward.",
		marker,
		stamp,
	}, "\n\n")
	if err := validateReviewSubmitBody(body, nil, "def", "APPROVE", decisionReviewPolicy, "OctoCat"); err != nil {
		t.Fatalf("validateReviewSubmitBody(APPROVE human body) error = %v", err)
	}
}

func TestValidateReviewSubmitEventAllowedRejectsApproveWhenDisabled(t *testing.T) {
	t.Parallel()
	if err := validateReviewSubmitEventAllowed("APPROVE", commentOnlyReviewPolicy); err == nil || !strings.Contains(err.Error(), "roles.reviewer.behavior.reviewEvents.clean=APPROVE") {
		t.Fatalf("validateReviewSubmitEventAllowed(APPROVE,commentOnly) error = %v, want policy rejection", err)
	}
	if err := validateReviewSubmitEventAllowed("APPROVE", decisionReviewPolicy); err != nil {
		t.Fatalf("validateReviewSubmitEventAllowed(APPROVE,decision) error = %v", err)
	}
	if err := validateReviewSubmitEventAllowed("REQUEST_CHANGES", commentOnlyReviewPolicy); err == nil || !strings.Contains(err.Error(), "roles.reviewer.behavior.reviewEvents.blocking=REQUEST_CHANGES") {
		t.Fatalf("validateReviewSubmitEventAllowed(REQUEST_CHANGES,commentOnly) error = %v, want policy rejection", err)
	}
	if err := validateReviewSubmitEventAllowed("REQUEST_CHANGES", decisionReviewPolicy); err != nil {
		t.Fatalf("validateReviewSubmitEventAllowed(REQUEST_CHANGES,decision) error = %v", err)
	}
	if err := validateReviewSubmitEventAllowed("COMMENT", commentOnlyReviewPolicy); err != nil {
		t.Fatalf("validateReviewSubmitEventAllowed(COMMENT,commentOnly) error = %v", err)
	}
}

func TestValidateReviewSubmitPolicyRejectsInvalidOverrides(t *testing.T) {
	t.Parallel()
	if err := validateReviewSubmitPolicy(config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventRequestChanges, Blocking: config.ReviewerReviewEventComment}); err == nil || !strings.Contains(err.Error(), "COMMENT or APPROVE") {
		t.Fatalf("validateReviewSubmitPolicy(invalid clean) error = %v, want clean rejection", err)
	}
	if err := validateReviewSubmitPolicy(config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventComment, Blocking: config.ReviewerReviewEventApprove}); err == nil || !strings.Contains(err.Error(), "COMMENT or REQUEST_CHANGES") {
		t.Fatalf("validateReviewSubmitPolicy(invalid blocking) error = %v, want blocking rejection", err)
	}
}

func TestEffectiveReviewSubmitPolicyHonorsDecisionOverrides(t *testing.T) {
	t.Parallel()

	policy, err := effectiveReviewSubmitPolicy(commentOnlyReviewPolicy, "APPROVE", "REQUEST_CHANGES")
	if err != nil {
		t.Fatalf("effectiveReviewSubmitPolicy(decision overrides) error = %v", err)
	}
	if policy != decisionReviewPolicy {
		t.Fatalf("effectiveReviewSubmitPolicy(decision overrides) = %+v, want %+v", policy, decisionReviewPolicy)
	}
}

func TestEffectiveReviewSubmitPolicyAllowsBaseAndNarrowingOverrides(t *testing.T) {
	t.Parallel()

	policy, err := effectiveReviewSubmitPolicy(decisionReviewPolicy, "COMMENT", "COMMENT")
	if err != nil {
		t.Fatalf("effectiveReviewSubmitPolicy(narrow to comment) error = %v", err)
	}
	if policy.Clean != config.ReviewerReviewEventComment || policy.Blocking != config.ReviewerReviewEventComment {
		t.Fatalf("effectiveReviewSubmitPolicy(narrow to comment) = %+v, want both COMMENT", policy)
	}

	policy, err = effectiveReviewSubmitPolicy(decisionReviewPolicy, "APPROVE", "REQUEST_CHANGES")
	if err != nil {
		t.Fatalf("effectiveReviewSubmitPolicy(base decisions) error = %v", err)
	}
	if policy != decisionReviewPolicy {
		t.Fatalf("effectiveReviewSubmitPolicy(base decisions) = %+v, want %+v", policy, decisionReviewPolicy)
	}
}

func TestEffectiveReviewSubmitEventDowngradesSelfAuthoredApproval(t *testing.T) {
	t.Parallel()

	runner := &reviewSubmitFakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api user --jq .login" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: "Reviewer\n"}, nil
	}
	gh := githubinfra.New(githubinfra.Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	cmd := &cobra.Command{Use: "test"}
	stderr := &bytes.Buffer{}
	cmd.SetErr(stderr)

	got, err := (&commandRuntime{}).effectiveReviewSubmitEvent(cmd, gh, "acme/looper", 42, "APPROVE", "reviewer", "")
	if err != nil {
		t.Fatalf("effectiveReviewSubmitEvent() error = %v", err)
	}
	if got != "COMMENT" {
		t.Fatalf("effectiveReviewSubmitEvent() = %q, want COMMENT", got)
	}
	if log := stderr.String(); !strings.Contains(log, "downgrading APPROVE review to COMMENT") || !strings.Contains(log, "GitHub does not allow self-approval") {
		t.Fatalf("stderr = %q, want self-approval downgrade log", log)
	}
}

func TestEffectiveReviewSubmitEventKeepsApprovalForDifferentAuthor(t *testing.T) {
	t.Parallel()

	runner := &reviewSubmitFakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api user --jq .login" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: "reviewer\n"}, nil
	}
	gh := githubinfra.New(githubinfra.Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	cmd := &cobra.Command{Use: "test"}
	stderr := &bytes.Buffer{}
	cmd.SetErr(stderr)

	got, err := (&commandRuntime{}).effectiveReviewSubmitEvent(cmd, gh, "acme/looper", 42, "APPROVE", "octocat", "")
	if err != nil {
		t.Fatalf("effectiveReviewSubmitEvent() error = %v", err)
	}
	if got != "APPROVE" {
		t.Fatalf("effectiveReviewSubmitEvent() = %q, want APPROVE", got)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestEffectiveReviewSubmitEventDoesNotFetchUserForComment(t *testing.T) {
	t.Parallel()

	runner := &reviewSubmitFakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	gh := githubinfra.New(githubinfra.Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	cmd := &cobra.Command{Use: "test"}

	got, err := (&commandRuntime{}).effectiveReviewSubmitEvent(cmd, gh, "acme/looper", 42, "COMMENT", "reviewer", "")
	if err != nil {
		t.Fatalf("effectiveReviewSubmitEvent() error = %v", err)
	}
	if got != "COMMENT" {
		t.Fatalf("effectiveReviewSubmitEvent() = %q, want COMMENT", got)
	}
}

func TestForgejoSelfReviewTransportPreservesOutcomeAndDisclosure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, event, outcome, author, wantEvent string
	}{
		{name: "self blocking", event: "REQUEST_CHANGES", outcome: "blocking", author: "Reviewer", wantEvent: "COMMENT"},
		{name: "self clean", event: "APPROVE", outcome: "clean", author: "reviewer", wantEvent: "COMMENT"},
		{name: "other author blocking", event: "REQUEST_CHANGES", outcome: "blocking", author: "alice", wantEvent: "REQUEST_CHANGES"},
		{name: "other author clean", event: "APPROVE", outcome: "clean", author: "alice", wantEvent: "APPROVED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var published map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/swagger.v1.json":
					_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
					_, _ = w.Write([]byte(`{"id":7,"login":"reviewer"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
					_, _ = w.Write([]byte(`[]`))
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
					if err := json.NewDecoder(r.Body).Decode(&published); err != nil {
						t.Error(err)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 9, "state": published["event"], "body": published["body"], "commit_id": "head", "user": map[string]any{"login": "reviewer"}})
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client, err := forge.NewForgejoClient(forge.RepositoryRef{ProviderID: "forgejo", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := config.DefaultConfig(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			vendor := config.AgentVendorCodex
			cfg.Agent.Vendor = &vendor
			cfg.Disclosure.Enabled = true
			cfg.Disclosure.IncludeAgent = true
			cfg.Disclosure.IncludeOS = false
			cfg.Disclosure.Channels.ReviewComment = true
			cfg.Disclosure.Channels.InlineCommentVisible = false
			stamper := disclosure.FromConfig(cfg)
			gateway := forgejoReviewSubmitGateway{client: client, stamper: stamper}
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			stderr := &bytes.Buffer{}
			cmd.SetErr(stderr)
			event, err := (&commandRuntime{}).effectiveReviewSubmitEvent(cmd, gateway, "acme/looper", 42, tc.event, tc.author, "")
			if err != nil {
				t.Fatal(err)
			}
			body := "@" + tc.author + " Thanks for the implementation; I checked the changed behavior.\n\n<!-- looper:review id=reviewer:loop:head head=head outcome=" + tc.outcome + " -->"
			input := githubinfra.SubmitReviewInput{PRNumber: 42, Event: event, Body: body, CommitID: "head"}
			if tc.outcome == "blocking" {
				input.Comments = []githubinfra.ReviewComment{{Body: "Return the discounted total.", Path: "app.go", Line: 1, Side: "RIGHT"}}
			}
			if err := gateway.SubmitReview(context.Background(), input); err != nil {
				t.Fatal(err)
			}
			if published["event"] != tc.wantEvent || published["commit_id"] != "head" {
				t.Fatalf("published transport = %#v; want %s at head", published, tc.wantEvent)
			}
			wantBody := stamper.Markdown(body, "reviewer", disclosure.ChannelReviewComment)
			if published["body"] != wantBody {
				t.Fatalf("Forgejo body differs from the shared GitHub template:\n%v\nwant:\n%s", published["body"], wantBody)
			}
			for _, want := range []string{"🔁 Powered by ", "runner=reviewer · agent=codex · " + disclosure.Slogan, "outcome=" + tc.outcome} {
				if !strings.Contains(wantBody, want) {
					t.Fatalf("body %q missing %q", wantBody, want)
				}
			}
			if tc.outcome == "blocking" {
				comments, _ := published["comments"].([]any)
				if len(comments) != 1 {
					t.Fatalf("published comments = %#v, want preserved blocking inline", comments)
				}
				comment, _ := comments[0].(map[string]any)
				if comment["body"] != stamper.ReviewComment(input.Comments[0].Body, "reviewer") {
					t.Fatalf("inline disclosure differs from GitHub: %#v", comment)
				}
			}
			if strings.EqualFold(tc.author, "reviewer") && !strings.Contains(stderr.String(), "authenticated Forgejo user") {
				t.Fatalf("self-review downgrade diagnostic = %q", stderr.String())
			}
		})
	}
}

func TestWrapReviewSubmitErrorSurfacesContentSafetyRecoveryGuidance(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{}
	stderr := &bytes.Buffer{}
	cmd.SetErr(stderr)
	secretPath := "SERVICE_TOKEN=secret-value"
	payload := reviewSubmitPayload{
		Body:     "Please address the findings.",
		Comments: []reviewSubmitComment{{Body: "Null check missing", Path: secretPath, Line: 1, Side: "RIGHT"}},
	}
	err := wrapReviewSubmitError(cmd, "acme/looper", 42, "COMMENT", "abc123", payload, "submit validated PR review", outboundguard.Validate(outboundguard.Field{Name: "inline review comment 1 path", Text: secretPath}))
	if err == nil {
		t.Fatal("wrapReviewSubmitError() error = nil, want content safety rejection")
	}
	msg := err.Error()
	for _, want := range []string{
		"blocked by content safety gate",
		"outbound content safety gate rejected inline review comment 1 path",
		"credential-shaped",
		outboundguard.RecoveryGuidance,
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, want substring %q", msg, want)
		}
	}
	if strings.Contains(msg, secretPath) {
		t.Fatalf("error %q echoed rejected path", msg)
	}
	if strings.Contains(stderr.String(), secretPath) {
		t.Fatalf("stderr diagnostic echoed rejected path: %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "github_review_submit_validation_failed") {
		t.Fatalf("stderr = %q, want validation diagnostic", stderr.String())
	}
	if !strings.Contains(stderr.String(), `"path_present":true`) {
		t.Fatalf("stderr = %q, want path_present without raw path", stderr.String())
	}
}

func TestWriteReviewSubmitDiagnosticWritesStructuredJSON(t *testing.T) {
	t.Parallel()
	stderr := &bytes.Buffer{}
	payload := reviewSubmitPayload{
		Body:     "Please revisit this.\n<!-- looper:review id=abc head=def outcome=blocking -->",
		Comments: []reviewSubmitComment{{Body: "anchor", Path: "app.go", Line: 7, Side: "RIGHT", StartLine: 5, StartSide: "RIGHT"}},
	}
	writeReviewSubmitDiagnostic(stderr, "github_review_submit_validation_failed", reviewSubmitDiagnosticFields{
		Repo:     "acme/looper",
		PRNumber: 42,
		Event:    "REQUEST_CHANGES",
		CommitID: "def",
		Payload:  payload,
		Error:    "review marker outcome=clean does not match REQUEST_CHANGES event",
	})
	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(stderr.Bytes()), &entry); err != nil {
		t.Fatalf("decode stderr JSON: %v\n%s", err, stderr.String())
	}
	if entry["event"] != "github_review_submit_validation_failed" {
		t.Fatalf("event = %#v, want validation_failed", entry["event"])
	}
	if entry["repo"] != "acme/looper" || entry["pr_number"] != float64(42) || entry["commit_id"] != "def" {
		t.Fatalf("entry = %#v, want repo/pr/commit", entry)
	}
	payloadEntry, _ := entry["payload"].(map[string]any)
	marker, _ := payloadEntry["body_marker"].(map[string]any)
	if marker["id"] != "abc" || marker["head"] != "def" || marker["outcome"] != "blocking" {
		t.Fatalf("body marker = %#v, want marker fields", marker)
	}
	comments, _ := payloadEntry["comments"].([]any)
	if len(comments) != 1 {
		t.Fatalf("comments = %#v, want one comment", comments)
	}
	comment, _ := comments[0].(map[string]any)
	if comment["path"] != "app.go" || comment["line"] != float64(7) || comment["side"] != "RIGHT" || comment["start_line"] != float64(5) || comment["start_side"] != "RIGHT" {
		t.Fatalf("comment = %#v, want anchor summary", comment)
	}
	if entry["error"] == "" {
		t.Fatalf("entry = %#v, want error field", entry)
	}
}

func TestValidateReviewerReviewSubmitHoldRejectsHeldAutomaticReviewerFlow(t *testing.T) {
	t.Parallel()
	runtime := &commandRuntime{}
	cmd := &cobra.Command{}
	err := runtime.validateReviewerReviewSubmitHold(cmd, config.Config{}, "acme/looper", 42, false, "", []string{domain.HoldLabelReviewer})
	if err == nil || !strings.Contains(err.Error(), "currently held") {
		t.Fatalf("validateReviewerReviewSubmitHold() error = %v, want held automatic reviewer rejection", err)
	}
	if err := runtime.validateReviewerReviewSubmitHold(cmd, config.Config{}, "acme/looper", 42, false, "", nil); err != nil {
		t.Fatalf("validateReviewerReviewSubmitHold(unheld) error = %v", err)
	}
}

func TestValidateLatestReviewerReviewSubmitHoldRefreshesLabels(t *testing.T) {
	t.Parallel()

	runtime := &commandRuntime{}
	cmd := &cobra.Command{}
	gh := &reviewSubmitFakePRViewer{detail: githubinfra.PullRequestDetail{Number: 42, Labels: []string{domain.HoldLabelReviewer}}}

	labels, err := runtime.validateLatestReviewerReviewSubmitHold(cmd, gh, config.Config{}, "acme/looper", 42, false, "", "/repo")
	if err == nil || !strings.Contains(err.Error(), "currently held") {
		t.Fatalf("validateLatestReviewerReviewSubmitHold() error = %v, want held rejection", err)
	}
	if labels != nil {
		t.Fatalf("labels = %#v, want nil on hold rejection", labels)
	}
	if len(gh.calls) != 1 {
		t.Fatalf("ViewPullRequest calls = %#v, want one refresh", gh.calls)
	}
	if gh.calls[0].Repo != "acme/looper" || gh.calls[0].PRNumber != 42 || gh.calls[0].CWD != "/repo" {
		t.Fatalf("ViewPullRequest call = %#v, want requested PR and cwd", gh.calls[0])
	}

	gh = &reviewSubmitFakePRViewer{detail: githubinfra.PullRequestDetail{Number: 42, Labels: []string{"ready-for-review"}}}
	labels, err = runtime.validateLatestReviewerReviewSubmitHold(cmd, gh, config.Config{}, "acme/looper", 42, false, "", "/repo")
	if err != nil {
		t.Fatalf("validateLatestReviewerReviewSubmitHold(unheld) error = %v", err)
	}
	if len(labels) != 1 || labels[0] != "ready-for-review" {
		t.Fatalf("labels = %#v, want refreshed PR labels for publish authority", labels)
	}
}

func TestValidateLatestReviewerReviewSubmitPublicationRejectsHeadAndBaseDrift(t *testing.T) {
	t.Parallel()

	runtime := &commandRuntime{}
	cmd := &cobra.Command{}
	base := strings.Repeat("b", 40)
	head := strings.Repeat("c", 40)
	gh := &reviewSubmitFakePRViewer{detail: githubinfra.PullRequestDetail{
		Number: 42, State: "OPEN", HeadSHA: strings.Repeat("d", 40), BaseSHA: base, Labels: nil,
	}}

	_, err := runtime.validateLatestReviewerReviewSubmitPublication(cmd, gh, config.Config{}, "acme/looper", 42, head, base, false, "", "/repo")
	if err == nil || !strings.Contains(err.Error(), "expected head commit") {
		t.Fatalf("publication validation error = %v, want head drift rejection", err)
	}

	gh = &reviewSubmitFakePRViewer{detail: githubinfra.PullRequestDetail{
		Number: 42, State: "OPEN", HeadSHA: head, BaseSHA: strings.Repeat("e", 40), Labels: nil,
	}}
	_, err = runtime.validateLatestReviewerReviewSubmitPublication(cmd, gh, config.Config{}, "acme/looper", 42, head, base, false, "", "/repo")
	if err == nil || !strings.Contains(err.Error(), "expected base commit") {
		t.Fatalf("publication validation error = %v, want base drift rejection", err)
	}

	gh = &reviewSubmitFakePRViewer{detail: githubinfra.PullRequestDetail{
		Number: 42, State: "OPEN", HeadSHA: head, BaseSHA: base, Labels: []string{"ready-for-review"},
	}}
	labels, err := runtime.validateLatestReviewerReviewSubmitPublication(cmd, gh, config.Config{}, "acme/looper", 42, head, base, false, "", "/repo")
	if err != nil {
		t.Fatalf("publication validation error = %v, want nil when head/base match", err)
	}
	if len(labels) != 1 || labels[0] != "ready-for-review" {
		t.Fatalf("labels = %#v, want refreshed PR labels for publish authority", labels)
	}
}

// Pre-gate validation (malformed marker / APPROVE-with-comments) never reaches
// SubmitReview's content guard, so diagnostics must redact paths — a path may
// itself be secret-shaped (SERVICE_TOKEN=...).
func TestPreGateValidationDiagnosticRedactsSecretShapedPaths(t *testing.T) {
	t.Parallel()
	stderr := &bytes.Buffer{}
	secretPath := "SERVICE_TOKEN=secret-value"
	payload := reviewSubmitPayload{
		Body:     "missing marker",
		Comments: []reviewSubmitComment{{Body: "note", Path: secretPath, Line: 1, Side: "RIGHT"}},
	}
	writeReviewSubmitDiagnostic(stderr, "github_review_submit_validation_failed", reviewSubmitDiagnosticFields{
		Repo: "acme/looper", PRNumber: 42, Event: "APPROVE", CommitID: "abc123", Payload: payload,
		Error: "APPROVE reviews require clean outcome without inline comments", RedactPaths: true,
	})
	out := stderr.String()
	if strings.Contains(out, secretPath) {
		t.Fatalf("stderr diagnostic echoed secret-shaped path: %s", out)
	}
	if !strings.Contains(out, `"path_present":true`) {
		t.Fatalf("stderr = %q, want path_present without raw path", out)
	}
}

type reviewSubmitFakeGHRunner struct {
	t       *testing.T
	respond func(options shell.Options) (shell.Result, error)
}

func (f *reviewSubmitFakeGHRunner) run(_ context.Context, options shell.Options) (shell.Result, error) {
	f.t.Helper()
	if f.respond == nil {
		f.t.Fatalf("fake GH runner missing responder for args: %q", strings.Join(options.Args, " "))
	}
	return f.respond(options)
}

type reviewSubmitFakePRViewer struct {
	detail githubinfra.PullRequestDetail
	calls  []githubinfra.ViewPullRequestInput
	err    error
}

func (f *reviewSubmitFakePRViewer) ViewPullRequest(_ context.Context, input githubinfra.ViewPullRequestInput) (githubinfra.PullRequestDetail, error) {
	f.calls = append(f.calls, input)
	return f.detail, f.err
}

func TestReviewSubmitProjectForRepoPrefersCWDMatchAmongDuplicates(t *testing.T) {
	t.Parallel()

	githubRepo := filepath.Join(t.TempDir(), "github-checkout")
	forgejoRepo := filepath.Join(t.TempDir(), "forgejo-checkout")
	forgejoWorktreeRoot := filepath.Join(t.TempDir(), "forgejo-worktrees")
	forgejoWorktree := filepath.Join(forgejoWorktreeRoot, "reviewer-wt")
	for _, path := range []string{githubRepo, forgejoRepo, forgejoWorktree} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
	}

	cfg := config.Config{
		Projects: []config.ProjectRefConfig{
			{ID: "github-acme", Name: "GitHub", Repo: "acme/looper", RepoPath: githubRepo, Provider: "github"},
			{ID: "forgejo-acme", Name: "Forgejo", Repo: "acme/looper", RepoPath: forgejoRepo, Provider: "forgejo", WorktreeRoot: &forgejoWorktreeRoot},
		},
	}

	matched, err := reviewSubmitProjectForRepo(cfg, "acme/looper", forgejoRepo)
	if err != nil {
		t.Fatalf("reviewSubmitProjectForRepo(repo path) error = %v", err)
	}
	if matched == nil || matched.ID != "forgejo-acme" {
		t.Fatalf("reviewSubmitProjectForRepo(repo path) = %#v, want forgejo-acme", matched)
	}

	matched, err = reviewSubmitProjectForRepo(cfg, "acme/looper", forgejoWorktree)
	if err != nil {
		t.Fatalf("reviewSubmitProjectForRepo(worktree) error = %v", err)
	}
	if matched == nil || matched.ID != "forgejo-acme" {
		t.Fatalf("reviewSubmitProjectForRepo(worktree) = %#v, want forgejo-acme", matched)
	}

	matched, err = reviewSubmitProjectForRepo(cfg, "acme/looper", githubRepo)
	if err != nil {
		t.Fatalf("reviewSubmitProjectForRepo(github path) error = %v", err)
	}
	if matched == nil || matched.ID != "github-acme" {
		t.Fatalf("reviewSubmitProjectForRepo(github path) = %#v, want github-acme", matched)
	}
}

func TestReviewSubmitProjectForRepoStillAmbiguousWithoutCWDMatch(t *testing.T) {
	t.Parallel()

	cfg := config.Config{
		Projects: []config.ProjectRefConfig{
			{ID: "github-acme", Name: "GitHub", Repo: "acme/looper", RepoPath: filepath.Join(t.TempDir(), "github"), Provider: "github"},
			{ID: "forgejo-acme", Name: "Forgejo", Repo: "acme/looper", RepoPath: filepath.Join(t.TempDir(), "forgejo"), Provider: "forgejo"},
		},
	}
	matched, err := reviewSubmitProjectForRepo(cfg, "acme/looper", filepath.Join(t.TempDir(), "unrelated"))
	if err == nil || !strings.Contains(err.Error(), "matches multiple configured projects") {
		t.Fatalf("reviewSubmitProjectForRepo() error = %v, matched = %#v; want multiple-project error", err, matched)
	}
}

func TestReviewSubmitGatewayForConfigUsesCWDMatchedForgejoProject(t *testing.T) {
	// t.Setenv is incompatible with t.Parallel.
	tokenEnv := "LOOPER_TEST_FORGEJO_REVIEW_SUBMIT_TOKEN"
	t.Setenv(tokenEnv, "test-token")
	forgejoRepo := filepath.Join(t.TempDir(), "forgejo-checkout")
	if err := os.MkdirAll(forgejoRepo, 0o755); err != nil {
		t.Fatalf("mkdir forgejo checkout: %v", err)
	}
	cfg := config.Config{
		Providers: []config.ProviderConfig{{
			ID:       "forgejo",
			Kind:     config.ProviderKindForgejo,
			BaseURL:  "https://forgejo.example.test",
			TokenEnv: &tokenEnv,
		}},
		Projects: []config.ProjectRefConfig{
			{ID: "github-acme", Name: "GitHub", Repo: "acme/looper", RepoPath: filepath.Join(t.TempDir(), "github"), Provider: "github"},
			{ID: "forgejo-acme", Name: "Forgejo", Repo: "acme/looper", RepoPath: forgejoRepo, Provider: "forgejo"},
		},
	}
	gateway, err := reviewSubmitGatewayForConfig(cfg, "acme/looper", forgejoRepo, nil)
	if err != nil {
		t.Fatalf("reviewSubmitGatewayForConfig() error = %v", err)
	}
	if _, ok := gateway.(forgejoReviewSubmitGateway); !ok {
		t.Fatalf("gateway type = %T, want forgejoReviewSubmitGateway", gateway)
	}
}

func TestReviewSubmitProjectForRepoResolvesAPIManagedForgejoFromSQLite(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repoPath := filepath.Join(root, "repo")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	dbPath := filepath.Join(root, "looper.sqlite")
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), dbPath, storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("RunPending() error = %v", err)
	}

	now := "2026-07-14T00:00:00.000Z"
	metadata := `{"provider":"forgejo","repo":"acme/looper","source":"api"}`
	if err := storage.NewRepositories(coordinator.DB()).Projects.Upsert(context.Background(), storage.ProjectRecord{
		ID: "api-forgejo", Name: "API Forgejo", RepoPath: repoPath, MetadataJSON: &metadata, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Projects.Upsert() error = %v", err)
	}

	tokenEnv := "LOOPER_TEST_FORGEJO_API_PROJECT_TOKEN"
	cfg := config.Config{
		Storage: config.StorageConfig{DBPath: dbPath},
		Providers: []config.ProviderConfig{{
			ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: "https://forgejo.example.test", TokenEnv: &tokenEnv,
		}},
		// No file-config projects: binding lives only in SQLite.
	}
	matched, err := reviewSubmitProjectForRepo(cfg, "acme/looper", repoPath)
	if err != nil {
		t.Fatalf("reviewSubmitProjectForRepo() error = %v", err)
	}
	if matched == nil || matched.ID != "api-forgejo" || matched.Provider != "forgejo" {
		t.Fatalf("reviewSubmitProjectForRepo() = %#v, want api-forgejo forgejo binding", matched)
	}
}

func TestReviewSubmitProjectForRepoCombinesFileAndStorageCandidates(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	githubRepo := filepath.Join(root, "github-checkout")
	forgejoRepo := filepath.Join(root, "forgejo-checkout")
	for _, path := range []string{githubRepo, forgejoRepo} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
	}
	dbPath := filepath.Join(root, "looper.sqlite")
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), dbPath, storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("RunPending() error = %v", err)
	}

	now := "2026-07-14T00:00:00.000Z"
	metadata := `{"provider":"forgejo","repo":"acme/looper","source":"api"}`
	if err := storage.NewRepositories(coordinator.DB()).Projects.Upsert(context.Background(), storage.ProjectRecord{
		ID: "api-forgejo", Name: "API Forgejo", RepoPath: forgejoRepo, MetadataJSON: &metadata, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Projects.Upsert() error = %v", err)
	}

	mixedTokenEnv := "LOOPER_TEST_MIXED_PROJECT_TOKEN"
	cfg := config.Config{
		Storage: config.StorageConfig{DBPath: dbPath},
		Providers: []config.ProviderConfig{{
			ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: "https://forgejo.example.test", TokenEnv: &mixedTokenEnv,
		}},
		// Single file-config match for the same owner/repo must not hide the storage project.
		Projects: []config.ProjectRefConfig{
			{ID: "github-acme", Name: "GitHub", Repo: "acme/looper", RepoPath: githubRepo, Provider: "github"},
		},
	}

	matched, err := reviewSubmitProjectForRepo(cfg, "acme/looper", forgejoRepo)
	if err != nil {
		t.Fatalf("reviewSubmitProjectForRepo(forgejo cwd) error = %v", err)
	}
	if matched == nil || matched.ID != "api-forgejo" || matched.Provider != "forgejo" {
		t.Fatalf("reviewSubmitProjectForRepo(forgejo cwd) = %#v, want api-forgejo", matched)
	}

	matched, err = reviewSubmitProjectForRepo(cfg, "acme/looper", githubRepo)
	if err != nil {
		t.Fatalf("reviewSubmitProjectForRepo(github cwd) error = %v", err)
	}
	if matched == nil || matched.ID != "github-acme" {
		t.Fatalf("reviewSubmitProjectForRepo(github cwd) = %#v, want github-acme", matched)
	}
}

func TestReviewSubmitGatewayUsesStorageProjectRoles(t *testing.T) {
	// t.Setenv is incompatible with t.Parallel.
	tokenEnv := "LOOPER_TEST_FORGEJO_STORAGE_ROLES_TOKEN"
	t.Setenv(tokenEnv, "test-token")

	root := t.TempDir()
	repoPath := filepath.Join(root, "repo")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	dbPath := filepath.Join(root, "looper.sqlite")
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), dbPath, storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator() error = %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("RunPending() error = %v", err)
	}

	now := "2026-07-14T00:00:00.000Z"
	// Project-specific policy: do not require a review request before publish.
	metadata := `{"provider":"forgejo","repo":"acme/looper","source":"api","roles":{"reviewer":{"discovery":{"triggers":{"requireReviewRequest":false,"labels":["looper:review"]}}}}}`
	if err := storage.NewRepositories(coordinator.DB()).Projects.Upsert(context.Background(), storage.ProjectRecord{
		ID: "api-forgejo", Name: "API Forgejo", RepoPath: repoPath, MetadataJSON: &metadata, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Projects.Upsert() error = %v", err)
	}

	cfg := config.Config{
		Storage: config.StorageConfig{DBPath: dbPath},
		Providers: []config.ProviderConfig{{
			ID: "forgejo", Kind: config.ProviderKindForgejo, BaseURL: "https://forgejo.example.test", TokenEnv: &tokenEnv,
		}},
		// Global policy still requires review requests; storage project must win.
		Roles: config.RoleConfigs{
			Reviewer: config.ReviewerRoleConfig{
				Discovery: config.ReviewerRoleDiscoveryConfig{
					Triggers: config.ReviewerRoleTriggersConfig{RequireReviewRequest: true},
				},
			},
		},
	}

	gateway, err := reviewSubmitGatewayForConfig(cfg, "acme/looper", repoPath, nil)
	if err != nil {
		t.Fatalf("reviewSubmitGatewayForConfig() error = %v", err)
	}
	forgeGateway, ok := gateway.(forgejoReviewSubmitGateway)
	if !ok {
		t.Fatalf("gateway type = %T, want forgejoReviewSubmitGateway", gateway)
	}
	if forgeGateway.requireReviewRequest {
		t.Fatalf("requireReviewRequest = true, want false from storage project roles")
	}
	if got := strings.Join(forgeGateway.labels, ","); got != "looper:review" {
		t.Fatalf("labels = %q, want looper:review from storage project roles", got)
	}
}

func TestValidateReviewSubmitCommentDispositionsRequiresMustFixEvidence(t *testing.T) {
	t.Parallel()

	mustFix := []reviewSubmitComment{{
		Body: "Null check missing", Path: "app.go", Line: 10, Side: "RIGHT",
		Disposition: "must_fix", ScopeBasis: "introduced_regression", ScopeEvidence: "PR adds nil deref on happy path",
	}}
	if err := validateReviewSubmitCommentDispositions(mustFix); err != nil {
		t.Fatalf("must_fix+evidence error = %v", err)
	}
	mustFixMinimal := []reviewSubmitComment{{
		Body: "Null check missing", Path: "app.go", Line: 10, Side: "RIGHT",
		Disposition: "must_fix",
	}}
	if err := validateReviewSubmitCommentDispositions(mustFixMinimal); err != nil {
		t.Fatalf("must_fix without optional scope fields error = %v", err)
	}
	if err := validateReviewSubmitCommentDispositions(nil); err != nil {
		t.Fatalf("empty comments error = %v", err)
	}

	for _, tc := range []struct {
		name     string
		comments []reviewSubmitComment
		want     string
	}{
		{
			name: "missing fields",
			comments: []reviewSubmitComment{{
				Body: "x", Path: "app.go", Line: 1, Side: "RIGHT",
			}},
			want: "requires disposition=must_fix",
		},
		{
			name: "follow_up rejected",
			comments: []reviewSubmitComment{{
				Body: "x", Path: "app.go", Line: 1, Side: "RIGHT",
				Disposition: "follow_up", ScopeBasis: "independent_improvement", ScopeEvidence: "nice to have",
			}},
			want: "follow_up",
		},
		{
			name: "needs_human rejected",
			comments: []reviewSubmitComment{{
				Body: "x", Path: "app.go", Line: 1, Side: "RIGHT",
				Disposition: "needs_human", ScopeBasis: "ambiguous_intent", ScopeEvidence: "unclear",
			}},
			want: "needs_human",
		},
		{
			name: "invalid scopeBasis rejected",
			comments: []reviewSubmitComment{{
				Body: "x", Path: "app.go", Line: 1, Side: "RIGHT",
				Disposition: "must_fix", ScopeBasis: "whatever", ScopeEvidence: "nil deref",
			}},
			want: "invalid scopeBasis",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateReviewSubmitCommentDispositions(tc.comments)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestReviewSubmitStripsLooperOnlyFieldsAndRejectsBeforeSubmit(t *testing.T) {
	t.Parallel()

	// Unknown extra JSON keys are ignored by encoding/json into the struct.
	raw := []byte(`{
		"body": "Blocking\n\n<!-- looper:review id=abc head=deadbeef outcome=blocking -->",
		"comments": [{
			"body": "fix it",
			"path": "app.go",
			"line": 10,
			"side": "RIGHT",
			"disposition": "must_fix",
			"severity": "blocking",
			"scopeBasis": "introduced_regression",
			"scopeEvidence": "nil deref",
			"unknownExtra": true
		}]
	}`)
	var payload reviewSubmitPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if err := validateReviewSubmitCommentDispositions(payload.Comments); err != nil {
		t.Fatalf("validate dispositions: %v", err)
	}
	if payload.Comments[0].Disposition != "must_fix" || payload.Comments[0].ScopeBasis == "" {
		t.Fatalf("payload comments = %#v", payload.Comments[0])
	}
	// Provider mapping strips Looper-only fields (same as reviewSubmit path).
	mapped := githubinfra.ReviewComment{
		Body: payload.Comments[0].Body, Path: payload.Comments[0].Path,
		Line: payload.Comments[0].Line, Side: payload.Comments[0].Side,
	}
	if mapped.Body != "fix it" || mapped.Path != "app.go" {
		t.Fatalf("mapped = %#v", mapped)
	}

	// Reject path: follow_up never reaches SubmitReview.
	submitCalls := 0
	gateway := &budgetGateSubmitGateway{onSubmit: func() { submitCalls++ }}
	_ = gateway
	bad := []reviewSubmitComment{{
		Body: "x", Path: "app.go", Line: 1, Side: "RIGHT",
		Disposition: "follow_up", ScopeBasis: "independent_improvement", ScopeEvidence: "later",
	}}
	if err := validateReviewSubmitCommentDispositions(bad); err == nil {
		t.Fatal("expected follow_up rejection")
	}
	if submitCalls != 0 {
		t.Fatalf("SubmitReview calls = %d, want 0", submitCalls)
	}
}

func TestForgejoReviewSubmitUsesLocalDiffWithoutRemotePatch(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base, head, line := seedReviewSubmitLargeRepo(t, repo)
	var published map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reviews"):
			if err := json.NewDecoder(r.Body).Decode(&published); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 9, "state": "COMMENT", "commit_id": head})
		default:
			t.Errorf("unexpected remote dependency: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unavailable", http.StatusRequestEntityTooLarge)
		}
	}))
	defer server.Close()
	client, err := forge.NewForgejoClient(forge.RepositoryRef{ProviderID: "forgejo", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
	if err != nil {
		t.Fatal(err)
	}
	gateway := forgejoReviewSubmitGateway{client: client, localGit: githubinfra.New(githubinfra.Options{GitPath: "git"}), stamper: disclosure.FromConfig(config.Config{})}
	anchors, err := resolveReviewSubmitAnchors(context.Background(), gateway, "acme/looper", 42, repo, githubinfra.PullRequestDetail{BaseSHA: base, HeadSHA: head}, []reviewSubmitComment{{Path: "target/late.go", Line: line, Side: "RIGHT"}})
	if err != nil {
		t.Fatal(err)
	}
	err = gateway.SubmitReview(context.Background(), githubinfra.SubmitReviewInput{PRNumber: 42, Event: "COMMENT", Body: "Local review", CommitID: head, Comments: []githubinfra.ReviewComment{{Body: "Fix this change", Path: "target/late.go", Line: line, Side: "RIGHT"}}, Anchors: anchors})
	if err != nil {
		t.Fatal(err)
	}
	comments, _ := published["comments"].([]any)
	if len(comments) != 1 {
		t.Fatalf("missing native inline comment: %#v", published)
	}
	comment := comments[0].(map[string]any)
	if comment["path"] != "target/late.go" || comment["new_position"] != float64(line) {
		t.Fatalf("wrong native anchor: %#v", comment)
	}
	// A body-only review works even without local Git or any diff endpoint.
	anchors, err = resolveReviewSubmitAnchors(context.Background(), forgejoReviewSubmitGateway{}, "acme/looper", 42, repo, githubinfra.PullRequestDetail{}, nil)
	if err != nil || anchors != nil {
		t.Fatalf("body-only anchor lookup = %v, %v", anchors, err)
	}
}

func TestForgejoRereviewSubmissionUsesExactRequestAndRecoversLostResponse(t *testing.T) {
	const id = "reviewer:loop:head:rereview:11256"
	const reviewsURL = "/api/v1/repos/acme/looper/pulls/42/reviews"
	const marker = "<!-- looper:review id=" + id + " head=head outcome=clean -->"
	publishCalls := 0
	reviews := []map[string]any{
		{"id": 11220, "state": "COMMENT", "commit_id": "head", "user": map[string]any{"login": "reviewer"}},
		{"id": 11257, "state": "REQUEST_REVIEW", "user": map[string]any{"login": "reviewer"}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.URL.Path == "/api/v1/user":
			_, _ = w.Write([]byte(`{"id":33,"login":"reviewer"}`))
		case r.Method == http.MethodGet && r.URL.Path == reviewsURL:
			_ = json.NewEncoder(w).Encode(reviews)
		case r.Method == http.MethodPost && r.URL.Path == reviewsURL:
			publishCalls++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			// Forgejo committed the review and consumed the request, but the
			// application did not receive a success response.
			reviews[1] = map[string]any{"id": 11258, "state": "COMMENT", "commit_id": "head", "body": payload["body"], "user": map[string]any{"login": "reviewer"}}
			http.Error(w, "upstream connection reset", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := forge.NewForgejoClient(forge.RepositoryRef{ProviderID: "forgejo", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
	if err != nil {
		t.Fatal(err)
	}
	gateway := forgejoReviewSubmitGateway{client: client, rereviewMarker: id}
	submit := func(body string) error {
		return gateway.SubmitReview(context.Background(), githubinfra.SubmitReviewInput{PRNumber: 42, Event: "COMMENT", CommitID: "head", Body: body})
	}
	if err := submit(marker); err == nil || !strings.Contains(err.Error(), "request removed") {
		t.Fatalf("replaced request must not publish: %v", err)
	}
	reviews[1]["id"] = 11256
	if err := submit(strings.Replace(marker, ":11256", ":11257", 1)); err == nil || !strings.Contains(err.Error(), "trusted Forgejo re-review") {
		t.Fatalf("agent-supplied marker must not replace its bound marker: %v", err)
	}
	if err := submit(marker); err == nil {
		t.Fatal("expected lost response")
	}
	if err := submit(marker); err != nil {
		t.Fatalf("retry must find the committed review after the request disappears: %v", err)
	}
	if publishCalls != 1 {
		t.Fatalf("publish calls = %d, want 1", publishCalls)
	}
}

func TestValidateSandboxReviewTarget(t *testing.T) {
	const checkpoint = `{"snapshot":{"headSha":"head","baseSha":"base"},"detail":{"baseRefName":"main","isDraft":false}}`
	live := githubinfra.PullRequestDetail{HeadSHA: "head", BaseSHA: "base", BaseRefName: "main", State: "OPEN"}
	if err := validateSandboxReviewTarget(checkpoint, live); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*githubinfra.PullRequestDetail){
		"retarget": func(pr *githubinfra.PullRequestDetail) { pr.BaseRefName = "release" },
		"base":     func(pr *githubinfra.PullRequestDetail) { pr.BaseSHA = "new-base" },
		"head":     func(pr *githubinfra.PullRequestDetail) { pr.HeadSHA = "new-head" },
		"draft":    func(pr *githubinfra.PullRequestDetail) { pr.IsDraft = true },
		"closed":   func(pr *githubinfra.PullRequestDetail) { pr.State = "CLOSED" },
	} {
		t.Run(name, func(t *testing.T) {
			drift := live
			change(&drift)
			if validateSandboxReviewTarget(checkpoint, drift) == nil {
				t.Fatal("accepted changed PR")
			}
		})
	}
}

func TestValidateReviewSubmitStandaloneModeAllowsNeedsHumanAndRejectsFollowUp(t *testing.T) {
	t.Parallel()
	needsHumanComment := []reviewSubmitComment{{
		Body: "Does AGENTS.md require preserving this legacy route?", Path: "app.go", Line: 10, Side: "RIGHT",
		Disposition: "needs_human", ScopeBasis: "ambiguous_intent", ScopeEvidence: "PR description omits route compatibility requirement",
	}}
	if err := validateReviewSubmitCommentDispositionsWithOptions(needsHumanComment, false); err == nil || !strings.Contains(err.Error(), "needs_human") {
		t.Fatalf("pair mode validateReviewSubmitCommentDispositionsWithOptions(needs_human) = %v, want rejection", err)
	}
	if err := validateReviewSubmitCommentDispositionsWithOptions(needsHumanComment, true); err != nil {
		t.Fatalf("standalone mode validateReviewSubmitCommentDispositionsWithOptions(needs_human) = %v, want nil", err)
	}
	missingScope := []reviewSubmitComment{{
		Body: "Needs human", Path: "app.go", Line: 10, Side: "RIGHT",
		Disposition: "needs_human",
	}}
	if err := validateReviewSubmitCommentDispositionsWithOptions(missingScope, true); err != nil {
		t.Fatalf("standalone mode rejected needs_human without optional scopeBasis/scopeEvidence: %v", err)
	}
	invalidScope := []reviewSubmitComment{{
		Body: "Needs human", Path: "app.go", Line: 10, Side: "RIGHT",
		Disposition: "needs_human", ScopeBasis: "vibes",
	}}
	if err := validateReviewSubmitCommentDispositionsWithOptions(invalidScope, true); err == nil || !strings.Contains(err.Error(), "invalid scopeBasis") {
		t.Fatalf("standalone mode invalid scopeBasis = %v, want rejection", err)
	}
	followUpComment := []reviewSubmitComment{{
		Body: "Nice to have", Path: "app.go", Line: 10, Side: "RIGHT",
		Disposition: "follow_up", ScopeBasis: "independent_improvement", ScopeEvidence: "unrelated cleanup",
	}}
	if err := validateReviewSubmitCommentDispositionsWithOptions(followUpComment, true); err == nil || !strings.Contains(err.Error(), "follow_up") {
		t.Fatalf("standalone mode validateReviewSubmitCommentDispositionsWithOptions(follow_up) = %v, want rejection", err)
	}

	needsHumanBody := "Human judgment required (needs_human) on route compatibility.\n<!-- looper:review id=abc head=def outcome=non_blocking -->"
	if err := validateReviewSubmitBodyWithOptions(needsHumanBody, needsHumanComment, "def", "COMMENT", commentOnlyReviewPolicy, "octocat", false); err == nil {
		t.Fatal("pair mode accepted needs_human in visible review body")
	}
	if err := validateReviewSubmitBodyWithOptions(needsHumanBody, needsHumanComment, "def", "COMMENT", commentOnlyReviewPolicy, "octocat", true); err != nil {
		t.Fatalf("standalone mode validateReviewSubmitBodyWithOptions(needs_human) = %v, want nil", err)
	}
	followUpBody := "Also a follow_up cleanup.\n<!-- looper:review id=abc head=def outcome=non_blocking -->"
	if err := validateReviewSubmitBodyWithOptions(followUpBody, needsHumanComment, "def", "COMMENT", commentOnlyReviewPolicy, "octocat", true); err == nil || !strings.Contains(err.Error(), "follow_up") {
		t.Fatalf("standalone mode validateReviewSubmitBodyWithOptions(follow_up) = %v, want rejection", err)
	}
}

func TestReviewSubmitIsReviewFixPairActive(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dbPath := filepath.Join(root, "looper.sqlite")
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), dbPath, storage.SQLiteCoordinatorOptions{Migrations: storage.EmbeddedMigrations, BackupDir: filepath.Join(root, "backups")})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator: %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("RunPending: %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-11-26T10:00:00.000Z"
	repo := "acme/looper"
	prNumber := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{ID: "p_standalone", Name: "Standalone", RepoPath: root, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("Projects.Upsert: %v", err)
	}
	falseVal := false
	cfg, err := config.DefaultConfig(root)
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	cfg.Storage.DBPath = dbPath
	cfg.Projects = []config.ProjectRefConfig{{
		ID: "p_standalone", Name: "Standalone", Repo: repo, RepoPath: root,
		Roles: &config.PartialRoleConfigs{Fixer: &config.PartialFixerRoleConfig{AutoDiscovery: &falseVal}},
	}}

	// Project overrides fixer.autoDiscovery=false with no fixer loop -> standalone (false).
	pairActive, err := reviewSubmitIsReviewFixPairActive(context.Background(), cfg, repo, prNumber, root)
	if err != nil || pairActive {
		t.Fatalf("standalone with no fixer loop = (%v, %v), want (false, nil)", pairActive, err)
	}

	// Historical terminated fixer loop -> still standalone (false).
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{
		ID: "loop_fixer_done", Seq: 1, ProjectID: "p_standalone", Type: "fixer", TargetType: "pull_request",
		Repo: &repo, PRNumber: &prNumber, Status: "terminated", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Loops.Upsert(done): %v", err)
	}
	pairActive, err = reviewSubmitIsReviewFixPairActive(context.Background(), cfg, repo, prNumber, root)
	if err != nil || pairActive {
		t.Fatalf("standalone with terminated fixer loop = (%v, %v), want (false, nil)", pairActive, err)
	}

	// Active fixer loop on same PR -> pair mode (true).
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{
		ID: "loop_fixer_active", Seq: 2, ProjectID: "p_standalone", Type: "fixer", TargetType: "pull_request",
		Repo: &repo, PRNumber: &prNumber, Status: "waiting", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Loops.Upsert(active): %v", err)
	}
	pairActive, err = reviewSubmitIsReviewFixPairActive(context.Background(), cfg, repo, prNumber, root)
	if err != nil || !pairActive {
		t.Fatalf("standalone config with active fixer loop = (%v, %v), want (true, nil)", pairActive, err)
	}

	// Default config (fixer.autoDiscovery=true) -> pair mode (true).
	cfgDefault, _ := config.DefaultConfig(root)
	cfgDefault.Storage.DBPath = filepath.Join(root, "missing.sqlite")
	pairActive, err = reviewSubmitIsReviewFixPairActive(context.Background(), cfgDefault, "acme/other", prNumber, root)
	if err != nil || !pairActive {
		t.Fatalf("default config (fixer autoDiscovery=true) = (%v, %v), want (true, nil)", pairActive, err)
	}
}
