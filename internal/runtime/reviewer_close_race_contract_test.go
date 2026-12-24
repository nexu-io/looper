package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/agent"
	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/processcontainment"
	"github.com/nexu-io/looper/internal/reviewer"
	"github.com/nexu-io/looper/internal/storage"
)

// Contract regression for P1-2a: wiring reviewer OnLoopTerminated through
// reviewerLoopTerminatedHook to ActiveExecutionRegistry.BeginLoopStop drains
// live bound agent executions, cancels bound operation leases, and keeps spawn
// admission closed (sticky) when a PR closes.
func TestReviewerLoopTerminatedHookDrainsBoundExecutionAndBlocksLateSpawn(t *testing.T) {
	// t.Setenv is incompatible with t.Parallel.

	root := t.TempDir()
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), filepath.Join(root, "looper.sqlite"), storage.SQLiteCoordinatorOptions{
		Migrations: storage.EmbeddedMigrations,
		BackupDir:  filepath.Join(root, "backups"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteCoordinator: %v", err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatalf("RunPending: %v", err)
	}
	repos := storage.NewRepositories(coordinator.DB())

	reg := NewActiveExecutionRegistry()
	reg.killTimeout = 5 * time.Second

	const loopID = "loop-close-race-1"
	now := "2026-12-24T00:00:00.000Z"
	repo := "acme/looper"
	prNum := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{
		ID: "proj-1", Name: "Proj", RepoPath: root, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	meta := `{"followUpdates":true,"loop":{"enabled":true}}`
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{
		ID: loopID, Seq: 1, ProjectID: "proj-1", Type: "reviewer", TargetType: "pull_request",
		Repo: &repo, PRNumber: &prNum, Status: "running", MetadataJSON: &meta,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate an active running agent process bound to loopID in the registry.
	lease, err := reg.AdmitSpawn(context.Background(), agent.SpawnMeta{
		LoopID: loopID, RunID: "run-1", ExecutionID: "exec-1",
	})
	if err != nil {
		t.Fatalf("AdmitSpawn: %v", err)
	}
	cmd := exec.Command("sleep", "60")
	processcontainment.Configure(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start: %v", err)
	}
	handle, err := processcontainment.Bind(cmd, processcontainment.Options{
		GracePeriod:  50 * time.Millisecond,
		DrainTimeout: 3 * time.Second,
	})
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("Bind: %v", err)
	}
	if err := lease.BindHandle(handle, func(string) error { return nil }); err != nil {
		t.Fatalf("BindHandle: %v", err)
	}

	// Build real default scheduler handlers (exercises scheduler.go:3829 wiring!).
	cfg, err := config.DefaultConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	tokenEnv := "LOOPER_TEST_CLOSE_RACE_TOKEN"
	t.Setenv(tokenEnv, "secret")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/swagger.v1.json":
			_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
		case r.URL.Path == "/api/v1/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "reviewer-bot"})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 42, "title": "Closed PR", "state": "closed",
				"user": map[string]any{"login": "alice"},
				"head": map[string]any{"ref": "feat", "sha": "head-42"},
				"base": map[string]any{"ref": "main", "sha": "base-42"},
			})
		case r.URL.Path == "/api/v1/repos/acme/looper/issues/42/comments":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.URL.Path == "/api/v1/repos/acme/looper/commits/head-42/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "", "total_count": 0, "statuses": []any{}})
		case r.URL.Path == "/api/v1/repos/acme/looper/actions/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg.Providers = []config.ProviderConfig{{
		ID: "fj", Kind: config.ProviderKindForgejo, BaseURL: server.URL, Auth: config.ProviderAuthTokenEnv, TokenEnv: &tokenEnv,
	}}
	cfg.Projects = []config.ProjectRefConfig{{
		ID: "proj-1", Name: "Proj", RepoPath: root, Provider: "fj", Repo: "acme/looper",
	}}
	vendor := config.AgentVendorCodex
	cfg.Agent.Vendor = &vendor

	handlers := buildDefaultSchedulerHandlers(cfg, &testLogger{}, coordinator, repos, nil, nil, reg, nil, nil, time.Now, nil)
	if handlers.reviewer == nil {
		t.Fatal("handlers.reviewer = nil, want configured reviewer runner")
	}

	// Targeted discovery sees the closed PR and terminates loopID via terminateLoop → OnLoopTerminated → BeginLoopStop.
	if _, err := handlers.reviewer.DiscoverPullRequest(context.Background(), reviewer.TargetedDiscoveryInput{
		ProjectID: "proj-1", Repo: "acme/looper", PRNumber: 42,
	}); err != nil {
		t.Fatalf("DiscoverPullRequest(closed) error = %v", err)
	}

	// 1. Live execution must be confirmed-drained and lease cancelled.
	if !handle.ConfirmedDead() {
		t.Fatal("active agent process was not confirmed-drained when reviewer loop terminated")
	}
	if lease.Context().Err() == nil {
		t.Fatal("bound spawn lease context not cancelled on loop termination")
	}
	// 2. Sticky stop gate blocks any late spawn for the terminated loop.
	if !reg.LoopStopActive(loopID) {
		t.Fatal("LoopStopActive = false after durable reviewer loop termination, want sticky true")
	}
	if _, admitErr := reg.AdmitSpawn(context.Background(), agent.SpawnMeta{
		LoopID: loopID, RunID: "run-late", ExecutionID: "exec-late",
	}); !errors.Is(admitErr, agent.ErrSpawnLoopStopping) {
		t.Fatalf("late AdmitSpawn error = %v, want ErrSpawnLoopStopping", admitErr)
	}
}

// Contract regression for P1-2a: reviewerGitHubAdapter.GetPullRequestHeadState
// returns both HeadSHA and State via a single lightweight GET on Forgejo.
func TestReviewerGitHubAdapterGetPullRequestHeadStateForgejo(t *testing.T) {
	tokenEnv := "LOOPER_TEST_HEAD_STATE_TOKEN"
	t.Setenv(tokenEnv, "secret")

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 42,
				"state":  "closed",
				"head":   map[string]any{"ref": "feat", "sha": "sha-closed-42"},
				"base":   map[string]any{"ref": "main", "sha": "sha-base"},
			})
			return
		}
		t.Errorf("unexpected extra Forgejo request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	cfg := config.Config{
		Providers: []config.ProviderConfig{{
			ID: "fj", Kind: config.ProviderKindForgejo, BaseURL: server.URL, Auth: config.ProviderAuthTokenEnv, TokenEnv: &tokenEnv,
		}},
		Projects: []config.ProjectRefConfig{{
			ID: "proj-1", RepoPath: t.TempDir(), Provider: "fj", Repo: "acme/looper",
		}},
	}
	adapter := reviewerGitHubAdapter{config: &cfg}
	got, err := adapter.GetPullRequestHeadState(context.Background(), reviewer.ViewPullRequestInput{
		Repo: "acme/looper", PRNumber: 42, CWD: cfg.Projects[0].RepoPath,
	})
	if err != nil {
		t.Fatalf("GetPullRequestHeadState() error = %v", err)
	}
	if got.HeadSHA != "sha-closed-42" || got.State != "closed" {
		t.Fatalf("GetPullRequestHeadState() = %#v, want {HeadSHA:sha-closed-42 State:closed}", got)
	}
	if requests.Load() != 1 {
		t.Fatalf("HTTP requests = %d, want exactly 1 lightweight GET", requests.Load())
	}
}
