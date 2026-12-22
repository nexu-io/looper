package runtime

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// AdmissionState is the single authoritative live-daemon admission state
// (ADR-0015 R1 / issue #575). HTTP mutation readiness and scheduler work
// (full tick: discovery/HITL/claims/stale-reconcile) are projections of this
// state — not a second ready flag.
//
// Trade-off (AGENTS.md new-concept gate):
//
// Failure prevented: mid-rollout dual ready flags (ownershipAcquired vs HTTP/
// scheduler gates) that disagree, admitting mutations or enqueueing work while
// recovery is incomplete or shutdown has begun; recovery inventing cleanliness
// from reusable PIDs without a single closed admission Authority.
//
// Costs / new edge cases: sticky degraded until process restart; startup window
// where reads work but all mutations and work-producing ticks no-op; shutdown
// must BeginShutdown before storage close; every new work-producing path must
// call AllowMutations/AllowClaim (audited under #580); more
// manual_intervention quarantine instead of aggressive auto-clean.
//
// Why simpler alternatives are insufficient: a boolean ready flag next to
// ownershipAcquired re-creates dual Authority; gating only ClaimNext* leaves
// discovery/HITL/reconcile free to mutate queue storage while admission is
// closed; trusting SQLite or PID probes as live Authority lags and is not
// atomic with admission decisions.
//
// Legal transitions (monotonic / legal only):
//
//	starting  → ready | stopping | degraded
//	ready     → draining | stopping | degraded
//	draining  → ready | stopping | degraded
//	degraded  → stopping          (sticky until process restart; no ready)
//	stopping  → (none)            (terminal for this process lifetime)
//
// draining stops new work admission (AllowMutations / AllowClaim / WithAllowWork)
// while keeping already-claimed operations running and eligible to spawn agents
// (AllowSpawn). Unlike degraded/stopping, draining does not cancel producer loop
// contexts, so draining → ready (ResumeFromDrain) cleanly resumes scheduling.
//
// any → degraded is sticky until process restart. There is no ClearDegraded:
// Runtime.MarkDegraded cancels producer contexts (scheduler, cleanup, webhook
// execute), so reopening admission without restart would leave a ready-looking
// daemon with permanently dead work producers.
type AdmissionState string

const (
	AdmissionStarting AdmissionState = "starting"
	AdmissionReady    AdmissionState = "ready"
	AdmissionDraining AdmissionState = "draining"
	AdmissionStopping AdmissionState = "stopping"
	AdmissionDegraded AdmissionState = "degraded"
)

// ErrAdmissionNotReady is returned when a mutation or queue claim is refused
// because admission is not ready.
var (
	ErrAdmissionNotReady    = errors.New("daemon admission is not ready")
	ErrAdmissionDraining    = errors.New("daemon admission is draining")
	ErrAdmissionStopping    = errors.New("daemon admission is stopping")
	ErrAdmissionDegraded    = errors.New("daemon admission is degraded")
	ErrAdmissionIllegalMove = errors.New("illegal admission state transition")
)

// Admission is the single Authority for live daemon admission.
// All gates must call AllowMutations / AllowClaim under the same mutex as
// state reads so there is no check-then-act dual flag that can disagree.
// Deletion attempt: remove separate ownershipAcquired readiness and trust only
// agent/process signals — insufficient for multi-PR rollout because recovery
// and ingress need a process-lifetime closed gate before Supervisor ownership.
type Admission struct {
	mu             sync.Mutex
	state          AdmissionState
	reason         string
	drainStartedAt *time.Time
	epoch          uint64
	sealedByDrain  bool
}

// NewAdmission starts in starting; recovery/CompleteStartup must move it to ready.
func NewAdmission() *Admission {
	return &Admission{state: AdmissionStarting}
}

// State returns the current admission state.
func (a *Admission) State() AdmissionState {
	if a == nil {
		return AdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// Reason returns the last transition reason (empty when unset).
func (a *Admission) Reason() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reason
}

// IsSealedByDrain reports whether admission transitioned to stopping via
// SealDrainForShutdownIf (rather than an external SIGTERM/BeginShutdown).
func (a *Admission) IsSealedByDrain() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state == AdmissionStopping && a.sealedByDrain
}

// DrainSnapshot atomically returns admission state, reason, drain start time,
// and the transition epoch. Callers comparing epochs before and after reading
// external counters can detect concurrent state changes without holding a.mu
// across other locks.
func (a *Admission) DrainSnapshot() (AdmissionState, string, *time.Time, uint64) {
	if a == nil {
		return AdmissionStopping, "", nil, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var startedCopy *time.Time
	if a.drainStartedAt != nil {
		ts := *a.drainStartedAt
		startedCopy = &ts
	}
	return a.state, a.reason, startedCopy, a.epoch
}

// legalAdmissionTransition documents the allowed graph in code.
func legalAdmissionTransition(from, to AdmissionState) bool {
	if from == to {
		return true
	}
	switch from {
	case AdmissionStarting:
		return to == AdmissionReady || to == AdmissionStopping || to == AdmissionDegraded
	case AdmissionReady:
		return to == AdmissionDraining || to == AdmissionStopping || to == AdmissionDegraded
	case AdmissionDraining:
		return to == AdmissionReady || to == AdmissionStopping || to == AdmissionDegraded
	case AdmissionDegraded:
		// Sticky until process restart: only stopping is legal (no ready reopen).
		return to == AdmissionStopping
	case AdmissionStopping:
		return false
	default:
		return false
	}
}

// applyTransitionLocked applies a validated transition while holding a.mu.
func (a *Admission) applyTransitionLocked(to AdmissionState, reason string, now time.Time) {
	changed := a.state != to
	a.state = to
	if changed {
		a.epoch++
	}
	if to == AdmissionDraining {
		if a.drainStartedAt == nil {
			ts := now.UTC()
			a.drainStartedAt = &ts
		}
		if reason != "" {
			a.reason = reason
		} else if changed && a.reason == "" {
			a.reason = "operator drain requested"
		}
		return
	}
	a.drainStartedAt = nil
	if reason != "" {
		a.reason = reason
	}
}

// Transition applies a legal state change. Illegal moves return
// ErrAdmissionIllegalMove without changing state.
func (a *Admission) Transition(to AdmissionState, reason string) error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !legalAdmissionTransition(a.state, to) {
		return fmt.Errorf("%w: %s → %s", ErrAdmissionIllegalMove, a.state, to)
	}
	a.applyTransitionLocked(to, reason, time.Now().UTC())
	return nil
}

// MarkReady is strictly starting → ready after CompleteStartup recovery
// finishes (idempotent when already ready). Reopening from draining must use
// ResumeFromDrain.
func (a *Admission) MarkReady(reason string) error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == AdmissionReady {
		if reason != "" {
			a.reason = reason
		}
		return nil
	}
	if a.state != AdmissionStarting {
		return fmt.Errorf("%w: %s → %s", ErrAdmissionIllegalMove, a.state, AdmissionReady)
	}
	a.applyTransitionLocked(AdmissionReady, reason, time.Now().UTC())
	return nil
}

// BeginDrain transitions ready → draining (idempotent when already draining).
// New work admission closes without canceling producer loop contexts so
// in-flight operations can complete cleanly or resume via ResumeFromDrain.
func (a *Admission) BeginDrain(reason string) error {
	return a.BeginDrainAt(reason, time.Now().UTC())
}

// BeginDrainAt transitions ready → draining using the caller-supplied timestamp.
// Idempotent when already draining: preserves the original drainStartedAt, and
// preserves the existing reason when reason is empty.
func (a *Admission) BeginDrainAt(reason string, now time.Time) error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == AdmissionDraining {
		if reason != "" {
			a.reason = reason
		}
		return nil
	}
	if a.state != AdmissionReady {
		return fmt.Errorf("%w: %s → %s", ErrAdmissionIllegalMove, a.state, AdmissionDraining)
	}
	if reason == "" {
		reason = "operator drain requested"
	}
	a.applyTransitionLocked(AdmissionDraining, reason, now)
	return nil
}

// ResumeFromDrain transitions draining → ready (idempotent when already ready).
// Refuses starting, degraded, and stopping so undrain cannot bypass startup
// recovery or clear sticky degradation.
func (a *Admission) ResumeFromDrain(reason string) error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == AdmissionReady {
		return nil
	}
	if a.state != AdmissionDraining {
		return fmt.Errorf("%w: %s → %s", ErrAdmissionIllegalMove, a.state, AdmissionReady)
	}
	a.applyTransitionLocked(AdmissionReady, reason, time.Now().UTC())
	return nil
}

// SealDrainForShutdownIf atomically transitions draining → stopping only if
// admission is still draining at expectedEpoch and check() (when non-nil)
// returns true. Returns (false, nil) when state/epoch match but check()
// reports transient in-flight work; returns ErrAdmissionIllegalMove when
// admission left draining or epoch changed (e.g. concurrent undrain).
func (a *Admission) SealDrainForShutdownIf(expectedEpoch uint64, reason string, check func() bool) (bool, error) {
	if a == nil {
		return false, ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state != AdmissionDraining || a.epoch != expectedEpoch {
		return false, fmt.Errorf("%w: cannot seal drain from %s (epoch %d != %d)", ErrAdmissionIllegalMove, a.state, a.epoch, expectedEpoch)
	}
	if check != nil && !check() {
		return false, nil
	}
	if reason == "" {
		reason = "drain sealed for shutdown"
	}
	a.applyTransitionLocked(AdmissionStopping, reason, time.Now().UTC())
	a.sealedByDrain = true
	return true, nil
}

// SealDrainForShutdown atomically transitions draining → stopping at expectedEpoch.
func (a *Admission) SealDrainForShutdown(expectedEpoch uint64, reason string) error {
	_, err := a.SealDrainForShutdownIf(expectedEpoch, reason, nil)
	return err
}

// BeginShutdown is ready|starting|degraded|draining → stopping. Idempotent when already stopping.
func (a *Admission) BeginShutdown(reason string) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == AdmissionStopping {
		if reason != "" {
			a.reason = reason
		}
		return nil
	}
	if !legalAdmissionTransition(a.state, AdmissionStopping) {
		return fmt.Errorf("%w: %s → %s", ErrAdmissionIllegalMove, a.state, AdmissionStopping)
	}
	a.applyTransitionLocked(AdmissionStopping, reason, time.Now().UTC())
	return nil
}

// MarkDegraded is sticky until process restart (degraded → ready is illegal).
// Recovery is restart looperd; Runtime.MarkDegraded also cancels work producers.
func (a *Admission) MarkDegraded(reason string) error {
	return a.Transition(AdmissionDegraded, reason)
}

// TransitionThen applies a legal state change and runs then while still holding
// a.mu. Runtime.MarkDegraded / BeginShutdown use this so cancelWorkProducers
// runs in the same critical section as the closed transition — there is no
// window where admission is already closed but producer cancel has not run yet
// (worktree cleanup could otherwise start git worktree remove after close).
// then must not call back into Admission methods that take a.mu (would deadlock).
func (a *Admission) TransitionThen(to AdmissionState, reason string, then func()) error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !legalAdmissionTransition(a.state, to) {
		return fmt.Errorf("%w: %s → %s", ErrAdmissionIllegalMove, a.state, to)
	}
	a.applyTransitionLocked(to, reason, time.Now().UTC())
	if then != nil {
		then()
	}
	return nil
}

// BeginShutdownThen is BeginShutdown plus a then callback still holding a.mu
// after the stopping transition (or when already stopping).
func (a *Admission) BeginShutdownThen(reason string, then func()) error {
	if a == nil {
		if then != nil {
			then()
		}
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == AdmissionStopping {
		if reason != "" {
			a.reason = reason
		}
		if then != nil {
			then()
		}
		return nil
	}
	if !legalAdmissionTransition(a.state, AdmissionStopping) {
		return fmt.Errorf("%w: %s → %s", ErrAdmissionIllegalMove, a.state, AdmissionStopping)
	}
	a.applyTransitionLocked(AdmissionStopping, reason, time.Now().UTC())
	if then != nil {
		then()
	}
	return nil
}

// AllowMutations is the atomic gate for HTTP mutating ingress. Callers must
// treat a nil error as admission to mutate; there is no separate ready flag.
func (a *Admission) AllowMutations() error {
	return a.allowWork()
}

// AllowClaim is the atomic gate for work-producing scheduler activity (full
// tick and each durable ClaimNext*). Same Authority as AllowMutations — a
// projection, not a second decision.
func (a *Admission) AllowClaim() error {
	return a.allowWork()
}

// WithAllowWork runs fn only when admission currently allows work, holding the
// same mutex as AllowMutations/AllowClaim for the full duration of fn. Use this
// for check-then-act sections (e.g. webhook accept + enqueue) so MarkDegraded
// and BeginShutdown cannot interleave between the gate and the mutation.
// fn must not call back into Admission methods that take a.mu (would deadlock).
func (a *Admission) WithAllowWork(fn func()) error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.allowWorkLocked(); err != nil {
		return err
	}
	if fn != nil {
		fn()
	}
	return nil
}

func (a *Admission) allowWork() error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.allowWorkLocked()
}

// WithAllowHTTPMutation runs fn only when HTTP mutations are admitted (ready,
// or draining when allowDuringDrain is true for work-reducing operator controls).
// Holding a.mu across fn lets callers increment in-flight mutation counters
// atomically with BeginDrain and SealDrainForShutdownIf without counting
// rejected requests.
func (a *Admission) WithAllowHTTPMutation(allowDuringDrain bool, fn func()) error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == AdmissionDraining && allowDuringDrain {
		if fn != nil {
			fn()
		}
		return nil
	}
	if err := a.allowWorkLocked(); err != nil {
		return err
	}
	if fn != nil {
		fn()
	}
	return nil
}

// AllowSpawn is the atomic gate for agent process spawns inside already-claimed
// operations. Unlike AllowClaim, draining permits already-claimed operations to
// finish spawning agents while starting, stopping, and degraded refuse.
func (a *Admission) AllowSpawn() error {
	if a == nil {
		return ErrAdmissionStopping
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch a.state {
	case AdmissionReady, AdmissionDraining:
		return nil
	case AdmissionStopping:
		return ErrAdmissionStopping
	case AdmissionDegraded:
		return ErrAdmissionDegraded
	default:
		return ErrAdmissionNotReady
	}
}

func (a *Admission) allowWorkLocked() error {
	switch a.state {
	case AdmissionReady:
		return nil
	case AdmissionDraining:
		return ErrAdmissionDraining
	case AdmissionStopping:
		return ErrAdmissionStopping
	case AdmissionDegraded:
		return ErrAdmissionDegraded
	default:
		return ErrAdmissionNotReady
	}
}

// AllowsReads reports whether read-only HTTP may proceed. Reads remain
// available in starting, ready, stopping, and degraded.
func (a *Admission) AllowsReads() bool {
	return true
}

// IsReady is a projection helper for status surfaces. Prefer AllowMutations /
// AllowClaim for gates so state and decision cannot diverge.
func (a *Admission) IsReady() bool {
	return a.State() == AdmissionReady
}
