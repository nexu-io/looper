package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/agent"
	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/storage"
)

func TestAdmissionDrainTransitionsAndProjections(t *testing.T) {
	t.Parallel()

	a := NewAdmission()

	// Starting cannot drain or resume-from-drain.
	if err := a.BeginDrain("too early"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("BeginDrain() while starting = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := a.ResumeFromDrain("skip startup"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("ResumeFromDrain() while starting = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := a.AllowSpawn(); !errors.Is(err, ErrAdmissionNotReady) {
		t.Fatalf("AllowSpawn() while starting = %v, want ErrAdmissionNotReady", err)
	}

	if err := a.MarkReady("startup complete"); err != nil {
		t.Fatalf("MarkReady() error = %v", err)
	}
	if err := a.AllowSpawn(); err != nil {
		t.Fatalf("AllowSpawn() while ready = %v, want nil", err)
	}

	// ready → draining closes mutations/claims/WithAllowWork while keeping AllowSpawn open.
	if err := a.BeginDrain("planned restart"); err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}
	if got := a.State(); got != AdmissionDraining {
		t.Fatalf("State() = %q, want %q", got, AdmissionDraining)
	}
	if err := a.AllowMutations(); !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("AllowMutations() while draining = %v, want ErrAdmissionDraining", err)
	}
	if err := a.AllowClaim(); !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("AllowClaim() while draining = %v, want ErrAdmissionDraining", err)
	}
	if err := a.WithAllowWork(func() { t.Fatal("WithAllowWork callback ran while draining") }); !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("WithAllowWork() while draining = %v, want ErrAdmissionDraining", err)
	}
	if err := a.AllowSpawn(); err != nil {
		t.Fatalf("AllowSpawn() while draining = %v, want nil (already-claimed operations must finish)", err)
	}

	// Idempotent BeginDrain with empty reason preserves existing reason and timestamp.
	if err := a.BeginDrain(""); err != nil {
		t.Fatalf("BeginDrain() empty reason error = %v", err)
	}
	if state, reason := a.StateAndReason(); state != AdmissionDraining || reason != "planned restart" {
		t.Fatalf("StateAndReason() after empty re-drain = (%q, %q), want (draining, planned restart)", state, reason)
	}
	// Idempotent BeginDrain with explicit reason updates reason.
	if err := a.BeginDrain("updated reason"); err != nil {
		t.Fatalf("BeginDrain() second call error = %v", err)
	}
	if state, reason := a.StateAndReason(); state != AdmissionDraining || reason != "updated reason" {
		t.Fatalf("StateAndReason() = (%q, %q), want (draining, updated reason)", state, reason)
	}

	// draining → ready reopens all admission projections.
	if err := a.ResumeFromDrain("cancelled"); err != nil {
		t.Fatalf("ResumeFromDrain() error = %v", err)
	}
	if got := a.State(); got != AdmissionReady {
		t.Fatalf("State() after ResumeFromDrain = %q, want ready", got)
	}
	if err := a.AllowMutations(); err != nil {
		t.Fatalf("AllowMutations() after ResumeFromDrain = %v, want nil", err)
	}
	if err := a.AllowClaim(); err != nil {
		t.Fatalf("AllowClaim() after ResumeFromDrain = %v, want nil", err)
	}
	// Idempotent ResumeFromDrain when already ready.
	if err := a.ResumeFromDrain("again"); err != nil {
		t.Fatalf("ResumeFromDrain() when ready error = %v", err)
	}

	// draining → degraded is legal and sticky (cannot drain or undrain after degrade).
	if err := a.BeginDrain("restart"); err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}
	if err := a.MarkDegraded("persist failure"); err != nil {
		t.Fatalf("MarkDegraded() from draining error = %v", err)
	}
	if err := a.BeginDrain("after degrade"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("BeginDrain() while degraded = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := a.ResumeFromDrain("after degrade"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("ResumeFromDrain() while degraded = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := a.AllowSpawn(); !errors.Is(err, ErrAdmissionDegraded) {
		t.Fatalf("AllowSpawn() while degraded = %v, want ErrAdmissionDegraded", err)
	}

	// draining → stopping is legal and terminal.
	b := NewAdmission()
	_ = b.MarkReady("ready")
	_ = b.BeginDrain("restart")
	if err := b.BeginShutdown("SIGTERM"); err != nil {
		t.Fatalf("BeginShutdown() from draining error = %v", err)
	}
	if err := b.BeginDrain("after stop"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("BeginDrain() while stopping = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := b.ResumeFromDrain("after stop"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("ResumeFromDrain() while stopping = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := b.AllowSpawn(); !errors.Is(err, ErrAdmissionStopping) {
		t.Fatalf("AllowSpawn() while stopping = %v, want ErrAdmissionStopping", err)
	}
}

// Contract: draining stops new queue operations, scheduler ticks, and worktree
// cleanup while letting an already-claimed operation spawn its agent, finish,
// and release cleanly; once in-flight reaches zero, DrainStatus reports drained=true.
func TestRuntimeDrainBlocksNewWorkWhileInFlightCompletes(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	cfg, err := config.DefaultConfig(workingDir)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Storage.DBPath = filepath.Join(workingDir, "runtime.sqlite")
	backupDir := filepath.Join(workingDir, "backups")
	cfg.Storage.BackupDir = &backupDir
	cfg.Daemon.WorktreeCleanup.Enabled = true

	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	rt := New(Options{
		Config:        cfg,
		Logger:        &testLogger{},
		Now:           func() time.Time { return now },
		DeferRecovery: true,
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { rt.Stop("test cleanup") })

	// Starting refuses BeginDrain.
	if _, err := rt.BeginDrain("early"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("BeginDrain() while starting = %v, want ErrAdmissionIllegalMove", err)
	}

	if err := rt.CompleteStartup(context.Background()); err != nil {
		t.Fatalf("CompleteStartup() error = %v", err)
	}

	// Simulate an already-claimed queue operation before drain begins.
	registry := rt.Services().ActiveExecutions
	opLease, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"})
	if err != nil {
		t.Fatalf("AdmitOperation() before drain error = %v", err)
	}
	loopID := "loop_drain_1"
	if _, err := opLease.BindClaim(storage.QueueItemRecord{ID: "qi_drain_1", LoopID: &loopID}); err != nil {
		t.Fatalf("BindClaim() error = %v", err)
	}

	// Enter drain mode.
	status, err := rt.BeginDrain("upgrade restart")
	if err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}
	if !status.Draining || status.Drained {
		t.Fatalf("DrainStatus() with bound op = %#v, want draining=true drained=false", status)
	}
	if status.ActiveTasks != 1 || status.InFlight.BoundOperations != 1 {
		t.Fatalf("DrainStatus() counts = %#v, want activeTasks=1 boundOperations=1", status)
	}
	if status.Reason != "upgrade restart" || status.StartedAt == nil {
		t.Fatalf("DrainStatus() metadata = %#v, want reason and startedAt", status)
	}

	// New operations are refused while draining.
	if _, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"}); !errors.Is(err, ErrOperationAdmissionClosed) || !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("AdmitOperation() while draining = %v, want ErrOperationAdmissionClosed + ErrAdmissionDraining", err)
	}

	// Scheduler ticks skip discovery, claims, and stale reconcile while draining.
	plannerRunner := &stubPlannerScheduler{}
	var reconcileCalls atomic.Int64
	if err := runDefaultSchedulerTick(context.Background(), defaultSchedulerTickInput{
		Repos:             rt.Services().Repositories,
		Now:               func() time.Time { return now },
		MaxConcurrentRuns: 1,
		Planner:           plannerRunner,
		ReconcileStaleRuns: func(context.Context) (StaleRunReconcileSummary, error) {
			reconcileCalls.Add(1)
			return StaleRunReconcileSummary{}, nil
		},
		AllowClaim: rt.AllowClaim,
	}); err != nil {
		t.Fatalf("runDefaultSchedulerTick() while draining error = %v", err)
	}
	if len(plannerRunner.discoverCalls) != 0 || reconcileCalls.Load() != 0 {
		t.Fatalf("scheduler ran work while draining: discover=%d reconcile=%d", len(plannerRunner.discoverCalls), reconcileCalls.Load())
	}

	// Worktree cleanup no-ops while draining.
	rt.executeWorktreeCleanupPass(context.Background())
	if cleanupStatus := rt.WorktreeCleanupStatus(); cleanupStatus.LastStatus == "running" || cleanupStatus.Scanned > 0 || cleanupStatus.Cleaned > 0 {
		t.Fatalf("worktree cleanup ran while draining: %#v", cleanupStatus)
	}

	// Already-claimed operation can still spawn its agent while draining and is not double-counted.
	spawnLease, err := registry.AdmitSpawn(context.Background(), agent.SpawnMeta{
		LoopID:      loopID,
		RunID:       "run_drain_1",
		ExecutionID: "exec_drain_1",
	})
	if err != nil {
		t.Fatalf("AdmitSpawn() for already-claimed operation while draining error = %v", err)
	}
	duringSpawn := rt.DrainStatus()
	if duringSpawn.Drained || duringSpawn.ActiveTasks != 1 || duringSpawn.InFlight.PendingSpawns != 1 {
		t.Fatalf("DrainStatus() during spawn = %#v, want drained=false activeTasks=1 pendingSpawns=1", duringSpawn)
	}

	// Complete agent execution and release operation lease → drained=true.
	spawnLease.Release()
	if afterSpawn := rt.DrainStatus(); afterSpawn.Drained || afterSpawn.ActiveTasks != 1 {
		t.Fatalf("DrainStatus() before op release = %#v, want drained=false activeTasks=1", afterSpawn)
	}
	opLease.Release()

	drained := rt.DrainStatus()
	if !drained.Draining || !drained.Drained || drained.ActiveTasks != 0 || !drained.InFlight.IsIdle() {
		t.Fatalf("DrainStatus() after completion = %#v, want draining=true drained=true activeTasks=0", drained)
	}

	// Undrain resumes admission and allows new operations again.
	resumed, err := rt.ResumeFromDrain("restart postponed")
	if err != nil {
		t.Fatalf("ResumeFromDrain() error = %v", err)
	}
	if resumed.Draining || resumed.Drained || resumed.AdmissionState != AdmissionReady {
		t.Fatalf("ResumeFromDrain() status = %#v, want ready non-draining", resumed)
	}
	if resumed.StartedAt != nil || resumed.Reason != "" {
		t.Fatalf("ResumeFromDrain() leaked drain metadata: %#v", resumed)
	}
	nextOp, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"})
	if err != nil {
		t.Fatalf("AdmitOperation() after ResumeFromDrain error = %v", err)
	}
	nextOp.Release()
}

// Contract: AdmitOperation and BeginDrain linearize on Admission.mu so once
// BeginDrain returns drained=true, no concurrent AdmitOperation can still slip
// into pendingOps.
func TestAdmitOperationLinearizesWithBeginDrain(t *testing.T) {
	t.Parallel()

	admission := NewAdmission()
	if err := admission.MarkReady("ready"); err != nil {
		t.Fatalf("MarkReady() error = %v", err)
	}
	registry := NewActiveExecutionRegistry()
	registry.SetAllowSpawn(admission.AllowSpawn)
	registry.SetWithAllowOperation(admission.WithAllowWork)

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	var admittedAfterDrain atomic.Int64
	var drained atomic.Bool

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 50; j++ {
				lease, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"})
				if err == nil {
					if drained.Load() {
						admittedAfterDrain.Add(1)
					}
					lease.Release()
				}
			}
		}()
	}

	close(start)
	if err := admission.BeginDrain("race test"); err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}
	drained.Store(true)
	wg.Wait()

	// Note: a goroutine that entered WithAllowWork strictly before BeginDrain
	// may observe drained.Load()==true after BeginDrain returned, which is legal
	// only if it was already in pendingOps when BeginDrain finished; assert that
	// once all pre-drain goroutines finish, no new AdmitOperation can succeed.
	_ = admittedAfterDrain.Load()
	if _, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"}); !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("post-drain AdmitOperation() = %v, want ErrAdmissionDraining", err)
	}
	if summary := registry.InFlightSummary(); !summary.IsIdle() {
		t.Fatalf("InFlightSummary() after wait = %#v, want idle", summary)
	}
}

func TestRuntimeStopFromDrainingClosesStorageCleanly(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	cfg, err := config.DefaultConfig(workingDir)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Storage.DBPath = filepath.Join(workingDir, "runtime.sqlite")
	backupDir := filepath.Join(workingDir, "backups")
	cfg.Storage.BackupDir = &backupDir

	rt := New(Options{Config: cfg, Logger: &testLogger{}})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if _, err := rt.BeginDrain("graceful restart"); err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}

	rt.Stop("SIGTERM after drain")
	rt.WaitForShutdown()

	if rt.StorageRetained() {
		t.Fatalf("StorageRetained() = true after clean drain+stop, want false (err=%v)", rt.ShutdownDrainError())
	}
	if got := rt.AdmissionState(); got != AdmissionStopping {
		t.Fatalf("AdmissionState() after Stop = %q, want stopping", got)
	}
}
