package reviewer

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/storage"
)

type commitStatusGitHubGateway struct {
	*fakeGitHubGateway
	statusCalls []CommitStatusInput
	statusErr   error
}

func (g *commitStatusGitHubGateway) SetCommitStatus(_ context.Context, input CommitStatusInput) error {
	g.statusCalls = append(g.statusCalls, input)
	return g.statusErr
}

func commitStatusStates(calls []CommitStatusInput) []string {
	states := make([]string, 0, len(calls))
	for _, call := range calls {
		states = append(states, call.State)
	}
	return states
}

func commitStatusTestConfig(t *testing.T, enabled bool) *config.Config {
	t.Helper()
	cfg, err := config.DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roles.Reviewer.Behavior.CommitStatus.Enabled = enabled
	// Match the default-less runner used by the reaction lifecycle tests: a
	// clean no-op publishes without an APPROVE marker.
	cfg.Roles.Reviewer.Behavior.ReviewEvents.Clean = config.ReviewerReviewEventComment
	return &cfg
}

func runCommitStatusReview(t *testing.T, github *commitStatusGitHubGateway, agent *fakeAgentExecutor, cfg *config.Config, retryMaxAttempts int64) (ProcessResult, *storage.QueueItemRecord) {
	t.Helper()
	fixture := newRunnerFixture(t)
	runner := New(Options{DB: fixture.coordinator.DB(), Repos: fixture.repos, GitHub: github, Git: &fakeGitGateway{}, AgentExecutor: agent, Logger: fixture.logger, Now: fixture.now, LoopConfig: testReviewerLoopConfig(), RetryMaxAttempts: retryMaxAttempts, CustomInstructions: cfg})
	ctx := context.Background()
	nowISO := fixture.nowISO()
	repo := "acme/looper"
	prNumber := int64(42)
	metadata := `{"followUpdates":true,"loop":{"enabled":true}}`
	loop := storage.LoopRecord{ID: "loop_commit_status", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "queued", MetadataJSON: &metadata, CreatedAt: nowISO, UpdatedAt: nowISO}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatalf("Loops.Upsert() error = %v", err)
	}
	queue, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber})
	if err != nil {
		t.Fatalf("enqueue() error = %v", err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
	if err != nil || claimed == nil || claimed.ID != queue.ID {
		t.Fatalf("ClaimNextOfType() = (%#v, %v), want queued item %s", claimed, err, queue.ID)
	}
	result, err := runner.ProcessClaimedItem(ctx, *claimed)
	if err != nil {
		t.Fatalf("ProcessClaimedItem() error = %v", err)
	}
	after, err := fixture.repos.Queue.GetByID(ctx, queue.ID)
	if err != nil {
		t.Fatalf("Queue.GetByID() error = %v", err)
	}
	return result, after
}

func cleanNoopAgent() *fakeAgentExecutor {
	return &fakeAgentExecutor{results: []AgentResult{{Status: "completed", ParseStatus: "parsed", Summary: "No actionable findings", Stdout: `__LOOPER_RESULT__={"summary":"No actionable findings","outcome":"clean","findings":[]}`}}}
}

func TestReviewerCommitStatusPendingThenSuccessOnCleanReview(t *testing.T) {
	t.Parallel()
	github := &commitStatusGitHubGateway{fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}, reviewMarkerMissing: true}}
	result, _ := runCommitStatusReview(t, github, cleanNoopAgent(), commitStatusTestConfig(t, true), 0)
	if result.Status != "success" {
		t.Fatalf("result = %#v, want success", result)
	}
	if got := commitStatusStates(github.statusCalls); len(got) != 2 || got[0] != "pending" || got[1] != "success" {
		t.Fatalf("status states = %#v, want pending then success", got)
	}
	for _, call := range github.statusCalls {
		if call.Repo != "acme/looper" || call.SHA != "abc123" || call.Context != "looper/review" {
			t.Fatalf("status call = %#v, want acme/looper abc123 looper/review", call)
		}
	}
}

func TestReviewerCommitStatusDisabledByDefault(t *testing.T) {
	t.Parallel()
	github := &commitStatusGitHubGateway{fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}, reviewMarkerMissing: true}}
	result, _ := runCommitStatusReview(t, github, cleanNoopAgent(), commitStatusTestConfig(t, false), 0)
	if result.Status != "success" {
		t.Fatalf("result = %#v, want success", result)
	}
	if len(github.statusCalls) != 0 {
		t.Fatalf("status calls = %#v, want none when commitStatus is disabled", github.statusCalls)
	}
}

func TestReviewerCommitStatusUsesConfiguredContext(t *testing.T) {
	t.Parallel()
	cfg := commitStatusTestConfig(t, true)
	cfg.Roles.Reviewer.Behavior.CommitStatus.Context = "ci/looper"
	github := &commitStatusGitHubGateway{fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}, reviewMarkerMissing: true}}
	runCommitStatusReview(t, github, cleanNoopAgent(), cfg, 0)
	if len(github.statusCalls) == 0 {
		t.Fatal("status calls = none, want writes")
	}
	for _, call := range github.statusCalls {
		if call.Context != "ci/looper" {
			t.Fatalf("status context = %q, want ci/looper", call.Context)
		}
	}
}

func TestReviewerCommitStatusWriteFailureDoesNotFailReview(t *testing.T) {
	t.Parallel()
	github := &commitStatusGitHubGateway{fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}, reviewMarkerMissing: true}, statusErr: fmt.Errorf("HTTP 403")}
	result, queue := runCommitStatusReview(t, github, cleanNoopAgent(), commitStatusTestConfig(t, true), 0)
	if result.Status != "success" || queue == nil || queue.Status != "completed" {
		t.Fatalf("result = %#v queue = %#v, want completed review despite status write failure", result, queue)
	}
	// The pending write failed, so the run has no SHA to finish on.
	if got := commitStatusStates(github.statusCalls); len(got) != 1 || got[0] != "pending" {
		t.Fatalf("status states = %#v, want only the failed pending attempt", got)
	}
}

func TestReviewerCommitStatusErrorWhenRunStopsForGood(t *testing.T) {
	t.Parallel()
	github := &commitStatusGitHubGateway{fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}}}
	agent := &fakeAgentExecutor{results: []AgentResult{{Status: "completed"}}, waitErr: fmt.Errorf("agent wait failed")}
	result, queue := runCommitStatusReview(t, github, agent, commitStatusTestConfig(t, true), 1)
	if result.Status != "failed" || queue == nil || queue.Status == "queued" {
		t.Fatalf("result = %#v queue = %#v, want terminal failure", result, queue)
	}
	got := commitStatusStates(github.statusCalls)
	if len(got) < 2 || got[0] != "pending" || got[len(got)-1] != "error" {
		t.Fatalf("status states = %#v, want pending then error", got)
	}
	last := github.statusCalls[len(github.statusCalls)-1]
	if last.SHA != "abc123" || !strings.HasPrefix(last.Description, "Looper review stopped") {
		t.Fatalf("error status = %#v, want abc123 with a stop description", last)
	}
}

func TestReviewerCommitStatusStaysPendingWhenRunIsRequeued(t *testing.T) {
	t.Parallel()
	github := &commitStatusGitHubGateway{fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}}}
	agent := &fakeAgentExecutor{results: []AgentResult{{Status: "completed"}}, waitErr: fmt.Errorf("agent wait failed")}
	result, queue := runCommitStatusReview(t, github, agent, commitStatusTestConfig(t, true), 0)
	if result.Status != "failed" || queue == nil || queue.Status != "queued" {
		t.Fatalf("result = %#v queue = %#v, want a requeued retry", result, queue)
	}
	if got := commitStatusStates(github.statusCalls); len(got) != 1 || got[0] != "pending" {
		t.Fatalf("status states = %#v, want pending kept for the retry", got)
	}
}

func TestCommitStatusForCompletedRun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		checkpoint reviewerCheckpoint
		state      string
	}{
		{"clean", reviewerCheckpoint{PendingReview: &pendingReviewCheckpoint{Outcome: "clean"}}, "success"},
		{"clean noop", reviewerCheckpoint{PendingReview: &pendingReviewCheckpoint{CleanNoop: true}}, "success"},
		{"non blocking", reviewerCheckpoint{PendingReview: &pendingReviewCheckpoint{Outcome: "non_blocking"}}, "success"},
		{"actionable", reviewerCheckpoint{PendingReview: &pendingReviewCheckpoint{Outcome: "actionable"}}, "failure"},
		{"blocking", reviewerCheckpoint{PendingReview: &pendingReviewCheckpoint{Outcome: "BLOCKING"}}, "failure"},
		{"skip", reviewerCheckpoint{SkipReason: "Skipped already-published review for head abc123"}, "success"},
	}
	for _, tc := range cases {
		state, description := commitStatusForCompletedRun(tc.checkpoint)
		if state != tc.state || description == "" {
			t.Fatalf("%s: commitStatusForCompletedRun() = (%q, %q), want %q with a description", tc.name, state, description, tc.state)
		}
	}
}

func TestReviewerCommitStatusErrorWhenPublishPersistFailsTerminally(t *testing.T) {
	fixture := newRunnerFixture(t)
	github := &commitStatusGitHubGateway{fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}, reviewMarkerMissing: true}}
	runner := New(Options{DB: fixture.coordinator.DB(), Repos: fixture.repos, GitHub: github, Git: &fakeGitGateway{}, AgentExecutor: cleanNoopAgent(), Logger: fixture.logger, Now: fixture.now, LoopConfig: testReviewerLoopConfig(), RetryMaxAttempts: 1, CustomInstructions: commitStatusTestConfig(t, true)})
	oldHook := persistStepCompletedHook
	t.Cleanup(func() { persistStepCompletedHook = oldHook })
	persistStepCompletedHook = func(step ReviewerStep) error {
		if step == stepPublish {
			return fmt.Errorf("persist publish checkpoint failed")
		}
		return nil
	}
	ctx := context.Background()
	nowISO := fixture.nowISO()
	repo := "acme/looper"
	prNumber := int64(42)
	metadata := `{"followUpdates":true,"loop":{"enabled":true}}`
	loop := storage.LoopRecord{ID: "loop_commit_status_persist_fail", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "queued", MetadataJSON: &metadata, CreatedAt: nowISO, UpdatedAt: nowISO}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatalf("Loops.Upsert() error = %v", err)
	}
	queue, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber})
	if err != nil {
		t.Fatalf("enqueue() error = %v", err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
	if err != nil || claimed == nil || claimed.ID != queue.ID {
		t.Fatalf("ClaimNextOfType() = (%#v, %v), want queued item %s", claimed, err, queue.ID)
	}
	if _, err := runner.ProcessClaimedQueueItem(ctx, *claimed); err == nil || !strings.Contains(err.Error(), "persist publish checkpoint failed") {
		t.Fatalf("ProcessClaimedQueueItem() error = %v, want persist failure", err)
	}
	got := commitStatusStates(github.statusCalls)
	if len(got) < 2 || got[0] != "pending" || got[len(got)-1] != "error" {
		t.Fatalf("status states = %#v, want pending then error", got)
	}
	if last := github.statusCalls[len(github.statusCalls)-1]; last.SHA != "abc123" {
		t.Fatalf("error status SHA = %q, want abc123", last.SHA)
	}
}

func TestCommitStatusSHAForClaimAttemptIgnoresOlderRuns(t *testing.T) {
	t.Parallel()
	fixture := newRunnerFixture(t)
	runner := New(Options{DB: fixture.coordinator.DB(), Repos: fixture.repos, GitHub: &fakeGitHubGateway{}, Git: &fakeGitGateway{}, AgentExecutor: &fakeAgentExecutor{}, Logger: fixture.logger, Now: fixture.now, LoopConfig: testReviewerLoopConfig(), CustomInstructions: commitStatusTestConfig(t, true)})
	ctx := context.Background()
	nowISO := fixture.nowISO()
	repo := "acme/looper"
	prNumber := int64(42)
	loop := storage.LoopRecord{ID: "loop_commit_status_old_run", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request", Repo: &repo, PRNumber: &prNumber, Status: "queued", CreatedAt: nowISO, UpdatedAt: nowISO}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatalf("Loops.Upsert() error = %v", err)
	}
	checkpoint := `{"commitStatusSha":"old123"}`
	if err := fixture.repos.Runs.Upsert(ctx, storage.RunRecord{ID: "run_old", LoopID: loop.ID, Status: "success", CheckpointJSON: &checkpoint, StartedAt: "2020-01-01T00:00:00.000Z", CreatedAt: "2020-01-01T00:00:00.000Z", UpdatedAt: "2020-01-01T00:00:00.000Z"}); err != nil {
		t.Fatalf("Runs.Upsert() error = %v", err)
	}
	queueItem := storage.QueueItemRecord{ID: "queue_new", Repo: &repo, PRNumber: &prNumber, StartedAt: &nowISO}
	if runID, sha := runner.commitStatusSHAForClaimAttempt(ctx, loop, queueItem); runID != "" || sha != "" {
		t.Fatalf("commitStatusSHAForClaimAttempt() = (%q, %q), want nothing from a run older than the claim", runID, sha)
	}
}
