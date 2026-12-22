package cliapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pkgapi "github.com/nexu-io/looper/pkg/api"
)

func TestDaemonDrainWaitsUntilIdleAndReportsProgress(t *testing.T) {
	t.Parallel()

	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/daemon/drain":
			writeEnvelope(t, w, pkgapi.Success("req_drain_1", daemonDrainStatus{
				Draining:       true,
				Drained:        false,
				AdmissionState: "draining",
				Reason:         "maintenance",
				ActiveTasks:    2,
				InFlight:       daemonDrainInFlightSummary{BoundOperations: 2, LiveExecutions: 2},
			}))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/daemon/drain":
			n := polls.Add(1)
			switch n {
			case 1:
				writeEnvelope(t, w, pkgapi.Success("req_drain_2", daemonDrainStatus{
					Draining:       true,
					Drained:        false,
					AdmissionState: "draining",
					ActiveTasks:    2,
					InFlight:       daemonDrainInFlightSummary{BoundOperations: 2, LiveExecutions: 2},
				}))
			case 2:
				writeEnvelope(t, w, pkgapi.Success("req_drain_3", daemonDrainStatus{
					Draining:       true,
					Drained:        false,
					AdmissionState: "draining",
					ActiveTasks:    1,
					InFlight:       daemonDrainInFlightSummary{BoundOperations: 1, LiveExecutions: 1},
				}))
			default:
				writeEnvelope(t, w, pkgapi.Success("req_drain_4", daemonDrainStatus{
					Draining:       true,
					Drained:        true,
					AdmissionState: "draining",
					ActiveTasks:    0,
				}))
			}
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	configPath := writeCLIConfig(t, server.URL, "")
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := New(Deps{
		HomeDir: t.TempDir(),
		Stdout:  stdout,
		Stderr:  stderr,
		Sleep:   func(time.Duration) {},
	})

	exitCode := app.Run(context.Background(), []string{"daemon", "drain", "--reason", "maintenance", "--config", configPath})
	if exitCode != 0 {
		t.Fatalf("Run([daemon drain]) exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	out := stdout.String()
	// Progress should report 2 active tasks once (deduped across poll 1), then 1, then drained.
	if strings.Count(out, "waiting for 2 active task(s)") != 1 {
		t.Fatalf("stdout = %q, want deduplicated 2-task progress line", out)
	}
	if !strings.Contains(out, "waiting for 1 active task(s)") {
		t.Fatalf("stdout = %q, want 1-task progress line", out)
	}
	if !strings.Contains(out, "looperd drained (0 active tasks).") {
		t.Fatalf("stdout = %q, want drained confirmation", out)
	}
}

func TestDaemonDrainNoWaitAndJSONAndUndrain(t *testing.T) {
	t.Parallel()

	var getCalled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/daemon/drain":
			writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
				Draining:       true,
				Drained:        false,
				AdmissionState: "draining",
				ActiveTasks:    1,
				InFlight:       daemonDrainInFlightSummary{BoundOperations: 1},
			}))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/daemon/drain":
			getCalled.Store(true)
			writeEnvelope(t, w, pkgapi.Success("req_poll", daemonDrainStatus{
				Draining:       true,
				Drained:        true,
				AdmissionState: "draining",
			}))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/daemon/undrain":
			writeEnvelope(t, w, pkgapi.Success("req_undrain", daemonDrainStatus{
				Draining:       false,
				Drained:        false,
				AdmissionState: "ready",
			}))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	configPath := writeCLIConfig(t, server.URL, "")
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := New(Deps{
		HomeDir: t.TempDir(),
		Stdout:  stdout,
		Stderr:  stderr,
		Sleep:   func(time.Duration) {},
	})

	exitCode := app.Run(context.Background(), []string{"daemon", "drain", "--no-wait", "--json", "--config", configPath})
	if exitCode != 0 {
		t.Fatalf("Run([daemon drain --no-wait --json]) exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
	}
	if getCalled.Load() {
		t.Fatal("GET /api/v1/daemon/drain was called despite --no-wait")
	}
	var got daemonDrainStatus
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout JSON failed: %v; raw=%q", err, stdout.String())
	}
	if !got.Draining || got.Drained || got.ActiveTasks != 1 {
		t.Fatalf("decoded drain status = %#v, want draining=true drained=false activeTasks=1", got)
	}

	// Undrain
	stdout.Reset()
	stderr.Reset()
	exitCode = app.Run(context.Background(), []string{"daemon", "undrain", "--config", configPath})
	if exitCode != 0 {
		t.Fatalf("Run([daemon undrain]) exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Resumed looperd from drain (admissionState: ready)") {
		t.Fatalf("undrain stdout = %q", stdout.String())
	}
}

func TestDaemonDrainTimeoutAndCancellationAndUnsupportedDaemon(t *testing.T) {
	t.Parallel()

	t.Run("timeout leaves daemon draining", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
				Draining:       true,
				Drained:        false,
				AdmissionState: "draining",
				ActiveTasks:    1,
			}))
		}))
		defer server.Close()

		configPath := writeCLIConfig(t, server.URL, "")
		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{
			HomeDir: t.TempDir(),
			Stdout:  stdout,
			Stderr:  stderr,
			Sleep:   func(time.Duration) { time.Sleep(15 * time.Millisecond) },
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "drain", "--timeout", "10ms", "--config", configPath})
		if exitCode == 0 {
			t.Fatal("expected non-zero exit on drain timeout")
		}
		if !strings.Contains(stderr.String(), "timed out") || !strings.Contains(stderr.String(), "daemon remains in drain mode") {
			t.Fatalf("stderr = %q, want timeout + drain mode guidance", stderr.String())
		}
	})

	t.Run("cancelled by external undrain", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				writeEnvelope(t, w, pkgapi.Success("req_1", daemonDrainStatus{
					Draining:       true,
					Drained:        false,
					AdmissionState: "draining",
					ActiveTasks:    1,
				}))
				return
			}
			writeEnvelope(t, w, pkgapi.Success("req_2", daemonDrainStatus{
				Draining:       false,
				Drained:        false,
				AdmissionState: "ready",
			}))
		}))
		defer server.Close()

		configPath := writeCLIConfig(t, server.URL, "")
		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{
			HomeDir: t.TempDir(),
			Stdout:  stdout,
			Stderr:  stderr,
			Sleep:   func(time.Duration) {},
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "drain", "--config", configPath})
		if exitCode == 0 {
			t.Fatal("expected non-zero exit when drain cancelled externally")
		}
		if !strings.Contains(stderr.String(), "drain was cancelled") {
			t.Fatalf("stderr = %q, want cancellation message", stderr.String())
		}
	})

	t.Run("older daemon 404 fails loud", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(pkgapi.Failure("req_404", pkgapi.ErrorCodeRouteNotFound, "Unknown route: /api/v1/daemon/drain", nil))
		}))
		defer server.Close()

		configPath := writeCLIConfig(t, server.URL, "")
		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{HomeDir: t.TempDir(), Stdout: stdout, Stderr: stderr})

		exitCode := app.Run(context.Background(), []string{"daemon", "drain", "--config", configPath})
		if exitCode == 0 {
			t.Fatal("expected non-zero exit for 404")
		}
		if !strings.Contains(stderr.String(), "does not support drain") {
			t.Fatalf("stderr = %q, want unsupported drain message", stderr.String())
		}
	})

	t.Run("flag validation", func(t *testing.T) {
		t.Parallel()
		app := New(Deps{HomeDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if code := app.Run(context.Background(), []string{"daemon", "drain", "--no-wait", "--timeout", "1m"}); code == 0 {
			t.Fatal("expected error combining --no-wait and --timeout")
		}
		if code := app.Run(context.Background(), []string{"daemon", "restart", "--timeout", "1m"}); code == 0 {
			t.Fatal("expected error for restart --timeout without --drain")
		}
		if code := app.Run(context.Background(), []string{"daemon", "stop", "--timeout", "1m"}); code == 0 {
			t.Fatal("expected error for stop --timeout without --drain")
		}
	})
}

func TestDaemonRestartWithDrainWaitsBeforeStoppingAndSpawning(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	managedPath := filepath.Join(homeDir, ".looper", "bin", "looperd")
	var eventsMu sync.Mutex
	var events []string
	recordEvent := func(event string) {
		eventsMu.Lock()
		events = append(events, event)
		eventsMu.Unlock()
	}
	var drainPolls atomic.Int32
	alive1234 := true
	alive2233 := false
	pidRemoved := false

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/daemon/drain":
			recordEvent("drain:start")
			writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
				Draining:       true,
				Drained:        false,
				AdmissionState: "draining",
				ActiveTasks:    1,
			}))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/daemon/drain":
			if drainPolls.Add(1) == 1 {
				recordEvent("drain:poll:active")
				writeEnvelope(t, w, pkgapi.Success("req_poll_1", daemonDrainStatus{
					Draining:       true,
					Drained:        false,
					AdmissionState: "draining",
					ActiveTasks:    1,
				}))
				return
			}
			recordEvent("drain:poll:done")
			writeEnvelope(t, w, pkgapi.Success("req_poll_2", daemonDrainStatus{
				Draining:       true,
				Drained:        true,
				AdmissionState: "draining",
				ActiveTasks:    0,
			}))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/status":
			writeEnvelope(t, w, pkgapi.Success("req_status", map[string]any{
				"service": map[string]any{
					"healthy":        true,
					"version":        "1.0.0",
					"admissionState": "ready",
					"binary":         map[string]any{"name": "looperd"},
				},
				"storage":   map[string]any{"healthy": true},
				"scheduler": map[string]any{"healthy": true},
			}))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	parsedURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	port, err := strconv.Atoi(parsedURL.Port())
	if err != nil {
		t.Fatalf("strconv.Atoi(port) error = %v", err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	rawCfg, err := json.Marshal(map[string]any{
		"server": map[string]any{"host": "127.0.0.1", "port": port},
		"daemon": map[string]any{
			"mode":   "foreground",
			"logDir": filepath.Join(homeDir, ".looper", "logs"),
		},
	})
	if err != nil {
		t.Fatalf("marshal config error = %v", err)
	}
	if err := os.WriteFile(configPath, rawCfg, 0o600); err != nil {
		t.Fatalf("write config error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(managedPath), 0o755); err != nil {
		t.Fatalf("mkdir managed bin error = %v", err)
	}
	if err := os.WriteFile(managedPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write managed bin error = %v", err)
	}

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := New(Deps{
		HomeDir:            homeDir,
		Stdout:             stdout,
		Stderr:             stderr,
		DaemonStartTimeout: 2 * time.Second,
		ReadFile: func(path string) ([]byte, error) {
			if !pidRemoved && strings.HasSuffix(path, filepath.Join(".looper", "looperd.pid")) {
				return []byte("1234\n"), nil
			}
			return nil, os.ErrNotExist
		},
		RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
			if command == "ps" && len(args) >= 2 && args[1] == "1234" {
				return commandExecutionResult{Stdout: managedPath + "\n", ExitCode: 0}, nil
			}
			if command == managedPath && len(args) == 1 && args[0] == "--version" {
				return commandExecutionResult{Stdout: "1.0.0\n", ExitCode: 0}, nil
			}
			return commandExecutionResult{ExitCode: 1}, nil
		},
		KillProcess: func(pid int, signal int) error {
			if pid == 1234 && signal == 0 {
				if !alive1234 {
					return os.ErrProcessDone
				}
				return nil
			}
			if pid == 1234 && signal == 15 {
				recordEvent("sigterm:1234")
				alive1234 = false
				return nil
			}
			if pid == 2233 && signal == 0 {
				if !alive2233 {
					return os.ErrProcessDone
				}
				return nil
			}
			return nil
		},
		SpawnDetached: func(command string, args []string, cwd string, env []string) (int, error) {
			recordEvent("spawn:2233")
			alive2233 = true
			return 2233, nil
		},
		MkdirAll:  func(string, os.FileMode) error { return nil },
		WriteFile: func(string, []byte, os.FileMode) error { return nil },
		RemoveFile: func(path string) error {
			if strings.HasSuffix(path, filepath.Join(".looper", "looperd.pid")) {
				pidRemoved = true
			}
			return nil
		},
		Sleep: func(time.Duration) {},
	})

	exitCode := app.Run(context.Background(), []string{"daemon", "restart", "--drain", "--config", configPath})
	if exitCode != 0 {
		t.Fatalf("Run([daemon restart --drain]) exitCode = %d, want 0; stderr=%q stdout=%q", exitCode, stderr.String(), stdout.String())
	}

	wantOrder := []string{"drain:start", "drain:poll:active", "drain:poll:done", "sigterm:1234", "spawn:2233"}
	if strings.Join(events, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("event order = %v, want %v", events, wantOrder)
	}
}

func TestDaemonStopWithDrainAbortsBeforeKillOnTimeout(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	managedPath := filepath.Join(homeDir, ".looper", "bin", "looperd")
	var sigtermCalled atomic.Bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
			Draining:       true,
			Drained:        false,
			AdmissionState: "draining",
			ActiveTasks:    2,
		}))
	}))
	defer server.Close()

	parsedURL, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(parsedURL.Port())
	configPath := filepath.Join(t.TempDir(), "config.json")
	rawCfg, _ := json.Marshal(map[string]any{
		"server": map[string]any{"host": "127.0.0.1", "port": port},
		"daemon": map[string]any{"mode": "foreground"},
	})
	_ = os.WriteFile(configPath, rawCfg, 0o600)

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := New(Deps{
		HomeDir:            homeDir,
		Stdout:             stdout,
		Stderr:             stderr,
		DaemonStartTimeout: 2 * time.Second,
		ReadFile: func(path string) ([]byte, error) {
			if strings.HasSuffix(path, filepath.Join(".looper", "looperd.pid")) {
				return []byte("1234\n"), nil
			}
			return nil, os.ErrNotExist
		},
		RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
			if command == "ps" && len(args) >= 2 && args[1] == "1234" {
				return commandExecutionResult{Stdout: managedPath + "\n", ExitCode: 0}, nil
			}
			return commandExecutionResult{ExitCode: 1}, nil
		},
		KillProcess: func(pid int, signal int) error {
			if pid == 1234 && signal == 0 {
				return nil
			}
			if signal == 15 {
				sigtermCalled.Store(true)
			}
			return nil
		},
		Sleep: func(time.Duration) { time.Sleep(15 * time.Millisecond) },
	})

	exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--timeout", "10ms", "--config", configPath})
	if exitCode == 0 {
		t.Fatal("expected non-zero exit when stop --drain times out")
	}
	if sigtermCalled.Load() {
		t.Fatal("SIGTERM was sent despite drain timeout; active tasks must not be killed")
	}
}

func TestDaemonStopWithDrainWhenNotRunningSkipsDrainAPI(t *testing.T) {
	t.Parallel()

	var drainCalled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		drainCalled.Store(true)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	parsedURL, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(parsedURL.Port())
	configPath := filepath.Join(t.TempDir(), "config.json")
	rawCfg, _ := json.Marshal(map[string]any{
		"server": map[string]any{"host": "127.0.0.1", "port": port},
		"daemon": map[string]any{"mode": "foreground"},
	})
	_ = os.WriteFile(configPath, rawCfg, 0o600)

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := New(Deps{
		HomeDir: t.TempDir(),
		Stdout:  stdout,
		Stderr:  stderr,
		ReadFile: func(string) ([]byte, error) {
			return nil, os.ErrNotExist
		},
	})

	exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
	if exitCode != 0 {
		t.Fatalf("Run([daemon stop --drain]) when not running exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
	}
	if drainCalled.Load() {
		t.Fatal("drain API should not be called when daemon is not running")
	}
}

func TestStatusHumanShowsDrainingDetails(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(t, w, pkgapi.Success("req_status", map[string]any{
			"service": map[string]any{
				"healthy":        true,
				"version":        "1.2.3",
				"daemonMode":     "foreground",
				"admissionState": "draining",
				"drain": map[string]any{
					"draining":       true,
					"drained":        false,
					"admissionState": "draining",
					"activeTasks":    3,
				},
			},
			"storage":   map[string]any{"dbPath": "/tmp/looper.sqlite", "schemaVersion": "12", "healthy": true, "pendingMigrations": []string{}},
			"scheduler": map[string]any{"healthy": true, "queuedItems": 1, "runningItems": 3},
		}))
	}))
	defer server.Close()

	configPath := writeCLIConfig(t, server.URL, "")
	exitCode, stdout, stderr := runApp(t, "status", "--config", configPath)
	if exitCode != 0 {
		t.Fatalf("status exitCode = %d, stderr=%q", exitCode, stderr)
	}
	for _, want := range []string{"admissionState : draining", "draining       : yes", "drained        : no", "activeTasks    : 3"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("status stdout missing %q:\n%s", want, stdout)
		}
	}
}
