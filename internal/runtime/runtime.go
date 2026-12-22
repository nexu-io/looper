package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nexu-io/looper/internal/bootstrap"
	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/domain"
	"github.com/nexu-io/looper/internal/hostingidentity"
	gitinfra "github.com/nexu-io/looper/internal/infra/git"
	githubinfra "github.com/nexu-io/looper/internal/infra/github"
	"github.com/nexu-io/looper/internal/infra/specpr"
	"github.com/nexu-io/looper/internal/loops"
	networkclient "github.com/nexu-io/looper/internal/network/client"
	"github.com/nexu-io/looper/internal/projects"
	"github.com/nexu-io/looper/internal/runs"
	"github.com/nexu-io/looper/internal/storage"
	"github.com/nexu-io/looper/internal/webhookforward"
)

type OpenSQLiteCoordinatorFunc func(context.Context, string, storage.SQLiteCoordinatorOptions) (*storage.SQLiteCoordinator, error)

type SyncConfiguredProjectsFunc func(context.Context, *projects.Service, config.Config, time.Time) error

type RunSchedulerTickFunc func(context.Context, Services) error

type ReadProcessCommandFunc func(context.Context, int) (string, error)

type SignalProcessFunc func(int, syscall.Signal) error

type RecoverySummary struct {
	StartedAt             string                     `json:"startedAt,omitempty"`
	CompletedAt           string                     `json:"completedAt,omitempty"`
	OrphanAgentCleanup    RecoveryOrphanAgentCleanup `json:"orphanAgentCleanup"`
	ExpiredLocksReleased  int64                      `json:"expiredLocksReleased"`
	InterruptedRunsMarked int64                      `json:"interruptedRunsMarked"`
	LoopsRequeued         int64                      `json:"loopsRequeued"`
	EventsWritten         int64                      `json:"eventsWritten"`
}

type StaleRunReconcileSummary struct {
	Mode                string `json:"mode"`
	StartedAt           string `json:"startedAt,omitempty"`
	CompletedAt         string `json:"completedAt,omitempty"`
	CandidateRuns       int64  `json:"candidateRuns"`
	InterruptedRuns     int64  `json:"interruptedRuns"`
	LoopsRequeued       int64  `json:"loopsRequeued"`
	QueueItemsRequeued  int64  `json:"queueItemsRequeued"`
	QueueItemsCancelled int64  `json:"queueItemsCancelled"`
	CleanedExecutions   int64  `json:"cleanedExecutions"`
	// QuarantinedExecutions counts executions parked via quarantineRecoveryEvidence
	// (still-running evidence + manual_intervention). Never report these as cleaned.
	QuarantinedExecutions int64    `json:"quarantinedExecutions"`
	SkippedUncertainRuns  int64    `json:"skippedUncertainRuns"`
	EventsWritten         int64    `json:"eventsWritten"`
	RunIDs                []string `json:"runIds,omitempty"`
	LoopIDs               []string `json:"loopIds,omitempty"`
	ExecutionIDs          []string `json:"executionIds,omitempty"`
}

type staleRunReconcileMode string

const (
	staleRunReconcileModeStartup staleRunReconcileMode = "startup"
	staleRunReconcileModeLive    staleRunReconcileMode = "live"
	staleRunReconcileModeManual  staleRunReconcileMode = "manual"
)

type RecoveryOrphanAgentCleanup struct {
	Attempted        bool  `json:"attempted"`
	CleanedCount     int64 `json:"cleanedCount"`
	QuarantinedCount int64 `json:"quarantinedCount"`
	// Classification counts for active execution evidence (ADR-0015 R8 / #581).
	// ConfirmedDead requires durable terminal finalization or current-daemon drain;
	// PID absence never increments ConfirmedDead.
	ConfirmedDeadCount int64  `json:"confirmedDeadCount"`
	ObservedLiveCount  int64  `json:"observedLiveCount"`
	UncertainCount     int64  `json:"uncertainCount"`
	Warning            string `json:"warning,omitempty"`
}

type Options struct {
	Config config.Config
	// InitialConfig and ReloadConfig are supplied by bootstrap so hot reloads
	// replay the daemon's exact startup precedence (file, environment, and CLI).
	// Tests and embedders that omit ReloadConfig simply run without a watcher.
	InitialConfig        config.LoadedFileConfig
	ReloadConfig         func() (config.LoadedFileConfig, error)
	LoadConfigAt         func(string) (config.LoadedFileConfig, error)
	ConfigReloadInterval time.Duration
	// ConfigPath is the daemon-loaded config file path (from --config /
	// LOOPER_CONFIG resolution). Runtime config management patches this source;
	// trusted review-submit children receive a separate sanitized run snapshot.
	ConfigPath                  string
	Logger                      bootstrap.Logger
	Now                         func() time.Time
	ShutdownTimeout             time.Duration
	WorktreeCleanupInitialDelay time.Duration
	OpenSQLiteCoordinator       OpenSQLiteCoordinatorFunc
	SyncConfiguredProjects      SyncConfiguredProjectsFunc
	RunSchedulerTick            RunSchedulerTickFunc
	ReadProcessCommand          ReadProcessCommandFunc
	SignalProcess               SignalProcessFunc
	DeferRecovery               bool
}

type Services struct {
	Coordinator      *storage.SQLiteCoordinator
	Repositories     *storage.Repositories
	Projects         *projects.Service
	Loops            *loops.Service
	Runs             *runs.Service
	ActiveExecutions *ActiveExecutionRegistry
}

type WebhookForwarder interface {
	Forward(context.Context, webhookforward.DeliveryRequest) (webhookforward.ForwardResult, error)
	Stats() webhookforward.Stats
	// CancelExecute aborts in-flight webhook discovery without waiting for drain.
	// BeginShutdown and MarkDegraded call this so admission-closed races cannot
	// still enqueue after a one-time AllowExecute pass.
	CancelExecute()
	Close()
}

type Runtime struct {
	config     config.Config
	configPath string
	logger     bootstrap.Logger
	now        func() time.Time

	configReloadMu       sync.Mutex
	configBoundary       sync.RWMutex
	loadedConfig         config.LoadedFileConfig
	reloadConfig         func() (config.LoadedFileConfig, error)
	loadConfigAt         func(string) (config.LoadedFileConfig, error)
	configReloadInterval time.Duration
	configReloadStop     chan struct{}
	configReloadDone     chan struct{}
	configReloadStatus   ConfigReloadStatus

	openSQLiteCoordinator  OpenSQLiteCoordinatorFunc
	syncConfiguredProjects SyncConfiguredProjectsFunc
	runSchedulerTick       RunSchedulerTickFunc
	defaultSchedulerTick   RunSchedulerTickFunc
	defaultSchedulerClaim  RunSchedulerTickFunc
	customSchedulerTick    bool
	readProcessCommand     ReadProcessCommandFunc
	signalProcess          SignalProcessFunc
	shutdownTimeout        time.Duration
	deferRecovery          bool

	mu                          sync.RWMutex
	startedAt                   *time.Time
	recovery                    RecoverySummary
	stopped                     bool
	services                    Services
	startErr                    error
	startOnce                   sync.Once
	shutdownOnce                sync.Once
	shutdownCh                  chan struct{}
	schedulerStop               chan struct{}
	schedulerDone               chan struct{}
	schedulerWake               chan struct{}
	schedulerClaimWake          chan struct{}
	schedulerCancel             context.CancelFunc
	schedulerTasks              *schedulerTaskTracker
	worktreeCleanupStop         chan struct{}
	worktreeCleanupDone         chan struct{}
	worktreeCleanupCancel       context.CancelFunc
	worktreeCleanupRunning      bool
	worktreeCleanupInitialDelay time.Duration
	worktreeCleanupStatus       WorktreeCleanupStatus
	recoveryCancel              context.CancelFunc
	recoveryDone                chan struct{}
	// humanAttentionNotifyCancel/Ctx are the shared cancelable parent for all
	// best-effort human-attention delivery (post-claim + recovery rescan).
	// humanAttentionNotifyWG drains those goroutines before SQLite close so
	// notification transports and persistence cannot race coordinator.Close.
	// humanAttentionNotifyDone is the latest recovery-rescan generation only
	// (WaitForHumanAttentionRecoveryNotify / API fixtures).
	humanAttentionNotifyCancel context.CancelFunc
	humanAttentionNotifyCtx    context.Context
	humanAttentionNotifyWG     sync.WaitGroup
	humanAttentionNotifyDone   chan struct{}
	activeExecutions           *ActiveExecutionRegistry
	// beginShutdownHooks run during BeginShutdown after admission flips to
	// stopping and before non-agent drain waits (cancel producers first).
	beginShutdownHooks []func()
	projectCatalog     *projects.Catalog
	githubGateway      *githubinfra.Gateway
	webhook            *webhookRuntime
	webhookDaemonLock  *daemonLock
	webhookForwarder   WebhookForwarder
	networkManager     runtimeNetworkManager
	schedulerDisabled  bool
	startupReadyOnce   sync.Once
	startupReadyErr    error
	// ownershipAcquired remains true after CompleteStartup succeeds so stop
	// still writes looperd.stopped. Admission is the sole ready Authority;
	// this flag is not a mutation/claim gate.
	ownershipAcquired             bool
	admission                     *Admission
	onDrainSealed                 func(reason string)
	deferredRecoveryPending       bool
	humanAttentionRecoveryPending bool
	schedulerPassInFlight         atomic.Int32
	httpMutationsInFlight         atomic.Int32
	modelProbesInFlight           atomic.Int32
	deferredRecoveryInFlight      atomic.Int32
	humanAttentionInFlight        atomic.Int32

	// shutdownDrainErr is set by BeginShutdown when producer/handle drain fails.
	// Stop retains SQLite when non-nil (ADR-0015 / #577).
	shutdownDrainErr error
	// storageRetained is true when Stop skipped coordinator.Close after a
	// drain failure so undrained ownership is not closed under SQLite.
	storageRetained bool
}

type runtimeNetworkManager interface {
	Start(context.Context) error
	Stop()
	Status() networkclient.Status
	UpdateConfig(config.Config)
}

const reviewerRecoveryLoginTimeout = 3 * time.Second

func New(options Options) *Runtime {
	now := options.Now
	if now == nil {
		now = time.Now
	}

	openSQLiteCoordinator := options.OpenSQLiteCoordinator
	if openSQLiteCoordinator == nil {
		openSQLiteCoordinator = storage.OpenSQLiteCoordinator
	}

	syncConfiguredProjects := options.SyncConfiguredProjects
	if syncConfiguredProjects == nil {
		syncConfiguredProjects = defaultSyncConfiguredProjects
	}

	runSchedulerTick := options.RunSchedulerTick
	customSchedulerTick := runSchedulerTick != nil

	readProcessCommand := options.ReadProcessCommand
	if readProcessCommand == nil {
		readProcessCommand = defaultReadProcessCommand
	}

	signalProcess := options.SignalProcess
	if signalProcess == nil {
		signalProcess = defaultSignalProcess
	}

	shutdownTimeout := options.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = time.Duration(options.Config.Daemon.ShutdownTimeoutMS) * time.Millisecond
	}
	if shutdownTimeout <= 0 {
		shutdownTimeout = time.Second
	}

	projectCatalog := projects.NewCatalog(options.Config)
	loadedConfig := options.InitialConfig
	if reflect.DeepEqual(loadedConfig.Config, config.Config{}) {
		loadedConfig.Config = options.Config
		loadedConfig.Metadata.ConfigPath = strings.TrimSpace(options.ConfigPath)
	}
	reloadInterval := options.ConfigReloadInterval
	if reloadInterval <= 0 {
		reloadInterval = time.Second
	}
	rt := &Runtime{
		config:                      options.Config,
		configPath:                  strings.TrimSpace(options.ConfigPath),
		logger:                      options.Logger,
		now:                         now,
		loadedConfig:                loadedConfig,
		reloadConfig:                options.ReloadConfig,
		loadConfigAt:                options.LoadConfigAt,
		configReloadInterval:        reloadInterval,
		openSQLiteCoordinator:       openSQLiteCoordinator,
		syncConfiguredProjects:      syncConfiguredProjects,
		runSchedulerTick:            runSchedulerTick,
		customSchedulerTick:         customSchedulerTick,
		readProcessCommand:          readProcessCommand,
		signalProcess:               signalProcess,
		shutdownTimeout:             shutdownTimeout,
		worktreeCleanupInitialDelay: options.WorktreeCleanupInitialDelay,
		deferRecovery:               options.DeferRecovery,
		recovery:                    createEmptyRecoverySummary(),
		shutdownCh:                  make(chan struct{}),
		activeExecutions:            NewActiveExecutionRegistry(),
		projectCatalog:              projectCatalog,
		webhook:                     newWebhookRuntime(options.Config, options.Logger, now),
		admission:                   NewAdmission(),
	}
	// Project daemon Admission onto agent spawn leases and queue operation leases
	// (#576 + #575 + drain). AllowSpawn permits already-claimed operations to
	// finish spawning agents during draining, while WithAllowClaim refuses new
	// queue operations atomically when draining/starting/stopping/degraded.
	rt.activeExecutions.SetAllowSpawn(rt.AllowSpawn)
	rt.activeExecutions.SetWithAllowOperation(rt.WithAllowClaim)
	// Hard agent_executions observation failures close admission until process
	// restart (#578 / ADR-0015 R5). Prefer split-brain stop over silent continue.
	rt.activeExecutions.SetOnHardPersistFailure(func(err error) {
		reason := "agent execution persistence hard failure"
		if err != nil {
			reason = reason + ": " + err.Error()
		}
		if markErr := rt.MarkDegraded(reason); markErr != nil && rt.logger != nil {
			rt.logger.Warn("failed to mark admission degraded after persistence failure", map[string]any{
				"error":  markErr.Error(),
				"reason": reason,
			})
		} else if rt.logger != nil {
			rt.logger.Error("daemon admission degraded after agent execution persistence failure", map[string]any{
				"reason": reason,
			})
		}
	})
	if rt.webhook != nil {
		rt.webhook.forwarder = rt.WebhookForwarder
		// Tunnel listener is not behind the API mutation gate; consult the same
		// admission Authority before accepting deliveries (#583). Worker-side
		// discovery rechecks via webhookforward.Options.AllowExecute.
		rt.webhook.allowForward = rt.AllowMutations
	}
	if !customSchedulerTick {
		rt.runSchedulerTick = rt.executeDefaultSchedulerTick
	}
	return rt
}

func Start(ctx context.Context, deps bootstrap.RuntimeDependencies) (bootstrap.Runtime, error) {
	rt := New(Options{
		Config:        deps.Config,
		InitialConfig: deps.InitialConfig,
		ReloadConfig:  deps.ReloadConfig,
		LoadConfigAt:  deps.LoadConfigAt,
		Logger:        deps.Logger,
	})
	if err := rt.Start(ctx); err != nil {
		return nil, err
	}

	return rt, nil
}

func (r *Runtime) Start(ctx context.Context) error {
	r.startOnce.Do(func() {
		r.startErr = r.start(ctx)
	})

	return r.startErr
}

func (r *Runtime) Stop(reason string) {
	r.shutdownOnce.Do(func() {
		if r.logger != nil {
			r.logger.Info("looperd runtime stopping", map[string]any{"reason": reason})
		}

		// Close admission and cancel work-producing contexts before draining
		// producers (ADR-0015 shutdown order). Use BeginShutdown so direct
		// Runtime.Stop matches the daemon path: scheduler, deferred recovery,
		// and in-flight webhook discovery are canceled before any waits.
		r.BeginShutdown(reason)

		r.stopConfigReloadLoop()
		r.stopDeferredReviewerRecovery()
		r.stopHumanAttentionRecoveryNotify()
		r.stopWorktreeCleanupLoop()
		r.stopSchedulerLoop()
		r.stopWebhookRuntime()

		// Re-collect non-agent containment drain failures reported while
		// producers finished after BeginShutdown (shell validation / trusted
		// review cancel paths). Agent failures were already joined above.
		if r.activeExecutions != nil {
			if err := r.activeExecutions.NonAgentDrainErr(); err != nil {
				r.mu.Lock()
				r.shutdownDrainErr = errors.Join(r.shutdownDrainErr, err)
				r.mu.Unlock()
			}
		}

		r.mu.Lock()
		r.stopped = true
		forwarder := r.webhookForwarder
		r.webhookForwarder = nil
		networkManager := r.networkManager
		r.networkManager = nil
		coordinator := r.services.Coordinator
		repositories := r.services.Repositories
		ownershipAcquired := r.ownershipAcquired
		drainErr := r.shutdownDrainErr
		r.mu.Unlock()

		if ownershipAcquired && repositories != nil {
			if err := r.appendStoppedEvent(context.Background(), repositories, reason); err != nil && r.logger != nil {
				r.logger.Warn("looperd runtime stop event failed", map[string]any{"error": err.Error()})
			}
		}

		// Independent infra (forwarder/network) still stop on drain failure;
		// they are not Supervisor domain and must not block retain-storage.
		if forwarder != nil {
			forwarder.Close()
		}
		if networkManager != nil {
			networkManager.Stop()
		}

		// #577: retain SQLite when containment drain failed. Never report
		// graceful success with undrained ownership under a closed DB.
		if drainErr != nil {
			r.mu.Lock()
			r.storageRetained = true
			r.mu.Unlock()
			close(r.shutdownCh)
			if r.logger != nil {
				r.logger.Error("looperd runtime stop retained storage after drain failure", map[string]any{
					"reason": reason,
					"error":  drainErr.Error(),
				})
			}
			return
		}

		r.mu.Lock()
		r.services = Services{}
		r.mu.Unlock()

		if coordinator != nil {
			if err := coordinator.Close(); err != nil && r.logger != nil {
				r.logger.Warn("looperd runtime close failed", map[string]any{"error": err.Error()})
			}
		}

		close(r.shutdownCh)

		if r.logger != nil {
			r.logger.Info("looperd runtime stopped", map[string]any{"reason": reason})
		}
	})
}

// BeginShutdown transitions admission to stopping without closing storage.
// Daemon stop drains HTTP ingress after this so mutations/claims stop first.
// Also cancels the scheduler context so an in-flight full tick observes
// cancellation during the HTTP drain window before Runtime.Stop closes the
// loop; work-producing lanes still recheck AllowClaim as the Authority.
// Cancels deferred reviewer recovery so a post-ready recovery goroutine cannot
// still requeue loops/queue items after admission is already stopping; the
// wait for recovery exit remains in Runtime.Stop via stopDeferredReviewerRecovery.
// Cancels webhook-forward discovery so process exit can abort in-flight
// CreateOrGetActiveByDedupe promptly (sticky MarkDegraded does not cancel
// webhook execute — accepted/202 deliveries must still complete).
//
// Shutdown order (ADR-0015 / #577): close admission → cancel producers →
// confirmed-drain handles (agents + tracked non-agent shell/trusted-review).
// Producer cancel must run before ActiveExecutionRegistry.BeginShutdown waits
// on tracked non-agent handles: validation shell.Run only enters Kill after its
// owner ctx is canceled. Waiting first would burn the full kill budget then
// force-kill instead of cancel/drain promptly.
// SQLite close happens only in Stop after drain succeeds; drain failure is
// recorded for retain-storage. Non-agent Kill/Drain failures that finish after
// this returns are re-collected in Stop via NonAgentDrainErr.
func (r *Runtime) BeginShutdown(reason string) {
	if r == nil {
		return
	}
	// Snapshot cancel targets under r.mu first, then flip stopping + invoke
	// cancels under admission.mu. Do not take r.mu while holding admission.mu
	// (other paths lock r.mu then read admission — that order would deadlock).
	cancels := r.snapshotWorkProducerCancels()
	hooks := r.snapshotBeginShutdownHooks()
	_ = r.admission.BeginShutdownThen(reason, func() {
		cancels.invokeForShutdown()
		for _, hook := range hooks {
			if hook != nil {
				hook()
			}
		}
	})
	// Close agent spawn admission and confirmed-drain live handles — agents and
	// tracked Supervisor-owned non-agents (#576/#577). Agent leases cancel via
	// registry; non-agent owners were canceled above.
	if r.activeExecutions != nil {
		if err := r.activeExecutions.BeginShutdown(reason); err != nil {
			r.mu.Lock()
			r.shutdownDrainErr = errors.Join(r.shutdownDrainErr, err)
			r.mu.Unlock()
		}
	}
}

// OnBeginShutdown registers a hook invoked during BeginShutdown after admission
// flips to stopping and work-producer cancels run, but before the registry
// waits on tracked non-agent handles. Used for Supervisor-owned non-agent
// work that is not scheduler/recovery (e.g. model catalog shared probes).
// Hooks must be safe to call more than once (idempotent cancel).
func (r *Runtime) OnBeginShutdown(hook func()) {
	if r == nil || hook == nil {
		return
	}
	r.mu.Lock()
	r.beginShutdownHooks = append(r.beginShutdownHooks, hook)
	r.mu.Unlock()
}

func (r *Runtime) snapshotBeginShutdownHooks() []func() {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.beginShutdownHooks) == 0 {
		return nil
	}
	out := make([]func(), len(r.beginShutdownHooks))
	copy(out, r.beginShutdownHooks)
	return out
}

// workProducerCancels is a lock-free snapshot of cancel targets so
// MarkDegraded/BeginShutdown can invoke them while holding admission.mu
// without re-entering r.mu (lock-order safety).
type workProducerCancels struct {
	scheduler      context.CancelFunc
	recovery       context.CancelFunc
	cleanup        context.CancelFunc
	humanAttention context.CancelFunc
	forwarder      interface{ CancelExecute() }
}

// invokeForDegrade cancels sticky-degrade producers but leaves webhook execute
// live: Forward may already have returned accepted/202 for queued discovery,
// and GitHub will not retry that delivery while the daemon stays up.
// Human-attention recovery rescan is left running on sticky degrade so an
// already-scheduled post-recovery alert can still deliver while the daemon stays up.
func (c workProducerCancels) invokeForDegrade() {
	if c.scheduler != nil {
		c.scheduler()
	}
	if c.recovery != nil {
		c.recovery()
	}
	if c.cleanup != nil {
		c.cleanup()
	}
}

// invokeForShutdown cancels all work producers including webhook discovery so
// process exit can abort in-flight CreateOrGetActiveByDedupe promptly.
// Also cancels human-attention delivery (recovery rescan + post-claim) so
// a slow notification transport cannot block process exit beyond
// stopHumanAttentionRecoveryNotify's wait budget.
func (c workProducerCancels) invokeForShutdown() {
	c.invokeForDegrade()
	if c.humanAttention != nil {
		c.humanAttention()
	}
	if c.forwarder != nil {
		c.forwarder.CancelExecute()
	}
}

func (r *Runtime) snapshotWorkProducerCancels() workProducerCancels {
	if r == nil {
		return workProducerCancels{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return workProducerCancels{
		scheduler:      r.schedulerCancel,
		recovery:       r.recoveryCancel,
		cleanup:        r.worktreeCleanupCancel,
		humanAttention: r.humanAttentionNotifyCancel,
		forwarder:      r.webhookForwarder,
	}
}

// cancelWorkProducers aborts in-flight scheduler ticks, deferred recovery,
// worktree cleanup, and (for process-exit paths) webhook discovery. Prefer
// invokeForDegrade vs invokeForShutdown at the call site: sticky degrade must
// not CancelExecute accepted webhook work.
func (r *Runtime) cancelWorkProducers() {
	r.snapshotWorkProducerCancels().invokeForShutdown()
}

// StorageRetained reports whether Stop skipped SQLite close after a drain
// failure (ADR-0015 / #577). Operators must not treat stop as graceful success.
func (r *Runtime) StorageRetained() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.storageRetained
}

// ShutdownDrainError returns the drain failure recorded during BeginShutdown,
// if any.
func (r *Runtime) ShutdownDrainError() error {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.shutdownDrainErr
}

// AdmissionState returns the authoritative live admission state.
func (r *Runtime) AdmissionState() AdmissionState {
	if r == nil || r.admission == nil {
		return AdmissionStopping
	}
	return r.admission.State()
}

// AllowMutations is the HTTP mutation readiness projection of admission.
func (r *Runtime) AllowMutations() error {
	if r == nil || r.admission == nil {
		return ErrAdmissionStopping
	}
	return r.admission.AllowMutations()
}

// AllowClaim is the scheduler work-producing projection of admission
// (full tick + durable claims).
func (r *Runtime) AllowClaim() error {
	if r == nil || r.admission == nil {
		return ErrAdmissionStopping
	}
	return r.admission.AllowClaim()
}

// AllowSpawn is the agent spawn projection of admission. Already-claimed
// operations may still spawn agents during draining; starting, stopping, and
// degraded refuse.
func (r *Runtime) AllowSpawn() error {
	if r == nil || r.admission == nil {
		return ErrAdmissionStopping
	}
	return r.admission.AllowSpawn()
}

// DrainStatus reports the daemon's current drain state and remaining in-flight
// work tracked by the Execution Supervisor.
type DrainStatus struct {
	Draining              bool            `json:"draining"`
	Drained               bool            `json:"drained"`
	Sealed                bool            `json:"sealed,omitempty"`
	PID                   int             `json:"pid,omitempty"`
	Epoch                 uint64          `json:"epoch,omitempty"`
	AdmissionState        AdmissionState  `json:"admissionState"`
	Reason                string          `json:"reason,omitempty"`
	StartedAt             *string         `json:"startedAt,omitempty"`
	ContainmentError      string          `json:"containmentError,omitempty"`
	ActiveTasks           int             `json:"activeTasks"`
	WorktreeCleanupActive bool            `json:"worktreeCleanupActive,omitempty"`
	InFlight              InFlightSummary `json:"inFlight"`
}

// SetOnDrainSealed registers a daemon-level shutdown hook invoked after
// SealDrain atomically transitions draining → stopping so a sealed daemon never
// stays stranded indefinitely if the calling CLI fails before SIGTERM/bootout.
func (r *Runtime) SetOnDrainSealed(fn func(reason string)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.onDrainSealed = fn
	r.mu.Unlock()
}

// AdmitHTTPMutation checks HTTP mutation admission and atomically increments
// httpMutationsInFlight under admission.mu only when admitted. Rejected
// requests never increment the counter, and admitted work-reducing mutations
// linearize against SealDrainForShutdownIf.
func (r *Runtime) AdmitHTTPMutation(allowDuringDrain bool) (func(), error) {
	if r == nil || r.admission == nil {
		return nil, ErrAdmissionStopping
	}
	if err := r.admission.WithAllowHTTPMutation(allowDuringDrain, func() {
		r.httpMutationsInFlight.Add(1)
	}); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			r.httpMutationsInFlight.Add(-1)
		})
	}, nil
}

// TrackInFlightMutation manually accounts for an in-flight HTTP mutation
// (primarily for unit tests). Production HTTP ingress uses AdmitHTTPMutation.
func (r *Runtime) TrackInFlightMutation() func() {
	if r == nil {
		return func() {}
	}
	r.httpMutationsInFlight.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			r.httpMutationsInFlight.Add(-1)
		})
	}
}

// AdmitModelProbe atomically checks admission and increments modelProbesInFlight
// under admission.mu so an already-admitted probe cannot race past BeginDrain or
// SealDrain before starting its subprocess.
func (r *Runtime) AdmitModelProbe() (func(), error) {
	if r == nil || r.admission == nil {
		return nil, ErrAdmissionStopping
	}
	if err := r.admission.WithAllowWork(func() {
		r.modelProbesInFlight.Add(1)
	}); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			r.modelProbesInFlight.Add(-1)
		})
	}, nil
}

// BeginDrain stops accepting new work (ready → draining) without canceling
// already-running operations or producer loop contexts. Idempotent when already
// draining.
func (r *Runtime) BeginDrain(reason string) (DrainStatus, error) {
	return r.BeginDrainForPID(reason, 0)
}

// BeginDrainForPID enters drain mode only after confirming expectedPID matches
// the current process (when expectedPID > 0), preventing a misdirected CLI from
// draining an unrelated daemon.
func (r *Runtime) BeginDrainForPID(reason string, expectedPID int) (DrainStatus, error) {
	if r == nil || r.admission == nil {
		return DrainStatus{AdmissionState: AdmissionStopping, PID: os.Getpid()}, ErrAdmissionStopping
	}
	if expectedPID > 0 && expectedPID != os.Getpid() {
		return r.DrainStatus(), fmt.Errorf("daemon PID mismatch before drain (expected pid %d, actual pid %d)", expectedPID, os.Getpid())
	}
	// Make retrying `daemon stop/restart --drain` recoverable if an earlier
	// launchctl bootout or CLI handoff failed after sealing: an idle daemon
	// already sealed by drain returns its sealed status instead of failing 503.
	if r.admission.IsSealedByDrain() {
		status := r.DrainStatus()
		if status.ContainmentError != "" {
			return status, fmt.Errorf("cannot complete drain: containment failure recorded: %s", status.ContainmentError)
		}
		if status.Sealed {
			return status, nil
		}
	}
	if err := r.admission.BeginDrainAt(strings.TrimSpace(reason), r.now().UTC()); err != nil {
		return r.DrainStatus(), err
	}

	status := r.DrainStatus()
	if r.logger != nil {
		r.logger.Info("looperd runtime draining", map[string]any{
			"reason":      status.Reason,
			"activeTasks": status.ActiveTasks,
			"drained":     status.Drained,
		})
	}
	return status, nil
}

// SealDrain conditionally transitions draining → stopping once confirmed idle
// with no recorded containment failure. Unlike BeginDrain, SealDrain never
// auto-drains from ready: it requires the daemon to already be in draining
// (and, when expectedEpoch > 0, at that exact drain generation) and verifies
// expectedPID before touching admission state so a wrong daemon is never sealed
// and a concurrent undrain is never silently overridden.
func (r *Runtime) SealDrain(reason string, expectedEpoch uint64, expectedPID int) (DrainStatus, error) {
	if r == nil || r.admission == nil {
		return DrainStatus{AdmissionState: AdmissionStopping, PID: os.Getpid()}, ErrAdmissionStopping
	}
	if expectedPID > 0 && expectedPID != os.Getpid() {
		return r.DrainStatus(), fmt.Errorf("daemon PID mismatch before seal (expected pid %d, actual pid %d)", expectedPID, os.Getpid())
	}

	status, epochBefore, stable := r.drainStatusSnapshot()
	if status.ContainmentError != "" {
		return status, fmt.Errorf("cannot complete drain: containment failure recorded: %s", status.ContainmentError)
	}
	if !status.Draining {
		return status, fmt.Errorf("%w: cannot seal drain from %s", ErrAdmissionIllegalMove, status.AdmissionState)
	}
	if expectedEpoch > 0 && epochBefore != expectedEpoch {
		return status, fmt.Errorf("%w: drain generation changed (expected %d, current %d)", ErrAdmissionIllegalMove, expectedEpoch, epochBefore)
	}
	if !stable || !status.Drained {
		return status, nil
	}

	sealReason := strings.TrimSpace(reason)
	if sealReason == "" {
		sealReason = status.Reason
	}
	sealed, err := r.admission.SealDrainForShutdownIf(epochBefore, sealReason, func() bool {
		return r.httpMutationsInFlight.Load() == 0 && r.modelProbesInFlight.Load() == 0
	})
	if err != nil {
		return r.DrainStatus(), err
	}
	if !sealed {
		return r.DrainStatus(), nil
	}

	status.AdmissionState = AdmissionStopping
	status.Draining = false
	status.Drained = true
	status.Sealed = true
	status.Epoch = epochBefore + 1
	if r.logger != nil {
		r.logger.Info("looperd runtime drain sealed for shutdown", map[string]any{
			"reason": sealReason,
			"pid":    status.PID,
		})
	}
	r.mu.RLock()
	onSealed := r.onDrainSealed
	r.mu.RUnlock()
	if onSealed != nil {
		onSealed(sealReason)
	}
	return status, nil
}

// ResumeFromDrain reopens admission (draining → ready), replays any startup
// recovery passes that were deferred while draining, and wakes the scheduler
// so queued work resumes immediately. Idempotent when already ready.
func (r *Runtime) ResumeFromDrain(reason string) (DrainStatus, error) {
	if r == nil || r.admission == nil {
		return DrainStatus{AdmissionState: AdmissionStopping, PID: os.Getpid()}, ErrAdmissionStopping
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "operator undrain requested"
	}
	if err := r.admission.ResumeFromDrain(reason); err != nil {
		return r.DrainStatus(), err
	}

	r.mu.Lock()
	runDeferredRecovery := r.deferredRecoveryPending
	r.deferredRecoveryPending = false
	gateway := r.githubGateway
	runHumanAttentionRecovery := r.humanAttentionRecoveryPending
	r.humanAttentionRecoveryPending = false
	repos := r.services.Repositories
	r.mu.Unlock()

	if runDeferredRecovery && gateway != nil {
		r.startDeferredReviewerRecovery(gateway)
	}
	if runHumanAttentionRecovery && repos != nil {
		r.scheduleHumanAttentionRecoveryNotify(repos)
	}

	r.TriggerSchedulerTick()
	status := r.DrainStatus()
	if r.logger != nil {
		r.logger.Info("looperd runtime resumed from drain", map[string]any{
			"reason": reason,
		})
	}
	return status, nil
}

// DrainStatus returns the current drain status and in-flight work counts.
func (r *Runtime) DrainStatus() DrainStatus {
	status, _, _ := r.drainStatusSnapshot()
	return status
}

func (r *Runtime) drainStatusSnapshot() (DrainStatus, uint64, bool) {
	if r == nil || r.admission == nil {
		return DrainStatus{AdmissionState: AdmissionStopping, PID: os.Getpid()}, 0, false
	}
	for attempt := 0; attempt < 2; attempt++ {
		state, reason, startedAt, epochBefore := r.admission.DrainSnapshot()
		inFlight := r.activeExecutions.InFlightSummary()
		inFlight.SchedulerPasses = int(r.schedulerPassInFlight.Load())
		inFlight.HTTPMutations = int(r.httpMutationsInFlight.Load())
		inFlight.ModelProbes = int(r.modelProbesInFlight.Load())
		inFlight.DeferredRecovery = int(r.deferredRecoveryInFlight.Load())
		inFlight.HumanAttention = int(r.humanAttentionInFlight.Load())

		r.mu.RLock()
		cleanupActive := r.worktreeCleanupRunning
		forwarder := r.webhookForwarder
		r.mu.RUnlock()

		if forwarder != nil {
			stats := forwarder.Stats()
			inFlight.WebhookPending = stats.InFlight + stats.Queued
		}

		containmentErr := r.activeExecutions.NonAgentDrainErr()
		stateAfter, _, _, epochAfter := r.admission.DrainSnapshot()
		stable := state == stateAfter && epochBefore == epochAfter
		if !stable && attempt == 0 {
			continue
		}

		draining := state == AdmissionDraining
		sealed := state == AdmissionStopping && r.admission.IsSealedByDrain() && stable && inFlight.IsIdle() && !cleanupActive && containmentErr == nil
		status := DrainStatus{
			Draining:              draining,
			Drained:               (draining && stable && inFlight.IsIdle() && !cleanupActive && containmentErr == nil) || sealed,
			Sealed:                sealed,
			PID:                   os.Getpid(),
			Epoch:                 epochBefore,
			AdmissionState:        state,
			ActiveTasks:           inFlight.ActiveTasks(),
			WorktreeCleanupActive: cleanupActive,
			InFlight:              inFlight,
		}
		if containmentErr != nil {
			status.ContainmentError = containmentErr.Error()
		}
		if draining {
			status.Reason = reason
			if startedAt != nil {
				formatted := formatJavaScriptISOString(startedAt.UTC())
				status.StartedAt = &formatted
			}
		}
		return status, epochBefore, stable
	}
	return DrainStatus{AdmissionState: r.AdmissionState(), PID: os.Getpid()}, 0, false
}

// WithAllowClaim runs fn only while claim admission is open, holding the
// admission mutex for the full duration of fn so MarkDegraded/BeginShutdown
// cannot interleave with the critical section (webhook accept + enqueue).
func (r *Runtime) WithAllowClaim(fn func()) error {
	if r == nil || r.admission == nil {
		return ErrAdmissionStopping
	}
	return r.admission.WithAllowWork(fn)
}

// MarkDegraded sticks admission until process restart and cancels work-producing
// contexts (scheduler, recovery, cleanup) so new discovery/claims/cleanup that
// already passed AllowClaim cannot complete after the transition. Unlike
// BeginShutdown, this does not drain active agent handles and does not
// CancelExecute webhook workers: Forward may already have returned accepted/202
// for in-memory queue entries, and sticky degrade leaves the daemon up with no
// GitHub retry. New webhook accepts are still refused via AllowExecute /
// AllowExecuteWhile. There is no clear-and-resume path: canceled producer
// contexts are not recreated; operators must restart looperd.
func (r *Runtime) MarkDegraded(reason string) error {
	if r == nil || r.admission == nil {
		return ErrAdmissionStopping
	}
	// Snapshot cancel targets under r.mu, then hold admission.mu across the
	// degraded transition + cancel invoke so there is no window where admission
	// is already closed but cleanup/scheduler contexts are still live. A
	// point-in-time AllowClaim winner must either start remove while still
	// ready, or observe cancel after close — never start git worktree remove
	// after close with a live context. Webhook execCtx stays live so accepted
	// deliveries can still finish CreateOrGetActiveByDedupe.
	cancels := r.snapshotWorkProducerCancels()
	return r.admission.TransitionThen(AdmissionDegraded, reason, cancels.invokeForDegrade)
}

func (r *Runtime) WaitForShutdown() {
	<-r.shutdownCh
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (r *Runtime) Services() Services {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.services
}

// Config returns the current runtime configuration with Projects materialized
// from the authoritative Project Catalog.
func (r *Runtime) Config() config.Config {
	if r.projectCatalog != nil {
		return r.projectCatalog.Snapshot()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.config
}

func (r *Runtime) StartedAt() (time.Time, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.startedAt == nil {
		return time.Time{}, false
	}

	return *r.startedAt, true
}

func (r *Runtime) WebhookForwarder() WebhookForwarder {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.webhookForwarder
}

func (r *Runtime) NetworkStatus() networkclient.Status {
	r.mu.RLock()
	manager := r.networkManager
	r.mu.RUnlock()
	if manager == nil {
		return networkclient.Status{}
	}
	return manager.Status()
}

func runtimeHomeDirOrEmpty() string {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return homeDir
}

func (r *Runtime) RecoverySummary() RecoverySummary {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.recovery
}

func (r *Runtime) WebhookStatus() WebhookStatus {
	r.mu.RLock()
	webhook := r.webhook
	forwarder := r.webhookForwarder
	r.mu.RUnlock()
	if webhook == nil {
		return WebhookStatus{}
	}
	status := webhook.Status()
	if forwarder == nil {
		return status
	}
	stats := forwarder.Stats()
	status.Queue.Pending = stats.Queued
	status.Queue.Capacity = stats.QueueCapacity
	status.Queue.ActiveWorkers = stats.InFlight
	status.Counters.DeliveriesReceived = int(stats.DeliveriesReceived)
	status.Counters.Coalesced = int(stats.QueueCoalesced)
	status.Counters.Dropped = int(stats.DeliveriesDeduped + stats.DeliveriesIgnored + stats.QueueRejected)
	status.Counters.Queued = int(stats.QueueEnqueued)
	status.Counters.Processed = int(stats.ExecutionsSucceeded)
	status.Counters.Failed = int(stats.ExecutionsFailed)
	status.RecentOutcomes = webhookRecentOutcomesFromStats(stats.RecentOutcomes)
	return status
}

func (r *Runtime) RecordWebhookDelivery(eventType, deliveryID string) {
	r.mu.RLock()
	webhook := r.webhook
	r.mu.RUnlock()
	if webhook != nil {
		webhook.RecordDelivery(eventType, deliveryID)
		r.TriggerSchedulerTick()
	}
}

func webhookRecentOutcomesFromStats(outcomes []webhookforward.Outcome) []WebhookRecentOutcome {
	if len(outcomes) == 0 {
		return []WebhookRecentOutcome{}
	}
	recent := make([]WebhookRecentOutcome, 0, len(outcomes))
	for _, outcome := range outcomes {
		recent = append(recent, WebhookRecentOutcome{
			At:      outcome.At,
			Outcome: outcome.Status,
			Message: formatWebhookOutcomeMessage(outcome),
		})
	}
	return recent
}

func formatWebhookOutcomeMessage(outcome webhookforward.Outcome) string {
	parts := make([]string, 0, 4)
	if repo := strings.TrimSpace(outcome.Repo); repo != "" {
		parts = append(parts, repo)
	}
	if objectType := strings.TrimSpace(outcome.ObjectType); objectType != "" && outcome.Number > 0 {
		parts = append(parts, fmt.Sprintf("%s #%d", objectType, outcome.Number))
	}
	if eventType := strings.TrimSpace(outcome.EventType); eventType != "" {
		parts = append(parts, eventType)
	}
	message := strings.Join(parts, " · ")
	if err := strings.TrimSpace(outcome.Error); err != "" {
		if message == "" {
			return err
		}
		return message + ": " + err
	}
	return message
}

func (r *Runtime) ReconcileWebhookForwarders() {
	r.mu.RLock()
	webhook := r.webhook
	repositories := r.services.Repositories
	r.mu.RUnlock()
	if webhook != nil {
		if err := webhook.Reconcile(repositories); err != nil && r.logger != nil {
			r.logger.Warn("webhook.reconcile_failed", map[string]any{"error": err.Error()})
		}
	}
}

func (r *Runtime) scheduleWebhookForwarderReconcile() {
	r.mu.RLock()
	webhook := r.webhook
	repositories := r.services.Repositories
	r.mu.RUnlock()
	if webhook != nil {
		webhook.ScheduleReconcile(repositories)
	}
}

func (r *Runtime) RefreshWebhookForwarders() error {
	r.ReconcileWebhookForwarders()
	return nil
}

func (r *Runtime) stopWebhookRuntime() {
	r.mu.RLock()
	webhook := r.webhook
	lock := r.webhookDaemonLock
	r.mu.RUnlock()
	if webhook != nil {
		webhook.Stop()
	}
	if lock != nil {
		_ = lock.Release()
		r.mu.Lock()
		if r.webhookDaemonLock == lock {
			r.webhookDaemonLock = nil
		}
		r.mu.Unlock()
	}
}

func (r *Runtime) start(ctx context.Context) error {
	r.mu.RLock()
	if r.stopped {
		r.mu.RUnlock()
		return fmt.Errorf("runtime already stopped")
	}
	r.mu.RUnlock()

	backupDir := ""
	if r.config.Storage.BackupDir != nil {
		backupDir = *r.config.Storage.BackupDir
	}

	var lock *daemonLock
	var err error
	if r.config.Webhook.Enabled {
		lockPath := webhookForwarderLockPath(r.config.Storage.DBPath)
		lock, err = acquireDaemonLock(lockPath, r.webhook.daemonID, r.now())
		if err != nil {
			if r.logger != nil {
				holder, _ := os.ReadFile(lockPath)
				r.logger.Warn("webhook.daemon.lock_failed", map[string]any{"path": lockPath, "existing_holder": strings.TrimSpace(string(holder)), "error": err.Error()})
			}
			return err
		}
		if r.logger != nil {
			r.logger.Info("webhook.daemon.lock_acquired", map[string]any{"path": lockPath})
		}
	}

	coordinator, err := r.openSQLiteCoordinator(ctx, r.config.Storage.DBPath, storage.SQLiteCoordinatorOptions{
		BackupDir: backupDir,
		Now:       r.now,
	})
	if err != nil {
		if lock != nil {
			_ = lock.Release()
		}
		return err
	}

	started := false
	defer func() {
		if !started {
			if lock != nil {
				_ = lock.Release()
			}
			r.mu.Lock()
			forwarder := r.webhookForwarder
			r.webhookForwarder = nil
			r.mu.Unlock()
			if forwarder != nil {
				forwarder.Close()
			}
			_ = coordinator.Close()
		}
	}()

	if r.config.Package.AutoMigrateOnStartup {
		_, err = coordinator.MigrationRunner().RunPending(ctx, storage.RunPendingOptions{
			RequireBackup: r.config.Package.RequireBackupBeforeMigrate,
		})
		if err != nil {
			return err
		}
	}

	repositories := storage.NewRepositories(coordinator.DB())
	gitGateway := gitinfra.New(gitinfra.Options{GitPath: derefString(r.config.Tools.GitPath), Repos: repositories, Now: r.now})
	var githubGateway *githubinfra.Gateway
	if strings.TrimSpace(derefString(r.config.Tools.GHPath)) != "" || runtimeConfigHasGitHubProjects(r.config) {
		githubGateway = githubinfra.New(githubinfra.Options{GHPath: derefString(r.config.Tools.GHPath), Now: r.now, DiscoveryCacheTTL: time.Duration(r.config.Scheduler.DiscoveryCacheTTLSeconds) * time.Second})
	}
	projectService := &projects.Service{
		DB:             coordinator.DB(),
		Repos:          repositories,
		Logger:         r.logger,
		Config:         r.config,
		ConfigSource:   r.projectCatalog,
		ConfigBoundary: &r.configBoundary,
		Now:            r.now,
		DetectRepo: func(ctx context.Context, repoPath string) (projects.DetectedRepo, error) {
			return detectProjectRepo(ctx, gitGateway, r.projectCatalog.Snapshot(), repoPath)
		},
		GetRepositorySettings: func(ctx context.Context, input githubinfra.RepositorySettingsInput) (githubinfra.RepositorySettings, error) {
			bound, err := bindProjectHostingOperation(ctx, r.projectCatalog.Snapshot(), "", input.Repo, "", "worker")
			if err != nil {
				return githubinfra.RepositorySettings{}, err
			}
			ctx = bound
			if githubGateway == nil {
				return githubinfra.RepositorySettings{}, fmt.Errorf("github gateway is not configured")
			}
			return githubGateway.GetRepositorySettings(ctx, input)
		},
		GetBranchProtection: func(ctx context.Context, input githubinfra.BranchProtectionInput) (githubinfra.BranchProtection, error) {
			bound, err := bindProjectHostingOperation(ctx, r.projectCatalog.Snapshot(), "", input.Repo, "", "worker")
			if err != nil {
				return githubinfra.BranchProtection{}, err
			}
			ctx = bound
			if githubGateway == nil {
				return githubinfra.BranchProtection{}, fmt.Errorf("github gateway is not configured")
			}
			return githubGateway.GetBranchProtection(ctx, input)
		},
		ListWorktrees: func(ctx context.Context, repoPath string) ([]projects.WorktreeListEntry, error) {
			worktrees, err := gitGateway.ListWorktrees(ctx, repoPath)
			if err != nil {
				return nil, err
			}
			items := make([]projects.WorktreeListEntry, 0, len(worktrees))
			for _, worktree := range worktrees {
				items = append(items, projects.WorktreeListEntry{Path: worktree.Path, Branch: worktree.Branch, HeadSHA: worktree.HeadSHA, Bare: worktree.Bare})
			}
			return items, nil
		},
		ListOpenPullRequests: func(ctx context.Context, input projects.ListOpenPullRequestsInput) ([]projects.PullRequestSummary, error) {
			bound, err := bindProjectHostingOperation(ctx, r.projectCatalog.Snapshot(), "", input.Repo, input.CWD, "worker")
			if err != nil {
				return nil, err
			}
			ctx = bound
			if githubGateway == nil {
				return nil, fmt.Errorf("github gateway is not configured")
			}
			pullRequests, err := githubGateway.ListOpenPullRequests(ctx, githubinfra.ListOpenPullRequestsInput{Repo: input.Repo, CWD: input.CWD, Limit: input.Limit, Timeout: input.Timeout})
			if err != nil {
				return nil, err
			}
			items := make([]projects.PullRequestSummary, 0, len(pullRequests))
			for _, pullRequest := range pullRequests {
				items = append(items, projects.PullRequestSummary{Number: pullRequest.Number, State: pullRequest.State, IsDraft: pullRequest.IsDraft})
			}
			return items, nil
		},
		CapturePullRequestSnapshot: func(ctx context.Context, input projects.CapturePullRequestSnapshotInput) (storage.PullRequestSnapshotRecord, error) {
			bound, err := bindProjectHostingOperation(ctx, r.projectCatalog.Snapshot(), input.ProjectID, input.Repo, input.CWD, "reviewer")
			if err != nil {
				return storage.PullRequestSnapshotRecord{}, err
			}
			ctx = bound
			if githubGateway == nil {
				return storage.PullRequestSnapshotRecord{}, fmt.Errorf("github gateway is not configured")
			}
			return githubGateway.CapturePullRequestSnapshot(ctx, githubinfra.CapturePullRequestSnapshotInput{ProjectID: input.ProjectID, Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.CWD, CapturedAt: input.CapturedAt})
		},
		AsyncSnapshotQueueEnabled: func() bool {
			return asyncSnapshotQueueEnabled(r.customSchedulerTick, r.Config())
		},
		PublishProjects: func(projects []config.ProjectRefConfig) {
			r.publishProjectsSnapshot(projects)
		},
		AfterPublishProjects: r.afterProjectsPublished,
	}
	loopService := &loops.Service{DB: coordinator.DB(), Repos: repositories, Now: r.now}
	runService := &runs.Service{DB: coordinator.DB(), Repos: repositories, Loops: loopService, Now: r.now}
	startedAt := r.now().UTC()
	if err := r.syncConfiguredProjects(ctx, projectService, r.config, startedAt); err != nil {
		return err
	}
	// Project import is already committed. Materialize that durable state even
	// when the startup request is canceled; CompleteStartup still observes ctx.
	if err := r.reloadProjectCatalog(context.Background(), repositories); err != nil {
		return err
	}
	r.config = r.projectCatalog.Snapshot()
	if strings.TrimSpace(derefString(r.config.Tools.GHPath)) != "" || runtimeConfigHasGitHubProjects(r.config) {
		if githubGateway == nil {
			githubGateway = githubinfra.New(githubinfra.Options{GHPath: derefString(r.config.Tools.GHPath), Now: r.now, DiscoveryCacheTTL: time.Duration(r.config.Scheduler.DiscoveryCacheTTLSeconds) * time.Second})
		}
	} else {
		githubGateway = nil
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return fmt.Errorf("runtime already stopped")
	}
	r.startedAt = &startedAt
	r.services = Services{
		Coordinator:      coordinator,
		Repositories:     repositories,
		Projects:         projectService,
		Loops:            loopService,
		Runs:             runService,
		ActiveExecutions: r.activeExecutions,
	}
	schedulerDisabled := false
	if !r.customSchedulerTick {
		handlers := buildCatalogSchedulerHandlers(r.projectCatalog, &r.configBoundary, r.configPath, r.logger, coordinator, repositories, gitGateway, githubGateway, r.activeExecutions, func() schedulerAsyncRunner {
			r.mu.RLock()
			defer r.mu.RUnlock()
			return r.schedulerTasks
		}, r.TriggerSchedulerClaim, r.now, r.reconcileLiveStaleRunningRuns, r.AllowClaim, r.WithAllowClaim, r.notifyHumanAttentionPostClaim)
		r.defaultSchedulerTick = handlers.tick
		r.defaultSchedulerClaim = handlers.claim
		r.webhookForwarder = handlers.webhook
		schedulerDisabled = !defaultSchedulerAgentsConfigured(r.config)
	}
	r.githubGateway = githubGateway
	r.networkManager = networkclient.NewManager(filepath.Join(runtimeHomeDirOrEmpty(), ".looper", "network.json"), r.config, repositories, githubGateway)
	r.webhookDaemonLock = lock
	r.schedulerDisabled = schedulerDisabled
	r.mu.Unlock()

	if r.deferRecovery {
		if r.networkManager != nil {
			_ = r.networkManager.Start(context.Background())
		}
		started = true
		return nil
	}

	if err := r.CompleteStartup(ctx); err != nil {
		return err
	}
	started = true
	return nil
}

func (r *Runtime) CompleteStartup(ctx context.Context) error {
	r.startupReadyOnce.Do(func() {
		r.mu.RLock()
		if r.stopped {
			r.mu.RUnlock()
			r.startupReadyErr = fmt.Errorf("runtime already stopped")
			return
		}
		startedAt := r.startedAt
		repositories := r.services.Repositories
		githubGateway := r.githubGateway
		schedulerDisabled := r.schedulerDisabled
		r.mu.RUnlock()

		if startedAt == nil {
			r.startupReadyErr = fmt.Errorf("runtime has not been started")
			return
		}
		if repositories == nil {
			r.startupReadyErr = fmt.Errorf("runtime repositories are not configured")
			return
		}
		if err := r.validateCoordinatorDependencyGates(ctx, repositories, githubGateway); err != nil {
			r.startupReadyErr = err
			return
		}
		recoverySummary, err := r.runRecoveryPipeline(ctx, repositories, githubGateway, *startedAt)
		if err != nil {
			r.startupReadyErr = err
			return
		}
		if err := r.appendStartedEvent(context.Background(), *startedAt, recoverySummary); err != nil {
			r.startupReadyErr = err
			return
		}

		r.mu.Lock()
		r.recovery = recoverySummary
		r.ownershipAcquired = true
		r.mu.Unlock()
		if r.networkManager != nil {
			if err := r.networkManager.Start(ctx); err != nil {
				r.startupReadyErr = err
				return
			}
		}

		if r.webhook != nil {
			if err := r.webhook.Start(repositories); err != nil {
				r.startupReadyErr = err
				return
			}
		}
		if schedulerDisabled && r.logger != nil {
			r.logger.Warn("looperd scheduler waiting for agent configuration", map[string]any{"reason": "no coding role agent is configured"})
		}
		// The scheduler's handlers snapshot the current config for each operation.
		// Keep the loop alive even without an initial vendor so configuring one can
		// take effect without restarting looperd.
		r.startSchedulerLoop()
		if r.config.Daemon.WorktreeCleanup.Enabled {
			r.startWorktreeCleanupLoop()
		}
		r.startConfigReloadLoop()

		// Open admission only after recovery and producer loops are assembled.
		// HTTP mutations and scheduler claims are projections of this state.
		if err := r.admission.MarkReady("complete startup"); err != nil {
			r.startupReadyErr = err
			return
		}
		// Deferred reviewer recovery requeues failed loops without the scheduler
		// claim path; start it only after admission is ready, and only while
		// admission remains ready (startDeferredReviewerRecovery rechecks under
		// the shutdown race where BeginShutdown may have already missed a nil
		// recoveryCancel between MarkReady and registration).
		r.startDeferredReviewerRecovery(githubGateway)
		// Rescan durable human-attention parks only after startup is committed
		// (admission ready). Launching earlier races Start's failure cleanup,
		// which closes SQLite while this goroutine still queries/persists or
		// waits on a notification transport. Delivery stays async so notification
		// dispatch cannot delay MarkReady / admission.
		r.scheduleHumanAttentionRecoveryNotify(repositories)
		// startSchedulerLoop already fired an immediate full tick while admission
		// was still starting (gate no-op). Wake full + claim pumps now that
		// admission is ready so discovery/HITL do not wait a full poll interval.
		r.TriggerSchedulerTick()

		if r.logger != nil {
			catalog := r.Config()
			r.logger.Info("looperd runtime assembled", map[string]any{
				"dbPath":                 r.config.Storage.DBPath,
				"projectCount":           len(catalog.Projects),
				"autoMigrate":            r.config.Package.AutoMigrateOnStartup,
				"backupRequired":         r.config.Package.RequireBackupBeforeMigrate,
				"recoverySummary":        recoverySummary,
				"schedulerDefaultActive": !r.customSchedulerTick && !schedulerDisabled,
				"admissionState":         string(r.admission.State()),
			})
		}
	})

	return r.startupReadyErr
}

func (r *Runtime) validateCoordinatorDependencyGates(ctx context.Context, repositories *storage.Repositories, githubGateway *githubinfra.Gateway) error {
	if repositories == nil || repositories.Projects == nil || githubGateway == nil {
		return nil
	}
	projectsList, err := repositories.Projects.List(ctx)
	if err != nil {
		return err
	}
	catalog := r.Config()
	botProbeCtx, cancelBotProbes := context.WithTimeout(ctx, 3*time.Second)
	defer cancelBotProbes()
	for _, project := range projectsList {
		if project.Archived {
			continue
		}
		roleCfg := config.ProjectRoleConfigs(catalog, project.ID).Coordinator
		if !roleCfg.Enabled || !roleCfg.Dependencies.Enabled {
			continue
		}
		repo := strings.TrimSpace(runtimeProjectRepo(project.MetadataJSON))
		if repo == "" {
			return fmt.Errorf("coordinator dependency gate enabled but repository metadata unavailable for project %s", project.ID)
		}
		probeCtx := ctx
		if _, selected, resolveErr := config.ResolveHostingIdentity(catalog, project.ID, "coordinator"); resolveErr != nil {
			return resolveErr
		} else if selected {
			probeCtx = botProbeCtx
		}
		bound, err := hostingidentity.Bind(probeCtx, catalog, project.ID, "coordinator")
		if err != nil {
			return err
		}
		issueNumber, err := r.firstDependencyProbeIssue(bound, githubGateway, repo, project.RepoPath)
		if err != nil {
			if session, selected := hostingidentity.FromContext(bound); selected {
				if r.logger != nil {
					r.logger.Warn("coordinator hosting identity probe failed", map[string]any{"identity": session.Name(), "projectId": project.ID, "error": err.Error()})
				}
				continue
			}
			return err
		}
		if issueNumber == 0 {
			continue
		}
		if err := r.probeDependencyAPI(bound, githubGateway, repo, project.RepoPath, issueNumber, roleCfg.Dependencies); err != nil {
			if session, selected := hostingidentity.FromContext(bound); selected {
				if r.logger != nil {
					r.logger.Warn("coordinator hosting identity capability probe failed", map[string]any{"identity": session.Name(), "projectId": project.ID, "error": err.Error()})
				}
				continue
			}
			return err
		}
	}
	return nil
}

func (r *Runtime) firstDependencyProbeIssue(ctx context.Context, githubGateway *githubinfra.Gateway, repo, cwd string) (int64, error) {
	return githubGateway.FindAnyIssueNumber(ctx, repo, cwd)
}

func (r *Runtime) probeDependencyAPI(ctx context.Context, githubGateway *githubinfra.Gateway, repo, cwd string, issueNumber int64, depsCfg config.CoordinatorDependenciesConfig) error {
	var lastErr error
	for attempt := 0; attempt < runtimeMaxDependencyAttempts(depsCfg.APIRetryAttempts); attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, runtimeDependencyTimeout(depsCfg.APITimeoutSeconds))
		_, err := githubGateway.ListIssueBlockedBy(callCtx, githubinfra.ListIssueBlockedByInput{Repo: repo, IssueNumber: issueNumber, CWD: cwd})
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if githubinfra.IsNotFoundError(err) {
			return fmt.Errorf("coordinator dependency gate enabled but dependencies API unavailable on %s; disable roles.coordinator.dependencies.enabled or upgrade GHES", repo)
		}
		if !runtimeShouldRetryDependencyError(err) {
			return err
		}
	}
	return lastErr
}

func runtimeProjectRepo(metadataJSON *string) string {
	if metadataJSON == nil || strings.TrimSpace(*metadataJSON) == "" {
		return ""
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(*metadataJSON), &metadata); err != nil {
		return ""
	}
	value, _ := metadata["repo"].(string)
	return strings.TrimSpace(value)
}

// defaultSchedulerAgentsConfigured reports whether the default scheduler has at
// least one coding-role agent vendor (global or role/profile). This is the same
// gate as buildDefaultSchedulerHandlersWithOptions.
func defaultSchedulerAgentsConfigured(cfg config.Config) bool {
	return config.AnyCodingRoleAgentConfigured(cfg)
}

// asyncSnapshotQueueEnabled reports whether project import can enqueue async PR
// snapshots for the scheduler to process. Role-only agent installs count as
// scheduler-enabled so import does not fall back to full synchronous capture.
func asyncSnapshotQueueEnabled(customSchedulerTick bool, cfg config.Config) bool {
	return customSchedulerTick || defaultSchedulerAgentsConfigured(cfg)
}

func runtimeConfigHasGitHubProjects(cfg config.Config) bool {
	for _, project := range cfg.Projects {
		switch config.ResolvedProjectProviderKind(cfg, project) {
		case config.ProviderKindGitHub:
			return true
		case config.ProviderKindPlane:
			// Plane is a task-source only: its pull requests live on the
			// project's GitHub code repo, so the GitHub gateway is required.
			return true
		}
	}
	return len(cfg.Projects) == 0
}

func runtimeProjectProviderKind(cfg config.Config, projectID string) config.ProviderKind {
	project, ok := runtimeProjectBinding(cfg, projectID)
	if ok {
		return config.ResolvedProjectProviderKind(cfg, project)
	}
	return config.ProviderKindGitHub
}

func runtimeProjectBinding(cfg config.Config, projectID string) (config.ProjectRefConfig, bool) {
	for _, project := range cfg.Projects {
		if project.ID == projectID {
			return project, true
		}
	}
	return config.ProjectRefConfig{}, false
}

func detectProjectRepo(ctx context.Context, gitGateway *gitinfra.Gateway, cfg config.Config, repoPath string) (projects.DetectedRepo, error) {
	if gitGateway == nil {
		return projects.DetectedRepo{}, fmt.Errorf("git gateway is not configured")
	}
	remote, err := gitGateway.DetectOriginRemote(ctx, repoPath)
	if err != nil {
		return projects.DetectedRepo{}, err
	}
	if strings.TrimSpace(remote.Repo) == "" {
		return projects.DetectedRepo{}, nil
	}
	if provider, ok := config.MatchForgejoProviderByRemoteHost(cfg, remote.Host); ok {
		return projects.DetectedRepo{Repo: remote.Repo, Provider: provider.ID}, nil
	}
	if remote.Host == "github.com" || strings.HasSuffix(remote.Host, ".github.com") {
		return projects.DetectedRepo{Repo: remote.Repo}, nil
	}
	return projects.DetectedRepo{}, nil
}

func (r *Runtime) reloadProjectCatalog(ctx context.Context, repos *storage.Repositories) error {
	if r.projectCatalog == nil || repos == nil || repos.Projects == nil {
		return fmt.Errorf("project catalog dependencies are not configured")
	}
	records, err := repos.Projects.List(ctx)
	if err != nil {
		return fmt.Errorf("list projects for runtime catalog: %w", err)
	}
	global := r.projectCatalog.Snapshot()
	materialized, err := projects.MaterializeCatalog(global, records)
	if err != nil {
		return fmt.Errorf("materialize runtime project catalog: %w", err)
	}
	r.publishProjects(materialized)
	return nil
}

func (r *Runtime) publishProjects(materialized []config.ProjectRefConfig) {
	r.publishProjectsSnapshot(materialized)
	r.afterProjectsPublished()
}

// publishProjectsSnapshot is the atomic in-memory half of project
// publication. Project mutations call it while holding configBoundary so a
// concurrent config reload cannot validate or publish a mixed catalog.
func (r *Runtime) publishProjectsSnapshot(materialized []config.ProjectRefConfig) {
	if r == nil || r.projectCatalog == nil {
		return
	}
	r.projectCatalog.Publish(materialized)
	r.publishCatalogConsumers(r.projectCatalog.Snapshot())
}

// publishCatalogConsumers keeps long-lived consumers on the same coherent
// globals-plus-projects snapshot used for new scheduler claims.
func (r *Runtime) publishCatalogConsumers(next config.Config) {
	r.mu.RLock()
	webhook := r.webhook
	networkManager := r.networkManager
	r.mu.RUnlock()
	if webhook != nil {
		webhook.updateConfig(next)
	}
	if networkManager != nil {
		networkManager.UpdateConfig(next)
	}
}

// afterProjectsPublished deliberately runs outside configBoundary. Webhook
// reconciliation can invoke gh and other external operations; those must not
// block config publication or new claim snapshots.
func (r *Runtime) afterProjectsPublished() {
	if r == nil {
		return
	}
	r.mu.RLock()
	started := r.startedAt != nil
	r.mu.RUnlock()
	if started {
		r.TriggerSchedulerTick()
		r.TriggerSchedulerClaim()
		r.scheduleWebhookForwarderReconcile()
	}
}

func runtimeDependencyTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		return 10 * time.Second
	}
	return time.Duration(seconds) * time.Second
}

func runtimeMaxDependencyAttempts(attempts int) int {
	if attempts <= 0 {
		return 1
	}
	return attempts
}

func runtimeShouldRetryDependencyError(err error) bool {
	if githubinfra.IsTransientError(err) {
		return true
	}
	message := strings.ToLower(githubinfra.ErrorMessage(err))
	return strings.Contains(message, "timed out") || strings.Contains(message, "context deadline exceeded")
}

func (r *Runtime) startSchedulerLoop() {
	pollInterval := schedulerFullPollInterval(r.config)
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	wakeCh := make(chan struct{}, 1)
	claimWakeCh := make(chan struct{}, 1)
	schedulerCtx, schedulerCancel := context.WithCancel(context.Background())
	taskTracker := &schedulerTaskTracker{}

	r.mu.Lock()
	r.schedulerStop = stopCh
	r.schedulerDone = doneCh
	r.schedulerWake = wakeCh
	r.schedulerClaimWake = claimWakeCh
	r.schedulerCancel = schedulerCancel
	r.schedulerTasks = taskTracker
	r.mu.Unlock()

	if len(r.config.Identities) > 0 {
		probeConfig := r.Config()
		taskTracker.Go(func() { r.probeHostingIdentities(schedulerCtx, probeConfig) })
	}

	if r.defaultSchedulerClaim != nil {
		taskTracker.Go(func() {
			r.runSchedulerClaimLoop(schedulerCtx, stopCh, claimWakeCh)
		})
	}

	go func() {
		defer close(doneCh)
		defer taskTracker.Wait()

		r.executeSchedulerTick(schedulerCtx)
		if pollInterval <= 0 {
			for {
				select {
				case <-stopCh:
					return
				case <-wakeCh:
					r.executeSchedulerTick(schedulerCtx)
				}
			}
		}

		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()

		for {
			select {
			case <-stopCh:
				return
			case <-wakeCh:
				r.executeSchedulerTick(schedulerCtx)
			case <-ticker.C:
				r.executeSchedulerTick(schedulerCtx)
			}
		}
	}()
}

func schedulerFullPollInterval(cfg config.Config) time.Duration {
	if cfg.Webhook.Enabled {
		return time.Duration(cfg.Webhook.FallbackPollIntervalSeconds) * time.Second
	}
	return time.Duration(cfg.Scheduler.PollIntervalSeconds) * time.Second
}

func (r *Runtime) stopSchedulerLoop() {
	r.mu.Lock()
	stopCh := r.schedulerStop
	doneCh := r.schedulerDone
	cancel := r.schedulerCancel
	taskTracker := r.schedulerTasks
	r.schedulerStop = nil
	r.schedulerDone = nil
	r.schedulerWake = nil
	r.schedulerClaimWake = nil
	r.schedulerCancel = nil
	r.mu.Unlock()

	if stopCh == nil || doneCh == nil {
		if cancel != nil {
			cancel()
		}
		return
	}

	if cancel != nil {
		cancel()
	}
	close(stopCh)
	timer := time.NewTimer(r.shutdownTimeout)
	defer timer.Stop()
	select {
	case <-doneCh:
	case <-timer.C:
		if r.logger != nil {
			r.logger.Warn("looperd stop timed out waiting for scheduler loop", map[string]any{"timeoutMs": r.shutdownTimeout.Milliseconds()})
		}
	}

	r.mu.Lock()
	if r.schedulerTasks == taskTracker {
		r.schedulerTasks = nil
	}
	r.mu.Unlock()
}

func (r *Runtime) startDeferredReviewerRecovery(githubGateway *githubinfra.Gateway) {
	if githubGateway == nil {
		return
	}
	services := r.Services()
	if services.Repositories == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.mu.Lock()
	// Refuse to arm recovery once shutdown has begun or admission is no longer
	// ready. Capture admission state once per decision so a concurrent undrain
	// cannot fall between two state reads and drop deferredRecoveryPending.
	initialState := AdmissionStopping
	if !r.stopped && r.admission != nil {
		initialState = r.admission.State()
	}
	if initialState != AdmissionReady {
		if initialState == AdmissionDraining {
			r.deferredRecoveryPending = true
		}
		r.mu.Unlock()
		cancel()
		return
	}
	r.recoveryCancel = cancel
	r.recoveryDone = done
	r.mu.Unlock()

	// Publish-then-recheck: if BeginShutdown raced between the ready check and
	// assigning recoveryCancel, it missed cancel. Capture state once under r.mu
	// so ResumeFromDrain cannot miss a newly published pending flag.
	if err := r.AllowClaim(); err != nil {
		r.mu.Lock()
		recheckState := AdmissionStopping
		if !r.stopped && r.admission != nil {
			recheckState = r.admission.State()
		}
		if recheckState == AdmissionDraining {
			r.deferredRecoveryPending = true
		}
		r.mu.Unlock()
		if recheckState != AdmissionReady {
			cancel()
		}
	}

	r.deferredRecoveryInFlight.Add(1)
	go func(repositories *storage.Repositories) {
		defer r.deferredRecoveryInFlight.Add(-1)
		defer close(done)
		if err := ctx.Err(); err != nil {
			return
		}
		// Deferred recovery requeues without AllowClaim on the scheduler path;
		// refuse when admission already closed after MarkReady/shutdown race.
		if err := r.AllowClaim(); err != nil {
			r.mu.Lock()
			state := AdmissionStopping
			if !r.stopped && r.admission != nil {
				state = r.admission.State()
			}
			if state == AdmissionDraining {
				r.deferredRecoveryPending = true
				r.mu.Unlock()
				return
			}
			r.mu.Unlock()
			if state != AdmissionReady {
				return
			}
		}
		requeued, err := r.runDeferredReviewerRecovery(ctx, repositories, githubGateway, r.now().UTC())
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			if r.logger != nil {
				r.logger.Warn("looperd deferred reviewer recovery failed", map[string]any{"error": err.Error()})
			}
			return
		}
		if requeued > 0 && r.logger != nil {
			r.logger.Info("looperd deferred reviewer recovery completed", map[string]any{"loopsRequeued": requeued})
		}
	}(services.Repositories)
}

func (r *Runtime) stopDeferredReviewerRecovery() {
	r.mu.Lock()
	cancel := r.recoveryCancel
	done := r.recoveryDone
	r.recoveryCancel = nil
	r.recoveryDone = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done == nil {
		return
	}
	timer := time.NewTimer(r.shutdownTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		if r.logger != nil {
			r.logger.Warn("looperd stop timed out waiting for deferred reviewer recovery", map[string]any{"timeoutMs": r.shutdownTimeout.Milliseconds()})
		}
	}
}

// admissionRefusesDeferredRequeue reports whether deferred recovery must not
// persist queue/loop requeues. Stopping and degraded are hard refusals;
// already-started deferred recovery is allowed to finish during draining under
// deferredRecoveryInFlight accounting (new claims remain blocked by AllowClaim).
func (r *Runtime) admissionRefusesDeferredRequeue() bool {
	if r == nil || r.admission == nil {
		return true
	}
	switch r.admission.State() {
	case AdmissionStopping, AdmissionDegraded:
		return true
	default:
		return false
	}
}

// WaitForDeferredReviewerRecovery blocks until the post-ready deferred
// reviewer recovery goroutine exits, or until ctx is canceled. It returns
// immediately when deferred recovery was never started (for example when no
// GitHub gateway is configured). Test fixtures call this after CompleteStartup
// so later inserts of terminal reviewer metadata cannot race
// normalizeTerminalReviewerLoopForRecovery.
func (r *Runtime) WaitForDeferredReviewerRecovery(ctx context.Context) error {
	r.mu.RLock()
	done := r.recoveryDone
	r.mu.RUnlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) TriggerSchedulerTick() {
	r.mu.RLock()
	if r.stopped {
		r.mu.RUnlock()
		return
	}
	wakeCh := r.schedulerWake
	claimWakeCh := r.schedulerClaimWake
	r.mu.RUnlock()

	if wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	if claimWakeCh != nil {
		select {
		case claimWakeCh <- struct{}{}:
		default:
		}
	}
}

func (r *Runtime) TriggerSchedulerClaim() {
	r.mu.RLock()
	if r.stopped {
		r.mu.RUnlock()
		return
	}
	claimWakeCh := r.schedulerClaimWake
	r.mu.RUnlock()
	if claimWakeCh != nil {
		select {
		case claimWakeCh <- struct{}{}:
		default:
		}
	}
}

func (r *Runtime) executeSchedulerTick(ctx context.Context) {
	// Track before consulting AllowClaim so an already-admitted tick (discovery
	// or HITL poll) is always visible to DrainStatus without a check-then-track gap.
	r.schedulerPassInFlight.Add(1)
	defer r.schedulerPassInFlight.Add(-1)

	r.mu.RLock()
	services := r.services
	tick := r.runSchedulerTick
	r.mu.RUnlock()
	if services.Repositories == nil {
		return
	}
	if tick == nil {
		return
	}

	if err := tick(ctx, services); err != nil && r.logger != nil {
		r.logger.Warn("looperd scheduler tick failed", map[string]any{"error": err.Error()})
	}
}

func (r *Runtime) executeDefaultSchedulerTick(ctx context.Context, services Services) error {
	r.mu.RLock()
	tick := r.defaultSchedulerTick
	r.mu.RUnlock()
	if tick == nil {
		return fmt.Errorf("default scheduler tick is not configured")
	}
	return tick(ctx, services)
}

func (r *Runtime) executeSchedulerClaimPass(ctx context.Context) {
	r.schedulerPassInFlight.Add(1)
	defer r.schedulerPassInFlight.Add(-1)

	// Claim is a projection of admission — refuse before any durable claim.
	if err := r.AllowClaim(); err != nil {
		return
	}
	r.mu.RLock()
	services := r.services
	claim := r.defaultSchedulerClaim
	r.mu.RUnlock()
	if services.Repositories == nil || claim == nil {
		return
	}
	if err := claim(ctx, services); err != nil && r.logger != nil {
		r.logger.Warn("looperd scheduler claim pump failed", map[string]any{"error": err.Error()})
	}
}

func (r *Runtime) runSchedulerClaimLoop(ctx context.Context, stopCh <-chan struct{}, wakeCh <-chan struct{}) {
	const claimPumpInterval = time.Second
	r.executeSchedulerClaimPass(ctx)
	ticker := time.NewTicker(claimPumpInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-wakeCh:
			r.executeSchedulerClaimPass(ctx)
		case <-ticker.C:
			r.executeSchedulerClaimPass(ctx)
		}
	}
}

func (r *Runtime) runRecoveryPipeline(ctx context.Context, repositories *storage.Repositories, githubGateway *githubinfra.Gateway, now time.Time) (RecoverySummary, error) {
	nowISO := formatJavaScriptISOString(now)
	eventsWritten := int64(0)
	summary := createEmptyRecoverySummary()
	summary.StartedAt = nowISO
	summary.OrphanAgentCleanup.Attempted = true
	uncertainAgentRunIDs := make(map[string]struct{})
	uncertainExecutionIDs := make(map[string]struct{})
	quarantinedLoopIDs := make(map[string]struct{})
	if repositories.AgentExecutions != nil {
		activeExecutions, err := repositories.AgentExecutions.ListActive(ctx)
		if err != nil {
			return RecoverySummary{}, err
		}
		for _, execution := range activeExecutions {
			// ADR-0015 R8 / #581: classify containment. PID/PGID is drift
			// evidence only. Never SIGTERM/SIGKILL raw PID/PGID, never mark
			// terminal from PID absence/leader exit, never requeue from
			// observed_live or uncertain. Pre-crash handles do not exist after
			// restart (currentDaemonHandle = nil).
			classification, classErr := r.classifyStartupExecution(ctx, execution, nil)
			if classErr != nil {
				return RecoverySummary{}, classErr
			}
			switch classification.Class {
			case ContainmentConfirmedDead:
				summary.OrphanAgentCleanup.ConfirmedDeadCount += 1
			case ContainmentObservedLive:
				summary.OrphanAgentCleanup.ObservedLiveCount += 1
			default:
				summary.OrphanAgentCleanup.UncertainCount += 1
				classification.Class = ContainmentUncertain
			}

			wroteClass, classEventErr := r.appendContainmentClassificationEvent(ctx, repositories, execution, classification, "orphan_cleanup", nowISO)
			if classEventErr != nil {
				return RecoverySummary{}, classEventErr
			}
			if wroteClass {
				eventsWritten += 1
			}

			// Legacy process-identity uncertain events for probe mismatch/error
			// (kept for operator tooling that already keys on this event type).
			if classification.Reason == "process_probe_error" || classification.Reason == "process_identity_mismatch" {
				if r.logger != nil && classification.Reason == "process_probe_error" {
					r.logger.Warn("failed to verify orphan agent execution identity", map[string]any{
						"executionId": execution.ID, "pid": classification.PID, "class": string(classification.Class),
					})
				}
				written, appendErr := r.appendUncertainProcessIdentityEvent(ctx, repositories, execution, classification.PID, "orphan_cleanup", nowISO)
				if appendErr != nil {
					return RecoverySummary{}, appendErr
				}
				if written {
					eventsWritten += 1
				}
			}

			// Active ListActive rows cannot be confirmed-dead from durable
			// terminal status (they would not be active). After restart there is
			// no current-daemon handle. Quarantine observed_live and uncertain.
			if classificationRequiresQuarantine(classification.Class) || !classificationAllowsTerminalOrRequeue(classification.Class) {
				if execution.RunID != nil && strings.TrimSpace(*execution.RunID) != "" {
					uncertainAgentRunIDs[*execution.RunID] = struct{}{}
				}
				uncertainExecutionIDs[execution.ID] = struct{}{}
				reason := "startup recovery: " + string(classification.Class) + " (" + classification.Reason + "); no PID Authority"
				quarantined, wrote, err := r.quarantineRecoveryEvidence(ctx, repositories, execution, nowISO, reason)
				if err != nil {
					return RecoverySummary{}, err
				}
				if quarantined {
					summary.OrphanAgentCleanup.QuarantinedCount += 1
					if execution.LoopID != nil && strings.TrimSpace(*execution.LoopID) != "" {
						quarantinedLoopIDs[*execution.LoopID] = struct{}{}
					}
				}
				if wrote {
					eventsWritten += 1
				}
			}
		}
		if summary.OrphanAgentCleanup.QuarantinedCount > 0 {
			summary.OrphanAgentCleanup.Warning = "active executions were quarantined without process kill; containment is not confirmed"
		}
	}

	expiredLocks, err := repositories.Locks.ListExpired(ctx, nowISO)
	if err != nil {
		return RecoverySummary{}, err
	}
	for _, lock := range expiredLocks {
		if err := repositories.Locks.Release(ctx, lock.Key); err != nil {
			return RecoverySummary{}, err
		}
		summary.ExpiredLocksReleased += 1
		if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
			ID:         newRuntimeEventID(),
			EventType:  "looperd.recovery.lock_released",
			EntityType: stringPtr("lock"),
			EntityID:   stringPtr(lock.Key),
			PayloadJSON: mustMarshalJSON(map[string]any{
				"owner":       lock.Owner,
				"expiredAt":   lock.ExpiresAt,
				"recoveredAt": nowISO,
			}),
			CreatedAt: nowISO,
		}); err != nil {
			return RecoverySummary{}, err
		}
		eventsWritten += 1
	}

	staleSummary, err := r.reconcileStaleRunningRunsWithMode(ctx, repositories, now, staleRunReconcileModeStartup)
	if err != nil {
		return RecoverySummary{}, err
	}
	summary.InterruptedRunsMarked += staleSummary.InterruptedRuns
	summary.LoopsRequeued += staleSummary.LoopsRequeued
	eventsWritten += staleSummary.EventsWritten

	loops, err := repositories.Loops.List(ctx)
	if err != nil {
		return RecoverySummary{}, err
	}
	loopsByID := make(map[string]storage.LoopRecord, len(loops))
	for _, loop := range loops {
		loopsByID[loop.ID] = loop
	}
	requeuedLoopIDs := make(map[string]struct{})
	terminalNormalizedLoopIDs := make(map[string]struct{})
	if staleSummary.LoopsRequeued > 0 {
		for _, loopID := range staleSummary.LoopIDs {
			loop, ok := loopsByID[loopID]
			if ok && loop.Status == "queued" {
				requeuedLoopIDs[loopID] = struct{}{}
			}
		}
	}
	activeAgentRunIDs := make(map[string]struct{})
	if repositories.AgentExecutions != nil {
		activeExecutions, err := repositories.AgentExecutions.ListActive(ctx)
		if err != nil {
			return RecoverySummary{}, err
		}
		activeAgentRunIDs = make(map[string]struct{}, len(activeExecutions))
		for _, execution := range activeExecutions {
			if execution.RunID == nil || strings.TrimSpace(*execution.RunID) == "" || execution.PID == nil || *execution.PID <= 0 {
				continue
			}
			pid := int(*execution.PID)
			matches, running, err := r.executionMatchesProcess(ctx, execution, pid)
			if err != nil {
				if r.logger != nil {
					r.logger.Warn("failed to verify active agent execution identity", map[string]any{"executionId": execution.ID, "pid": *execution.PID, "error": err.Error()})
				}
				continue
			}
			if running && matches {
				activeAgentRunIDs[*execution.RunID] = struct{}{}
			}
		}
	}
	for _, loop := range loops {
		if _, wasRequeued := requeuedLoopIDs[loop.ID]; wasRequeued {
			continue
		}
		// Quarantined work must not requeue or auto-recover as if cleaned.
		if _, quarantined := quarantinedLoopIDs[loop.ID]; quarantined {
			continue
		}
		latestRun, err := repositories.Runs.GetLatestByLoopID(ctx, loop.ID)
		if err != nil {
			return RecoverySummary{}, err
		}
		latestQueue, err := repositories.Queue.GetLatestByLoopID(ctx, loop.ID)
		if err != nil {
			return RecoverySummary{}, err
		}
		if handled, wroteEvent, err := normalizeTerminalReviewerLoopForRecovery(ctx, repositories, loop, latestRun, nowISO); err != nil {
			return RecoverySummary{}, err
		} else if handled {
			if wroteEvent {
				eventsWritten += 1
			}
			terminalNormalizedLoopIDs[loop.ID] = struct{}{}
			continue
		}
		policy := r.reviewerRecoveryPolicyForProject(loop.ProjectID)
		if reviewerRecoveryNeedsFreshLogin(loop, latestRun, policy) {
			continue
		}
		if shouldAutoRecoverFailedReviewerLoop(loop, latestRun, latestQueue, policy) {
			// Share discard/retry exclusion with deferred recovery and discovery.
			didRequeue, recoveredQueueItems, err := requeueFailedReviewerWithSharedGuards(ctx, repositories, loop, latestQueue, nowISO, policy, latestRun)
			if err != nil {
				return RecoverySummary{}, err
			}
			if !didRequeue {
				continue
			}
			requeuedLoopIDs[loop.ID] = struct{}{}
			summary.LoopsRequeued += 1
			if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
				ID:         newRuntimeEventID(),
				EventType:  "looperd.recovery.reviewer_auto_recovered",
				LoopID:     stringPtr(loop.ID),
				EntityType: stringPtr("loop"),
				EntityID:   stringPtr(loop.ID),
				PayloadJSON: mustMarshalJSON(map[string]any{
					"previousStatus":      loop.Status,
					"nextRunAt":           nowISO,
					"recoveredQueueItems": recoveredQueueItems,
				}),
				CreatedAt: nowISO,
			}); err != nil {
				return RecoverySummary{}, err
			}
			eventsWritten += 1
			terminalNormalizedLoopIDs[loop.ID] = struct{}{}
			continue
		}

		_, latestRunHasActiveAgent := activeAgentRunIDs[derefRunID(latestRun)]
		_, latestRunHasUncertainAgent := uncertainAgentRunIDs[derefRunID(latestRun)]
		if latestQueueIsManualIntervention(latestQueue) && (loop.Status == "running" || loop.Status == "queued") {
			if latestQueue.Status == "manual_intervention" {
				normalizedLoop := loop
				normalizedLoop.Status = normalizeStaleQueuedLoopStatus(loop, derefRunOrZero(latestRun))
				normalizedLoop.NextRunAt = nil
				if latestRun != nil {
					normalizedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
				}
				normalizedLoop.UpdatedAt = nowISO
				if err := repositories.Loops.Upsert(ctx, normalizedLoop); err != nil {
					return RecoverySummary{}, err
				}
				terminalNormalizedLoopIDs[loop.ID] = struct{}{}
				latestRunStatus := ""
				if latestRun != nil {
					latestRunStatus = latestRun.Status
				}
				if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
					ID:         newRuntimeEventID(),
					EventType:  "looperd.recovery.loop_queue_normalized",
					LoopID:     stringPtr(loop.ID),
					EntityType: stringPtr("loop"),
					EntityID:   stringPtr(loop.ID),
					PayloadJSON: mustMarshalJSON(map[string]any{
						"previousStatus":  loop.Status,
						"recoveredStatus": normalizedLoop.Status,
						"latestRunStatus": latestRunStatus,
					}),
					CreatedAt: nowISO,
				}); err != nil {
					return RecoverySummary{}, err
				}
				eventsWritten += 1
				continue
			}

			requeuedLoop := loop
			requeuedLoop.Status = "queued"
			requeuedLoop.NextRunAt = stringPtr(nowISO)
			if latestRun != nil {
				requeuedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
			}
			requeuedLoop.UpdatedAt = nowISO
			if _, err := repositories.Queue.RequeueRunningByLoop(ctx, loop.ID, nowISO); err != nil {
				return RecoverySummary{}, err
			}
			if err := repositories.Loops.Upsert(ctx, requeuedLoop); err != nil {
				return RecoverySummary{}, err
			}
			requeuedLoopIDs[loop.ID] = struct{}{}
			if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
				ID:         newRuntimeEventID(),
				EventType:  "looperd.recovery.loop_manual_intervention_requeued",
				LoopID:     stringPtr(loop.ID),
				EntityType: stringPtr("loop"),
				EntityID:   stringPtr(loop.ID),
				PayloadJSON: mustMarshalJSON(map[string]any{
					"previousStatus":  loop.Status,
					"recoveredStatus": requeuedLoop.Status,
					"queueItemId":     latestQueue.ID,
					"lastErrorKind":   derefString(latestQueue.LastErrorKind),
				}),
				CreatedAt: nowISO,
			}); err != nil {
				return RecoverySummary{}, err
			}
			eventsWritten += 1
			continue
		}
		if shouldRequeueLoop(loop, latestRun, latestRunHasActiveAgent || latestRunHasUncertainAgent) {
			requeuedLoop := loop
			requeuedLoop.Status = "queued"
			requeuedLoop.NextRunAt = stringPtr(nowISO)
			if latestRun != nil {
				requeuedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
			}
			requeuedLoop.UpdatedAt = nowISO
			if err := repositories.Loops.Upsert(ctx, requeuedLoop); err != nil {
				return RecoverySummary{}, err
			}
			requeuedLoopIDs[loop.ID] = struct{}{}
			recoveredQueueItems, err := repositories.Queue.RequeueRunningByLoop(ctx, loop.ID, nowISO)
			if err != nil {
				return RecoverySummary{}, err
			}
			if recoveredQueueItems == 0 {
				if err := ensureRecoveryQueueItem(ctx, repositories, requeuedLoop, nowISO, int64(r.Config().Scheduler.RetryMaxAttempts)); err != nil {
					return RecoverySummary{}, err
				}
			}
			summary.LoopsRequeued += 1
			if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
				ID:         newRuntimeEventID(),
				EventType:  "looperd.recovery.loop_requeued",
				LoopID:     stringPtr(loop.ID),
				EntityType: stringPtr("loop"),
				EntityID:   stringPtr(loop.ID),
				PayloadJSON: mustMarshalJSON(map[string]any{
					"previousStatus":      loop.Status,
					"nextRunAt":           nowISO,
					"recoveredQueueItems": recoveredQueueItems,
				}),
				CreatedAt: nowISO,
			}); err != nil {
				return RecoverySummary{}, err
			}
			eventsWritten += 1
		}
	}

	queueItems, err := repositories.Queue.List(ctx)
	if err != nil {
		return RecoverySummary{}, err
	}
	queuedLoopIDs := make(map[string]struct{})
	for _, item := range queueItems {
		if item.LoopID == nil {
			continue
		}
		if item.Status == "queued" || item.Status == "running" {
			queuedLoopIDs[*item.LoopID] = struct{}{}
		}
	}

	for _, loop := range loops {
		if _, normalized := terminalNormalizedLoopIDs[loop.ID]; normalized {
			continue
		}
		if _, exists := queuedLoopIDs[loop.ID]; exists {
			continue
		}

		if loop.Status != "queued" {
			continue
		}

		latestRun, err := repositories.Runs.GetLatestByLoopID(ctx, loop.ID)
		if err != nil {
			return RecoverySummary{}, err
		}
		if latestRun == nil {
			continue
		}

		normalizedLoop := loop
		normalizedLoop.Status = normalizeStaleQueuedLoopStatus(loop, *latestRun)
		normalizedLoop.NextRunAt = nil
		normalizedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
		normalizedLoop.UpdatedAt = nowISO
		if err := repositories.Loops.Upsert(ctx, normalizedLoop); err != nil {
			return RecoverySummary{}, err
		}
		if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
			ID:         newRuntimeEventID(),
			EventType:  "looperd.recovery.loop_queue_normalized",
			LoopID:     stringPtr(loop.ID),
			EntityType: stringPtr("loop"),
			EntityID:   stringPtr(loop.ID),
			PayloadJSON: mustMarshalJSON(map[string]any{
				"previousStatus":  loop.Status,
				"recoveredStatus": normalizedLoop.Status,
				"latestRunStatus": latestRun.Status,
			}),
			CreatedAt: nowISO,
		}); err != nil {
			return RecoverySummary{}, err
		}
		eventsWritten += 1
	}

	summary.CompletedAt = nowISO
	if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
		ID:         newRuntimeEventID(),
		EventType:  "looperd.recovery.completed",
		EntityType: stringPtr("notification"),
		EntityID:   stringPtr("looperd-recovery"),
		PayloadJSON: mustMarshalJSON(map[string]any{
			"expiredLocksReleased":  summary.ExpiredLocksReleased,
			"interruptedRunsMarked": summary.InterruptedRunsMarked,
			"loopsRequeued":         summary.LoopsRequeued,
			"orphanAgentCleanup":    summary.OrphanAgentCleanup,
		}),
		CreatedAt: nowISO,
	}); err != nil {
		return RecoverySummary{}, err
	}
	eventsWritten += 1
	summary.EventsWritten = eventsWritten

	return summary, nil
}

func runtimeNativeResumeSupported(vendor string) bool {
	switch config.AgentVendor(vendor) {
	case config.AgentVendorClaudeCode, config.AgentVendorCodex, config.AgentVendorOpenCode, config.AgentVendorCursorCLI:
		return true
	default:
		return false
	}
}

func (r *Runtime) runDeferredReviewerRecovery(ctx context.Context, repositories *storage.Repositories, githubGateway *githubinfra.Gateway, now time.Time) (int64, error) {
	if repositories == nil || githubGateway == nil {
		return 0, nil
	}
	// Refuse up front when admission already closed for shutdown/degraded.
	// (startDeferredReviewerRecovery only arms after ready; unit tests may call
	// this helper while still starting.)
	if r.admissionRefusesDeferredRequeue() {
		return 0, nil
	}
	nowISO := formatJavaScriptISOString(now)
	loops, err := repositories.Loops.List(ctx)
	if err != nil {
		return 0, err
	}
	reviewerLoginByProjectID := make(map[string]string)
	requeued := int64(0)
	for _, loop := range loops {
		if err := ctx.Err(); err != nil {
			return requeued, err
		}
		// Recheck before each durable requeue so BeginShutdown cannot leave a
		// still-running recovery path persisting queued loop/queue state.
		if r.admissionRefusesDeferredRequeue() {
			return requeued, nil
		}
		latestRun, err := repositories.Runs.GetLatestByLoopID(ctx, loop.ID)
		if err != nil {
			return requeued, err
		}
		latestQueue, err := repositories.Queue.GetLatestByLoopID(ctx, loop.ID)
		if err != nil {
			return requeued, err
		}
		if handled, _, err := normalizeTerminalReviewerLoopForRecovery(ctx, repositories, loop, latestRun, nowISO); err != nil {
			return requeued, err
		} else if handled {
			continue
		}
		policy := r.reviewerRecoveryPolicyForProject(loop.ProjectID)
		if !reviewerRecoveryNeedsFreshLogin(loop, latestRun, policy) {
			continue
		}
		cachedLogin, cached := reviewerLoginByProjectID[loop.ProjectID]
		if !cached {
			login, ok := r.currentReviewerLoginForRecovery(ctx, repositories, githubGateway, loop, latestRun, policy)
			if !ok {
				continue
			}
			cachedLogin = login
			reviewerLoginByProjectID[loop.ProjectID] = cachedLogin
		}
		policy.currentLogin = cachedLogin
		if !shouldAutoRecoverFailedReviewerLoop(loop, latestRun, latestQueue, policy) {
			continue
		}
		currentLoop, err := repositories.Loops.GetByID(ctx, loop.ID)
		if err != nil {
			return requeued, err
		}
		if currentLoop == nil || !shouldAutoRecoverFailedReviewerLoop(*currentLoop, latestRun, latestQueue, policy) {
			continue
		}
		// Final admission gate immediately before lock+persist: matches the
		// shutdown race where cancel registration was missed after MarkReady.
		if r.admissionRefusesDeferredRequeue() {
			return requeued, nil
		}
		// Share discard/retry exclusion: recovery requeue of a PR reviewer must
		// not interleave with operator discard of a sibling loop on the same
		// managed worktree between preflight and git reset.
		didRequeue, recoveredQueueItems, err := requeueFailedReviewerWithSharedGuards(ctx, repositories, *currentLoop, latestQueue, nowISO, policy, latestRun)
		if err != nil {
			return requeued, err
		}
		if !didRequeue {
			continue
		}
		requeued += 1
		if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
			ID:         newRuntimeEventID(),
			EventType:  "looperd.recovery.reviewer_auto_recovered",
			LoopID:     stringPtr(loop.ID),
			EntityType: stringPtr("loop"),
			EntityID:   stringPtr(loop.ID),
			PayloadJSON: mustMarshalJSON(map[string]any{
				"previousStatus":      loop.Status,
				"nextRunAt":           nowISO,
				"recoveredQueueItems": recoveredQueueItems,
				"deferred":            true,
			}),
			CreatedAt: nowISO,
		}); err != nil {
			return requeued, err
		}
	}
	return requeued, nil
}

func (r *Runtime) appendStartedEvent(ctx context.Context, startedAt time.Time, recoverySummary RecoverySummary) error {
	services := r.Services()
	if services.Repositories == nil {
		return nil
	}

	return appendSystemEvent(ctx, services.Repositories, storage.EventLogRecord{
		ID:         newRuntimeEventID(),
		EventType:  "looperd.started",
		EntityType: stringPtr("notification"),
		EntityID:   stringPtr("looperd"),
		PayloadJSON: mustMarshalJSON(map[string]any{
			"daemonMode": r.config.Daemon.Mode,
			"host":       r.config.Server.Host,
			"port":       r.config.Server.Port,
			"recovery":   recoverySummary,
		}),
		CreatedAt: formatJavaScriptISOString(startedAt.Add(time.Millisecond)),
	})
}

func (r *Runtime) ExecutionMatchesProcess(ctx context.Context, execution storage.AgentExecutionRecord, pid int) (matches bool, running bool, err error) {
	return r.executionMatchesProcess(ctx, execution, pid)
}

func (r *Runtime) ReconcileStaleRunningRuns(ctx context.Context) (StaleRunReconcileSummary, error) {
	r.mu.RLock()
	repositories := r.services.Repositories
	now := r.now
	r.mu.RUnlock()
	if repositories == nil {
		return StaleRunReconcileSummary{}, fmt.Errorf("storage is not configured")
	}
	if now == nil {
		now = time.Now
	}
	return r.reconcileStaleRunningRunsWithMode(ctx, repositories, now().UTC(), staleRunReconcileModeManual)
}

func (r *Runtime) reconcileLiveStaleRunningRuns(ctx context.Context) (StaleRunReconcileSummary, error) {
	r.mu.RLock()
	repositories := r.services.Repositories
	now := r.now
	r.mu.RUnlock()
	if repositories == nil {
		return StaleRunReconcileSummary{}, fmt.Errorf("storage is not configured")
	}
	if now == nil {
		now = time.Now
	}
	return r.reconcileStaleRunningRunsWithMode(ctx, repositories, now().UTC(), staleRunReconcileModeLive)
}

func (r *Runtime) reconcileStaleRunningRunsWithMode(ctx context.Context, repositories *storage.Repositories, now time.Time, mode staleRunReconcileMode) (StaleRunReconcileSummary, error) {
	summary := StaleRunReconcileSummary{Mode: string(mode), StartedAt: formatJavaScriptISOString(now)}
	if repositories == nil || repositories.Runs == nil || repositories.Loops == nil {
		return summary, nil
	}
	nowISO := summary.StartedAt
	runningRuns, err := repositories.Runs.ListByStatus(ctx, string(domain.RunStatusRunning))
	if err != nil {
		return StaleRunReconcileSummary{}, err
	}
	activeExecutionsByRunID := make(map[string][]storage.AgentExecutionRecord)
	if repositories.AgentExecutions != nil {
		activeExecutions, err := repositories.AgentExecutions.ListActive(ctx)
		if err != nil {
			return StaleRunReconcileSummary{}, err
		}
		for _, execution := range activeExecutions {
			if execution.RunID == nil || strings.TrimSpace(*execution.RunID) == "" {
				continue
			}
			activeExecutionsByRunID[*execution.RunID] = append(activeExecutionsByRunID[*execution.RunID], execution)
		}
	}
	// Loops whose work was parked via quarantineRecoveryEvidence must not be
	// requeued by the post-interrupt repair pass or the later interrupted-loop
	// sweep while agent_executions remain running evidence (#575).
	quarantinedLoopIDs := make(map[string]struct{})
	for _, run := range runningRuns {
		if err := ctx.Err(); err != nil {
			return StaleRunReconcileSummary{}, err
		}
		loop, err := repositories.Loops.GetByID(ctx, run.LoopID)
		if err != nil {
			return StaleRunReconcileSummary{}, err
		}
		if loop == nil {
			continue
		}
		latestRun, err := repositories.Runs.GetLatestByLoopID(ctx, run.LoopID)
		if err != nil {
			return StaleRunReconcileSummary{}, err
		}
		decision, err := r.evaluateStaleRunCandidate(ctx, repositories, run, *loop, latestRun, activeExecutionsByRunID[run.ID], now, mode)
		if err != nil {
			return StaleRunReconcileSummary{}, err
		}
		if !decision.Candidate {
			continue
		}
		summary.CandidateRuns += 1
		if decision.Uncertain {
			summary.SkippedUncertainRuns += 1
			summary.EventsWritten += decision.EventsWritten
			continue
		}
		if !decision.Interrupt {
			continue
		}
		if err := interruptRecoveryRun(ctx, repositories, run, *loop, nowISO, decision.Message); err != nil {
			return StaleRunReconcileSummary{}, err
		}
		summary.InterruptedRuns += 1
		summary.EventsWritten += 1
		summary.RunIDs = append(summary.RunIDs, run.ID)
		summary.LoopIDs = append(summary.LoopIDs, run.LoopID)

		quarantinedAny := false
		for _, execution := range decision.CleanupExecutions {
			// #575: do not mark terminal as "cleaned" from PID evidence alone.
			// Quarantine affected work; leave agent_executions as evidence.
			message := decision.ExecutionMessage
			if strings.TrimSpace(message) == "" {
				message = "stale-run reconciliation: execution evidence without containment confirmation"
			}
			quarantined, wrote, err := r.quarantineRecoveryEvidence(ctx, repositories, execution, nowISO, message)
			if err != nil {
				return StaleRunReconcileSummary{}, err
			}
			if quarantined {
				quarantinedAny = true
				// Quarantine is not cleanup: agent_executions stay active evidence.
				summary.QuarantinedExecutions += 1
				summary.ExecutionIDs = append(summary.ExecutionIDs, execution.ID)
			}
			if wrote {
				summary.EventsWritten += 1
			}
		}
		// Dead/nil-PID cleanup paths leave agent_executions as running evidence and
		// may have just parked the loop/queue. Do not continue into queue repair
		// with the pre-quarantine loop/latestRun snapshot — that can flip
		// paused/manual_intervention back to interrupted/queued and create an
		// active queue item, defeating the safety floor.
		if quarantinedAny || len(decision.CleanupExecutions) > 0 {
			quarantinedLoopIDs[run.LoopID] = struct{}{}
			continue
		}

		latestRunBlocksRequeue := false
		if latestRun != nil && latestRun.ID != run.ID && latestRun.Status == string(domain.RunStatusRunning) {
			verification, err := r.verifyRunExecutionLiveness(ctx, repositories, activeExecutionsByRunID[latestRun.ID], now, string(mode)+"_latest_run")
			if err != nil {
				return StaleRunReconcileSummary{}, err
			}
			summary.EventsWritten += verification.EventsWritten
			latestRunBlocksRequeue = verification.Live || verification.Uncertain
		}
		queueRepair, err := r.repairStaleRunQueueState(ctx, repositories, *loop, latestRun, latestRunBlocksRequeue, nowISO)
		if err != nil {
			return StaleRunReconcileSummary{}, err
		}
		summary.LoopsRequeued += queueRepair.LoopsRequeued
		summary.QueueItemsRequeued += queueRepair.QueueItemsRequeued
		summary.QueueItemsCancelled += queueRepair.QueueItemsCancelled
		summary.EventsWritten += queueRepair.EventsWritten
	}
	if repositories.Queue != nil {
		loops, err := repositories.Loops.List(ctx)
		if err != nil {
			return StaleRunReconcileSummary{}, err
		}
		for _, loop := range loops {
			if _, quarantined := quarantinedLoopIDs[loop.ID]; quarantined {
				continue
			}
			queueRepair, err := r.repairInterruptedLoopQueueIfNeeded(ctx, repositories, loop, nowISO)
			if err != nil {
				return StaleRunReconcileSummary{}, err
			}
			summary.LoopsRequeued += queueRepair.LoopsRequeued
			summary.QueueItemsRequeued += queueRepair.QueueItemsRequeued
			summary.QueueItemsCancelled += queueRepair.QueueItemsCancelled
			summary.EventsWritten += queueRepair.EventsWritten
		}
	}
	summary.CompletedAt = nowISO
	return summary, nil
}

func (r *Runtime) appendStoppedEvent(ctx context.Context, repositories *storage.Repositories, reason string) error {
	return appendSystemEvent(ctx, repositories, storage.EventLogRecord{
		ID:         newRuntimeEventID(),
		EventType:  "looperd.stopped",
		EntityType: stringPtr("notification"),
		EntityID:   stringPtr("looperd"),
		PayloadJSON: mustMarshalJSON(map[string]any{
			"reason": reason,
		}),
		CreatedAt: formatJavaScriptISOString(r.now()),
	})
}

func defaultSyncConfiguredProjects(ctx context.Context, service *projects.Service, cfg config.Config, now time.Time) error {
	if service == nil {
		return fmt.Errorf("projects service is not configured")
	}
	return service.SyncConfigured(ctx, cfg, now)
}

type staleRunCandidateDecision struct {
	Candidate         bool
	Interrupt         bool
	Uncertain         bool
	Message           string
	ExecutionMessage  string
	CleanupExecutions []storage.AgentExecutionRecord
	EventsWritten     int64
}

type staleRunQueueRepairSummary struct {
	LoopsRequeued       int64
	QueueItemsRequeued  int64
	QueueItemsCancelled int64
	EventsWritten       int64
}

func (r *Runtime) evaluateStaleRunCandidate(ctx context.Context, repositories *storage.Repositories, run storage.RunRecord, loop storage.LoopRecord, latestRun *storage.RunRecord, activeExecutions []storage.AgentExecutionRecord, now time.Time, mode staleRunReconcileMode) (staleRunCandidateDecision, error) {
	decision := staleRunCandidateDecision{}
	if run.Status != string(domain.RunStatusRunning) {
		return decision, nil
	}
	if mode == staleRunReconcileModeStartup {
		decision.Candidate = true
		if latestRun != nil && latestRun.ID == run.ID && len(activeExecutions) > 0 {
			// Active execution evidence is never Authority to kill, mark terminal,
			// or requeue as cleaned (#575/#581). Classify for events; orphan
			// cleanup quarantines observed_live/uncertain. Leader exit / PID
			// absence alone cannot confirm dead or interrupt for requeue.
			verification, err := r.verifyRunExecutionLiveness(ctx, repositories, activeExecutions, now, "startup_stale_run")
			if err != nil {
				return staleRunCandidateDecision{}, err
			}
			decision.EventsWritten += verification.EventsWritten
			decision.Uncertain = true
			return decision, nil
		}
		// No active agent_execution rows: no process evidence to mis-handle.
		// Interrupt orphan running runs only; queue repair uses durable
		// finalize/lease semantics (not PID inference).
		decision.Interrupt = latestRun == nil || latestRun.ID != run.ID || len(activeExecutions) == 0
		decision.Message = "Interrupted stale/orphaned running run during looperd recovery"
		return decision, nil
	}

	if latestRun == nil {
		return decision, nil
	}
	if runHeartbeatIsRecent(run, now, 30*time.Minute) {
		return decision, nil
	}
	if len(activeExecutions) == 0 && latestRun.ID == run.ID && !isAgentBackedRunStep(loop, run) {
		return decision, nil
	}
	decision.Candidate = true
	if len(activeExecutions) > 0 {
		verification, err := r.verifyRunExecutionLiveness(ctx, repositories, activeExecutions, now, string(mode)+"_stale_run")
		if err != nil {
			return staleRunCandidateDecision{}, err
		}
		decision.EventsWritten += verification.EventsWritten
		if verification.Uncertain {
			decision.Uncertain = true
			return decision, nil
		}
		if verification.Live {
			return staleRunCandidateDecision{}, nil
		}
		decision.CleanupExecutions = append(decision.CleanupExecutions, verification.DeadExecutions...)
		decision.ExecutionMessage = "Killed during stale-run reconciliation"
	}
	decision.Interrupt = true
	if latestRun.ID != run.ID {
		decision.Message = "Interrupted superseded stale running run during stale-run reconciliation"
	} else {
		decision.Message = "Interrupted stale running run during stale-run reconciliation"
	}
	return decision, nil
}

type executionLivenessResult struct {
	Live bool
	// Uncertain is true when any execution cannot be treated as confirmed-dead
	// Authority (including PID absent / not running after restart rules).
	Uncertain bool
	// DeadExecutions holds rows whose PID probe found no matching live process.
	// These are NOT confirmed-dead Authority (#581): callers may quarantine
	// evidence but must not mark terminal, signal, or requeue from this alone.
	// Name retained for call-site compatibility; treat as "no live match".
	DeadExecutions []storage.AgentExecutionRecord
	EventsWritten  int64
}

func (r *Runtime) verifyRunExecutionLiveness(ctx context.Context, repositories *storage.Repositories, executions []storage.AgentExecutionRecord, now time.Time, scope string) (executionLivenessResult, error) {
	result := executionLivenessResult{}
	nowISO := formatJavaScriptISOString(now)
	for _, execution := range executions {
		// Shared classification: PID/PGID is evidence only (#581). Confirmed-dead
		// never comes from PID absence. Live reconcile still uses DeadExecutions
		// to quarantine "no live match" rows without requeue or SIGKILL.
		classification, err := r.classifyStartupExecution(ctx, execution, nil)
		if err != nil {
			return executionLivenessResult{}, err
		}
		wroteClass, classErr := r.appendContainmentClassificationEvent(ctx, repositories, execution, classification, scope, nowISO)
		if classErr != nil {
			return executionLivenessResult{}, classErr
		}
		if wroteClass {
			result.EventsWritten += 1
		}
		switch classification.Class {
		case ContainmentConfirmedDead:
			// Durable terminal or current-daemon drain — not expected for active
			// ListActive rows without a handle.
			continue
		case ContainmentObservedLive:
			result.Live = true
			continue
		default:
			// Uncertain classes:
			// - identity probe error / mismatch → skip automatic interrupt (ambiguous)
			// - pid absent / not running → not confirmed-dead; still list for
			//   quarantine-only cleanup (no signal, no agent_execution terminal)
			if classification.Reason == "process_probe_error" || classification.Reason == "process_identity_mismatch" {
				if r.logger != nil && classification.Reason == "process_probe_error" {
					r.logger.Warn("failed to verify active agent execution identity", map[string]any{
						"executionId": execution.ID, "pid": classification.PID, "error": classification.Reason, "scope": scope,
					})
				}
				written, appendErr := r.appendUncertainProcessIdentityEvent(ctx, repositories, execution, classification.PID, scope, nowISO)
				if appendErr != nil {
					return executionLivenessResult{}, appendErr
				}
				if written {
					result.EventsWritten += 1
				}
				result.Uncertain = true
				continue
			}
			// pid_absent / pid_not_running_not_confirmed_dead / other uncertain:
			// "no live match" evidence for quarantine paths. Do not set Uncertain
			// alone here — that would skip quarantine in live reconcile. Callers
			// must still treat DeadExecutions as non-Authority for terminal/requeue.
			result.DeadExecutions = append(result.DeadExecutions, execution)
		}
	}
	return result, nil
}

func (r *Runtime) repairStaleRunQueueState(ctx context.Context, repositories *storage.Repositories, loop storage.LoopRecord, latestRun *storage.RunRecord, latestRunHasLiveAgent bool, nowISO string) (staleRunQueueRepairSummary, error) {
	summary := staleRunQueueRepairSummary{}
	if repositories == nil || repositories.Queue == nil {
		return summary, nil
	}
	latestQueue, err := repositories.Queue.GetLatestByLoopID(ctx, loop.ID)
	if err != nil {
		return staleRunQueueRepairSummary{}, err
	}
	if latestQueueIsManualIntervention(latestQueue) {
		if loop.Status == "running" || loop.Status == "queued" {
			if latestQueue.Status == "manual_intervention" {
				normalizedLoop := loop
				normalizedLoop.Status = normalizeStaleQueuedLoopStatus(loop, derefRunOrZero(latestRun))
				normalizedLoop.NextRunAt = nil
				if latestRun != nil {
					normalizedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
				}
				normalizedLoop.UpdatedAt = nowISO
				if err := repositories.Loops.Upsert(ctx, normalizedLoop); err != nil {
					return staleRunQueueRepairSummary{}, err
				}
			} else if latestQueue.Status == "running" {
				requeuedLoop := loop
				requeuedLoop.Status = "queued"
				requeuedLoop.NextRunAt = stringPtr(nowISO)
				if latestRun != nil {
					requeuedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
				}
				requeuedLoop.UpdatedAt = nowISO
				if _, err := repositories.Queue.RequeueRunningByLoop(ctx, loop.ID, nowISO); err != nil {
					return staleRunQueueRepairSummary{}, err
				}
				if err := repositories.Loops.Upsert(ctx, requeuedLoop); err != nil {
					return staleRunQueueRepairSummary{}, err
				}
				summary.LoopsRequeued = 1
				summary.QueueItemsRequeued = 1
				return summary, nil
			}
		}
	}
	if shouldRequeueLoop(loop, latestRun, latestRunHasLiveAgent) {
		requeuedLoop := loop
		requeuedLoop.Status = "queued"
		requeuedLoop.NextRunAt = stringPtr(nowISO)
		if latestRun != nil {
			requeuedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
		}
		requeuedLoop.UpdatedAt = nowISO
		if err := repositories.Loops.Upsert(ctx, requeuedLoop); err != nil {
			return staleRunQueueRepairSummary{}, err
		}
		activeQueue, err := repositories.Queue.FindActiveByLoopID(ctx, loop.ID)
		if err != nil {
			return staleRunQueueRepairSummary{}, err
		}
		keepQueueID := ""
		if activeQueue != nil {
			keepQueueID = activeQueue.ID
		}
		requeuedCount, err := repositories.Queue.RequeueRunningByLoop(ctx, loop.ID, nowISO)
		if err != nil {
			return staleRunQueueRepairSummary{}, err
		}
		createdQueue := int64(0)
		if requeuedCount == 0 {
			if err := ensureRecoveryQueueItem(ctx, repositories, requeuedLoop, nowISO, int64(r.Config().Scheduler.RetryMaxAttempts)); err != nil {
				return staleRunQueueRepairSummary{}, err
			}
			activeQueue, err = repositories.Queue.FindActiveByLoopID(ctx, loop.ID)
			if err != nil {
				return staleRunQueueRepairSummary{}, err
			}
			if activeQueue != nil {
				keepQueueID = activeQueue.ID
				createdQueue = 1
			}
		}
		if keepQueueID != "" {
			duplicateReason := "Cancelled duplicate active queue items during stale-run reconciliation"
			cancelledDuplicates, err := repositories.Queue.CancelActiveByLoopExcept(ctx, loop.ID, keepQueueID, nowISO, &duplicateReason)
			if err != nil {
				return staleRunQueueRepairSummary{}, err
			}
			summary.QueueItemsCancelled += cancelledDuplicates
		}
		summary.LoopsRequeued = 1
		summary.QueueItemsRequeued = requeuedCount + createdQueue
		if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
			ID:         newRuntimeEventID(),
			EventType:  "looperd.recovery.loop_requeued",
			LoopID:     stringPtr(loop.ID),
			EntityType: stringPtr("loop"),
			EntityID:   stringPtr(loop.ID),
			PayloadJSON: mustMarshalJSON(map[string]any{
				"previousStatus":      loop.Status,
				"nextRunAt":           nowISO,
				"recoveredQueueItems": requeuedCount + createdQueue,
			}),
			CreatedAt: nowISO,
		}); err != nil {
			return staleRunQueueRepairSummary{}, err
		}
		summary.EventsWritten = 1
		return summary, nil
	}
	reason := "Cancelled stale queue items during stale-run reconciliation"
	cancelledCount, err := repositories.Queue.CancelByLoop(ctx, loop.ID, nowISO, &reason)
	if err != nil {
		return staleRunQueueRepairSummary{}, err
	}
	summary.QueueItemsCancelled = cancelledCount
	return summary, nil
}

func (r *Runtime) repairInterruptedLoopQueueIfNeeded(ctx context.Context, repositories *storage.Repositories, loop storage.LoopRecord, nowISO string) (staleRunQueueRepairSummary, error) {
	if repositories == nil || repositories.Runs == nil || repositories.Queue == nil {
		return staleRunQueueRepairSummary{}, nil
	}
	latestRun, err := repositories.Runs.GetLatestByLoopID(ctx, loop.ID)
	if err != nil || latestRun == nil || latestRun.Status != string(domain.RunStatusInterrupted) {
		return staleRunQueueRepairSummary{}, err
	}
	activeCount, err := repositories.Queue.CountActiveByLoopID(ctx, loop.ID)
	if err != nil {
		return staleRunQueueRepairSummary{}, err
	}
	runningCount, err := repositories.Queue.CountByLoopIDAndStatus(ctx, loop.ID, "running")
	if err != nil {
		return staleRunQueueRepairSummary{}, err
	}
	if loop.Status == "queued" && runningCount == 0 && activeCount == 1 {
		return staleRunQueueRepairSummary{}, nil
	}
	if activeCount == 0 && !shouldRequeueLoop(loop, latestRun, false) {
		return staleRunQueueRepairSummary{}, nil
	}
	return r.repairStaleRunQueueState(ctx, repositories, loop, latestRun, false, nowISO)
}

func isAgentBackedRunStep(loop storage.LoopRecord, run storage.RunRecord) bool {
	if run.CurrentStep == nil {
		return false
	}
	step := strings.TrimSpace(*run.CurrentStep)
	switch loop.Type {
	case "planner":
		return step == "write-spec"
	case "reviewer":
		return step == "thread_resolution" || step == "review"
	case "fixer":
		return step == "repair"
	case "worker":
		return step == "execute"
	default:
		return false
	}
}

func runHeartbeatIsRecent(run storage.RunRecord, now time.Time, ttl time.Duration) bool {
	if ttl <= 0 {
		return true
	}
	heartbeatAt := firstNonEmpty(stringOrEmpty(run.LastHeartbeatAt), run.UpdatedAt, run.StartedAt)
	if heartbeatAt == "" {
		return false
	}
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(heartbeatAt))
	if err != nil {
		return false
	}
	return !parsed.UTC().Before(now.UTC().Add(-ttl))
}

func (r *Runtime) appendUncertainProcessIdentityEvent(ctx context.Context, repositories *storage.Repositories, execution storage.AgentExecutionRecord, pid int, scope string, nowISO string) (bool, error) {
	if r.logger != nil {
		r.logger.Warn("recovery skipped due to uncertain process identity", map[string]any{"executionId": execution.ID, "pid": pid, "scope": scope})
	}
	payloadJSON := mustMarshalJSON(map[string]any{
		"pid":    pid,
		"reason": "command_mismatch",
		"scope":  scope,
	})
	if repositories != nil && repositories.Events != nil {
		events, err := repositories.Events.ListByEntity(ctx, "agent_execution", execution.ID)
		if err != nil {
			return false, err
		}
		for _, event := range events {
			if event.EventType == "looperd.recovery.process_identity_uncertain" && event.PayloadJSON == payloadJSON {
				return false, nil
			}
		}
	}
	if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
		ID:          newRuntimeEventID(),
		EventType:   "looperd.recovery.process_identity_uncertain",
		ProjectID:   execution.ProjectID,
		LoopID:      execution.LoopID,
		RunID:       execution.RunID,
		EntityType:  stringPtr("agent_execution"),
		EntityID:    stringPtr(execution.ID),
		PayloadJSON: payloadJSON,
		CreatedAt:   nowISO,
	}); err != nil {
		return false, err
	}
	return true, nil
}

// appendContainmentClassificationEvent records confirmed_dead / observed_live /
// uncertain for an execution observation. Dedupes identical class+reason+scope.
func (r *Runtime) appendContainmentClassificationEvent(ctx context.Context, repositories *storage.Repositories, execution storage.AgentExecutionRecord, classification ContainmentClassification, scope, nowISO string) (bool, error) {
	payload := map[string]any{
		"class":  string(classification.Class),
		"reason": classification.Reason,
		"scope":  scope,
	}
	if classification.PID > 0 {
		payload["pid"] = classification.PID
	}
	payloadJSON := mustMarshalJSON(payload)
	if repositories != nil && repositories.Events != nil {
		events, err := repositories.Events.ListByEntity(ctx, "agent_execution", execution.ID)
		if err != nil {
			return false, err
		}
		for _, event := range events {
			if event.EventType == "looperd.recovery.containment_classified" && event.PayloadJSON == payloadJSON {
				return false, nil
			}
		}
	}
	if r.logger != nil {
		r.logger.Info("startup recovery classified containment evidence", map[string]any{
			"executionId": execution.ID,
			"class":       string(classification.Class),
			"reason":      classification.Reason,
			"scope":       scope,
			"pid":         classification.PID,
		})
	}
	if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
		ID:          newRuntimeEventID(),
		EventType:   "looperd.recovery.containment_classified",
		ProjectID:   execution.ProjectID,
		LoopID:      execution.LoopID,
		RunID:       execution.RunID,
		EntityType:  stringPtr("agent_execution"),
		EntityID:    stringPtr(execution.ID),
		PayloadJSON: payloadJSON,
		CreatedAt:   nowISO,
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (r *Runtime) markRecoveredExecutionTerminal(ctx context.Context, repositories *storage.Repositories, execution storage.AgentExecutionRecord, pid int, nowISO string, message string) error {
	// Retained for any non-recovery callers; startup recovery must not use this
	// to invent cleanliness from raw PID probes (#575).
	cleaned := execution
	cleaned.Status = "killed"
	if cleaned.ErrorMessage == nil {
		cleaned.ErrorMessage = stringPtr(message)
	}
	if r.Config().Agent.NativeResume.Enabled && runtimeNativeResumeSupported(cleaned.Vendor) && cleaned.NativeSessionID != nil && strings.TrimSpace(*cleaned.NativeSessionID) != "" {
		cleaned.NativeResumeMode = stringPtr("native_resume")
		cleaned.NativeResumeStatus = stringPtr("pending")
		if r.logger != nil {
			r.logger.Info("agent execution eligible for native resume", map[string]any{"executionId": execution.ID, "runId": execution.RunID, "vendor": execution.Vendor})
		}
	} else if r.logger != nil {
		r.logger.Info("agent execution will restart from checkpoint", map[string]any{"executionId": execution.ID, "runId": execution.RunID, "vendor": execution.Vendor})
	}
	cleaned.EndedAt = stringPtr(nowISO)
	cleaned.UpdatedAt = nowISO
	if err := repositories.AgentExecutions.Upsert(ctx, cleaned); err != nil {
		return err
	}
	payload := map[string]any{"recoveredAt": nowISO}
	if pid > 0 {
		payload["pid"] = pid
	}
	return appendSystemEvent(ctx, repositories, storage.EventLogRecord{
		ID:          newRuntimeEventID(),
		EventType:   "agent.killed",
		ProjectID:   execution.ProjectID,
		LoopID:      execution.LoopID,
		RunID:       execution.RunID,
		EntityType:  stringPtr("agent_execution"),
		EntityID:    stringPtr(execution.ID),
		PayloadJSON: mustMarshalJSON(payload),
		CreatedAt:   nowISO,
	})
}

// quarantineRecoveryEvidence parks work tied to uncertain/orphan execution
// evidence using existing manual_intervention / paused states. It does not
// signal processes or mark agent_executions terminal.
//
// Returns (didQuarantine, wroteEvent, err).
func (r *Runtime) quarantineRecoveryEvidence(ctx context.Context, repositories *storage.Repositories, execution storage.AgentExecutionRecord, nowISO, reason string) (bool, bool, error) {
	if repositories == nil {
		return false, false, nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "recovery quarantine: execution evidence without containment confirmation"
	}
	did := false
	wrote := false

	if execution.LoopID != nil && strings.TrimSpace(*execution.LoopID) != "" && repositories.Loops != nil {
		loop, err := repositories.Loops.GetByID(ctx, *execution.LoopID)
		if err != nil {
			return false, false, err
		}
		if loop != nil {
			switch loop.Status {
			case "paused", "completed", "failed", "terminated", "stopped", "human_takeover":
				// Already non-actionable for claim/requeue. human_takeover is a
				// deliberate park (interactive handback); do not rewrite to paused.
			default:
				updated := *loop
				updated.Status = "paused"
				updated.NextRunAt = nil
				updated.UpdatedAt = nowISO
				if err := repositories.Loops.Upsert(ctx, updated); err != nil {
					return false, false, err
				}
				did = true
			}
		}
	}

	if execution.LoopID != nil && strings.TrimSpace(*execution.LoopID) != "" && repositories.Queue != nil {
		var items []storage.QueueItemRecord
		if active, err := repositories.Queue.FindActiveByLoopID(ctx, *execution.LoopID); err != nil {
			return false, false, err
		} else if active != nil {
			items = append(items, *active)
		}
		if latest, err := repositories.Queue.GetLatestByLoopID(ctx, *execution.LoopID); err != nil {
			return false, false, err
		} else if latest != nil && (len(items) == 0 || items[0].ID != latest.ID) {
			items = append(items, *latest)
		}
		for _, item := range items {
			if item.Status != "queued" && item.Status != "running" {
				continue
			}
			msg := reason
			if err := repositories.Queue.Fail(ctx, storage.QueueFailInput{
				ID:           item.ID,
				FinishedAt:   nowISO,
				UpdatedAt:    nowISO,
				ErrorMessage: &msg,
				ErrorKind:    "manual_intervention",
			}); err != nil {
				return false, false, err
			}
			did = true
			// Operator notify is deliberately not invoked here. Synchronous
			// notification delivery could block the recovery critical path
			// before MarkReady. CompleteStartup rescans durable
			// human-attention parks asynchronously after recovery finishes;
			// permanent entry dedupe decides whether an alert is sent.
		}
	}

	payload := map[string]any{
		"reason":      reason,
		"recoveredAt": nowISO,
		"executionId": execution.ID,
		"status":      execution.Status,
	}
	if execution.PID != nil && *execution.PID > 0 {
		payload["pid"] = *execution.PID
	}
	if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
		ID:          newRuntimeEventID(),
		EventType:   "looperd.recovery.execution_quarantined",
		ProjectID:   execution.ProjectID,
		LoopID:      execution.LoopID,
		RunID:       execution.RunID,
		EntityType:  stringPtr("agent_execution"),
		EntityID:    stringPtr(execution.ID),
		PayloadJSON: mustMarshalJSON(payload),
		CreatedAt:   nowISO,
	}); err != nil {
		return did, false, err
	}
	wrote = true
	if r.logger != nil {
		r.logger.Warn("recovery quarantined execution evidence without process kill", map[string]any{
			"executionId": execution.ID,
			"loopId":      execution.LoopID,
			"runId":       execution.RunID,
			"reason":      reason,
		})
	}
	return did || wrote, wrote, nil
}

func ensureRecoveryQueueItem(ctx context.Context, repositories *storage.Repositories, loop storage.LoopRecord, nowISO string, maxAttempts int64) error {
	activeQueue, err := repositories.Queue.FindActiveByLoopID(ctx, loop.ID)
	if err != nil {
		return err
	}
	if activeQueue != nil {
		return nil
	}

	latestQueue, err := repositories.Queue.GetLatestByLoopID(ctx, loop.ID)
	if err != nil {
		return err
	}
	if latestQueue != nil {
		if latestQueue.Status == "queued" || latestQueue.Status == "running" {
			return nil
		}
		if latestQueue.DedupeKey != "" {
			activeByDedupe, err := repositories.Queue.FindActiveByDedupe(ctx, latestQueue.DedupeKey)
			if err != nil {
				return err
			}
			if activeByDedupe != nil {
				return nil
			}
		}

		replacement := *latestQueue
		replacement.ID = newRuntimeEventID()
		replacement.Status = "queued"
		replacement.AvailableAt = nowISO
		replacement.Attempts = 0
		replacement.ClaimedBy = nil
		replacement.ClaimedAt = nil
		replacement.StartedAt = nil
		replacement.FinishedAt = nil
		replacement.LastError = nil
		replacement.LastErrorKind = nil
		replacement.CreatedAt = nowISO
		replacement.UpdatedAt = nowISO
		_, _, err := repositories.Queue.UpsertActiveByDedupeOrGetExisting(ctx, replacement)
		return err
	}

	queueRecord, ok, err := buildRecoveryQueueItem(loop, nowISO, maxAttempts)
	if err != nil || !ok {
		return err
	}
	_, _, err = repositories.Queue.UpsertActiveByDedupeOrGetExisting(ctx, queueRecord)
	return err
}

func shouldInterruptStaleRunningRun(run storage.RunRecord, latestRun *storage.RunRecord, hasActiveAgent bool, hasUncertainAgent bool) bool {
	if run.Status != string(domain.RunStatusRunning) {
		return false
	}
	if latestRun == nil || latestRun.ID != run.ID {
		return true
	}
	if hasActiveAgent || hasUncertainAgent {
		return false
	}
	// Recovery runs during daemon startup, so a persisted running run without an
	// active agent execution is orphaned regardless of loop status or heartbeat.
	return true
}

func interruptRecoveryRun(ctx context.Context, repositories *storage.Repositories, run storage.RunRecord, loop storage.LoopRecord, nowISO string, message string) error {
	interrupted := run
	interrupted.Status = string(domain.RunStatusInterrupted)
	if interrupted.ErrorMessage == nil {
		interrupted.ErrorMessage = stringPtr(message)
	}
	interrupted.EndedAt = stringPtr(nowISO)
	interrupted.LastHeartbeatAt = stringPtr(nowISO)
	interrupted.UpdatedAt = nowISO
	if err := repositories.Runs.Upsert(ctx, interrupted); err != nil {
		return err
	}
	return appendSystemEvent(ctx, repositories, storage.EventLogRecord{
		ID:         newRuntimeEventID(),
		EventType:  "looperd.recovery.run_interrupted",
		ProjectID:  stringPtr(loop.ProjectID),
		LoopID:     stringPtr(loop.ID),
		RunID:      stringPtr(run.ID),
		EntityType: stringPtr("run"),
		EntityID:   stringPtr(run.ID),
		PayloadJSON: mustMarshalJSON(map[string]any{
			"previousStatus":  "running",
			"recoveredStatus": "interrupted",
		}),
		CreatedAt: nowISO,
	})
}

func buildRecoveryQueueItem(loop storage.LoopRecord, nowISO string, maxAttempts int64) (storage.QueueItemRecord, bool, error) {
	queueType := domain.LoopType(loop.Type)
	if queueType != domain.LoopTypePlanner && queueType != domain.LoopTypeReviewer && queueType != domain.LoopTypeFixer && queueType != domain.LoopTypeWorker {
		return storage.QueueItemRecord{}, false, nil
	}

	projectID := loop.ProjectID
	loopID := loop.ID
	queueRecord := storage.QueueItemRecord{
		ID:          newRuntimeEventID(),
		ProjectID:   &projectID,
		LoopID:      &loopID,
		Type:        loop.Type,
		TargetType:  loop.TargetType,
		TargetID:    strings.TrimSpace(derefString(loop.TargetID)),
		Repo:        loop.Repo,
		PRNumber:    loop.PRNumber,
		Status:      "queued",
		AvailableAt: nowISO,
		Attempts:    0,
		MaxAttempts: maxAttempts,
		CreatedAt:   nowISO,
		UpdatedAt:   nowISO,
	}

	switch queueType {
	case domain.LoopTypePlanner:
		repo := strings.TrimSpace(derefString(loop.Repo))
		issueNumber, err := parseIssueNumberFromTargetID(queueRecord.TargetID)
		if err != nil || repo == "" || loop.TargetType != string(domain.LoopTargetTypeIssue) {
			if err == nil {
				err = fmt.Errorf("planner loop requires repo and issue target")
			}
			return storage.QueueItemRecord{}, false, err
		}
		lockKey := storage.IssueLockKey(loop.ProjectID, repo, issueNumber)
		targetID := fmt.Sprintf("issue:%s:%d", repo, issueNumber)
		payload := map[string]any{"issueNumber": issueNumber}
		payloadJSON := mustMarshalJSON(payload)
		queueRecord.TargetType = string(domain.LoopTargetTypeIssue)
		queueRecord.TargetID = targetID
		queueRecord.Repo = &repo
		queueRecord.PRNumber = nil
		queueRecord.DedupeKey = fmt.Sprintf("planner:%s:%s:%s:%d", loop.ProjectID, loop.ID, repo, issueNumber)
		queueRecord.Priority = storage.QueuePriorityPlanner
		queueRecord.LockKey = &lockKey
		queueRecord.PayloadJSON = &payloadJSON
	case domain.LoopTypeReviewer:
		repo := strings.TrimSpace(derefString(loop.Repo))
		if repo == "" || loop.PRNumber == nil || loop.TargetType != string(domain.LoopTargetTypePullRequest) {
			return storage.QueueItemRecord{}, false, fmt.Errorf("reviewer loop requires repo and pull request target")
		}
		prNumber := *loop.PRNumber
		lockKey := storage.PullRequestLockKey(loop.ProjectID, repo, prNumber)
		targetID := fmt.Sprintf("pr:%s:%d", repo, prNumber)
		queueRecord.TargetType = string(domain.LoopTargetTypePullRequest)
		queueRecord.TargetID = targetID
		queueRecord.Repo = &repo
		queueRecord.PRNumber = &prNumber
		queueRecord.DedupeKey = fmt.Sprintf("reviewer:%s:%s:%s:%d", loop.ProjectID, loop.ID, repo, prNumber)
		queueRecord.Priority = storage.QueuePriorityReviewer
		queueRecord.LockKey = &lockKey
	case domain.LoopTypeFixer:
		repo := strings.TrimSpace(derefString(loop.Repo))
		if repo == "" || loop.PRNumber == nil || loop.TargetType != string(domain.LoopTargetTypePullRequest) {
			return storage.QueueItemRecord{}, false, fmt.Errorf("fixer loop requires repo and pull request target")
		}
		prNumber := *loop.PRNumber
		lockKey := storage.PullRequestLockKey(loop.ProjectID, repo, prNumber)
		targetID := fmt.Sprintf("pr:%s:%d", repo, prNumber)
		queueRecord.TargetType = string(domain.LoopTargetTypePullRequest)
		queueRecord.TargetID = targetID
		queueRecord.Repo = &repo
		queueRecord.PRNumber = &prNumber
		queueRecord.DedupeKey = fmt.Sprintf("fixer:%s", loop.ID)
		queueRecord.Priority = storage.QueuePriorityFixer
		queueRecord.LockKey = &lockKey
	case domain.LoopTypeWorker:
		payloadJSON := buildRecoveryWorkerPayloadJSON(loop.MetadataJSON)
		if payloadJSON != nil {
			queueRecord.PayloadJSON = payloadJSON
		}
		queueRecord.Priority = storage.QueuePriorityWorker
		lockKey := fmt.Sprintf("worker:%s", loop.ID)
		queueRecord.DedupeKey = fmt.Sprintf("worker:%s", loop.ID)
		if loop.TargetType == string(domain.LoopTargetTypeIssue) {
			repo := strings.TrimSpace(derefString(loop.Repo))
			issueNumber, err := parseIssueNumberFromTargetID(queueRecord.TargetID)
			if err != nil || repo == "" {
				if err == nil {
					err = fmt.Errorf("worker loop requires repo and issue target")
				}
				return storage.QueueItemRecord{}, false, err
			}
			lockKey = storage.IssueLockKey(loop.ProjectID, repo, issueNumber)
			targetID := fmt.Sprintf("issue:%s:%d", repo, issueNumber)
			queueRecord.TargetType = string(domain.LoopTargetTypeIssue)
			queueRecord.TargetID = targetID
			queueRecord.Repo = &repo
			queueRecord.PRNumber = nil
			queueRecord.DedupeKey = fmt.Sprintf("worker:%s:%s:%d", loop.ProjectID, repo, issueNumber)
		} else if loop.TargetType == string(domain.LoopTargetTypePullRequest) {
			repo := strings.TrimSpace(derefString(loop.Repo))
			if repo == "" || loop.PRNumber == nil {
				return storage.QueueItemRecord{}, false, fmt.Errorf("worker loop requires repo and prNumber")
			}
			prNumber := *loop.PRNumber
			lockKey = storage.PullRequestLockKey(loop.ProjectID, repo, prNumber)
			targetID := fmt.Sprintf("pr:%s:%d", repo, prNumber)
			queueRecord.TargetType = string(domain.LoopTargetTypePullRequest)
			queueRecord.TargetID = targetID
			queueRecord.Repo = &repo
			queueRecord.PRNumber = &prNumber
			queueRecord.DedupeKey = fmt.Sprintf("worker:%s:%s:%d", loop.ProjectID, repo, prNumber)
		}
		queueRecord.LockKey = &lockKey
	}

	return queueRecord, true, nil
}

func buildRecoveryWorkerPayloadJSON(metadataJSON *string) *string {
	if metadataJSON == nil || strings.TrimSpace(*metadataJSON) == "" {
		return nil
	}
	metadata := map[string]any{}
	if err := json.Unmarshal([]byte(*metadataJSON), &metadata); err != nil {
		return nil
	}
	workerMeta, ok := metadata["worker"].(map[string]any)
	if !ok || len(workerMeta) == 0 {
		return nil
	}
	encoded, err := json.Marshal(workerMeta)
	if err != nil {
		return nil
	}
	text := string(encoded)
	return &text
}

func parseIssueNumberFromTargetID(targetID string) (int64, error) {
	parts := strings.Split(strings.TrimSpace(targetID), ":")
	if len(parts) != 3 || parts[0] != "issue" {
		return 0, fmt.Errorf("invalid issue target id %q", targetID)
	}
	var issueNumber int64
	if _, err := fmt.Sscanf(parts[2], "%d", &issueNumber); err != nil || issueNumber <= 0 {
		return 0, fmt.Errorf("invalid issue target id %q", targetID)
	}
	return issueNumber, nil
}

func formatJavaScriptISOString(value time.Time) string {
	value = value.UTC()
	return fmt.Sprintf("%s.%03dZ", value.Format("2006-01-02T15:04:05"), value.Nanosecond()/int(time.Millisecond))
}

func appendSystemEvent(ctx context.Context, repositories *storage.Repositories, record storage.EventLogRecord) error {
	if repositories == nil || repositories.Events == nil {
		return fmt.Errorf("events repository is not configured")
	}

	record.ActorType = stringPtr("system")
	record.ActorID = stringPtr("looperd")
	record.ActorDisplayName = stringPtr("looperd")
	return repositories.Events.Append(ctx, record)
}

func (r *Runtime) executionMatchesProcess(ctx context.Context, execution storage.AgentExecutionRecord, pid int) (matches bool, running bool, err error) {
	processCommand, err := r.readProcessCommand(ctx, pid)
	if err != nil {
		return false, false, err
	}
	processCommand = strings.TrimSpace(processCommand)
	if processCommand == "" {
		return false, false, nil
	}
	expectedTokens, err := expectedExecutionCommandTokens(execution)
	if err != nil {
		return false, true, err
	}
	actualTokens := splitProcessCommand(processCommand)
	return commandPrefixMatches(expectedTokens, actualTokens), true, nil
}

func expectedExecutionCommandTokens(execution storage.AgentExecutionRecord) ([]string, error) {
	if execution.CommandJSON == nil || strings.TrimSpace(*execution.CommandJSON) == "" {
		return nil, fmt.Errorf("missing execution command metadata")
	}
	var payload struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal([]byte(*execution.CommandJSON), &payload); err != nil {
		return nil, fmt.Errorf("parse execution command metadata: %w", err)
	}
	if strings.TrimSpace(payload.Command) == "" {
		return nil, fmt.Errorf("missing execution command")
	}
	tokens := make([]string, 0, len(payload.Args)+1)
	tokens = append(tokens, payload.Command)
	tokens = append(tokens, payload.Args...)
	return tokens, nil
}

func commandPrefixMatches(expected, actual []string) bool {
	if len(expected) == 0 || len(actual) == 0 {
		return false
	}
	if filepath.Base(expected[0]) != filepath.Base(actual[0]) {
		return false
	}
	if len(expected) == 1 {
		return true
	}
	if len(actual) < len(expected)-1 {
		return false
	}
	for i := 1; i < len(expected)-1; i++ {
		if !processCommandTokenMatches(expected[i], actual[i]) {
			return false
		}
	}
	actualTail := strings.Join(actual[len(expected)-1:], " ")
	expectedTail := expected[len(expected)-1]
	return processCommandTokenMatches(expectedTail, actualTail)
}

func processCommandTokenMatches(expected, actual string) bool {
	return expected == actual
}

func splitProcessCommand(command string) []string {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil
	}

	tokens := make([]string, 0)
	var current strings.Builder
	var quote rune
	escaped := false

	flush := func() {
		if current.Len() == 0 {
			return
		}
		tokens = append(tokens, current.String())
		current.Reset()
	}

	for _, r := range command {
		if escaped {
			current.WriteRune(r)
			escaped = false
			continue
		}

		switch {
		case r == '\\' && quote != 0:
			escaped = true
		case quote != 0:
			if r == quote {
				quote = 0
				continue
			}
			current.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t' || r == '\n':
			flush()
		default:
			current.WriteRune(r)
		}
	}

	flush()
	return tokens
}

func defaultReadProcessCommand(ctx context.Context, pid int) (string, error) {
	cmd := exec.CommandContext(ctx, "ps", "-p", fmt.Sprintf("%d", pid), "-o", "command=")
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", nil
		}
		return "", fmt.Errorf("inspect process %d with ps: %w", pid, err)
	}
	return strings.TrimSpace(string(output)), nil
}

func defaultSignalProcess(pid int, signal syscall.Signal) error {
	return syscall.Kill(pid, signal)
}

func (r *Runtime) signalAgentProcessGroup(pid int, signal syscall.Signal) error {
	if r.signalProcess == nil {
		return nil
	}
	if err := r.signalProcess(-pid, signal); err != nil {
		if !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return r.signalProcess(pid, signal)
	}
	return nil
}

func createEmptyRecoverySummary() RecoverySummary {
	return RecoverySummary{
		OrphanAgentCleanup: RecoveryOrphanAgentCleanup{
			Attempted:    false,
			CleanedCount: 0,
		},
		ExpiredLocksReleased:  0,
		InterruptedRunsMarked: 0,
		LoopsRequeued:         0,
		EventsWritten:         0,
	}
}

type runtimeReviewerCheckpoint struct {
	ResumePolicy string `json:"resumePolicy,omitempty"`
	Detail       *struct {
		State          string           `json:"state,omitempty"`
		IsDraft        bool             `json:"isDraft,omitempty"`
		ReviewDecision string           `json:"reviewDecision,omitempty"`
		Labels         []string         `json:"labels,omitempty"`
		HeadSHA        string           `json:"headSha,omitempty"`
		CurrentLogin   string           `json:"currentLogin,omitempty"`
		Reviews        []map[string]any `json:"reviews,omitempty"`
	} `json:"detail,omitempty"`
}

type runtimeReviewerRecoveryPolicy struct {
	includeDrafts    bool
	stopOnApproved   bool
	stopOnReadyLabel bool
	currentLogin     string
	retry            config.ReviewerRetryConfig
}

func (r *Runtime) reviewerRecoveryPolicyForProject(projectID string) runtimeReviewerRecoveryPolicy {
	roles := config.ProjectRoleConfigs(r.Config(), projectID)
	return runtimeReviewerRecoveryPolicy{
		includeDrafts:    roles.Reviewer.Discovery.Triggers.IncludeDrafts,
		stopOnApproved:   roles.Reviewer.Behavior.Loop.StopOnApproved,
		stopOnReadyLabel: roles.Reviewer.Behavior.Loop.StopOnReadyLabel,
		retry:            config.NormalizeReviewerRetryConfig(roles.Reviewer.Behavior.Retry),
	}
}

func (r *Runtime) currentReviewerLoginForRecovery(ctx context.Context, repositories *storage.Repositories, githubGateway *githubinfra.Gateway, loop storage.LoopRecord, latestRun *storage.RunRecord, policy runtimeReviewerRecoveryPolicy) (string, bool) {
	if githubGateway == nil || !policy.stopOnApproved || latestRun == nil || strings.TrimSpace(loop.ProjectID) == "" {
		return "", false
	}
	checkpoint := parseRuntimeReviewerCheckpoint(latestRun.CheckpointJSON)
	if checkpoint.Detail == nil || len(checkpoint.Detail.Reviews) == 0 {
		return "", false
	}
	project, err := repositories.Projects.GetByID(ctx, loop.ProjectID)
	if err != nil {
		if r.logger != nil {
			r.logger.Warn("failed to load project for reviewer recovery login refresh", map[string]any{"loopId": loop.ID, "projectId": loop.ProjectID, "error": err.Error()})
		}
		return "", false
	}
	if project == nil || strings.TrimSpace(project.RepoPath) == "" {
		return "", false
	}
	bound, bindErr := hostingidentity.Bind(ctx, r.Config(), loop.ProjectID, "reviewer")
	if bindErr != nil {
		return "", false
	}
	loginCtx, cancel := context.WithTimeout(bound, reviewerRecoveryLoginTimeout)
	defer cancel()
	login, err := githubGateway.GetCurrentUserLogin(loginCtx, project.RepoPath)
	if err != nil {
		if r.logger != nil {
			r.logger.Warn("failed to refresh reviewer login during recovery", map[string]any{"loopId": loop.ID, "projectId": loop.ProjectID, "error": err.Error()})
		}
		return "", false
	}
	login = strings.ToLower(strings.TrimSpace(login))
	if login == "" {
		return "", false
	}
	return login, true
}

func canRefreshReviewerLoginForRecovery(loop storage.LoopRecord, latestRun *storage.RunRecord) bool {
	return loop.Type == string(domain.LoopTypeReviewer) && loop.Status == "failed" && latestRun != nil && latestRun.Status == "failed"
}

func reviewerRecoveryNeedsFreshLogin(loop storage.LoopRecord, latestRun *storage.RunRecord, policy runtimeReviewerRecoveryPolicy) bool {
	if !canRefreshReviewerLoginForRecovery(loop, latestRun) || !policy.stopOnApproved || latestRun == nil {
		return false
	}
	checkpoint := parseRuntimeReviewerCheckpoint(latestRun.CheckpointJSON)
	return checkpoint.Detail != nil && len(checkpoint.Detail.Reviews) > 0
}

func shouldAutoRecoverFailedReviewerLoop(loop storage.LoopRecord, latestRun *storage.RunRecord, latestQueue *storage.QueueItemRecord, policy runtimeReviewerRecoveryPolicy) bool {
	if loop.Type != string(domain.LoopTypeReviewer) || loop.Status != "failed" || latestRun == nil || latestRun.Status != "failed" || latestQueue == nil || latestQueue.Status != "failed" {
		return false
	}
	meta := parseRuntimeJSONObject(loop.MetadataJSON)
	if manual, _ := meta["manual"].(bool); manual {
		return false
	}
	if !runtimeReviewerLoopEnabled(meta) {
		return false
	}
	loopMeta := runtimeReviewerLoopMetadata(meta)
	if reason, _ := runtimeStringFromAny(loopMeta["terminationReason"]); reason != "" && !isDeprecatedReviewerLoopBudgetReason(reason) {
		return false
	}
	policy.retry = config.NormalizeReviewerRetryConfig(policy.retry)
	if runtimeIntFromAny(loopMeta["autoRecoveryAttempts"]) >= policy.retry.AutoRecoveryMaxAttempts {
		return false
	}
	checkpoint := parseRuntimeReviewerCheckpoint(latestRun.CheckpointJSON)
	queueKind := derefString(latestQueue.LastErrorKind)
	queueMessage := derefString(latestQueue.LastError)
	resumePolicy := loops.NormalizeResumePolicy(queueKind, checkpoint.ResumePolicy)
	if loops.SuppressesAutonomousRecovery(queueKind, resumePolicy) {
		return false
	}
	if checkpoint.Detail == nil {
		return false
	}
	if strings.ToLower(strings.TrimSpace(checkpoint.Detail.State)) != "open" {
		return false
	}
	if !policy.includeDrafts && checkpoint.Detail.IsDraft {
		return false
	}
	currentLogin := checkpoint.Detail.CurrentLogin
	if strings.TrimSpace(policy.currentLogin) != "" {
		currentLogin = policy.currentLogin
	}
	if policy.stopOnApproved && runtimeReviewerCheckpointApprovedForRecovery(checkpoint.Detail.Reviews, currentLogin, checkpoint.Detail.HeadSHA, checkpoint.Detail.ReviewDecision) {
		return false
	}
	if policy.stopOnReadyLabel && specpr.HasLabel(checkpoint.Detail.Labels, specpr.ReadyLabel) {
		return false
	}
	failureSummary := firstNonEmpty(derefString(latestRun.Summary), derefString(latestRun.ErrorMessage), queueMessage)
	return (queueKind == loops.FailureKindRetryableAfterResume && (resumePolicy == loops.ResumePolicyRestartFromDiscover || resumePolicy == "rerun_review")) || isRuntimeRetryableTransientWithRemainingAttempts(*latestQueue) || runtimeRecoverableEnhancedTransient(policy.retry, *latestQueue, failureSummary) || (isKnownReviewerRediscoveryGuardrail(failureSummary) && isRuntimeReviewerRediscoveryRunStep(latestRun))
}

func requeueFailedReviewerQueueItemForRecovery(ctx context.Context, repositories *storage.Repositories, loopID string, latestQueue *storage.QueueItemRecord, queuedAt string, policy runtimeReviewerRecoveryPolicy, matchedMessage string) (int64, error) {
	if latestQueue != nil && (isRuntimeRetryableTransientWithRemainingAttempts(*latestQueue) || runtimeRecoverableEnhancedTransient(policy.retry, *latestQueue, matchedMessage)) {
		return repositories.Queue.RequeueFailedByIDWithAttempts(ctx, loopID, latestQueue.ID, queuedAt, latestQueue.Attempts)
	}
	if latestQueue == nil {
		return 0, nil
	}
	return repositories.Queue.RequeueFailedByID(ctx, loopID, latestQueue.ID, queuedAt)
}

// requeueFailedReviewerWithSharedGuards requeues a failed reviewer under the
// same per-loop + same-target locks as API discard+retry, so deferred/startup
// recovery cannot activate a PR worktree sibling between discard preflight and
// git reset/clean. didRequeue is false when eligibility no longer holds under
// the lock (no error).
func requeueFailedReviewerWithSharedGuards(ctx context.Context, repositories *storage.Repositories, loop storage.LoopRecord, latestQueue *storage.QueueItemRecord, nowISO string, policy runtimeReviewerRecoveryPolicy, latestRun *storage.RunRecord) (didRequeue bool, recoveredQueueItems int64, err error) {
	unlock := LockLoopRequeue(loop.ID)
	defer unlock()
	unlockTarget := LockLoopTarget(LoopTargetGuardKeyFromRecord(loop))
	defer unlockTarget()

	// Re-check eligibility under the lock: discard/retry may have already
	// requeued or otherwise changed status while we waited.
	current, err := repositories.Loops.GetByID(ctx, loop.ID)
	if err != nil {
		return false, 0, err
	}
	if current == nil || !shouldAutoRecoverFailedReviewerLoop(*current, latestRun, latestQueue, policy) {
		return false, 0, nil
	}
	failureSummary := firstNonEmpty(derefString(latestRun.Summary), derefString(latestRun.ErrorMessage), derefString(latestQueue.LastError))
	recoveredQueueItems, err = requeueFailedReviewerQueueItemForRecovery(ctx, repositories, loop.ID, latestQueue, nowISO, policy, failureSummary)
	if err != nil {
		return false, 0, err
	}
	if recoveredQueueItems == 0 {
		active, activeErr := repositories.Queue.FindActiveByLoopID(ctx, loop.ID)
		if activeErr != nil {
			return false, 0, activeErr
		}
		if active == nil {
			return false, 0, fmt.Errorf("reviewer recovery did not requeue failed queue item %s for loop %s", latestQueue.ID, loop.ID)
		}
	}
	requeuedLoop := autoRecoveredReviewerLoop(*current, nowISO)
	if err := repositories.Loops.Upsert(ctx, requeuedLoop); err != nil {
		return false, 0, err
	}
	return true, recoveredQueueItems, nil
}

func isRuntimeRetryableTransientWithRemainingAttempts(queue storage.QueueItemRecord) bool {
	if derefString(queue.LastErrorKind) != "retryable_transient" {
		return false
	}
	return runtimeQueueHasRemainingAttempts(queue)
}

func runtimeRecoverableEnhancedTransient(policy config.ReviewerRetryConfig, queue storage.QueueItemRecord, message string) bool {
	policy = config.NormalizeReviewerRetryConfig(policy)
	return policy.RecoverExistingMatchedFailures && runtimeQueueHasRemainingAttempts(queue) && config.ReviewerRetryMessageMatches(policy, message)
}

func runtimeQueueHasRemainingAttempts(queue storage.QueueItemRecord) bool {
	return true
}

func autoRecoveredReviewerLoop(loop storage.LoopRecord, nowISO string) storage.LoopRecord {
	updated := loop
	updated.Status = "queued"
	updated.NextRunAt = stringPtr(nowISO)
	updated.UpdatedAt = nowISO
	meta := parseRuntimeJSONObject(updated.MetadataJSON)
	loopMeta := runtimeReviewerLoopMetadata(meta)
	loopMeta["status"] = "active"
	loopMeta["lastStatus"] = "auto_recovered"
	loopMeta["autoRecoveryAttempts"] = runtimeIntFromAny(loopMeta["autoRecoveryAttempts"]) + 1
	delete(loopMeta, "terminationReason")
	removeDeprecatedReviewerLoopBudgetMetadata(loopMeta)
	meta["loop"] = loopMeta
	encoded, err := json.Marshal(meta)
	if err == nil {
		text := string(encoded)
		updated.MetadataJSON = &text
	}
	return updated
}

func parseRuntimeReviewerCheckpoint(value *string) runtimeReviewerCheckpoint {
	if value == nil || strings.TrimSpace(*value) == "" {
		return runtimeReviewerCheckpoint{}
	}
	var checkpoint runtimeReviewerCheckpoint
	_ = json.Unmarshal([]byte(*value), &checkpoint)
	return checkpoint
}

func parseRuntimeJSONObject(value *string) map[string]any {
	if value == nil || strings.TrimSpace(*value) == "" {
		return map[string]any{}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(*value), &decoded); err != nil || decoded == nil {
		return map[string]any{}
	}
	return decoded
}

func runtimeReviewerLoopMetadata(meta map[string]any) map[string]any {
	loopMeta, _ := meta["loop"].(map[string]any)
	if loopMeta == nil {
		loopMeta = map[string]any{}
	}
	return loopMeta
}

func runtimeReviewerLoopEnabled(meta map[string]any) bool {
	if enabled, ok := meta["followUpdates"].(bool); ok {
		return enabled
	}
	if loopMeta, ok := meta["loop"].(map[string]any); ok {
		if enabled, ok := loopMeta["enabled"].(bool); ok {
			return enabled
		}
	}
	return false
}

func runtimeIntFromAny(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

func runtimeStringFromAny(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

func runtimeHasApprovedReviewByAuthorForHead(reviews []map[string]any, login string, headSHA string) bool {
	login = strings.ToLower(strings.TrimSpace(login))
	headSHA = strings.TrimSpace(headSHA)
	if login == "" || headSHA == "" {
		return false
	}
	for _, review := range reviews {
		author, ok := review["author"].(map[string]any)
		if !ok {
			continue
		}
		authorLogin, ok := runtimeStringFromAny(author["login"])
		if !ok || strings.ToLower(strings.TrimSpace(authorLogin)) != login {
			continue
		}
		state, _ := runtimeStringFromAny(review["state"])
		if !strings.EqualFold(strings.TrimSpace(state), "APPROVED") {
			continue
		}
		commit, ok := review["commit"].(map[string]any)
		if !ok {
			continue
		}
		if oid, ok := runtimeStringFromAny(commit["oid"]); ok && strings.TrimSpace(oid) == headSHA {
			return true
		}
	}
	return false
}

func runtimeReviewerCheckpointApprovedForRecovery(reviews []map[string]any, login string, headSHA string, reviewDecision string) bool {
	if runtimeHasApprovedReviewByAuthorForHead(reviews, login, headSHA) {
		return true
	}
	return false
}

func isDeprecatedReviewerLoopBudgetReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "max_iterations_per_pr", "max_iterations_per_head", "max_wall_clock", "max_consecutive_failures", "max_agent_executions_per_pr":
		return true
	default:
		return false
	}
}

func removeDeprecatedReviewerLoopBudgetMetadata(loopMeta map[string]any) {
	for _, key := range deprecatedReviewerLoopBudgetMetadataKeys {
		delete(loopMeta, key)
	}
	reason, _ := runtimeStringFromAny(loopMeta["terminationReason"])
	if isDeprecatedReviewerLoopBudgetReason(reason) {
		delete(loopMeta, "terminationReason")
		status, _ := runtimeStringFromAny(loopMeta["status"])
		if status == "failed" || status == "terminated" {
			loopMeta["status"] = "active"
		}
	}
}

var deprecatedReviewerLoopBudgetMetadataKeys = []string{
	"maxIterationsPerPR",
	"maxIterationsPerHead",
	"maxWallClockSeconds",
	"maxConsecutiveFailures",
	"maxAgentExecutionsPerPR",
}

func isKnownReviewerRediscoveryGuardrail(message string) bool {
	return strings.Contains(message, "PR head changed before publish") || strings.Contains(message, "review request removed before publish")
}

func isRuntimeReviewerRediscoveryRunStep(run *storage.RunRecord) bool {
	if run == nil || run.CurrentStep == nil {
		return false
	}
	switch strings.TrimSpace(*run.CurrentStep) {
	case "publish", "review", "thread_resolution":
		return true
	default:
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func shouldRequeueLoop(loop storage.LoopRecord, latestRun *storage.RunRecord, latestRunHasLiveAgent bool) bool {
	if terminalReviewerRecoveryMetadataStatus(loop) != "" {
		return false
	}
	// paused + awaiting_human + human_takeover are deliberately parked: a human
	// paused it, the agent is waiting for an answer, or a human is driving its
	// session via takeover. Recovery must NOT re-queue them (the killed run looks
	// "interrupted", but that's expected) — only an explicit resume does.
	if loop.Status == "paused" || loop.Status == string(domain.LoopStatusAwaitingHuman) || loop.Status == string(domain.LoopStatusHumanTakeover) {
		return false
	}
	if loop.Status == "completed" || loop.Status == "failed" || loop.Status == "terminated" || loop.Status == "stopped" {
		return false
	}
	if latestRun == nil {
		return loop.Status == "running"
	}
	if latestRun.Status == string(domain.RunStatusRunning) && latestRunHasLiveAgent {
		return false
	}

	return loop.Status == "running" || latestRun.Status == "interrupted"
}

func derefRunID(run *storage.RunRecord) string {
	if run == nil {
		return ""
	}
	return run.ID
}

func terminalReviewerRecoveryMetadataStatus(loop storage.LoopRecord) string {
	if loop.Type != string(domain.LoopTypeReviewer) || loop.MetadataJSON == nil || strings.TrimSpace(*loop.MetadataJSON) == "" {
		return ""
	}
	meta := parseRuntimeJSONObject(loop.MetadataJSON)
	loopMeta := runtimeReviewerLoopMetadata(meta)
	removeDeprecatedReviewerLoopBudgetMetadata(loopMeta)
	status, _ := runtimeStringFromAny(loopMeta["status"])
	if status == "terminated" || status == "stopped" {
		return status
	}
	return ""
}

func normalizeTerminalReviewerLoopForRecovery(ctx context.Context, repositories *storage.Repositories, loop storage.LoopRecord, latestRun *storage.RunRecord, nowISO string) (bool, bool, error) {
	terminalReviewerStatus := terminalReviewerRecoveryMetadataStatus(loop)
	if terminalReviewerStatus == "" {
		return false, false, nil
	}
	cancelReason := "reviewer terminal metadata recovered during runtime recovery"
	cancelledQueueItems, err := repositories.Queue.CancelByLoop(ctx, loop.ID, nowISO, &cancelReason)
	if err != nil {
		return true, false, err
	}
	if loop.Status != terminalReviewerStatus || loop.NextRunAt != nil || cancelledQueueItems > 0 {
		normalizedLoop := loop
		normalizedLoop.Status = terminalReviewerStatus
		normalizedLoop.NextRunAt = nil
		if latestRun != nil {
			normalizedLoop.LastRunAt = coalesceString(latestRun.EndedAt, stringPtr(latestRun.StartedAt), loop.LastRunAt)
		}
		normalizedLoop.UpdatedAt = nowISO
		if err := repositories.Loops.Upsert(ctx, normalizedLoop); err != nil {
			return true, false, err
		}
		latestRunStatus := ""
		if latestRun != nil {
			latestRunStatus = latestRun.Status
		}
		if err := appendSystemEvent(ctx, repositories, storage.EventLogRecord{
			ID:         newRuntimeEventID(),
			EventType:  "looperd.recovery.reviewer_terminal_metadata_normalized",
			LoopID:     stringPtr(loop.ID),
			EntityType: stringPtr("loop"),
			EntityID:   stringPtr(loop.ID),
			PayloadJSON: mustMarshalJSON(map[string]any{
				"previousStatus":      loop.Status,
				"recoveredStatus":     normalizedLoop.Status,
				"latestRunStatus":     latestRunStatus,
				"cancelledQueueItems": cancelledQueueItems,
			}),
			CreatedAt: nowISO,
		}); err != nil {
			return true, false, err
		}
		return true, true, nil
	}
	return true, false, nil
}

func normalizeStaleQueuedLoopStatus(loop storage.LoopRecord, latestRun storage.RunRecord) string {
	if status := terminalReviewerRecoveryMetadataStatus(loop); status != "" {
		return status
	}

	switch latestRun.Status {
	case "success":
		return "completed"
	case "interrupted", "running":
		return "interrupted"
	default:
		return "paused"
	}
}

func latestQueueIsManualIntervention(queue *storage.QueueItemRecord) bool {
	return queue != nil && (queue.Status == "manual_intervention" || (queue.LastErrorKind != nil && *queue.LastErrorKind == "manual_intervention"))
}

func derefRunOrZero(run *storage.RunRecord) storage.RunRecord {
	if run == nil {
		return storage.RunRecord{}
	}
	return *run
}

func mustMarshalJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func stringPtr(value string) *string {
	return &value
}

func coalesceString(values ...*string) *string {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func stringOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func newRuntimeEventID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("runtime_%d", time.Now().UTC().UnixNano())
	}
	return "runtime_" + hex.EncodeToString(raw)
}
