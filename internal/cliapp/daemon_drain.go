package cliapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nexu-io/looper/internal/config"
	pkgapi "github.com/nexu-io/looper/pkg/api"
	"github.com/spf13/cobra"
)

const daemonDrainPollInterval = 500 * time.Millisecond

type daemonDrainStatus struct {
	Draining              bool                       `json:"draining"`
	Drained               bool                       `json:"drained"`
	AdmissionState        string                     `json:"admissionState"`
	Reason                string                     `json:"reason,omitempty"`
	StartedAt             *string                    `json:"startedAt,omitempty"`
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
}

type daemonDrainRequestBody struct {
	Reason string `json:"reason,omitempty"`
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
	client := r.apiClientFromLoaded(loaded)
	reason := strings.TrimSpace(getStringFlag(cmd, "reason"))

	status, err := r.requestDaemonDrain(cmd.Context(), client, reason)
	if err != nil {
		return err
	}

	jsonMode := getBoolFlag(cmd, "json")
	if !noWait && !status.Drained {
		var progressOut io.Writer
		if !jsonMode {
			progressOut = cmd.OutOrStdout()
		}
		status, err = r.waitForDaemonDrain(cmd.Context(), progressOut, client, status, timeout)
		if err != nil {
			return err
		}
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
	client := r.apiClientFromLoaded(loaded)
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

func (r *commandRuntime) drainBeforeStop(ctx context.Context, out io.Writer, reason string, timeout time.Duration) error {
	loaded, err := r.loadConfig()
	if err != nil {
		return err
	}
	lifecycle, err := r.daemonLifecycleStatus(ctx, loaded)
	if err != nil {
		return err
	}
	client := r.localAPIClientFromLoaded(loaded)
	running := lifecycle.Process == "running"
	if !running && loaded.Config.Daemon.Mode == config.DaemonModeLaunchd && lifecycle.Process != "not-looperd" {
		if probe, probeErr := r.probeDaemonStatus(ctx, client); probeErr == nil && probe.isLooperd {
			running = true
		}
	}
	if !running {
		return nil
	}

	status, err := r.requestDaemonDrain(ctx, client, reason)
	if err != nil {
		return err
	}
	if status.Drained {
		if out != nil {
			_, _ = fmt.Fprintln(out, "looperd drained (0 active tasks).")
		}
		return nil
	}
	_, err = r.waitForDaemonDrain(ctx, out, client, status, timeout)
	if err != nil {
		return err
	}
	if out != nil {
		_, _ = fmt.Fprintln(out, "looperd drained (0 active tasks).")
	}
	return nil
}

func (r *commandRuntime) requestDaemonDrain(ctx context.Context, client *DaemonAPIClient, reason string) (daemonDrainStatus, error) {
	var status daemonDrainStatus
	var body any
	if reason != "" {
		body = daemonDrainRequestBody{Reason: reason}
	}
	if err := client.Post(ctx, "/api/v1/daemon/drain", body, &status); err != nil {
		return daemonDrainStatus{}, formatDrainAPIError(err)
	}
	return status, nil
}

func (r *commandRuntime) waitForDaemonDrain(ctx context.Context, out io.Writer, client *DaemonAPIClient, initial daemonDrainStatus, timeout time.Duration) (daemonDrainStatus, error) {
	status := initial
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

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
		if err := ctx.Err(); err != nil {
			return status, fmt.Errorf("interrupted while waiting for looperd to drain (%s); daemon remains in drain mode (run `looper daemon drain` to keep waiting or `looper daemon undrain` to resume): %w", describeRemainingDrainWork(status), err)
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return status, fmt.Errorf("timed out after %s waiting for looperd to drain (%s); daemon remains in drain mode (run `looper daemon drain` to keep waiting or `looper daemon undrain` to resume)", timeout, describeRemainingDrainWork(status))
		}
		if err := r.sleepContext(ctx, daemonDrainPollInterval); err != nil {
			return status, fmt.Errorf("interrupted while waiting for looperd to drain (%s); daemon remains in drain mode (run `looper daemon drain` to keep waiting or `looper daemon undrain` to resume): %w", describeRemainingDrainWork(status), err)
		}

		var next daemonDrainStatus
		if err := client.Get(ctx, "/api/v1/daemon/drain", &next); err != nil {
			return status, fmt.Errorf("poll daemon drain status: %w", formatDrainAPIError(err))
		}
		status = next
		if !status.Draining {
			if status.AdmissionState == "ready" {
				return status, fmt.Errorf("daemon drain was cancelled (admissionState is now ready)")
			}
			return status, fmt.Errorf("daemon left drain mode unexpectedly (admissionState: %s)", status.AdmissionState)
		}
		if !status.Drained {
			reportProgress(status)
		}
	}
	return status, nil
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
	parts := make([]string, 0, 4)
	if status.ActiveTasks > 0 {
		parts = append(parts, fmt.Sprintf("%d active task(s)", status.ActiveTasks))
	}
	if status.InFlight.NonAgentTracked > 0 {
		parts = append(parts, fmt.Sprintf("%d tracked subprocess(es)", status.InFlight.NonAgentTracked))
	}
	if status.InFlight.WebhookPending > 0 {
		parts = append(parts, fmt.Sprintf("%d pending webhook(s)", status.InFlight.WebhookPending))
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
