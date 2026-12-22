package runtime

import (
	"context"
	"errors"
	"os"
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
	// MarkReady must not bypass ResumeFromDrain.
	if err := a.MarkReady("bypass"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("MarkReady() while draining = %v, want ErrAdmissionIllegalMove", err)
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
	_, _, firstStarted, firstEpoch := a.DrainSnapshot()
	if firstStarted == nil {
		t.Fatal("DrainSnapshot() startedAt = nil while draining")
	}
	if err := a.BeginDrain(""); err != nil {
		t.Fatalf("BeginDrain() empty reason error = %v", err)
	}
	if state, reason, started, epoch := a.DrainSnapshot(); state != AdmissionDraining || reason != "planned restart" || started == nil || !started.Equal(*firstStarted) || epoch != firstEpoch {
		t.Fatalf("DrainSnapshot() after empty re-drain = (%q, %q, %v, %d), want preserved metadata", state, reason, started, epoch)
	}
	// Idempotent BeginDrain with explicit reason updates reason.
	if err := a.BeginDrain("updated reason"); err != nil {
		t.Fatalf("BeginDrain() second call error = %v", err)
	}
	if state, reason, _, _ := a.DrainSnapshot(); state != AdmissionDraining || reason != "updated reason" {
		t.Fatalf("DrainSnapshot() = (%q, %q), want (draining, updated reason)", state, reason)
	}

	// draining → ready reopens all admission projections and bumps epoch.
	if err := a.ResumeFromDrain("cancelled"); err != nil {
		t.Fatalf("ResumeFromDrain() error = %v", err)
	}
	if state, _, started, epoch := a.DrainSnapshot(); state != AdmissionReady || started != nil || epoch == firstEpoch {
		t.Fatalf("DrainSnapshot() after ResumeFromDrain = (%q, %v, %d), want ready/nil/new epoch", state, started, epoch)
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

	// Generic Transition(AdmissionDraining, ...) also records drainStartedAt.
	if err := a.Transition(AdmissionDraining, "generic"); err != nil {
		t.Fatalf("Transition(draining) error = %v", err)
	}
	if _, _, started, _ := a.DrainSnapshot(); started == nil {
		t.Fatal("Transition(draining) did not set drainStartedAt")
	}

	// SealDrainForShutdown rejects stale epoch, accepts current epoch, and makes ResumeFromDrain illegal.
	_, _, _, currentEpoch := a.DrainSnapshot()
	if err := a.SealDrainForShutdown(currentEpoch-1, "stale"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("SealDrainForShutdown(stale) = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := a.SealDrainForShutdown(currentEpoch, "sealed"); err != nil {
		t.Fatalf("SealDrainForShutdown(current) error = %v", err)
	}
	if got := a.State(); got != AdmissionStopping {
		t.Fatalf("State() after SealDrainForShutdown = %q, want stopping", got)
	}
	if err := a.ResumeFromDrain("too late"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("ResumeFromDrain() after seal = %v, want ErrAdmissionIllegalMove", err)
	}

	// draining → degraded is legal and sticky (cannot drain or undrain after degrade).
	c := NewAdmission()
	_ = c.MarkReady("ready")
	_ = c.BeginDrain("restart")
	if err := c.MarkDegraded("persist failure"); err != nil {
		t.Fatalf("MarkDegraded() from draining error = %v", err)
	}
	if err := c.BeginDrain("after degrade"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("BeginDrain() while degraded = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := c.ResumeFromDrain("after degrade"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("ResumeFromDrain() while degraded = %v, want ErrAdmissionIllegalMove", err)
	}
	if err := c.AllowSpawn(); !errors.Is(err, ErrAdmissionDegraded) {
		t.Fatalf("AllowSpawn() while degraded = %v, want ErrAdmissionDegraded", err)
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
	if err := rt.WaitForDeferredReviewerRecovery(context.Background()); err != nil {
		t.Fatalf("WaitForDeferredReviewerRecovery() error = %v", err)
	}
	if err := rt.WaitForHumanAttentionRecoveryNotify(context.Background()); err != nil {
		t.Fatalf("WaitForHumanAttentionRecoveryNotify() error = %v", err)
	}

	// Simulate an already-claimed queue operation before drain begins.
	registry := rt.Services().ActiveExecutions
	opLease, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"})
	if err != nil {
		t.Fatalf("AdmitOperation() before drain error = %v", err)
	}
	defer opLease.Release()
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
	if status.ActiveTasks < 1 || status.InFlight.BoundOperations != 1 {
		t.Fatalf("DrainStatus() counts = %#v, want activeTasks>=1 boundOperations=1", status)
	}
	if status.Reason != "upgrade restart" || status.StartedAt == nil || status.PID <= 0 {
		t.Fatalf("DrainStatus() metadata = %#v, want reason, startedAt, and pid", status)
	}

	// SealDrain while busy does not seal; stays draining.
	busySeal, err := rt.SealDrain("upgrade restart", status.Epoch, os.Getpid())
	if err != nil || busySeal.Sealed || !busySeal.Draining {
		t.Fatalf("SealDrain() while busy = (%#v, %v), want draining unsealed nil err", busySeal, err)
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
	defer spawnLease.Release()
	duringSpawn := rt.DrainStatus()
	if duringSpawn.Drained || duringSpawn.InFlight.BoundOperations != 1 || duringSpawn.InFlight.PendingSpawns != 1 || duringSpawn.ActiveTasks != duringSpawn.InFlight.BoundOperations+duringSpawn.InFlight.PendingOperations {
		t.Fatalf("DrainStatus() during spawn = %#v, want drained=false boundOperations=1 pendingSpawns=1 without double-counting", duringSpawn)
	}

	// Complete agent execution and release operation lease → drained=true.
	spawnLease.Release()
	if afterSpawn := rt.DrainStatus(); afterSpawn.Drained || afterSpawn.ActiveTasks < 1 || afterSpawn.InFlight.BoundOperations != 1 {
		t.Fatalf("DrainStatus() before op release = %#v, want drained=false activeTasks>=1 boundOperations=1", afterSpawn)
	}
	opLease.Release()

	// Wait briefly for any startup scheduler tick woken during CompleteStartup to exit.
	var drained DrainStatus
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		drained = rt.DrainStatus()
		if drained.Drained {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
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

	// SealDrain while ready (e.g. after concurrent ResumeFromDrain) must NOT silently re-drain.
	if _, err := rt.SealDrain("after undrain", drained.Epoch, os.Getpid()); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("SealDrain() while ready = %v, want ErrAdmissionIllegalMove", err)
	}

	// Wrong expectedPID on initial BeginDrainForPID must fail without mutating admission.
	if _, err := rt.BeginDrainForPID("wrong pid", os.Getpid()+99999); err == nil {
		t.Fatal("BeginDrainForPID() with wrong PID succeeded")
	}
	if got := rt.AdmissionState(); got != AdmissionReady {
		t.Fatalf("AdmissionState() after wrong-PID BeginDrainForPID = %q, want still ready", got)
	}

	// Re-enter drain, verify wrong expectedPID is rejected without mutating state,
	// verify stale epoch is rejected, then seal at current epoch + PID and confirm OnDrainSealed fires.
	redrained, err := rt.BeginDrain("final restart")
	if err != nil {
		t.Fatalf("re-BeginDrain() error = %v", err)
	}
	if _, err := rt.SealDrain("wrong pid", redrained.Epoch, os.Getpid()+99999); err == nil {
		t.Fatal("SealDrain() with wrong expectedPID succeeded")
	}
	if got := rt.AdmissionState(); got != AdmissionDraining {
		t.Fatalf("AdmissionState() after wrong-PID seal = %q, want still draining", got)
	}
	if _, err := rt.SealDrain("stale epoch", drained.Epoch, os.Getpid()); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("SealDrain() with stale epoch = %v, want ErrAdmissionIllegalMove", err)
	}

	var sealedCallbackCalled atomic.Bool
	rt.SetOnDrainSealed(func(string) { sealedCallbackCalled.Store(true) })

	var sealed DrainStatus
	sealDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(sealDeadline) {
		sealed, err = rt.SealDrain("final restart", redrained.Epoch, os.Getpid())
		if err != nil {
			t.Fatalf("SealDrain() error = %v", err)
		}
		if sealed.Sealed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sealed.Sealed || !sealed.Drained || sealed.AdmissionState != AdmissionStopping || !sealedCallbackCalled.Load() {
		t.Fatalf("SealDrain() when idle = (%#v, %v, callback=%v), want sealed=true drained=true stopping callback=true", sealed, err, sealedCallbackCalled.Load())
	}
	// Undrain after seal is refused so SIGTERM cannot race a newly claimed task.
	if _, err := rt.ResumeFromDrain("too late"); !errors.Is(err, ErrAdmissionIllegalMove) {
		t.Fatalf("ResumeFromDrain() after SealDrain = %v, want ErrAdmissionIllegalMove", err)
	}
	// Retrying BeginDrainForPID on an already drain-sealed idle daemon is
	// idempotent so a failed launchctl bootout can be retried with --drain.
	retrySealed, err := rt.BeginDrainForPID("retry stop --drain", os.Getpid())
	if err != nil || !retrySealed.Sealed || !retrySealed.Drained || retrySealed.AdmissionState != AdmissionStopping {
		t.Fatalf("BeginDrainForPID() retry after seal = (%#v, %v), want sealed=true drained=true stopping", retrySealed, err)
	}
}

// Contract (review P1 #4): a recorded non-agent containment failure must never
// report drained=true or allow SealDrain even after all handles and leases are released.
func TestRuntimeDrainSurfacesContainmentFailureAndBlocksSeal(t *testing.T) {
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
	t.Cleanup(func() { rt.Stop("test cleanup") })

	rt.Services().ActiveExecutions.ReportDrainFailure(errors.New("validation pgid 9999 survived SIGKILL"))

	status, err := rt.BeginDrain("restart")
	if err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}
	if status.Drained {
		t.Fatalf("DrainStatus() reported drained=true despite containment failure: %#v", status)
	}
	if status.ContainmentError == "" {
		t.Fatalf("DrainStatus() missing ContainmentError: %#v", status)
	}

	if _, err := rt.SealDrain("restart", status.Epoch, os.Getpid()); err == nil {
		t.Fatal("SealDrain() succeeded despite recorded containment failure")
	}
}

// Contract (review round-2 P2 #5 & #7):
//   - Rejected HTTP mutations never increment httpMutationsInFlight.
//   - Admitted work-reducing HTTP mutations and already-admitted model probes
//     keep DrainStatus non-idle and block SealDrain until released.
func TestRuntimeDrainAtomicHTTPMutationAndModelProbeAccounting(t *testing.T) {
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
	t.Cleanup(func() { rt.Stop("test cleanup") })
	_ = rt.WaitForDeferredReviewerRecovery(context.Background())
	_ = rt.WaitForHumanAttentionRecoveryNotify(context.Background())

	// Admit a model probe while ready, then enter drain before it completes.
	releaseProbe, err := rt.AdmitModelProbe()
	if err != nil {
		t.Fatalf("AdmitModelProbe() while ready error = %v", err)
	}
	defer releaseProbe()

	drained, err := rt.BeginDrain("accounting test")
	if err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}
	if drained.Drained || drained.InFlight.ModelProbes != 1 {
		t.Fatalf("DrainStatus() with active model probe = %#v, want drained=false modelProbes=1", drained)
	}
	// New model probes are refused while draining.
	if _, err := rt.AdmitModelProbe(); !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("AdmitModelProbe() while draining = %v, want ErrAdmissionDraining", err)
	}
	// Rejected work-producing HTTP mutations never increment httpMutationsInFlight.
	if _, err := rt.AdmitHTTPMutation(false); !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("AdmitHTTPMutation(false) while draining = %v, want ErrAdmissionDraining", err)
	}
	if cur := rt.DrainStatus(); cur.InFlight.HTTPMutations != 0 {
		t.Fatalf("rejected HTTP mutation incremented httpMutations: %#v", cur.InFlight)
	}

	// Work-reducing HTTP mutation admitted during drain blocks SealDrain until released.
	releaseStop, err := rt.AdmitHTTPMutation(true)
	if err != nil {
		t.Fatalf("AdmitHTTPMutation(true) while draining error = %v", err)
	}
	defer releaseStop()
	releaseProbe()

	busySeal, err := rt.SealDrain("accounting test", drained.Epoch, os.Getpid())
	if err != nil || busySeal.Sealed {
		t.Fatalf("SealDrain() while work-reducing HTTP mutation active = (%#v, %v), want unsealed", busySeal, err)
	}
	releaseStop()

	var sealed DrainStatus
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sealed, err = rt.SealDrain("accounting test", drained.Epoch, os.Getpid())
		if err != nil {
			t.Fatalf("SealDrain() after release error = %v", err)
		}
		if sealed.Sealed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sealed.Sealed {
		t.Fatalf("SealDrain() never sealed after all work released: %#v", sealed)
	}
}

// Contract (review P2 #5, #6, #9): in-flight scheduler passes, admitted HTTP
// mutations, and dispatched human-attention notifications keep drained=false until finished.
func TestRuntimeDrainWaitsForSchedulerPassesHTTPMutationsAndNotifications(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	cfg, err := config.DefaultConfig(workingDir)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Storage.DBPath = filepath.Join(workingDir, "runtime.sqlite")
	backupDir := filepath.Join(workingDir, "backups")
	cfg.Storage.BackupDir = &backupDir

	tickStarted := make(chan struct{})
	releaseTick := make(chan struct{})
	var tickOnce sync.Once
	rt := New(Options{
		Config: cfg,
		Logger: &testLogger{},
		RunSchedulerTick: func(ctx context.Context, services Services) error {
			tickOnce.Do(func() { close(tickStarted) })
			<-releaseTick
			return nil
		},
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		select {
		case <-releaseTick:
		default:
			close(releaseTick)
		}
		rt.Stop("test cleanup")
	})

	<-tickStarted
	releaseMutation := rt.TrackInFlightMutation()
	notifyStarted := make(chan struct{})
	releaseNotify := make(chan struct{})
	rt.goHumanAttentionNotify(func(ctx context.Context) {
		close(notifyStarted)
		<-releaseNotify
	})
	<-notifyStarted

	status, err := rt.BeginDrain("in-flight check")
	if err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}
	if status.Drained {
		t.Fatalf("DrainStatus() drained=true while scheduler/http/notify active: %#v", status)
	}
	if status.InFlight.SchedulerPasses < 1 || status.InFlight.HTTPMutations != 1 || status.InFlight.HumanAttention < 1 {
		t.Fatalf("unexpected inFlight counts: %#v", status.InFlight)
	}

	releaseMutation()
	close(releaseNotify)
	close(releaseTick)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cur := rt.DrainStatus(); cur.Drained {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("runtime never reached drained=true after releasing in-flight work: %#v", rt.DrainStatus())
}

// Contract (review nit #13): deterministic barrier proves that an AdmitOperation
// entering WithAllowWork before BeginDrain is already registered in pendingOps
// before BeginDrain can return and observe InFlightSummary().
func TestAdmitOperationLinearizesWithBeginDrain(t *testing.T) {
	t.Parallel()

	admission := NewAdmission()
	if err := admission.MarkReady("ready"); err != nil {
		t.Fatalf("MarkReady() error = %v", err)
	}
	registry := NewActiveExecutionRegistry()
	registry.SetAllowSpawn(admission.AllowSpawn)

	entered := make(chan struct{})
	release := make(chan struct{})
	var barrierOnce sync.Once
	registry.SetWithAllowOperation(func(fn func()) error {
		return admission.WithAllowWork(func() {
			barrierOnce.Do(func() {
				close(entered)
				<-release
			})
			fn()
		})
	})

	admitDone := make(chan OperationLease, 1)
	go func() {
		lease, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"})
		if err != nil {
			t.Errorf("pre-drain AdmitOperation() error = %v", err)
			admitDone <- nil
			return
		}
		admitDone <- lease
	}()

	<-entered
	drainDone := make(chan error, 1)
	go func() {
		drainDone <- admission.BeginDrain("barrier test")
	}()

	// BeginDrain must block until the in-progress AdmitOperation inserts into pendingOps.
	select {
	case err := <-drainDone:
		t.Fatalf("BeginDrain() returned while AdmitOperation still held admission lock: err=%v", err)
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	if err := <-drainDone; err != nil {
		t.Fatalf("BeginDrain() error = %v", err)
	}

	// Immediately after BeginDrain returns, the pre-drain lease MUST be visible in InFlightSummary.
	summary := registry.InFlightSummary()
	if summary.PendingOperations != 1 || summary.IsIdle() {
		t.Fatalf("InFlightSummary() immediately after BeginDrain = %#v, want PendingOperations=1", summary)
	}

	// Post-drain AdmitOperation is refused.
	if _, err := registry.AdmitOperation(context.Background(), OperationMeta{ClaimedBy: "scheduler"}); !errors.Is(err, ErrAdmissionDraining) {
		t.Fatalf("post-drain AdmitOperation() = %v, want ErrAdmissionDraining", err)
	}

	lease := <-admitDone
	if lease == nil {
		t.Fatal("expected pre-drain lease")
	}
	lease.Release()
	if after := registry.InFlightSummary(); !after.IsIdle() {
		t.Fatalf("InFlightSummary() after Release = %#v, want idle", after)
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
