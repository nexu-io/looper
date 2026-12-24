package reviewer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/agent"
	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/forge"
	"github.com/nexu-io/looper/internal/storage"
)

// Regression for P1-1c: Forgejo list discovery omits HasConflicts (always false),
// so conflicted skip suppression must key on (headSha, baseSha) and only
// re-enqueue when headSha or baseSha changes.
func TestDiscoverPullRequestsSuppressesConflictedSkipByBaseSHAWhenListOmitsConflicts(t *testing.T) {
	t.Parallel()
	fixture := newRunnerFixture(t)
	ctx := context.Background()
	repo := "acme/looper"

	listSummary := func(headSHA, baseSHA string) []PullRequestSummary {
		return []PullRequestSummary{{
			Number:         42,
			Title:          "Conflicted Forgejo PR",
			State:          "open",
			HeadSHA:        headSHA,
			BaseSHA:        baseSHA,
			HasConflicts:   false, // Forgejo list discovery intentionally omits merge-tree conflicts.
			Author:         "alice",
			ReviewRequests: []string{"octocat"},
		}}
	}

	github := &fakeGitHubGateway{
		reviewRequestedPullRequests: listSummary("head-1", "base-1"),
		viewHeadSHA:                 "head-1",
		viewBaseSHA:                 "base-1",
		hasConflicts:                true,
		reviewRequests:              []string{"octocat"},
	}
	runner := New(Options{
		DB:            fixture.coordinator.DB(),
		Repos:         fixture.repos,
		GitHub:        github,
		Git:           &fakeGitGateway{},
		AgentExecutor: &fakeAgentExecutor{},
		Logger:        fixture.logger,
		Now:           fixture.now,
		LoopConfig:    testReviewerLoopConfig(),
	})

	first, err := runner.DiscoverPullRequests(ctx, DiscoveryInput{ProjectID: "project_1", Repo: repo})
	if err != nil || len(first.QueueItems) != 1 {
		t.Fatalf("first DiscoverPullRequests() = (%#v, %v), want 1 queue item", first, err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
	if err != nil || claimed == nil {
		t.Fatalf("ClaimNextOfType() = (%#v, %v)", claimed, err)
	}
	processed, err := runner.ProcessClaimedItem(ctx, *claimed)
	if err != nil || processed.Status != "skipped" || !strings.Contains(processed.Summary, "conflicted") {
		t.Fatalf("ProcessClaimedItem() = (%#v, %v), want conflicted skip", processed, err)
	}

	loop, err := fixture.repos.Loops.GetByID(ctx, first.CreatedLoopIDs[0])
	if err != nil || loop == nil {
		t.Fatalf("Loops.GetByID() = (%#v, %v)", loop, err)
	}
	lastSkip, _ := parseJSONObject(loop.MetadataJSON)["lastFilterSkip"].(map[string]any)
	if got, _ := stringFromAny(lastSkip["baseSha"]); got != "base-1" {
		t.Fatalf("lastFilterSkip.baseSha = %q, want base-1 (skip=%#v)", got, lastSkip)
	}

	// Same head + same base with HasConflicts=false in list must stay suppressed.
	second, err := runner.DiscoverPullRequests(ctx, DiscoveryInput{ProjectID: "project_1", Repo: repo})
	if err != nil {
		t.Fatalf("second DiscoverPullRequests() error = %v", err)
	}
	if len(second.QueueItems) != 0 || second.Skipped == 0 {
		t.Fatalf("second DiscoverPullRequests() = %#v, want suppressed with 0 queue items", second)
	}

	// Advancing baseSha on the same head must clear suppression and re-enqueue.
	github.reviewRequestedPullRequests = listSummary("head-1", "base-2")
	github.viewBaseSHA = "base-2"
	github.hasConflicts = false
	third, err := runner.DiscoverPullRequests(ctx, DiscoveryInput{ProjectID: "project_1", Repo: repo})
	if err != nil {
		t.Fatalf("third DiscoverPullRequests() error = %v", err)
	}
	if len(third.QueueItems) != 1 {
		t.Fatalf("third DiscoverPullRequests() = %#v, want re-enqueue when baseSha changes", third)
	}

	// Legacy lastFilterSkip without baseSha must not falsely suppress when HasConflicts is false.
	legacyMeta := `{"lastFilterSkip":{"kind":"conflicted","headSha":"head-1","hasConflicts":true}}`
	legacyLoop := storage.LoopRecord{ID: "legacy", MetadataJSON: &legacyMeta}
	if reviewerDiscoverySuppressedByLastSkip(legacyLoop, PullRequestSummary{HeadSHA: "head-1", BaseSHA: "base-1", HasConflicts: false}, "octocat", DiscoveryPolicy{}) {
		t.Fatal("legacy conflicted skip without baseSha must not suppress when HasConflicts=false")
	}
}

// Regression for P1-2a: terminateLoop invokes OnLoopTerminated after durable
// termination and queue cancellation.
func TestTerminateLoopInvokesOnLoopTerminatedAfterDurableTermination(t *testing.T) {
	t.Parallel()
	fixture := newRunnerFixture(t)
	ctx := context.Background()
	repo := "acme/looper"
	prNumber := int64(42)

	var hookLoopID, hookReason string
	var hookLoopStatus string
	var hookQueueStatus string
	runner := New(Options{
		DB:            fixture.coordinator.DB(),
		Repos:         fixture.repos,
		GitHub:        &fakeGitHubGateway{viewState: "CLOSED", reviewRequests: []string{"octocat"}},
		Git:           &fakeGitGateway{},
		AgentExecutor: &fakeAgentExecutor{},
		Logger:        fixture.logger,
		Now:           fixture.now,
		LoopConfig:    testReviewerLoopConfig(),
		OnLoopTerminated: func(cbCtx context.Context, loopID string, reason string) {
			hookLoopID = loopID
			hookReason = reason
			if l, err := fixture.repos.Loops.GetByID(cbCtx, loopID); err == nil && l != nil {
				hookLoopStatus = l.Status
			}
			if items, err := fixture.repos.Queue.List(cbCtx); err == nil && len(items) == 1 {
				hookQueueStatus = items[0].Status
			}
		},
	})

	meta := `{"followUpdates":true,"loop":{"enabled":true}}`
	loop := storage.LoopRecord{
		ID: "loop_terminate_hook", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request",
		Repo: &repo, PRNumber: &prNumber, Status: "running", MetadataJSON: &meta,
		CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO(),
	}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber}); err != nil {
		t.Fatal(err)
	}

	if err := runner.terminateLoop(ctx, loop, "pr_closed_or_merged"); err != nil {
		t.Fatalf("terminateLoop() error = %v", err)
	}
	if hookLoopID != loop.ID || hookReason != "pr_closed_or_merged" {
		t.Fatalf("OnLoopTerminated called with (%q, %q), want (%q, pr_closed_or_merged)", hookLoopID, hookReason, loop.ID)
	}
	if hookLoopStatus != "terminated" || hookQueueStatus != "cancelled" {
		t.Fatalf("DB state at hook time: loop=%q queue=%q, want terminated/cancelled", hookLoopStatus, hookQueueStatus)
	}
}

// Regression for P1-2a: runReviewStep re-checks PR state, ctx cancellation,
// loop termination, and queue cancellation right before agentExecutor.Start so
// an agent can never spawn after pr_closed_or_merged cancellation.
func TestRunReviewStepBlocksLateAgentStartOnCloseOrCancel(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name              string
		mutateBeforeStart func(t *testing.T, ctx context.Context, fixture *runnerFixture, github *fakeGitHubGateway, loopID, queueID string, cancel context.CancelFunc)
		wantErrIs         error
		wantSkipKind      string
		wantLoopStatus    string
	}{
		{
			name: "loop_terminated_in_db",
			mutateBeforeStart: func(t *testing.T, ctx context.Context, fixture *runnerFixture, _ *fakeGitHubGateway, loopID, _ string, _ context.CancelFunc) {
				loop, err := fixture.repos.Loops.GetByID(ctx, loopID)
				if err != nil || loop == nil {
					t.Fatalf("Loops.GetByID: %v", err)
				}
				loop.Status = "terminated"
				if err := fixture.repos.Loops.Upsert(ctx, *loop); err != nil {
					t.Fatalf("Loops.Upsert: %v", err)
				}
			},
			wantSkipKind:   "cancelled",
			wantLoopStatus: "terminated",
		},
		{
			name: "queue_cancelled_in_db",
			mutateBeforeStart: func(t *testing.T, ctx context.Context, fixture *runnerFixture, _ *fakeGitHubGateway, loopID, _ string, _ context.CancelFunc) {
				reason := "pr_closed_or_merged"
				if _, err := fixture.repos.Queue.CancelByLoop(ctx, loopID, fixture.nowISO(), &reason); err != nil {
					t.Fatalf("CancelByLoop: %v", err)
				}
			},
			wantSkipKind: "cancelled",
		},
		{
			name: "ctx_cancelled_before_start",
			mutateBeforeStart: func(_ *testing.T, _ context.Context, _ *runnerFixture, _ *fakeGitHubGateway, _, _ string, cancel context.CancelFunc) {
				cancel()
			},
			wantErrIs: context.Canceled,
		},
		{
			name: "pr_closed_on_pre_start_view",
			mutateBeforeStart: func(_ *testing.T, _ context.Context, _ *runnerFixture, github *fakeGitHubGateway, _, _ string, _ context.CancelFunc) {
				github.viewState = "CLOSED"
			},
			wantSkipKind:   "non_open",
			wantLoopStatus: "terminated",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixture := newRunnerFixture(t)
			runCtx, cancel := context.WithCancel(context.Background())
			defer cancel()

			repo := "acme/looper"
			prNumber := int64(42)
			loopID := "loop_late_start_" + tc.name
			var queueID string
			var github *fakeGitHubGateway
			github = &fakeGitHubGateway{
				reviewRequests: []string{"octocat"},
				onView: func(call int) {
					// Call 1 is stepDiscover; Call 2 is runReviewStep's pre-start ViewPullRequest.
					if call == 2 {
						tc.mutateBeforeStart(t, context.Background(), fixture, github, loopID, queueID, cancel)
					}
				},
			}
			agentExec := &fakeAgentExecutor{results: []AgentResult{{Status: "completed", Summary: "should never run", ParseStatus: "parsed"}}}
			runner := New(Options{
				DB:            fixture.coordinator.DB(),
				Repos:         fixture.repos,
				GitHub:        github,
				Git:           &fakeGitGateway{},
				AgentExecutor: agentExec,
				Logger:        fixture.logger,
				Now:           fixture.now,
				LoopConfig:    testReviewerLoopConfig(),
			})

			meta := `{"followUpdates":true,"loop":{"enabled":true}}`
			loop := storage.LoopRecord{
				ID: loopID, Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request",
				Repo: &repo, PRNumber: &prNumber, Status: "queued", MetadataJSON: &meta,
				CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO(),
			}
			if err := fixture.repos.Loops.Upsert(context.Background(), loop); err != nil {
				t.Fatal(err)
			}
			q, err := runner.enqueue(context.Background(), enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber})
			if err != nil {
				t.Fatal(err)
			}
			queueID = q.ID
			claimed, err := fixture.repos.Queue.ClaimNextOfType(context.Background(), fixture.nowISO(), "reviewer-worker-1", "reviewer")
			if err != nil || claimed == nil {
				t.Fatalf("ClaimNextOfType() = (%#v, %v)", claimed, err)
			}

			result, err := runner.ProcessClaimedItem(runCtx, *claimed)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("ProcessClaimedItem() err = %v, want %v", err, tc.wantErrIs)
				}
			} else {
				if err != nil || result.Status != "skipped" {
					t.Fatalf("ProcessClaimedItem() = (%#v, %v), want skipped", result, err)
				}
				latestRun, runErr := fixture.repos.Runs.GetLatestByLoopID(context.Background(), loopID)
				if runErr != nil || latestRun == nil {
					t.Fatalf("GetLatestByLoopID() = (%#v, %v)", latestRun, runErr)
				}
				if got := parseCheckpoint(latestRun.CheckpointJSON).SkipKind; got != tc.wantSkipKind {
					t.Fatalf("SkipKind = %q, want %q", got, tc.wantSkipKind)
				}
			}
			if len(agentExec.starts) != 0 {
				t.Fatalf("agent starts = %d, want 0 after %s", len(agentExec.starts), tc.name)
			}
			if tc.wantLoopStatus != "" {
				liveLoop, lErr := fixture.repos.Loops.GetByID(context.Background(), loopID)
				if lErr != nil || liveLoop == nil || liveLoop.Status != tc.wantLoopStatus {
					t.Fatalf("loop = (%#v, %v), want status %q", liveLoop, lErr, tc.wantLoopStatus)
				}
			}
		})
	}
}

type syncHeadStateGitHubGateway struct {
	*fakeGitHubGateway
	mu        sync.Mutex
	liveHead  string
	liveState string
}

func (g *syncHeadStateGitHubGateway) GetPullRequestHeadState(_ context.Context, _ ViewPullRequestInput) (PullRequestHeadState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return PullRequestHeadState{HeadSHA: g.liveHead, State: g.liveState}, nil
}

// Regression for P1-2a: startReviewerHeadChangeMonitor kills an active execution
// and terminates the loop cleanly (without leaving a stuck running run when
// OnLoopTerminated cancels the operation lease context) if PR state leaves OPEN.
func TestHeadChangeMonitorInterruptsAndTerminatesWhenPRClosesMidRun(t *testing.T) {
	t.Parallel()
	for _, closedState := range []string{"closed", "MERGED"} {
		t.Run(closedState, func(t *testing.T) {
			t.Parallel()
			fixture := newRunnerFixture(t)
			baseCtx, cancelLease := context.WithCancelCause(context.Background())
			defer cancelLease(nil)

			github := &syncHeadStateGitHubGateway{
				fakeGitHubGateway: &fakeGitHubGateway{reviewRequests: []string{"octocat"}},
				liveHead:          "abc123",
				liveState:         "open",
			}
			killedCh := make(chan struct{})
			exec := &killSignalingExecutor{
				killedCh: killedCh,
				inner: &fakeAgentExecutor{
					results: []AgentResult{{Status: "cancelled", Summary: "interrupted"}},
					onStart: func(AgentRunInput) {
						github.mu.Lock()
						github.liveState = closedState
						github.mu.Unlock()
					},
					wait: func(waitCtx context.Context) error {
						select {
						case <-killedCh:
							return errors.New("killed by monitor")
						case <-waitCtx.Done():
							return waitCtx.Err()
						case <-time.After(10 * time.Second):
							t.Error("timed out waiting for monitor kill")
							return errors.New("timeout")
						}
					},
				},
			}

			var terminatedReasons []string
			runner := New(Options{
				DB:                     fixture.coordinator.DB(),
				Repos:                  fixture.repos,
				GitHub:                 github,
				Git:                    &fakeGitGateway{},
				AgentExecutor:          exec,
				Logger:                 fixture.logger,
				Now:                    fixture.now,
				HeadChangePollInterval: time.Millisecond,
				LoopConfig:             testReviewerLoopConfig(),
				OnLoopTerminated: func(_ context.Context, _ string, reason string) {
					terminatedReasons = append(terminatedReasons, reason)
					// Simulate ActiveExecutionRegistry.BeginLoopStop cancelling the worker's bound operation lease.
					cancelLease(agent.ErrSpawnLoopStopping)
				},
			})

			repo := "acme/looper"
			prNumber := int64(42)
			meta := `{"followUpdates":true,"loop":{"enabled":true}}`
			loop := storage.LoopRecord{
				ID: "loop_monitor_close_" + closedState, Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request",
				Repo: &repo, PRNumber: &prNumber, Status: "queued", MetadataJSON: &meta,
				CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO(),
			}
			if err := fixture.repos.Loops.Upsert(context.Background(), loop); err != nil {
				t.Fatal(err)
			}
			if _, err := runner.enqueue(context.Background(), enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNumber}); err != nil {
				t.Fatal(err)
			}
			claimed, err := fixture.repos.Queue.ClaimNextOfType(context.Background(), fixture.nowISO(), "reviewer-worker-1", "reviewer")
			if err != nil || claimed == nil {
				t.Fatalf("ClaimNextOfType() = (%#v, %v)", claimed, err)
			}

			result, err := runner.ProcessClaimedItem(baseCtx, *claimed)
			if err != nil {
				t.Fatalf("ProcessClaimedItem() error = %v", err)
			}
			if result.Status != "skipped" {
				t.Fatalf("result = %#v, want skipped", result)
			}
			if exec.kills() != 1 {
				t.Fatalf("kills = %d, want 1", exec.kills())
			}
			if len(terminatedReasons) != 1 || terminatedReasons[0] != "pr_closed_or_merged" {
				t.Fatalf("terminatedReasons = %#v, want [pr_closed_or_merged]", terminatedReasons)
			}
			liveLoop, err := fixture.repos.Loops.GetByID(context.Background(), loop.ID)
			if err != nil || liveLoop == nil || liveLoop.Status != "terminated" {
				t.Fatalf("loop = (%#v, %v), want terminated", liveLoop, err)
			}
			latestRun, err := fixture.repos.Runs.GetLatestByLoopID(context.Background(), loop.ID)
			if err != nil || latestRun == nil || latestRun.Status != "success" {
				t.Fatalf("latestRun = (%#v, %v), want finalized success (not stuck running)", latestRun, err)
			}
		})
	}
}

// Regression for P1-4 / P2: Forgejo nono sandbox reviewer emits pull-request.json
// with metadata, prior reviews, inline comments, and issue comments directly from
// checkpoint.Detail (zero extra API calls) and injects the prompt pointer.
func TestSandboxForgejoReviewerWritesPullRequestJSONWithoutExtraAPICalls(t *testing.T) {
	t.Parallel()
	fixture := newRunnerFixture(t)
	cfg, err := config.DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.HITL.Enabled = false
	cfg.Providers = []config.ProviderConfig{{
		ID:      "fj",
		Kind:    config.ProviderKindForgejo,
		BaseURL: "https://code.example.test",
		Auth:    config.ProviderAuthTokenEnv,
	}}
	cfg.Projects = []config.ProjectRefConfig{{
		ID:       "project_1",
		Provider: "fj",
		Repo:     "core/looper",
	}}
	cfg.Roles.Reviewer.Nono = &config.ReviewerNonoConfig{Profile: "/operator/reviewer-nono.json"}
	cfg.Roles.Reviewer.Behavior.ReviewEvents.Clean = config.ReviewerReviewEventComment

	gateway := &fakeGitHubGateway{
		reviewRequests: []string{"octocat"},
		reviews: []map[string]any{{
			"id":     float64(99),
			"state":  "CHANGES_REQUESTED",
			"body":   "Prior blocking review finding on tier_unify.go",
			"author": map[string]any{"login": "reviewer-bot"},
			"commit": map[string]any{"oid": "old-head"},
		}},
		comments: []map[string]any{{
			"id":   float64(101),
			"path": "tier_unify.go",
			"line": float64(162),
			"body": "[P2] Keep tier normalization aligned",
		}},
		issueComments: []map[string]any{{
			"id":   float64(202),
			"body": "Author note: please re-check tier_unify.go",
		}},
		reviewMarkerOutcome: "clean",
		reviewMarkerEvent:   ReviewEventComment,
	}

	var capturedSandboxDir string
	agentExec := &fakeAgentExecutor{
		results: []AgentResult{{
			Status:      "completed",
			Summary:     "No actionable findings",
			ParseStatus: "parsed",
			Stdout:      `__LOOPER_RESULT__={"summary":"No actionable findings","outcome":"clean","findings":[]}`,
		}},
		onStart: func(run AgentRunInput) {
			if gateway.viewCalls != 2 {
				t.Errorf("viewCalls before agent start = %d, want 2 (discover + pre-start freshDetail; zero extra call from writeSandboxForgejoContext)", gateway.viewCalls)
			}
			capturedSandboxDir = run.SandboxInputDir
			path := filepath.Join(run.SandboxInputDir, "pull-request.json")
			info, statErr := os.Stat(path)
			if statErr != nil {
				t.Errorf("pull-request.json missing: %v", statErr)
				return
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("pull-request.json mode = %o, want 0600", info.Mode().Perm())
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Errorf("read pull-request.json: %v", readErr)
				return
			}
			var decoded sandboxPullRequestContext
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Errorf("unmarshal pull-request.json: %v", err)
				return
			}
			if decoded.PR.Number != 42 || decoded.PR.HeadSHA != "abc123" || decoded.PR.BaseSHA != "base123" {
				t.Errorf("unexpected PR metadata: %#v", decoded.PR)
			}
			if len(decoded.PR.Reviews) != 1 || len(decoded.PR.Comments) != 1 || len(decoded.PR.IssueComments) != 1 {
				t.Errorf("missing prior review context in pr: reviews=%d comments=%d issueComments=%d", len(decoded.PR.Reviews), len(decoded.PR.Comments), len(decoded.PR.IssueComments))
			}
			if len(decoded.Conversation) != 1 || decoded.Conversation[0].ID != 202 || !strings.Contains(decoded.Conversation[0].Body, "tier_unify.go") {
				t.Errorf("unexpected conversation: %#v", decoded.Conversation)
			}
			for _, want := range []string{"Prior blocking review finding on tier_unify.go", "[P2] Keep tier normalization aligned", "Author note: please re-check tier_unify.go"} {
				if !strings.Contains(string(raw), want) {
					t.Errorf("pull-request.json missing %q", want)
				}
			}
			if !strings.Contains(run.Prompt, path) {
				t.Errorf("prompt does not reference pull-request.json path %q", path)
			}
			if !strings.Contains(run.Prompt, "daemon-supplied Forgejo PR metadata") {
				t.Errorf("prompt missing Forgejo sandbox pointer: %s", run.Prompt)
			}
			if strings.Contains(run.Prompt, "The daemon reads GitHub") || strings.Contains(run.Prompt, "gh pr view") {
				t.Errorf("Forgejo sandbox prompt leaked GitHub instructions")
			}
		},
	}

	runner := New(Options{
		DB:                 fixture.coordinator.DB(),
		Repos:              fixture.repos,
		GitHub:             gateway,
		Git:                &fakeGitGateway{},
		AgentExecutor:      agentExec,
		Logger:             fixture.logger,
		Now:                fixture.now,
		CustomInstructions: &cfg,
		LoopConfig:         testReviewerLoopConfig(),
	})

	ctx := context.Background()
	repo, prNum := "core/looper", int64(42)
	loop := storage.LoopRecord{
		ID: "forgejo_sandbox_review", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request",
		Repo: &repo, PRNumber: &prNum, Status: "queued",
		CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO(),
	}
	if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.enqueue(ctx, enqueueInput{ProjectID: loop.ProjectID, LoopID: loop.ID, Repo: repo, PRNumber: prNum}); err != nil {
		t.Fatal(err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "review-worker", "reviewer")
	if err != nil || claimed == nil {
		t.Fatalf("ClaimNextOfType() = (%#v, %v)", claimed, err)
	}
	result, err := runner.ProcessClaimedItem(ctx, *claimed)
	if err != nil || result.Status != "success" {
		t.Fatalf("ProcessClaimedItem() = (%#v, %v), want success", result, err)
	}
	if capturedSandboxDir == "" {
		t.Fatal("agent did not receive SandboxInputDir")
	}
	if _, err := os.Stat(capturedSandboxDir); !os.IsNotExist(err) {
		t.Fatalf("sandbox dir survived run completion: %v", err)
	}
	// Forgejo sandbox context reuses checkpoint.Detail: zero ListIssueComments / ListReviewThreads calls.
	if gateway.listIssueCommentsCalls != 0 {
		t.Fatalf("listIssueCommentsCalls = %d, want 0 for Forgejo sandbox context", gateway.listIssueCommentsCalls)
	}
	if gateway.listReviewThreadsCalls != 0 {
		t.Fatalf("listReviewThreadsCalls = %d, want 0 for Forgejo sandbox context", gateway.listReviewThreadsCalls)
	}
}

// Regression for P1-4 / P2: 0-file empty diffs (HeadSHA == BaseSHA) are skipped
// in runFilterStep without spawning an agent, and suppressed on repeated discovery
// until headSha or baseSha changes.
func TestRunFilterStepSkipsEmptyDiffAndSuppressesRepeatedDiscovery(t *testing.T) {
	t.Parallel()
	fixture := newRunnerFixture(t)
	ctx := context.Background()
	repo := "acme/looper"

	github := &fakeGitHubGateway{
		listHeadSHA:    "same-sha-1",
		listBaseSHA:    "same-sha-1",
		viewHeadSHA:    "same-sha-1",
		viewBaseSHA:    "same-sha-1",
		reviewRequests: []string{"octocat"},
	}
	agentExec := &fakeAgentExecutor{}
	runner := New(Options{
		DB:            fixture.coordinator.DB(),
		Repos:         fixture.repos,
		GitHub:        github,
		Git:           &fakeGitGateway{},
		AgentExecutor: agentExec,
		Logger:        fixture.logger,
		Now:           fixture.now,
		LoopConfig:    testReviewerLoopConfig(),
	})

	first, err := runner.DiscoverPullRequests(ctx, DiscoveryInput{ProjectID: "project_1", Repo: repo})
	if err != nil || len(first.QueueItems) != 1 {
		t.Fatalf("first DiscoverPullRequests() = (%#v, %v), want 1 queue item", first, err)
	}
	claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
	if err != nil || claimed == nil {
		t.Fatalf("ClaimNextOfType() = (%#v, %v)", claimed, err)
	}
	processed, err := runner.ProcessClaimedItem(ctx, *claimed)
	if err != nil || processed.Status != "skipped" || !strings.Contains(processed.Summary, "empty-diff") {
		t.Fatalf("ProcessClaimedItem() = (%#v, %v), want empty-diff skip", processed, err)
	}
	if len(agentExec.starts) != 0 {
		t.Fatalf("agent starts = %d, want 0 for empty diff", len(agentExec.starts))
	}

	loop, err := fixture.repos.Loops.GetByID(ctx, first.CreatedLoopIDs[0])
	if err != nil || loop == nil {
		t.Fatalf("Loops.GetByID() = (%#v, %v)", loop, err)
	}
	lastSkip, _ := parseJSONObject(loop.MetadataJSON)["lastFilterSkip"].(map[string]any)
	if kind, _ := stringFromAny(lastSkip["kind"]); kind != "empty_diff" {
		t.Fatalf("lastFilterSkip.kind = %q, want empty_diff", kind)
	}
	if base, _ := stringFromAny(lastSkip["baseSha"]); base != "same-sha-1" {
		t.Fatalf("lastFilterSkip.baseSha = %q, want same-sha-1", base)
	}

	// Unchanged (head == base) stays suppressed on subsequent discovery ticks.
	second, err := runner.DiscoverPullRequests(ctx, DiscoveryInput{ProjectID: "project_1", Repo: repo})
	if err != nil {
		t.Fatalf("second DiscoverPullRequests() error = %v", err)
	}
	if len(second.QueueItems) != 0 {
		t.Fatalf("second QueueItems = %#v, want suppressed empty-diff PR", second.QueueItems)
	}

	// Once a real commit is pushed (head != base), discovery re-enqueues it.
	github.listHeadSHA = "real-commit-2"
	github.viewHeadSHA = "real-commit-2"
	third, err := runner.DiscoverPullRequests(ctx, DiscoveryInput{ProjectID: "project_1", Repo: repo})
	if err != nil {
		t.Fatalf("third DiscoverPullRequests() error = %v", err)
	}
	if len(third.QueueItems) != 1 {
		t.Fatalf("third QueueItems = %#v, want re-enqueue after head advances", third.QueueItems)
	}
}

// Regression for P2-2: transient errors during post-agent marker verification
// retry locally with bounded backoff inside runReviewStep instead of returning
// a retryable error to executeStepWithTransientExternalRetry and re-spawning a
// second full agent.
func TestVerifyAgentNativeReviewMarkerRetriesLocallyWithoutRespawningAgent(t *testing.T) {
	t.Parallel()

	t.Run("recovers_on_third_attempt_single_agent_spawn", func(t *testing.T) {
		t.Parallel()
		fixture := newRunnerFixture(t)
		ctx := context.Background()
		github := &fakeGitHubGateway{
			reviewRequests:      []string{"octocat"},
			reviewMarkerEvent:   ReviewEventApprove,
			reviewMarkerOutcome: "clean",
			reviewMarkerErrs: []error{
				TransientCommandError{Err: errors.New("HTTP 502 Bad Gateway")},
				&forge.ForgejoHTTPError{StatusCode: 503, Message: "service unavailable"},
			},
		}
		agentExec := &fakeAgentExecutor{
			results: []AgentResult{{
				Status:      "completed",
				Summary:     "No actionable findings",
				ParseStatus: "parsed",
				Stdout:      `__LOOPER_RESULT__={"summary":"No actionable findings","outcome":"clean","findings":[]}`,
			}},
		}
		runner := New(Options{
			DB:               fixture.coordinator.DB(),
			Repos:            fixture.repos,
			GitHub:           github,
			Git:              &fakeGitGateway{},
			AgentExecutor:    agentExec,
			Logger:           fixture.logger,
			Now:              fixture.now,
			RetryBaseDelay:   time.Millisecond,
			RetryMaxAttempts: 5,
			ReviewEvents:     config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventApprove, Blocking: config.ReviewerReviewEventRequestChanges},
			LoopConfig:       testReviewerLoopConfig(),
		})

		repo, prNum := "acme/looper", int64(42)
		loop := storage.LoopRecord{
			ID: "loop_marker_local_retry_ok", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request",
			Repo: &repo, PRNumber: &prNum, Status: "queued",
			CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO(),
		}
		if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
			t.Fatal(err)
		}
		if _, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNum}); err != nil {
			t.Fatal(err)
		}
		claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
		if err != nil || claimed == nil {
			t.Fatalf("ClaimNextOfType() = (%#v, %v)", claimed, err)
		}

		result, err := runner.ProcessClaimedItem(ctx, *claimed)
		if err != nil || result.Status != "success" {
			t.Fatalf("ProcessClaimedItem() = (%#v, %v), want success after local marker retry", result, err)
		}
		if len(agentExec.starts) != 1 {
			t.Fatalf("agent starts = %d, want 1 (must not re-spawn agent on transient marker verify)", len(agentExec.starts))
		}
		// 3 calls in stepReview (2 failures + 1 success) + 1 call in stepPublish.
		if github.reviewMarkerCalls < 3 {
			t.Fatalf("reviewMarkerCalls = %d, want >= 3", github.reviewMarkerCalls)
		}
	})

	t.Run("exhausted_local_retries_do_not_respawn_agent", func(t *testing.T) {
		t.Parallel()
		fixture := newRunnerFixture(t)
		ctx := context.Background()
		github := &fakeGitHubGateway{
			reviewRequests:      []string{"octocat"},
			reviewMarkerEvent:   ReviewEventApprove,
			reviewMarkerOutcome: "clean",
			reviewMarkerErr:     errors.New("HTTP 502 Bad Gateway"),
		}
		agentExec := &fakeAgentExecutor{
			results: []AgentResult{
				{Status: "completed", Summary: "No actionable findings", ParseStatus: "parsed", Stdout: `__LOOPER_RESULT__={"summary":"No actionable findings","outcome":"clean","findings":[]}`},
				{Status: "completed", Summary: "Second spawn should not happen", ParseStatus: "parsed", Stdout: `__LOOPER_RESULT__={"summary":"Second spawn","outcome":"clean","findings":[]}`},
			},
		}
		runner := New(Options{
			DB:               fixture.coordinator.DB(),
			Repos:            fixture.repos,
			GitHub:           github,
			Git:              &fakeGitGateway{},
			AgentExecutor:    agentExec,
			Logger:           fixture.logger,
			Now:              fixture.now,
			RetryBaseDelay:   time.Millisecond,
			RetryMaxAttempts: 5,
			ReviewEvents:     config.ReviewerReviewEventsConfig{Clean: config.ReviewerReviewEventApprove, Blocking: config.ReviewerReviewEventRequestChanges},
			LoopConfig:       testReviewerLoopConfig(),
		})

		repo, prNum := "acme/looper", int64(42)
		loop := storage.LoopRecord{
			ID: "loop_marker_local_retry_exhaust", Seq: 1, ProjectID: "project_1", Type: "reviewer", TargetType: "pull_request",
			Repo: &repo, PRNumber: &prNum, Status: "queued",
			CreatedAt: fixture.nowISO(), UpdatedAt: fixture.nowISO(),
		}
		if err := fixture.repos.Loops.Upsert(ctx, loop); err != nil {
			t.Fatal(err)
		}
		if _, err := runner.enqueue(ctx, enqueueInput{ProjectID: "project_1", LoopID: loop.ID, Repo: repo, PRNumber: prNum}); err != nil {
			t.Fatal(err)
		}
		claimed, err := fixture.repos.Queue.ClaimNextOfType(ctx, fixture.nowISO(), "reviewer-worker-1", "reviewer")
		if err != nil || claimed == nil {
			t.Fatalf("ClaimNextOfType() = (%#v, %v)", claimed, err)
		}

		result, err := runner.ProcessClaimedItem(ctx, *claimed)
		if err != nil {
			t.Fatalf("ProcessClaimedItem() err = %v, want handled run failure", err)
		}
		if result.Status != "failed" || result.FailureKind != FailureRetryableAfterResume {
			t.Fatalf("result = %#v, want failed with FailureRetryableAfterResume", result)
		}
		if len(agentExec.starts) != 1 {
			t.Fatalf("agent starts = %d, want 1 (step retry must not re-spawn agent after local marker retries exhaust)", len(agentExec.starts))
		}
		if github.reviewMarkerCalls != defaultMarkerVerifyMaxAttempts {
			t.Fatalf("reviewMarkerCalls = %d, want %d bounded local attempts", github.reviewMarkerCalls, defaultMarkerVerifyMaxAttempts)
		}
	})

	t.Run("non_transient_error_fails_fast_and_ctx_cancel_aborts", func(t *testing.T) {
		t.Parallel()
		fixture := newRunnerFixture(t)
		github := &fakeGitHubGateway{
			reviewMarkerErr: &forge.ForgejoHTTPError{StatusCode: 403, Message: "forbidden"},
		}
		runner := New(Options{
			DB:             fixture.coordinator.DB(),
			Repos:          fixture.repos,
			GitHub:         github,
			Git:            &fakeGitGateway{},
			AgentExecutor:  &fakeAgentExecutor{},
			Logger:         fixture.logger,
			Now:            fixture.now,
			RetryBaseDelay: time.Millisecond,
		})
		input := stepInput{Project: storage.ProjectRecord{ID: "project_1"}, Loop: storage.LoopRecord{ID: "loop_fast"}, Repo: "acme/looper", PRNumber: 42}
		if _, err := runner.verifyAgentNativeReviewMarkerWithRetry(context.Background(), input, "abc123", "id-1", "alice"); err == nil {
			t.Fatal("expected 403 error")
		}
		if github.reviewMarkerCalls != 1 {
			t.Fatalf("reviewMarkerCalls = %d, want 1 for non-transient 403", github.reviewMarkerCalls)
		}

		github.reviewMarkerCalls = 0
		github.reviewMarkerErr = TransientCommandError{Err: errors.New("HTTP 503 service unavailable")}
		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := runner.verifyAgentNativeReviewMarkerWithRetry(cancelledCtx, input, "abc123", "id-1", "alice"); err == nil {
			t.Fatal("expected cancelled error")
		}
		if github.reviewMarkerCalls != 1 {
			t.Fatalf("reviewMarkerCalls = %d, want 1 when context is already cancelled", github.reviewMarkerCalls)
		}
	})
}
