package reviewer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/disclosure"
	"github.com/nexu-io/looper/internal/e2e/harness"
	githubinfra "github.com/nexu-io/looper/internal/infra/github"
	"github.com/nexu-io/looper/internal/infra/shell"
	"github.com/nexu-io/looper/internal/reviewer/criteria"
	"github.com/nexu-io/looper/internal/storage"
)

func TestThreadResolutionReplyPassesStampedGitHubPublicationBoundary(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, harness.GHSchema{})
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	const (
		repo     = "acme/looper"
		threadID = "MDQ6UHVsbFJlcXVlc3RSZXZpZXdUaHJlYWQxMjM0NTY="
		headSHA  = "0dd6a5019812fc422f9f20626530758ad67ad66e"
	)
	fakeGH.WriteState(t, harness.GHState{PullRequests: map[string]harness.GHPullRequest{
		repo + "#42": {Number: 42, Repo: repo, Threads: []harness.GHThread{{ID: threadID}}},
	}})

	policy := config.ReviewerThreadResolutionConfig{Mode: config.ReviewerThreadResolutionModeResolveObjective}
	body := (&Runner{}).buildThreadResolutionReply(threadID, headSHA, threadResolutionAgentDecision{
		Decision: "objectively_fixed", Evidence: "the nil check is present", Confidence: "high",
	}, policy)
	stamper := disclosure.Stamper{Config: config.DisclosureConfig{
		Enabled:  true,
		Channels: config.DisclosureChannelsConfig{ReviewComment: true},
	}}
	body = stamper.ReviewComment(body, "reviewer")

	gateway := githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path})
	if err := gateway.AddReviewThreadReply(context.Background(), githubinfra.AddReviewThreadReplyInput{Repo: repo, ThreadID: threadID, Body: body}); err != nil {
		t.Fatalf("AddReviewThreadReply() error = %v", err)
	}
	if err := gateway.ResolveReviewThread(context.Background(), githubinfra.ResolveReviewThreadInput{Repo: repo, ThreadID: threadID}); err != nil {
		t.Fatalf("ResolveReviewThread() error = %v", err)
	}

	stateBytes, err := os.ReadFile(fakeGH.StatePath)
	if err != nil {
		t.Fatalf("ReadFile(fake gh state) error = %v", err)
	}
	var state harness.GHState
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("Unmarshal(fake gh state) error = %v", err)
	}
	thread := state.PullRequests[repo+"#42"].Threads[0]
	if !thread.IsResolved {
		t.Fatal("review thread remained unresolved")
	}
	if len(thread.Comments) != 1 || thread.Comments[0].Body != body {
		t.Fatalf("thread comments = %#v, want stamped audit reply", thread.Comments)
	}
}

func TestReviewerAutoMergeHappyPathWithFakeGH(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, harness.GHSchema{JSONFieldAllowlist: map[string][]string{"pr view": {"number", "title", "body", "url", "state", "createdAt", "updatedAt", "closedAt", "isDraft", "reviewDecision", "labels", "headRefName", "baseRefName", "headRefOid", "baseRefOid", "author", "authorAssociation", "reviewRequests", "comments", "reviews", "statusCheckRollup", "mergeStateStatus"}}})
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	fakeGH.WriteState(t, harness.GHState{
		Commands: map[string]any{"pr diff": map[string]any{"stdout": json.RawMessage(`"diff --git a/app.go b/app.go\n@@ -1,1 +1,2 @@\n-old\n+new\n+more\n"`)}},
		Routes: map[string]any{
			"repos/acme/looper/issues/358":               json.RawMessage(`{"number":358,"title":"Auto merge","body":"## Acceptance criteria\n- ship app change\n- add more\n","html_url":"https://example.test/issues/358","state":"open","created_at":"2026-05-14T12:00:00Z","updated_at":"2026-05-14T12:00:00Z","user":{"login":"octo"},"labels":[{"name":"triaged"},{"name":"dispatch/plan"}]}`),
			"repos/acme/looper":                          json.RawMessage(`{"allow_squash_merge":true,"allow_merge_commit":true,"allow_rebase_merge":true,"allow_auto_merge":true}`),
			"repos/acme/looper/branches/main/protection": json.RawMessage(`{"required_status_checks":{"contexts":["ci"]}}`),
		},
		CurrentUserLogin: "reviewer",
		PullRequests: map[string]harness.GHPullRequest{
			"acme/looper#42": {Number: 42, Repo: "acme/looper", Title: "Review me", Body: "Implements feature.\n\nCloses #358", State: "OPEN", Labels: []string{"looper:worker-ready"}, HeadRefName: "feature/review-me", BaseRefName: "main", HeadSHA: "abc123", BaseSHA: "base123", Author: "octocat", ReviewRequests: []string{"reviewer"}},
		},
	})

	fixture := newRunnerFixture(t)
	ctx := context.Background()
	repoPath := t.TempDir()
	baseBranch := "main"
	if err := fixture.repos.Projects.Upsert(ctx, storage.ProjectRecord{ID: "project_1", Name: "Looper", RepoPath: repoPath, BaseBranch: &baseBranch, CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO()}); err != nil {
		t.Fatalf("Projects.Upsert() error = %v", err)
	}
	github := reviewerIntegrationGatewayAdapter{Gateway: githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: repoPath, Now: fixture.now})}
	agent := &fakeAgentExecutor{results: []AgentResult{{Status: "completed", Summary: "No actionable findings", Stdout: `__LOOPER_RESULT__={"summary":"No actionable findings"}`, ParseStatus: "parsed"}}}
	runner := New(Options{DB: fixture.coordinator.DB(), Repos: fixture.repos, GitHub: github, Git: &fakeGitGateway{}, AgentExecutor: agent, Logger: fixture.logger, Now: fixture.now, ReviewEvents: config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventApprove}, LoopConfig: testReviewerLoopConfig(), CustomInstructions: reviewerAutoMergeTestConfig(t), CriteriaVerifier: stubCriteriaVerifier{responses: map[criteria.AcceptanceCriterion]criteria.CriterionAssessment{
		"ship app change": {Verdict: criteria.VerdictPass, Justification: "present in diff", Evidence: []criteria.Evidence{{FilePath: "app.go", StartLine: 1, EndLine: 2}}},
		"add more":        {Verdict: criteria.VerdictPass, Justification: "present in diff", Evidence: []criteria.Evidence{{FilePath: "app.go", StartLine: 2, EndLine: 2}}},
	}}})
	repo := "acme/looper"
	prNumber := int64(42)
	metadata := `{"followUpdates":true,"loop":{"enabled":true}}`
	loop := storage.LoopRecord{ID: "loop_fakegh_auto_merge_pass", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "queued", MetadataJSON: &metadata, CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO()}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatalf("Loops.Upsert() error = %v", err)
	}
	queue, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber})
	if err != nil {
		t.Fatalf("enqueue() error = %v", err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
	if err != nil || claimed == nil || claimed.ID != queue.ID {
		t.Fatalf("ClaimNextOfType() = (%#v, %v), want queue item %s", claimed, err, queue.ID)
	}
	result, err := runner.ProcessClaimedItem(ctx, *claimed)
	if err != nil {
		t.Fatalf("ProcessClaimedItem() error = %v", err)
	}
	logBytes, err := os.ReadFile(fakeGH.InvocationLog)
	if err != nil {
		t.Fatalf("ReadFile(invocation log) error = %v", err)
	}
	if result.Status != "success" {
		t.Fatalf("result = %#v\ninvocations:\n%s", result, string(logBytes))
	}
	assertOrderedText(t, string(logBytes),
		`"argv":["api","repos/acme/looper/pulls/42/reviews","--method","POST","--input","-","--include"]`,
		`"argv":["pr","merge","42","--repo","acme/looper","--auto","--squash","--match-head-commit","abc123"]`,
	)
	if !strings.Contains(string(logBytes), criteriaVerificationHeading) {
		t.Fatalf("invocation log missing criteria verification heading:\n%s", string(logBytes))
	}
}

func TestReviewerAutoMergeCriteriaFailWithFakeGH(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, harness.GHSchema{JSONFieldAllowlist: map[string][]string{"pr view": {"number", "title", "body", "url", "state", "createdAt", "updatedAt", "closedAt", "isDraft", "reviewDecision", "labels", "headRefName", "baseRefName", "headRefOid", "baseRefOid", "author", "authorAssociation", "reviewRequests", "comments", "reviews", "statusCheckRollup", "mergeStateStatus"}}})
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	fakeGH.WriteState(t, harness.GHState{
		Commands: map[string]any{"pr diff": map[string]any{"stdout": json.RawMessage(`"diff --git a/app.go b/app.go\n@@ -1,1 +1,1 @@\n-old\n+new\n"`)}},
		Routes: map[string]any{
			"repos/acme/looper/issues/358": json.RawMessage(`{"number":358,"title":"Auto merge","body":"## Acceptance criteria\n- ship app change\n- add tests\n","html_url":"https://example.test/issues/358","state":"open","created_at":"2026-05-14T12:00:00Z","updated_at":"2026-05-14T12:00:00Z","user":{"login":"octo"},"labels":[{"name":"triaged"},{"name":"dispatch/plan"}]}`),
		},
		CurrentUserLogin: "reviewer",
		PullRequests: map[string]harness.GHPullRequest{
			"acme/looper#42": {Number: 42, Repo: "acme/looper", Title: "Review me", Body: "Implements feature.\n\nCloses #358", State: "OPEN", Labels: []string{"looper:worker-ready"}, HeadRefName: "feature/review-me", BaseRefName: "main", HeadSHA: "abc123", BaseSHA: "base123", Author: "octocat", ReviewRequests: []string{"reviewer"}},
		},
	})

	fixture := newRunnerFixture(t)
	ctx := context.Background()
	repoPath := t.TempDir()
	baseBranch := "main"
	if err := fixture.repos.Projects.Upsert(ctx, storage.ProjectRecord{ID: "project_1", Name: "Looper", RepoPath: repoPath, BaseBranch: &baseBranch, CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO()}); err != nil {
		t.Fatalf("Projects.Upsert() error = %v", err)
	}
	github := reviewerIntegrationGatewayAdapter{Gateway: githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: repoPath, Now: fixture.now})}
	agent := &fakeAgentExecutor{results: []AgentResult{{Status: "completed", Summary: "No actionable findings", Stdout: `__LOOPER_RESULT__={"summary":"No actionable findings"}`, ParseStatus: "parsed"}}}
	runner := New(Options{DB: fixture.coordinator.DB(), Repos: fixture.repos, GitHub: github, Git: &fakeGitGateway{}, AgentExecutor: agent, Logger: fixture.logger, Now: fixture.now, ReviewEvents: config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventApprove}, LoopConfig: testReviewerLoopConfig(), CustomInstructions: reviewerAutoMergeTestConfig(t), CriteriaVerifier: stubCriteriaVerifier{responses: map[criteria.AcceptanceCriterion]criteria.CriterionAssessment{
		"ship app change": {Verdict: criteria.VerdictPass, Justification: "present in diff", Evidence: []criteria.Evidence{{FilePath: "app.go", StartLine: 1, EndLine: 1}}},
		"add tests":       {Verdict: criteria.VerdictFail, Justification: "no test change in diff"},
	}}})
	repo := "acme/looper"
	prNumber := int64(42)
	metadata := `{"followUpdates":true,"loop":{"enabled":true}}`
	loop := storage.LoopRecord{ID: "loop_fakegh_auto_merge_fail", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "queued", MetadataJSON: &metadata, CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO()}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatalf("Loops.Upsert() error = %v", err)
	}
	queue, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber})
	if err != nil {
		t.Fatalf("enqueue() error = %v", err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
	if err != nil || claimed == nil || claimed.ID != queue.ID {
		t.Fatalf("ClaimNextOfType() = (%#v, %v), want queue item %s", claimed, err, queue.ID)
	}
	result, err := runner.ProcessClaimedItem(ctx, *claimed)
	if err != nil {
		t.Fatalf("ProcessClaimedItem() error = %v", err)
	}
	logBytes, err := os.ReadFile(fakeGH.InvocationLog)
	if err != nil {
		t.Fatalf("ReadFile(invocation log) error = %v", err)
	}
	if result.Status != "success" {
		t.Fatalf("result = %#v\ninvocations:\n%s", result, string(logBytes))
	}
	assertOrderedText(t, string(logBytes),
		`"argv":["api","repos/acme/looper/pulls/42/reviews","--method","POST","--input","-","--include"]`,
		`"argv":["api","repos/acme/looper/issues/358/labels/triaged","--method","DELETE"]`,
		`"argv":["api","repos/acme/looper/issues/358/labels/dispatch%2Fplan","--method","DELETE"]`,
	)
	if strings.Contains(string(logBytes), `"argv":["pr","merge","42"`) {
		t.Fatalf("criteria-fail path unexpectedly enabled auto-merge:\n%s", string(logBytes))
	}
	if !strings.Contains(string(logBytes), criteriaFailCommentMarker) && !strings.Contains(string(logBytes), "criteria-fail") {
		t.Fatalf("invocation log missing criteria-fail marker:\n%s", string(logBytes))
	}
}

func assertOrderedText(t *testing.T, text string, parts ...string) {
	t.Helper()
	index := 0
	for _, part := range parts {
		next := strings.Index(text[index:], part)
		if next < 0 {
			t.Fatalf("missing ordered text %q in:\n%s", part, text)
		}
		index += next + len(part)
	}
}

type reviewerIntegrationGatewayAdapter struct{ *githubinfra.Gateway }

func (a reviewerIntegrationGatewayAdapter) ListOpenPullRequests(ctx context.Context, input ListOpenPullRequestsInput) ([]PullRequestSummary, error) {
	prs, err := a.Gateway.ListOpenPullRequests(ctx, githubinfra.ListOpenPullRequestsInput{Repo: input.Repo, CWD: input.CWD, Limit: input.Limit, Label: input.Label, Labels: input.Labels})
	if err != nil {
		return nil, err
	}
	out := make([]PullRequestSummary, 0, len(prs))
	for _, pr := range prs {
		out = append(out, PullRequestSummary{Number: pr.Number, Title: pr.Title, State: pr.State, IsDraft: pr.IsDraft, ReviewDecision: pr.ReviewDecision, Labels: append([]string(nil), pr.Labels...), HeadSHA: pr.HeadSHA, BaseSHA: pr.BaseSHA, HasConflicts: pr.HasConflicts, Author: pr.Author, ReviewRequests: append([]string(nil), pr.ReviewRequests...), Reviews: pr.Reviews})
	}
	return out, nil
}

func (a reviewerIntegrationGatewayAdapter) ListReviewRequestedPullRequests(ctx context.Context, input ListReviewRequestedPullRequestsInput) ([]PullRequestSummary, error) {
	prs, err := a.Gateway.ListReviewRequestedPullRequests(ctx, githubinfra.ListReviewRequestedPullRequestsInput{Repo: input.Repo, CWD: input.CWD, Limit: input.Limit, Reviewer: input.Reviewer})
	if err != nil {
		return nil, err
	}
	out := make([]PullRequestSummary, 0, len(prs))
	for _, pr := range prs {
		out = append(out, PullRequestSummary{Number: pr.Number, Title: pr.Title, State: pr.State, IsDraft: pr.IsDraft, ReviewDecision: pr.ReviewDecision, Labels: append([]string(nil), pr.Labels...), HeadSHA: pr.HeadSHA, BaseSHA: pr.BaseSHA, HasConflicts: pr.HasConflicts, Author: pr.Author, ReviewRequests: append([]string(nil), pr.ReviewRequests...), Reviews: pr.Reviews})
	}
	return out, nil
}

func (a reviewerIntegrationGatewayAdapter) GetCurrentUserLogin(ctx context.Context, cwd string) (string, error) {
	return a.Gateway.GetCurrentUserLogin(ctx, cwd)
}

func (a reviewerIntegrationGatewayAdapter) ViewPullRequest(ctx context.Context, input ViewPullRequestInput) (PullRequestDetail, error) {
	// Match production reviewerGitHubAdapter: use the reviewer profile so reviews
	// are present even when a DiscoverySnapshot is attached to ctx.
	detail, err := a.Gateway.ViewPullRequestForReviewer(ctx, githubinfra.ViewPullRequestInput{Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.CWD})
	if err != nil {
		return PullRequestDetail{}, err
	}
	issueComments := make([]map[string]any, 0, len(detail.IssueComments))
	for _, comment := range detail.IssueComments {
		issueComments = append(issueComments, map[string]any{"body": comment.Body})
	}
	return PullRequestDetail{Number: detail.Number, Title: detail.Title, Body: detail.Body, State: detail.State, IsDraft: detail.IsDraft, ReviewDecision: detail.ReviewDecision, Labels: append([]string(nil), detail.Labels...), HeadSHA: detail.HeadSHA, BaseSHA: detail.BaseSHA, HeadRefName: detail.HeadRefName, BaseRefName: detail.BaseRefName, Author: detail.Author, ReviewRequests: append([]string(nil), detail.ReviewRequests...), HasConflicts: detail.HasConflicts, Comments: detail.Comments, IssueComments: issueComments, Reviews: detail.Reviews}, nil
}

func (a reviewerIntegrationGatewayAdapter) LoadPullRequestReviews(ctx context.Context, input ViewPullRequestInput) ([]map[string]any, error) {
	detail, err := a.ViewPullRequest(ctx, input)
	if err != nil {
		return nil, err
	}
	return detail.Reviews, nil
}

func (a reviewerIntegrationGatewayAdapter) GetPullRequestHeadSHA(ctx context.Context, input ViewPullRequestInput) (string, error) {
	return a.Gateway.GetPullRequestHeadSHA(ctx, githubinfra.ViewPullRequestInput{Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.CWD})
}

func (a reviewerIntegrationGatewayAdapter) ViewIssue(ctx context.Context, input githubinfra.ViewIssueInput) (githubinfra.IssueDetail, error) {
	return a.Gateway.ViewIssue(ctx, input)
}

func (a reviewerIntegrationGatewayAdapter) GetRepositorySettings(ctx context.Context, input githubinfra.RepositorySettingsInput) (githubinfra.RepositorySettings, error) {
	return a.Gateway.GetRepositorySettings(ctx, input)
}

func (a reviewerIntegrationGatewayAdapter) GetBranchProtection(ctx context.Context, input githubinfra.BranchProtectionInput) (githubinfra.BranchProtection, error) {
	return a.Gateway.GetBranchProtection(ctx, input)
}

func (a reviewerIntegrationGatewayAdapter) CapturePullRequestSnapshot(ctx context.Context, input CapturePullRequestSnapshotInput) (storage.PullRequestSnapshotRecord, error) {
	return a.Gateway.CapturePullRequestSnapshot(ctx, githubinfra.CapturePullRequestSnapshotInput{ProjectID: input.ProjectID, Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.CWD, CapturedAt: input.CapturedAt})
}

func (a reviewerIntegrationGatewayAdapter) FindReviewMarker(ctx context.Context, input VerifyReviewMarkerInput) (ReviewMarkerResult, error) {
	found, err := a.Gateway.FindReviewMarker(ctx, githubinfra.VerifyReviewMarkerInput{Repo: input.Repo, PRNumber: input.PRNumber, Marker: input.Marker, AllowedReviewEvents: reviewEventsToStringsLocal(input.AllowedReviewEvents), AuthorLogin: input.AuthorLogin, AllowCleanComment: input.AllowCleanComment, CWD: input.CWD})
	if err != nil {
		return ReviewMarkerResult{}, err
	}
	return ReviewMarkerResult{Found: found.Found, Outcome: found.Outcome, Event: ReviewEvent(found.Event), AuthorLogin: found.AuthorLogin, Body: found.Body, InlineCommentBodies: append([]string(nil), found.InlineCommentBodies...)}, nil
}

func (a reviewerIntegrationGatewayAdapter) CreateIssueComment(ctx context.Context, input IssueCommentInput) (IssueCommentResult, error) {
	comment, err := a.Gateway.CreateIssueComment(ctx, githubinfra.IssueCommentInput{Repo: input.Repo, IssueNumber: input.IssueNumber, Body: input.Body, CWD: input.CWD})
	if err != nil {
		return IssueCommentResult{}, err
	}
	return IssueCommentResult{ID: comment.ID, URL: comment.URL}, nil
}

func (a reviewerIntegrationGatewayAdapter) ListIssueComments(ctx context.Context, input ViewPullRequestInput) ([]IssueComment, error) {
	comments, err := a.Gateway.ListIssueComments(ctx, githubinfra.ViewIssueInput{Repo: input.Repo, IssueNumber: input.PRNumber, CWD: input.CWD})
	if err != nil {
		return nil, err
	}
	out := make([]IssueComment, 0, len(comments))
	for _, comment := range comments {
		out = append(out, IssueComment{ID: comment.ID, Body: comment.Body})
	}
	return out, nil
}

func (a reviewerIntegrationGatewayAdapter) UpdateIssueComment(ctx context.Context, input UpdateIssueCommentInput) error {
	return a.Gateway.UpdateIssueComment(ctx, githubinfra.UpdateIssueCommentInput{Repo: input.Repo, CommentID: input.CommentID, Body: input.Body, CWD: input.CWD})
}

func (a reviewerIntegrationGatewayAdapter) SubmitReview(ctx context.Context, input githubinfra.SubmitReviewInput) error {
	return a.Gateway.SubmitReview(ctx, input)
}

func (a reviewerIntegrationGatewayAdapter) EnableAutoMerge(ctx context.Context, input githubinfra.EnableAutoMergeInput) error {
	return a.Gateway.EnableAutoMerge(ctx, input)
}

func (a reviewerIntegrationGatewayAdapter) AddPullRequestReaction(ctx context.Context, input PullRequestReactionInput) error {
	return a.Gateway.AddPullRequestReaction(ctx, githubinfra.PullRequestReactionInput{Repo: input.Repo, PRNumber: input.PRNumber, Content: input.Content, CWD: input.CWD})
}

func (a reviewerIntegrationGatewayAdapter) RemovePullRequestReaction(ctx context.Context, input PullRequestReactionInput) error {
	return a.Gateway.RemovePullRequestReaction(ctx, githubinfra.PullRequestReactionInput{Repo: input.Repo, PRNumber: input.PRNumber, Content: input.Content, CWD: input.CWD})
}

func (a reviewerIntegrationGatewayAdapter) AddPullRequestLabels(ctx context.Context, input PullRequestLabelsInput) error {
	return a.Gateway.AddPullRequestLabels(ctx, githubinfra.PullRequestLabelsInput{Repo: input.Repo, PRNumber: input.PRNumber, Labels: input.Labels, CWD: input.CWD})
}

func (a reviewerIntegrationGatewayAdapter) RemovePullRequestLabels(ctx context.Context, input PullRequestLabelsInput) error {
	return a.Gateway.RemovePullRequestLabels(ctx, githubinfra.PullRequestLabelsInput{Repo: input.Repo, PRNumber: input.PRNumber, Labels: input.Labels, CWD: input.CWD})
}

func (a reviewerIntegrationGatewayAdapter) RemoveIssueLabels(ctx context.Context, input githubinfra.IssueLabelsInput) error {
	return a.Gateway.RemoveIssueLabels(ctx, input)
}

func (a reviewerIntegrationGatewayAdapter) ListReviewThreads(ctx context.Context, input ListReviewThreadsInput) ([]ReviewThread, error) {
	threads, err := a.Gateway.ListReviewThreads(ctx, githubinfra.ListReviewThreadsInput{Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.CWD, Limit: input.Limit, AllPages: input.AllPages})
	if err != nil {
		return nil, err
	}
	out := make([]ReviewThread, 0, len(threads))
	for _, thread := range threads {
		comments := make([]ReviewThreadComment, 0, len(thread.Comments))
		for _, comment := range thread.Comments {
			comments = append(comments, ReviewThreadComment{ID: comment.ID, Body: comment.Body, Author: comment.Author, AuthorAssociation: comment.AuthorAssociation, CreatedAt: comment.CreatedAt, UpdatedAt: comment.UpdatedAt, Path: comment.Path, Line: comment.Line, OriginalCommitOID: comment.OriginalCommitOID, CommitOID: comment.CommitOID, URL: comment.URL})
		}
		out = append(out, ReviewThread{ID: thread.ID, IsResolved: thread.IsResolved, Path: thread.Path, Line: thread.Line, URL: thread.URL, Comments: comments})
	}
	return out, nil
}

func (a reviewerIntegrationGatewayAdapter) AddReviewThreadReply(ctx context.Context, input AddReviewThreadReplyInput) error {
	return a.Gateway.AddReviewThreadReply(ctx, githubinfra.AddReviewThreadReplyInput{Repo: input.Repo, ThreadID: input.ThreadID, Body: input.Body, CWD: input.CWD})
}

func (a reviewerIntegrationGatewayAdapter) ResolveReviewThread(ctx context.Context, input ResolveReviewThreadInput) error {
	return a.Gateway.ResolveReviewThread(ctx, githubinfra.ResolveReviewThreadInput{Repo: input.Repo, ThreadID: input.ThreadID, CWD: input.CWD})
}

func reviewEventsToStringsLocal(events []ReviewEvent) []string {
	result := make([]string, 0, len(events))
	for _, event := range events {
		result = append(result, string(event))
	}
	return result
}

func TestReviewerBaseAdvanceBeforePublishWithFakeGH(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, harness.GHSchema{JSONFieldAllowlist: map[string][]string{"pr view": {"number", "title", "body", "url", "state", "createdAt", "updatedAt", "closedAt", "isDraft", "reviewDecision", "labels", "headRefName", "baseRefName", "headRefOid", "baseRefOid", "author", "authorAssociation", "reviewRequests", "comments", "reviews", "statusCheckRollup", "mergeStateStatus"}}})
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	fakeGH.WriteState(t, harness.GHState{
		Commands: map[string]any{"pr diff": map[string]any{"stdout": json.RawMessage(`"diff --git a/app.go b/app.go\n@@ -1,1 +1,2 @@\n-old\n+new\n+more\n"`)}},
		Routes: map[string]any{
			"repos/acme/looper/issues/358":               json.RawMessage(`{"number":358,"title":"Auto merge","body":"## Acceptance criteria\n- ship app change\n- add more\n","html_url":"https://example.test/issues/358","state":"open","created_at":"2026-05-14T12:00:00Z","updated_at":"2026-05-14T12:00:00Z","user":{"login":"octo"},"labels":[{"name":"triaged"},{"name":"dispatch/plan"}]}`),
			"repos/acme/looper":                          json.RawMessage(`{"allow_squash_merge":true,"allow_merge_commit":true,"allow_rebase_merge":true,"allow_auto_merge":true}`),
			"repos/acme/looper/branches/main/protection": json.RawMessage(`{"required_status_checks":{"contexts":["ci"]}}`),
		},
		CurrentUserLogin: "reviewer",
		PullRequests: map[string]harness.GHPullRequest{
			"acme/looper#42": {Number: 42, Repo: "acme/looper", Title: "Review me", Body: "Implements feature.\n\nCloses #358", State: "OPEN", Labels: []string{"looper:worker-ready"}, HeadRefName: "feature/review-me", BaseRefName: "main", HeadSHA: "abc123", BaseSHA: "base123", Author: "octocat", ReviewRequests: []string{"reviewer"}},
		},
	})

	fixture := newRunnerFixture(t)
	ctx := context.Background()
	repoPath := t.TempDir()
	baseBranch := "main"
	if err := fixture.repos.Projects.Upsert(ctx, storage.ProjectRecord{ID: "project_1", Name: "Looper", RepoPath: repoPath, BaseBranch: &baseBranch, CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO()}); err != nil {
		t.Fatalf("Projects.Upsert() error = %v", err)
	}
	github := reviewerIntegrationGatewayAdapter{Gateway: githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: repoPath, Now: fixture.now})}
	agent := &fakeAgentExecutor{results: []AgentResult{{Status: "completed", Summary: "No actionable findings", Stdout: `__LOOPER_RESULT__={"summary":"No actionable findings"}`, ParseStatus: "parsed"}}}
	git := &baseDriftGitGateway{}
	agent.onStart = func(AgentRunInput) {
		state := readFakeGHState(t, fakeGH.StatePath)
		pr := state.PullRequests["acme/looper#42"]
		pr.BaseSHA = "advanced-base"
		state.PullRequests["acme/looper#42"] = pr
		fakeGH.WriteState(t, state)
	}
	runner := New(Options{DB: fixture.coordinator.DB(), Repos: fixture.repos, GitHub: github, Git: git, AgentExecutor: agent, Logger: fixture.logger, Now: fixture.now, ReviewEvents: config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventApprove}, LoopConfig: testReviewerLoopConfig(), CustomInstructions: reviewerAutoMergeTestConfig(t), CriteriaVerifier: stubCriteriaVerifier{responses: map[criteria.AcceptanceCriterion]criteria.CriterionAssessment{
		"ship app change": {Verdict: criteria.VerdictPass, Justification: "present in diff", Evidence: []criteria.Evidence{{FilePath: "app.go", StartLine: 1, EndLine: 2}}},
		"add more":        {Verdict: criteria.VerdictPass, Justification: "present in diff", Evidence: []criteria.Evidence{{FilePath: "app.go", StartLine: 2, EndLine: 2}}},
	}}})
	repo := "acme/looper"
	prNumber := int64(42)
	metadata := `{"followUpdates":true,"loop":{"enabled":true}}`
	loop := storage.LoopRecord{ID: "loop_fakegh_auto_merge_pass", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "queued", MetadataJSON: &metadata, CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO()}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatalf("Loops.Upsert() error = %v", err)
	}
	queue, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber})
	if err != nil {
		t.Fatalf("enqueue() error = %v", err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
	if err != nil || claimed == nil || claimed.ID != queue.ID {
		t.Fatalf("ClaimNextOfType() = (%#v, %v), want queue item %s", claimed, err, queue.ID)
	}
	result, err := runner.ProcessClaimedItem(ctx, *claimed)
	if err != nil {
		t.Fatalf("ProcessClaimedItem() error = %v", err)
	}
	logBytes, err := os.ReadFile(fakeGH.InvocationLog)
	if err != nil {
		t.Fatalf("ReadFile(invocation log) error = %v", err)
	}
	if result.Status != "skipped" {
		t.Fatalf("result = %#v\ninvocations:\n%s", result, string(logBytes))
	}
	run, err := fixture.repos.Runs.GetByID(ctx, result.RunID)
	if err != nil || run == nil {
		t.Fatalf("load run: %v, %v", run, err)
	}
	checkpoint := parseCheckpoint(run.CheckpointJSON)
	if checkpoint.SkipKind != "stale" || checkpoint.PendingReview != nil || !strings.Contains(checkpoint.SkipReason, "PR base changed before publish") {
		t.Fatalf("expected stale review with no pending publication, got %#v", checkpoint)
	}
	if git.diffReads != 0 {
		t.Fatalf("criteria diff reads = %d, want none after base drift", git.diffReads)
	}
	assertNoMutatingPublicationBesidesEyes(t, logBytes)
}

type baseDriftGitGateway struct {
	fakeGitGateway
	diffReads int
}

func (g *baseDriftGitGateway) ReadPullRequestDiff(ctx context.Context, cwd, base, head string) (string, error) {
	g.diffReads++
	return g.fakeGitGateway.ReadPullRequestDiff(ctx, cwd, base, head)
}

func assertNoMutatingPublicationBesidesEyes(t *testing.T, logBytes []byte) {
	t.Helper()
	sawEyes := false
	for _, line := range bytes.Split(logBytes, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var rec struct {
			Argv []string `json:"argv"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if isEyesReactionArgv(rec.Argv) {
			sawEyes = true
			continue
		}
		if isMutatingGitHubArgv(rec.Argv) {
			t.Fatalf("unexpected publication after base drift: %s", line)
		}
	}
	if !sawEyes {
		t.Fatalf("expected in-progress eyes reaction before agent start, log:\n%s", logBytes)
	}
}

func isEyesReactionArgv(argv []string) bool {
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "/reactions") || !strings.Contains(joined, "content=eyes") {
		return false
	}
	return githubArgvHasMethod(argv, "POST")
}

func isMutatingGitHubArgv(argv []string) bool {
	if githubArgvHasMethod(argv, "POST") || githubArgvHasMethod(argv, "PATCH") || githubArgvHasMethod(argv, "PUT") || githubArgvHasMethod(argv, "DELETE") {
		return true
	}
	for i, arg := range argv {
		if arg != "pr" || i+1 >= len(argv) {
			continue
		}
		switch argv[i+1] {
		case "merge", "review", "comment", "close", "ready", "edit":
			return true
		}
	}
	return false
}

func githubArgvHasMethod(argv []string, method string) bool {
	for i, arg := range argv {
		if arg == "--method" && i+1 < len(argv) && strings.EqualFold(argv[i+1], method) {
			return true
		}
	}
	return false
}

func TestReviewerTakeoverDiscoverStepSucceedsWithOversizedReviews(t *testing.T) {
	t.Parallel()

	fixture := newRunnerFixture(t)
	ctx := context.Background()
	repoPath := t.TempDir()
	baseBranch := "main"
	if err := fixture.repos.Projects.Upsert(ctx, storage.ProjectRecord{
		ID:         "openwisp-wifi-login-pages",
		Name:       "openwisp-wifi-login-pages",
		RepoPath:   repoPath,
		BaseBranch: &baseBranch,
		CreatedAt:  fixture.nowISO(),
		UpdatedAt:  fixture.nowISO(),
	}); err != nil {
		t.Fatalf("Projects.Upsert() error = %v", err)
	}

	reviews := make([]map[string]any, 0, 45)
	for i := 0; i < 45; i++ {
		reviews = append(reviews, map[string]any{
			"id":     fmt.Sprintf("PRR_%d", i),
			"author": map[string]any{"login": "coderabbitai[bot]"},
			"state":  "CHANGES_REQUESTED",
			"commit": map[string]any{"oid": "old-head"},
			"body":   "Review details mentioning stream error: " + strings.Repeat("a", 7500),
		})
	}
	checks := make([]map[string]any, 0, 20)
	for i := 0; i < 20; i++ {
		checks = append(checks, map[string]any{
			"name":       fmt.Sprintf("ci-%d", i),
			"conclusion": "SUCCESS",
			"detailsUrl": fmt.Sprintf("https://example.test/checks/%d", i),
		})
	}
	rawPR, err := json.Marshal(map[string]any{
		"number":            1146,
		"title":             "Enhance captive portal",
		"body":              "Implements feature",
		"url":               "https://github.com/openwisp/openwisp-wifi-login-pages/pull/1146",
		"state":             "OPEN",
		"isDraft":           false,
		"reviewDecision":    "CHANGES_REQUESTED",
		"labels":            []map[string]any{},
		"headRefName":       "feature",
		"baseRefName":       "main",
		"headRefOid":        "head-1146",
		"baseRefOid":        "base-1146",
		"author":            map[string]any{"login": "pandafy"},
		"reviewRequests":    []any{},
		"mergeStateStatus":  "CLEAN",
		"reviews":           reviews,
		"statusCheckRollup": checks,
	})
	if err != nil {
		t.Fatalf("marshal oversized PR: %v", err)
	}
	if len(rawPR) <= 256*1024 {
		t.Fatalf("rawPR bytes = %d, want > 262144", len(rawPR))
	}

	ghPath := filepath.Join(repoPath, "gh")
	var gw *githubinfra.Gateway
	if jqPath, err := exec.LookPath("jq"); err == nil {
		rawPath := filepath.Join(repoPath, "pr.json")
		if err := os.WriteFile(rawPath, rawPR, 0o600); err != nil {
			t.Fatalf("write raw PR: %v", err)
		}
		script := fmt.Sprintf(`#!/bin/sh
set -eu
cmd="$1 $2"
if [ "$cmd" = "pr view" ]; then
  jq_expr=""
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "--jq" ]; then
      jq_expr="$2"
      break
    fi
    shift
  done
  if [ -n "$jq_expr" ]; then
    exec %q -c "$jq_expr" %q
  fi
  exec cat %q
fi
if [ "$cmd" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
if [ "$cmd" = "api graphql" ]; then
  printf '{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}\n'
  exit 0
fi
exit 0
`, jqPath, rawPath, rawPath)
		if err := os.WriteFile(ghPath, []byte(script), 0o700); err != nil {
			t.Fatalf("write fake gh script: %v", err)
		}
		gw = githubinfra.New(githubinfra.Options{GHPath: ghPath, CWD: repoPath, Now: fixture.now})
	} else {
		gw = githubinfra.New(githubinfra.Options{
			GHPath: "gh",
			CWD:    repoPath,
			Now:    fixture.now,
			GHRun: func(_ context.Context, options shell.Options) (shell.Result, error) {
				args := strings.Join(options.Args, " ")
				switch {
				case strings.HasPrefix(args, "pr view 1146 "):
					if !strings.Contains(args, "--jq ") {
						return shell.Result{Stdout: string(rawPR[:256*1024]), StdoutTruncated: true}, nil
					}
					return shell.Result{Stdout: `{"number":1146,"title":"Enhance captive portal","body":"Implements feature","url":"https://github.com/openwisp/openwisp-wifi-login-pages/pull/1146","state":"OPEN","isDraft":false,"reviewDecision":"CHANGES_REQUESTED","labels":[],"headRefName":"feature","baseRefName":"main","headRefOid":"head-1146","baseRefOid":"base-1146","author":{"login":"pandafy"},"reviewRequests":[],"mergeStateStatus":"CLEAN","reviews":[{"state":"CHANGES_REQUESTED","author":{"login":"coderabbitai[bot]"},"commit":{"oid":"old-head"}}],"statusCheckRollup":[{"conclusion":"SUCCESS"}]}`}, nil
				case strings.HasPrefix(args, "api user"):
					return shell.Result{Stdout: "looper-bot\n"}, nil
				case strings.Contains(args, "reviewThreads"):
					return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
				default:
					return shell.Result{}, nil
				}
			},
		})
	}

	runner := New(Options{
		DB:            fixture.coordinator.DB(),
		Repos:         fixture.repos,
		GitHub:        reviewerIntegrationGatewayAdapter{Gateway: gw},
		Git:           &fakeGitGateway{},
		AgentExecutor: &fakeAgentExecutor{},
		Logger:        fixture.logger,
		Now:           fixture.now,
		LoopConfig:    testReviewerLoopConfig(),
	})

	repo := "openwisp/openwisp-wifi-login-pages"
	prNumber := int64(1146)
	metadata := `{"manual":true,"followUpdates":true}`
	loop := storage.LoopRecord{
		ID:           "loop_takeover_685",
		Seq:          1,
		ProjectID:    "openwisp-wifi-login-pages",
		Type:         "reviewer",
		TargetType:   "pull_request",
		Repo:         &repo,
		PRNumber:     &prNumber,
		Status:       "running",
		MetadataJSON: &metadata,
		CreatedAt:    fixture.nowISO(),
		UpdatedAt:    fixture.nowISO(),
	}
	checkpoint, err := runner.runDiscoverStep(ctx, stepInput{
		Project:  storage.ProjectRecord{ID: "openwisp-wifi-login-pages", RepoPath: repoPath},
		Loop:     loop,
		Repo:     repo,
		PRNumber: prNumber,
	})
	if err != nil {
		t.Fatalf("runDiscoverStep() error = %v", err)
	}
	if checkpoint.Detail == nil || checkpoint.Detail.HeadSHA != "head-1146" || len(checkpoint.Detail.Reviews) == 0 {
		t.Fatalf("checkpoint.Detail = %#v, want discovered PR detail with projected reviews", checkpoint.Detail)
	}
	if fixture.logger.hasMessage("reviewer transient external failure retrying") {
		t.Fatal("unexpected transient retry warning during oversized PR discovery")
	}
}
