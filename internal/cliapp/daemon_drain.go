package cliapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/nexu-io/looper/internal/config"
	pkgapi "github.com/nexu-io/looper/pkg/api"
	"github.com/spf13/cobra"
)

const daemonDrainPollInterval = 500 * time.Millisecond

type daemonDrainStatus struct {
	Draining              bool                       `json:"draining"`
	Drained               bool                       `json:"drained"`
	Sealed                bool                       `json:"sealed,omitempty"`
	PID                   int                        `json:"pid,omitempty"`
	Epoch                 uint64                     `json:"epoch,omitempty"`
	AdmissionState        string                     `json:"admissionState"`
	Reason                string                     `json:"reason,omitempty"`
	StartedAt             *string                    `json:"startedAt,omitempty"`
	ContainmentError      string                     `json:"containmentError,omitempty"`
	ActiveTasks           int                        `json:"activeTasks"`
	WorktreeCleanupActive bool                       `json:"worktreeCleanupActive,omitempty"`
	InFlight              daemonDrainInFlightSummary `json:"inFlight"`
}

type daemonDrainInFlightSummary struct {
	PendingOperations int `json:"pendingOperations"`
	BoundOperations   int `json:"boundOperations"`
	PendingSpawns     int `json:"pendingSpawns"`
	LiveExecutions    int `json:"liveExecutions"`
	NonAgentTracked   int `json:"nonAgentTracked"`
	WebhookPending    int `json:"webhookPending,omitempty"`
	SchedulerPasses   int `json:"schedulerPasses,omitempty"`
	HTTPMutations     int `json:"httpMutations,omitempty"`
	ModelProbes       int `json:"modelProbes,omitempty"`
	DeferredRecovery  int `json:"deferredRecovery,omitempty"`
	HumanAttention    int `json:"humanAttention,omitempty"`
}

type daemonDrainRequestBody struct {
	Reason        string `json:"reason,omitempty"`
	Seal          bool   `json:"seal,omitempty"`
	ExpectedEpoch uint64 `json:"expectedEpoch,omitempty"`
	ExpectedPID   int    `json:"expectedPid,omitempty"`
}

type drainStopOptions struct {
	drain   bool
	timeout time.Duration
}

func parseDrainStopFlags(cmd *cobra.Command) (drainStopOptions, error) {
	drain := getBoolFlag(cmd, "drain")
	timeoutRaw := strings.TrimSpace(getStringFlag(cmd, "timeout"))
	if !drain && timeoutRaw != "" {
		return drainStopOptions{}, fmt.Errorf("--timeout requires --drain")
	}
	timeout, err := parseOptionalDrainTimeout(timeoutRaw)
	if err != nil {
		return drainStopOptions{}, err
	}
	return drainStopOptions{drain: drain, timeout: timeout}, nil
}

func (r *commandRuntime) drainClientFromLoaded(loaded config.LoadedFileConfig, localOnly bool) (*DaemonAPIClient, bool) {
	if localOnly {
		return r.localAPIClientFromLoaded(loaded), true
	}
	return r.apiClientFromLoaded(loaded), false
}

func explicitConfigFlagValue(argv []string) string {
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--config=") {
			return strings.TrimSpace(strings.TrimPrefix(arg, "--config="))
		}
		if arg == "--config" && i+1 < len(argv) {
			return strings.TrimSpace(argv[i+1])
		}
	}
	return ""
}

func shellQuoteArg(value string) string {
	if value == "" {
		return "''"
	}
	safe := true
	for _, r := range value {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '/' || r == '.' || r == '_' || r == '-' || r == ':' || r == '@' || r == '~') {
			safe = false
			break
		}
	}
	if safe {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (r *commandRuntime) recoveryHintCommands(loaded config.LoadedFileConfig, client *DaemonAPIClient, localTarget bool) (drainCmd string, undrainCmd string) {
	suffix := ""
	if localTarget && client != nil && loaded.Config.Server.BaseURL != nil {
		base := strings.TrimRight(strings.TrimSpace(*loaded.Config.Server.BaseURL), "/")
		if base != "" && base != strings.TrimRight(client.baseURL, "/") {
			suffix += " --local"
		}
	}
	if cfgArg := explicitConfigFlagValue(r.argv); cfgArg != "" {
		suffix += " --config " + shellQuoteArg(cfgArg)
	}
	return "looper daemon drain" + suffix, "looper daemon undrain" + suffix
}

func (r *commandRuntime) daemonDrain(cmd *cobra.Command, args []string) error {
	_ = args

	noWait := getBoolFlag(cmd, "no-wait")
	timeoutRaw := strings.TrimSpace(getStringFlag(cmd, "timeout"))
	if noWait && timeoutRaw != "" {
		return fmt.Errorf("--timeout cannot be combined with --no-wait")
	}
	timeout, err := parseOptionalDrainTimeout(timeoutRaw)
	if err != nil {
		return err
	}

	loaded, err := r.loadConfig()
	if err != nil {
		return err
	}
	localOnly := getBoolFlag(cmd, "local")
	client, usedLocal := r.drainClientFromLoaded(loaded, localOnly)
	reason := strings.TrimSpace(getStringFlag(cmd, "reason"))

	waitCtx := cmd.Context()
	var cancel context.CancelFunc
	if timeout > 0 {
		waitCtx, cancel = context.WithTimeout(cmd.Context(), timeout)
		defer cancel()
	}

	status, err := r.requestDaemonDrain(waitCtx, client, daemonDrainRequestBody{Reason: reason})
	if err != nil {
		if timeout > 0 && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			drainCmd, undrainCmd := r.recoveryHintCommands(loaded, client, usedLocal)
			return fmt.Errorf("timed out after %s starting daemon drain; inspect status or run `%s` / `%s`: %w", timeout, drainCmd, undrainCmd, err)
		}
		return err
	}
	if status.ContainmentError != "" {
		return formatContainmentDrainError(status.ContainmentError)
	}

	jsonMode := getBoolFlag(cmd, "json")
	if !noWait && !status.Drained {
		var progressOut io.Writer
		if !jsonMode {
			progressOut = cmd.OutOrStdout()
		}
		drainCmd, undrainCmd := r.recoveryHintCommands(loaded, client, usedLocal)
		status, err = r.waitForDaemonDrain(waitCtx, progressOut, client, status, status.Epoch, timeout, drainCmd, undrainCmd)
		if err != nil {
			return err
		}
	}
	if !noWait && timeout > 0 && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
		drainCmd, undrainCmd := r.recoveryHintCommands(loaded, client, usedLocal)
		return fmt.Errorf("timed out after %s waiting for looperd to drain (%s); daemon remains in drain mode (run `%s` to keep waiting or `%s` to resume)", timeout, describeRemainingDrainWork(status), drainCmd, undrainCmd)
	}

	if jsonMode {
		return writeJSON(cmd.OutOrStdout(), status)
	}
	return writeHumanDaemonDrainStatus(cmd.OutOrStdout(), status)
}

func (r *commandRuntime) daemonUndrain(cmd *cobra.Command, args []string) error {
	_ = args

	loaded, err := r.loadConfig()
	if err != nil {
		return err
	}
	client, _ := r.drainClientFromLoaded(loaded, getBoolFlag(cmd, "local"))
	reason := strings.TrimSpace(getStringFlag(cmd, "reason"))

	var status daemonDrainStatus
	var body any
	if reason != "" {
		body = daemonDrainRequestBody{Reason: reason}
	}
	if err := client.Post(cmd.Context(), "/api/v1/daemon/undrain", body, &status); err != nil {
		return formatDrainAPIError(err)
	}

	if getBoolFlag(cmd, "json") {
		return writeJSON(cmd.OutOrStdout(), status)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Resumed looperd from drain (admissionState: %s)\n", status.AdmissionState)
	return err
}

type localDaemonStopTarget struct {
	mode          config.DaemonMode
	statePath     string
	state         *daemonLifecycleState
	pidFilePath   string
	hasPIDFile    bool
	pidFilePID    int
	livePID       int
	launchdLoaded bool
	running       bool
}

func (r *commandRuntime) resolveLocalDaemonStopTarget(ctx context.Context, loaded config.LoadedFileConfig, localClient *DaemonAPIClient) (localDaemonStopTarget, error) {
	statePath, err := r.resolveDaemonStatePath()
	if err != nil {
		return localDaemonStopTarget{}, err
	}
	state, err := r.readDaemonLifecycleState(statePath)
	if err != nil {
		return localDaemonStopTarget{}, err
	}
	pidFilePath, err := r.resolveDaemonPIDFilePath()
	if err != nil {
		return localDaemonStopTarget{}, err
	}
	pidFilePID, hasPIDFile := r.readPIDFile(pidFilePath)

	target := localDaemonStopTarget{
		mode:        config.DaemonModeForeground,
		statePath:   statePath,
		state:       state,
		pidFilePath: pidFilePath,
		hasPIDFile:  hasPIDFile,
		pidFilePID:  pidFilePID,
	}

	useLaunchd := (state != nil && state.Mode == config.DaemonModeLaunchd) ||
		(state == nil && !hasPIDFile && loaded.Config.Daemon.Mode == config.DaemonModeLaunchd)
	if useLaunchd {
		target.mode = config.DaemonModeLaunchd
		if r.platform() != "darwin" {
			return target, fmt.Errorf("daemon.mode=launchd is only supported on macOS; cannot inspect or stop launchd supervision on this platform")
		}
		launchctlPath, err := r.lookPath()("launchctl")
		if err != nil || strings.TrimSpace(launchctlPath) == "" {
			return target, fmt.Errorf("daemon.mode=launchd requires launchctl to inspect supervised looperd before draining")
		}
		label := launchdLooperdLabel
		if state != nil && state.Supervisor != nil && strings.TrimSpace(state.Supervisor.Label) != "" {
			label = state.Supervisor.Label
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		pid, loadedInLaunchd, err := r.inspectLaunchdService(ctx, launchctlPath, domain, label)
		if err != nil {
			return target, fmt.Errorf("cannot verify launchd daemon state before --drain: %w", err)
		}
		target.launchdLoaded = loadedInLaunchd
		target.livePID = pid
		if loadedInLaunchd {
			if pid <= 0 {
				return target, fmt.Errorf("launchd service %s is loaded but did not report a running PID; cannot verify daemon identity before --drain", label)
			}
			target.running = true
			return target, nil
		}
		// Confirmed not loaded in launchd; verify local API is also absent so
		// we never seal an unmanaged daemon and then boot out an unloaded service.
		isLooperd, err := r.probeLocalDaemonForDrain(ctx, localClient)
		if err != nil {
			return target, fmt.Errorf("cannot confirm local looperd is absent before --drain: %w", err)
		}
		if isLooperd {
			return target, fmt.Errorf("looperd is serving %s but is not loaded under launchd; stop or drain that process directly instead of launchd --drain", localClient.baseURL)
		}
		return target, nil
	}

	// Foreground mode: inspect both lifecycle state PID and PID file so stale
	// state never skips draining a live pidfile daemon (and vice versa).
	candidates := make([]int, 0, 2)
	if state != nil && state.PID > 0 {
		candidates = append(candidates, state.PID)
	}
	if hasPIDFile && pidFilePID > 0 && (len(candidates) == 0 || candidates[0] != pidFilePID) {
		candidates = append(candidates, pidFilePID)
	}

	livePIDs := make([]int, 0, len(candidates))
	for _, pid := range candidates {
		if !r.isProcessAlive(pid) {
			continue
		}
		isLooperd, err := r.isLooperdProcess(ctx, pid)
		if err != nil {
			return target, fmt.Errorf("inspect daemon pid %d before --drain: %w", pid, err)
		}
		if isLooperd {
			livePIDs = append(livePIDs, pid)
		}
	}
	if len(livePIDs) > 1 {
		return target, fmt.Errorf("conflicting live looperd PIDs found (state pid %d vs pid file %d); inspect running processes before stopping with --drain", state.PID, pidFilePID)
	}
	if len(livePIDs) == 1 {
		target.running = true
		target.livePID = livePIDs[0]
	}
	return target, nil
}

// probeLocalDaemonForDrain distinguishes a confirmed unreachable local port
// from timeouts, HTTP auth/server errors, or non-looperd services so --drain
// never fails open into stopping an active daemon.
func (r *commandRuntime) probeLocalDaemonForDrain(ctx context.Context, client *DaemonAPIClient) (bool, error) {
	payload, err := r.getJSONWithClient(ctx, client, "/api/v1/status")
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		var apiErr *DaemonAPIError
		if errors.As(err, &apiErr) && apiErr.Status > 0 {
			return false, fmt.Errorf("local API endpoint %s responded with status %d: %w", client.baseURL, apiErr.Status, err)
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return false, fmt.Errorf("timed out probing local API endpoint %s: %w", client.baseURL, err)
		}
		return false, nil
	}
	if !isLooperdStatusPayload(payload) {
		return false, fmt.Errorf("local API endpoint %s is occupied by a non-looperd service", client.baseURL)
	}
	return true, nil
}

func (r *commandRuntime) handleAbsentDaemonTarget(out io.Writer, target localDaemonStopTarget, startIfMissing bool) (bool, error) {
	if target.mode == config.DaemonModeLaunchd {
		if target.state != nil {
			now := time.Now().UTC()
			target.state.LastExit = &daemonLifecycleExitState{At: now, Reason: "launchd service not loaded", LogPath: target.state.Logs.Main}
			target.state.PID = 0
			_ = r.writeDaemonLifecycleState(target.statePath, *target.state)
		}
		if target.hasPIDFile {
			r.removePIDFile(target.pidFilePath)
		}
		if startIfMissing {
			if _, err := fmt.Fprintln(out, "No running launchd-supervised looperd found; starting daemon."); err != nil {
				return false, err
			}
			return false, nil
		}
		if _, err := fmt.Fprintln(out, "No running launchd-supervised looperd found; nothing to stop."); err != nil {
			return false, err
		}
		return false, nil
	}

	if target.hasPIDFile {
		r.removePIDFile(target.pidFilePath)
		if startIfMissing {
			if _, err := fmt.Fprintf(out, "Daemon pid %d is stale; starting daemon.\n", target.pidFilePID); err != nil {
				return false, err
			}
			return false, nil
		}
		if _, err := fmt.Fprintf(out, "Removed stale daemon pid file for pid %d\n", target.pidFilePID); err != nil {
			return false, err
		}
		return false, nil
	}
	if startIfMissing {
		if _, err := fmt.Fprintln(out, "No daemon pid file found; starting daemon."); err != nil {
			return false, err
		}
		return false, nil
	}
	if _, err := fmt.Fprintln(out, "No daemon pid file found; nothing to stop."); err != nil {
		return false, err
	}
	return false, nil
}

func (r *commandRuntime) stopDaemonWithDrain(ctx context.Context, out io.Writer, startIfMissing bool, reason string, timeout time.Duration) (bool, error) {
	loaded, err := r.loadConfig()
	if err != nil {
		return false, err
	}
	localClient := r.localAPIClientFromLoaded(loaded)
	target, err := r.resolveLocalDaemonStopTarget(ctx, loaded, localClient)
	if err != nil {
		return false, err
	}
	if !target.running {
		return r.handleAbsentDaemonTarget(out, target, startIfMissing)
	}

	waitCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	drainCmd, undrainCmd := r.recoveryHintCommands(loaded, localClient, true)

	sealed, err := r.drainAndSealDaemon(waitCtx, out, localClient, reason, target.livePID, timeout, drainCmd, undrainCmd)
	if err != nil {
		return false, err
	}
	if target.livePID > 0 && sealed.PID > 0 && sealed.PID != target.livePID {
		return false, fmt.Errorf("daemon PID changed during drain (expected pid %d, drained pid %d); refusing to signal a different process", target.livePID, sealed.PID)
	}
	if out != nil {
		_, _ = fmt.Fprintln(out, "looperd drained (0 active tasks).")
	}

	stopped, err := r.stopResolvedLocalDaemonTarget(ctx, out, loaded, target, startIfMissing)
	if err != nil {
		retryCmd := "looper daemon stop --drain"
		if startIfMissing {
			retryCmd = "looper daemon restart --drain"
		}
		if cfgArg := explicitConfigFlagValue(r.argv); cfgArg != "" {
			retryCmd += " --config " + shellQuoteArg(cfgArg)
		}
		return false, fmt.Errorf("%w (daemon is drained and sealed for shutdown; retry `%s` to complete shutdown)", err, retryCmd)
	}
	return stopped, nil
}

func (r *commandRuntime) drainAndSealDaemon(waitCtx context.Context, out io.Writer, client *DaemonAPIClient, reason string, expectedPID int, timeout time.Duration, drainCmd string, undrainCmd string) (daemonDrainStatus, error) {
	// Step 1: enter drain mode with expectedPID (without sealing yet) so the
	// daemon verifies identity BEFORE mutating admission state and returns the
	// drain generation epoch for conditional sealing.
	status, err := r.requestDaemonDrain(waitCtx, client, daemonDrainRequestBody{
		Reason:      reason,
		ExpectedPID: expectedPID,
	})
	if err != nil {
		if timeout > 0 && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			return daemonDrainStatus{}, fmt.Errorf("timed out after %s starting daemon drain; daemon may remain in drain mode (run `%s` to keep waiting or `%s` to resume): %w", timeout, drainCmd, undrainCmd, err)
		}
		return daemonDrainStatus{}, err
	}
	if expectedPID > 0 && status.PID > 0 && status.PID != expectedPID {
		return status, fmt.Errorf("daemon PID mismatch (expected pid %d, API served pid %d); refusing to drain or stop a different process", expectedPID, status.PID)
	}
	if status.ContainmentError != "" {
		return status, formatContainmentDrainError(status.ContainmentError)
	}
	// Idempotent recovery: if an earlier attempt sealed this daemon before
	// launchctl bootout or SIGTERM failed, proceed directly to stopping it.
	if status.Sealed {
		return status, nil
	}
	drainEpoch := status.Epoch

	// Step 2: wait for all in-flight work to finish within this exact drain generation.
	if !status.Drained {
		status, err = r.waitForDaemonDrain(waitCtx, out, client, status, drainEpoch, timeout, drainCmd, undrainCmd)
		if err != nil {
			return status, err
		}
	}
	if err := waitCtx.Err(); err != nil {
		return status, formatDrainWaitCancelError(err, timeout, status, drainCmd, undrainCmd)
	}

	// Step 3: conditionally seal draining → stopping at the exact drainEpoch
	// and expectedPID. Concurrent undrain or PID mismatch is rejected by the
	// daemon without mutating admission state.
	sealed, err := r.requestDaemonDrain(waitCtx, client, daemonDrainRequestBody{
		Reason:        reason,
		Seal:          true,
		ExpectedEpoch: drainEpoch,
		ExpectedPID:   expectedPID,
	})
	if err != nil {
		return status, fmt.Errorf("seal daemon drain before stop: %w", err)
	}
	if sealed.ContainmentError != "" {
		return sealed, formatContainmentDrainError(sealed.ContainmentError)
	}
	if !sealed.Sealed {
		if !sealed.Draining {
			if sealed.AdmissionState == "ready" {
				return sealed, fmt.Errorf("daemon drain was cancelled before stop (admissionState is now ready)")
			}
			return sealed, fmt.Errorf("daemon left drain mode unexpectedly before stop (admissionState: %s)", sealed.AdmissionState)
		}
		return sealed, fmt.Errorf("daemon still had in-flight work when sealing drain (%s); rerun `%s` or retry stop", describeRemainingDrainWork(sealed), drainCmd)
	}
	return sealed, nil
}

func (r *commandRuntime) stopResolvedLocalDaemonTarget(ctx context.Context, out io.Writer, loaded config.LoadedFileConfig, target localDaemonStopTarget, startIfMissing bool) (bool, error) {
	if target.mode == config.DaemonModeLaunchd {
		return r.stopLaunchdDaemon(ctx, out, loaded, target.state, startIfMissing)
	}
	return r.stopForegroundDaemonPID(out, loaded, target.livePID, target.pidFilePath, target.statePath, target.state, true)
}

func foregroundExitWaitTimeout(loaded config.LoadedFileConfig) time.Duration {
	const minWait = 2 * time.Second
	if loaded.Config.Daemon.ShutdownTimeoutMS > 0 {
		budget := time.Duration(loaded.Config.Daemon.ShutdownTimeoutMS)*time.Millisecond + 2*time.Second
		if budget > minWait {
			return budget
		}
	}
	return minWait
}

func (r *commandRuntime) stopForegroundDaemonPID(out io.Writer, loaded config.LoadedFileConfig, pid int, pidFilePath string, statePath string, state *daemonLifecycleState, afterDrain bool) (bool, error) {
	if err := r.killProcess(pid, int(syscall.SIGTERM)); err != nil {
		return false, fmt.Errorf("stop looperd pid %d: %w", pid, err)
	}
	exitTimeout := foregroundExitWaitTimeout(loaded)
	if err := r.waitForProcessExit(pid, exitTimeout, 100*time.Millisecond); err != nil {
		if afterDrain {
			return false, fmt.Errorf("daemon drained cleanly, but timed out after %s waiting for looperd pid %d to exit after SIGTERM", exitTimeout, pid)
		}
		return false, err
	}
	r.removePIDFile(pidFilePath)
	if state != nil {
		now := time.Now().UTC()
		state.LastExit = &daemonLifecycleExitState{At: now, Reason: "stopped by looper daemon stop", LogPath: state.Logs.Main}
		state.PID = 0
		_ = r.writeDaemonLifecycleState(statePath, *state)
	}
	if _, err := fmt.Fprintf(out, "Stopped looperd pid %d\n", pid); err != nil {
		return false, err
	}
	return true, nil
}

func (r *commandRuntime) requestDaemonDrain(ctx context.Context, client *DaemonAPIClient, req daemonDrainRequestBody) (daemonDrainStatus, error) {
	var status daemonDrainStatus
	var body any
	if req.Reason != "" || req.Seal || req.ExpectedEpoch != 0 || req.ExpectedPID != 0 {
		body = req
	}
	if err := client.Post(ctx, "/api/v1/daemon/drain", body, &status); err != nil {
		return daemonDrainStatus{}, formatDrainAPIError(err)
	}
	return status, nil
}

func (r *commandRuntime) waitForDaemonDrain(ctx context.Context, out io.Writer, client *DaemonAPIClient, initial daemonDrainStatus, expectedEpoch uint64, timeout time.Duration, drainCmd string, undrainCmd string) (daemonDrainStatus, error) {
	status := initial
	deadline, hasDeadline := ctx.Deadline()

	lastSummary := ""
	reportProgress := func(s daemonDrainStatus) {
		if out == nil {
			return
		}
		summary := formatDrainProgressLine(s)
		if summary == lastSummary {
			return
		}
		lastSummary = summary
		_, _ = fmt.Fprintln(out, summary)
	}

	reportProgress(status)
	for !status.Drained {
		if status.ContainmentError != "" {
			return status, formatContainmentDrainError(status.ContainmentError)
		}
		if err := ctx.Err(); err != nil {
			return status, formatDrainWaitCancelError(err, timeout, status, drainCmd, undrainCmd)
		}

		sleepFor := daemonDrainPollInterval
		if hasDeadline {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return status, formatDrainWaitCancelError(context.DeadlineExceeded, timeout, status, drainCmd, undrainCmd)
			}
			if remaining < sleepFor {
				sleepFor = remaining
			}
		}
		if err := r.sleepContext(ctx, sleepFor); err != nil {
			return status, formatDrainWaitCancelError(err, timeout, status, drainCmd, undrainCmd)
		}
		if err := ctx.Err(); err != nil {
			return status, formatDrainWaitCancelError(err, timeout, status, drainCmd, undrainCmd)
		}

		var next daemonDrainStatus
		if err := client.Get(ctx, "/api/v1/daemon/drain", &next); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return status, formatDrainWaitCancelError(ctxErr, timeout, status, drainCmd, undrainCmd)
			}
			return status, fmt.Errorf("poll daemon drain status: %w", formatDrainAPIError(err))
		}
		status = next
		if status.ContainmentError != "" {
			return status, formatContainmentDrainError(status.ContainmentError)
		}
		if err := ctx.Err(); err != nil {
			return status, formatDrainWaitCancelError(err, timeout, status, drainCmd, undrainCmd)
		}
		if !status.Draining {
			if status.AdmissionState == "ready" {
				return status, fmt.Errorf("daemon drain was cancelled (admissionState is now ready)")
			}
			return status, fmt.Errorf("daemon left drain mode unexpectedly (admissionState: %s)", status.AdmissionState)
		}
		if expectedEpoch > 0 && status.Epoch > 0 && status.Epoch != expectedEpoch {
			return status, fmt.Errorf("daemon drain generation changed while waiting (expected %d, got %d)", expectedEpoch, status.Epoch)
		}
		if !status.Drained {
			reportProgress(status)
		}
	}
	return status, nil
}

func formatDrainWaitCancelError(err error, timeout time.Duration, status daemonDrainStatus, drainCmd string, undrainCmd string) error {
	if timeout > 0 && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s waiting for looperd to drain (%s); daemon remains in drain mode (run `%s` to keep waiting or `%s` to resume)", timeout, describeRemainingDrainWork(status), drainCmd, undrainCmd)
	}
	return fmt.Errorf("interrupted while waiting for looperd to drain (%s); daemon remains in drain mode (run `%s` to keep waiting or `%s` to resume): %w", describeRemainingDrainWork(status), drainCmd, undrainCmd, err)
}

func formatContainmentDrainError(detail string) error {
	return fmt.Errorf("cannot complete drain: containment failure recorded (%s); inspect running processes and daemon logs before forcing restart", detail)
}

func (r *commandRuntime) sleepContext(ctx context.Context, duration time.Duration) error {
	if r.app.deps.Sleep != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.app.deps.Sleep(duration)
		return ctx.Err()
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func parseOptionalDrainTimeout(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid --timeout %q: %w (expected Go duration such as 30s, 10m, or 1h)", raw, err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("--timeout must be greater than 0")
	}
	return duration, nil
}

func formatDrainAPIError(err error) error {
	var apiErr *DaemonAPIError
	if errors.As(err, &apiErr) && (apiErr.Code == pkgapi.ErrorCodeRouteNotFound || apiErr.Status == 404) {
		return fmt.Errorf("running looperd does not support drain (endpoint not found); restart looperd without --drain to upgrade first")
	}
	return err
}

func describeRemainingDrainWork(status daemonDrainStatus) string {
	parts := make([]string, 0, 6)
	if status.ActiveTasks > 0 {
		parts = append(parts, fmt.Sprintf("%d active task(s)", status.ActiveTasks))
	}
	if status.InFlight.NonAgentTracked > 0 {
		parts = append(parts, fmt.Sprintf("%d tracked subprocess(es)", status.InFlight.NonAgentTracked))
	}
	if status.InFlight.WebhookPending > 0 {
		parts = append(parts, fmt.Sprintf("%d pending webhook(s)", status.InFlight.WebhookPending))
	}
	if status.InFlight.SchedulerPasses > 0 {
		parts = append(parts, fmt.Sprintf("%d scheduler pass(es)", status.InFlight.SchedulerPasses))
	}
	if status.InFlight.HTTPMutations > 0 {
		parts = append(parts, fmt.Sprintf("%d in-flight mutation(s)", status.InFlight.HTTPMutations))
	}
	if status.InFlight.ModelProbes > 0 {
		parts = append(parts, fmt.Sprintf("%d model probe(s)", status.InFlight.ModelProbes))
	}
	if status.InFlight.DeferredRecovery > 0 {
		parts = append(parts, "deferred recovery in progress")
	}
	if status.InFlight.HumanAttention > 0 {
		parts = append(parts, fmt.Sprintf("%d pending notification(s)", status.InFlight.HumanAttention))
	}
	if status.WorktreeCleanupActive {
		parts = append(parts, "worktree cleanup in progress")
	}
	if len(parts) == 0 {
		return "in-flight work finishing"
	}
	return strings.Join(parts, ", ")
}

func formatDrainProgressLine(status daemonDrainStatus) string {
	return fmt.Sprintf("Draining looperd: waiting for %s...", describeRemainingDrainWork(status))
}

func writeHumanDaemonDrainStatus(w io.Writer, status daemonDrainStatus) error {
	if status.Drained {
		_, err := fmt.Fprintln(w, "looperd drained (0 active tasks).")
		return err
	}
	_, err := fmt.Fprintf(w, "looperd is draining (admissionState: %s; %s).\n", status.AdmissionState, describeRemainingDrainWork(status))
	return err
}
