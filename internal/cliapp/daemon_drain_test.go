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
			var req daemonDrainRequestBody
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Seal {
				if req.ExpectedEpoch != 7 || req.ExpectedPID != 1234 {
					t.Errorf("seal request = %#v, want expectedEpoch=7 expectedPid=1234", req)
				}
				recordEvent("drain:seal")
				writeEnvelope(t, w, pkgapi.Success("req_seal", daemonDrainStatus{
					Draining:       false,
					Drained:        true,
					Sealed:         true,
					PID:            1234,
					Epoch:          8,
					AdmissionState: "stopping",
					ActiveTasks:    0,
				}))
				return
			}
			recordEvent("drain:start")
			writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
				Draining:       true,
				Drained:        false,
				PID:            1234,
				Epoch:          7,
				AdmissionState: "draining",
				ActiveTasks:    1,
			}))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/daemon/drain":
			if drainPolls.Add(1) == 1 {
				recordEvent("drain:poll:active")
				writeEnvelope(t, w, pkgapi.Success("req_poll_1", daemonDrainStatus{
					Draining:       true,
					Drained:        false,
					PID:            1234,
					Epoch:          7,
					AdmissionState: "draining",
					ActiveTasks:    1,
				}))
				return
			}
			recordEvent("drain:poll:done")
			writeEnvelope(t, w, pkgapi.Success("req_poll_2", daemonDrainStatus{
				Draining:       true,
				Drained:        true,
				PID:            1234,
				Epoch:          7,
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

	wantOrder := []string{"drain:start", "drain:poll:active", "drain:poll:done", "drain:seal", "sigterm:1234", "spawn:2233"}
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

// Regression (review P1 #1): stale lifecycle state PID 100 + live PID file PID 200
// must STILL drain PID 200 before sending SIGTERM, and live state PID 200 with a
// missing PID file must STILL drain AND stop PID 200.
func TestDaemonStopWithDrainResolvesStateAndPIDFileMismatches(t *testing.T) {
	t.Parallel()

	t.Run("stale state pid with live pidfile drains before SIGTERM", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		managedPath := filepath.Join(homeDir, ".looper", "bin", "looperd")
		var drained, sigtermed atomic.Bool
		alive200 := true

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/api/v1/daemon/drain" {
				var req daemonDrainRequestBody
				_ = json.NewDecoder(r.Body).Decode(&req)
				drained.Store(true)
				if req.Seal {
					writeEnvelope(t, w, pkgapi.Success("req_seal", daemonDrainStatus{
						Drained:        true,
						Sealed:         true,
						PID:            200,
						Epoch:          4,
						AdmissionState: "stopping",
					}))
					return
				}
				writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
					Draining:       true,
					Drained:        true,
					PID:            200,
					Epoch:          3,
					AdmissionState: "draining",
				}))
				return
			}
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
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
			HomeDir: homeDir,
			Stdout:  stdout,
			Stderr:  stderr,
			ReadFile: func(path string) ([]byte, error) {
				if strings.HasSuffix(path, "looperd.state.json") {
					return []byte(`{"schemaVersion":1,"mode":"foreground","pid":100}`), nil
				}
				if strings.HasSuffix(path, "looperd.pid") {
					return []byte("200\n"), nil
				}
				return nil, os.ErrNotExist
			},
			RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
				if command == "ps" && len(args) >= 2 && args[1] == "200" {
					return commandExecutionResult{Stdout: managedPath + "\n", ExitCode: 0}, nil
				}
				return commandExecutionResult{ExitCode: 1}, nil
			},
			KillProcess: func(pid int, signal int) error {
				if pid == 100 {
					return os.ErrProcessDone
				}
				if pid == 200 && signal == 0 {
					if !alive200 {
						return os.ErrProcessDone
					}
					return nil
				}
				if pid == 200 && signal == 15 {
					if !drained.Load() {
						t.Error("SIGTERM sent to PID 200 before drain!")
					}
					sigtermed.Store(true)
					alive200 = false
					return nil
				}
				return nil
			},
			WriteFile:  func(string, []byte, os.FileMode) error { return nil },
			MkdirAll:   func(string, os.FileMode) error { return nil },
			RemoveFile: func(string) error { return nil },
			Sleep:      func(time.Duration) {},
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode != 0 {
			t.Fatalf("exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
		}
		if !drained.Load() || !sigtermed.Load() {
			t.Fatalf("drained=%v sigtermed=%v, want both true", drained.Load(), sigtermed.Load())
		}
	})

	t.Run("live state pid with missing pidfile drains and stops that pid", func(t *testing.T) {
		t.Parallel()
		homeDir := t.TempDir()
		managedPath := filepath.Join(homeDir, ".looper", "bin", "looperd")
		var drained, sigtermed atomic.Bool
		alive200 := true

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/api/v1/daemon/drain" {
				var req daemonDrainRequestBody
				_ = json.NewDecoder(r.Body).Decode(&req)
				drained.Store(true)
				if req.Seal {
					writeEnvelope(t, w, pkgapi.Success("req_seal", daemonDrainStatus{
						Drained:        true,
						Sealed:         true,
						PID:            200,
						Epoch:          4,
						AdmissionState: "stopping",
					}))
					return
				}
				writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
					Draining:       true,
					Drained:        true,
					PID:            200,
					Epoch:          3,
					AdmissionState: "draining",
				}))
				return
			}
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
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
			HomeDir: homeDir,
			Stdout:  stdout,
			Stderr:  stderr,
			ReadFile: func(path string) ([]byte, error) {
				if strings.HasSuffix(path, "looperd.state.json") {
					return []byte(`{"schemaVersion":1,"mode":"foreground","pid":200}`), nil
				}
				return nil, os.ErrNotExist
			},
			RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
				if command == "ps" && len(args) >= 2 && args[1] == "200" {
					return commandExecutionResult{Stdout: managedPath + "\n", ExitCode: 0}, nil
				}
				return commandExecutionResult{ExitCode: 1}, nil
			},
			KillProcess: func(pid int, signal int) error {
				if pid == 200 && signal == 0 {
					if !alive200 {
						return os.ErrProcessDone
					}
					return nil
				}
				if pid == 200 && signal == 15 {
					sigtermed.Store(true)
					alive200 = false
					return nil
				}
				return nil
			},
			WriteFile:  func(string, []byte, os.FileMode) error { return nil },
			MkdirAll:   func(string, os.FileMode) error { return nil },
			RemoveFile: func(string) error { return nil },
			Sleep:      func(time.Duration) {},
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode != 0 {
			t.Fatalf("exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
		}
		if !drained.Load() || !sigtermed.Load() {
			t.Fatalf("drained=%v sigtermed=%v, want both true", drained.Load(), sigtermed.Load())
		}
	})
}

// Regression (review P1 #2): launchctl inspection failure must fail closed and
// never proceed to launchctl bootout under --drain.
func TestDaemonStopWithDrainLaunchdInspectionFailureNeverBootsOut(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	var bootoutCalled atomic.Bool
	configPath := filepath.Join(t.TempDir(), "config.json")
	rawCfg, _ := json.Marshal(map[string]any{
		"server": map[string]any{"host": "127.0.0.1", "port": 1},
		"daemon": map[string]any{"mode": "launchd"},
	})
	_ = os.WriteFile(configPath, rawCfg, 0o600)

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := New(Deps{
		HomeDir:  homeDir,
		Platform: "darwin",
		Stdout:   stdout,
		Stderr:   stderr,
		LookPath: func(file string) (string, error) {
			if file == "launchctl" {
				return "/bin/launchctl", nil
			}
			return "", os.ErrNotExist
		},
		ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
		RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
			if len(args) > 0 && args[0] == "print" {
				return commandExecutionResult{ExitCode: 113, Stderr: "temporary IPC error"}, nil
			}
			if len(args) > 0 && args[0] == "bootout" {
				bootoutCalled.Store(true)
			}
			return commandExecutionResult{ExitCode: 0}, nil
		},
	})

	exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
	if exitCode == 0 {
		t.Fatal("expected non-zero exit when launchd inspection fails under --drain")
	}
	if bootoutCalled.Load() {
		t.Fatal("launchctl bootout was called after launchd inspection failed")
	}
}

// Regression (review P1 #3 & #4):
// - Concurrent undrain before seal aborts stop without sending SIGTERM.
// - Containment failure aborts stop immediately without waiting or sending SIGTERM.
// - PID mismatch between resolved target and drained daemon aborts without SIGTERM.
func TestDaemonStopWithDrainSealGuardsAbortBeforeSIGTERM(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		handler   http.HandlerFunc
		wantError string
	}{
		{
			name: "concurrent undrain before seal",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					var req daemonDrainRequestBody
					_ = json.NewDecoder(r.Body).Decode(&req)
					if !req.Seal {
						writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
							Draining:       true,
							Drained:        true,
							PID:            1234,
							Epoch:          5,
							AdmissionState: "draining",
						}))
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_ = json.NewEncoder(w).Encode(pkgapi.Failure("req_err", pkgapi.ErrorCodeServiceUnavailable, "illegal admission state transition: cannot seal drain from ready", nil))
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantError: "illegal admission state transition",
		},
		{
			name: "containment failure recorded",
			handler: func(w http.ResponseWriter, r *http.Request) {
				writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
					Draining:         true,
					Drained:          false,
					PID:              1234,
					Epoch:            5,
					AdmissionState:   "draining",
					ContainmentError: "pgid 9999 survived SIGKILL",
				}))
			},
			wantError: "containment failure recorded",
		},
		{
			name: "daemon pid mismatch rejected before seal",
			handler: func(w http.ResponseWriter, r *http.Request) {
				var req daemonDrainRequestBody
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.Seal {
					t.Error("CLI attempted to seal despite PID mismatch on initial drain response")
				}
				writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
					Draining:       true,
					Drained:        true,
					PID:            9999,
					Epoch:          5,
					AdmissionState: "draining",
				}))
			},
			wantError: "daemon PID mismatch",
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			homeDir := t.TempDir()
			managedPath := filepath.Join(homeDir, ".looper", "bin", "looperd")
			var sigtermCalled atomic.Bool

			server := httptest.NewServer(tc.handler)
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
				HomeDir: homeDir,
				Stdout:  stdout,
				Stderr:  stderr,
				ReadFile: func(path string) ([]byte, error) {
					if strings.HasSuffix(path, "looperd.pid") {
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
				Sleep: func(time.Duration) {},
			})

			exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
			if exitCode == 0 {
				t.Fatalf("expected non-zero exit for %s", tc.name)
			}
			if sigtermCalled.Load() {
				t.Fatalf("SIGTERM was sent during %s", tc.name)
			}
			if !strings.Contains(stderr.String(), tc.wantError) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantError)
			}
		})
	}
}

// Regression (review P2 #10 & #11):
//   - Late HTTP response after --timeout expires does not proceed to SIGTERM.
//   - When server.baseUrl points elsewhere, timeout guidance names --local, and
//     `looper daemon undrain --local` hits the local host:port.
func TestDaemonDrainStrictTimeoutAndLocalFlag(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	managedPath := filepath.Join(homeDir, ".looper", "bin", "looperd")
	var sigtermCalled atomic.Bool
	var localUndrainCalled atomic.Bool

	localServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/daemon/undrain" {
			localUndrainCalled.Store(true)
			writeEnvelope(t, w, pkgapi.Success("req_undrain", daemonDrainStatus{
				Draining:       false,
				AdmissionState: "ready",
			}))
			return
		}
		if r.Method == http.MethodPost {
			writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
				Draining:       true,
				Drained:        false,
				PID:            1234,
				AdmissionState: "draining",
				ActiveTasks:    1,
			}))
			return
		}
		// Simulate a late GET response arriving after timeout has expired.
		time.Sleep(80 * time.Millisecond)
		writeEnvelope(t, w, pkgapi.Success("req_late", daemonDrainStatus{
			Draining:       true,
			Drained:        true,
			PID:            1234,
			AdmissionState: "draining",
			ActiveTasks:    0,
		}))
	}))
	defer localServer.Close()

	parsedURL, _ := url.Parse(localServer.URL)
	port, _ := strconv.Atoi(parsedURL.Port())
	spacedDir := filepath.Join(t.TempDir(), "Looper Config")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatalf("mkdir spacedDir error = %v", err)
	}
	configPath := filepath.Join(spacedDir, "config.json")
	rawCfg, _ := json.Marshal(map[string]any{
		"server": map[string]any{
			"host":    "127.0.0.1",
			"port":    port,
			"baseUrl": "http://127.0.0.1:1", // distinct remote/proxy baseUrl
		},
		"daemon": map[string]any{"mode": "foreground"},
	})
	_ = os.WriteFile(configPath, rawCfg, 0o600)

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := New(Deps{
		HomeDir: homeDir,
		Stdout:  stdout,
		Stderr:  stderr,
		ReadFile: func(path string) ([]byte, error) {
			if strings.HasSuffix(path, "looperd.pid") {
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
		Sleep: func(time.Duration) {},
	})

	exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--timeout", "30ms", "--config", configPath})
	if exitCode == 0 {
		t.Fatal("expected timeout error on late response")
	}
	if sigtermCalled.Load() {
		t.Fatal("SIGTERM was sent despite timeout expiring during poll")
	}
	wantHint := "looper daemon undrain --local --config '" + configPath + "'"
	if !strings.Contains(stderr.String(), wantHint) {
		t.Fatalf("stderr = %q, want %q when baseUrl differs and --config has spaces", stderr.String(), wantHint)
	}

	// Verify `looper daemon undrain --local` hits localServer rather than baseUrl.
	stdout.Reset()
	stderr.Reset()
	exitCode = app.Run(context.Background(), []string{"daemon", "undrain", "--local", "--config", configPath})
	if exitCode != 0 || !localUndrainCalled.Load() {
		t.Fatalf("daemon undrain --local exitCode=%d localCalled=%v stderr=%q", exitCode, localUndrainCalled.Load(), stderr.String())
	}
}

// Regression (review round-2 P1 #1 & #2):
//   - Stale foreground state + missing pidfile + configured launchd mode must NOT
//     fall back to stopDaemonProcess and boot out launchd.
//   - Launchd PID mismatch against API refuses BEFORE sending seal and NEVER boots out.
//   - Unmanaged local daemon while launchd is unloaded fails loud without sealing or booting out.
func TestDaemonStopWithDrainPreventsFallbackAndLaunchdMismatch(t *testing.T) {
	t.Parallel()

	t.Run("confirmed absent foreground state never falls back to launchd bootout", func(t *testing.T) {
		t.Parallel()
		var bootoutCalled atomic.Bool
		homeDir := t.TempDir()
		configPath := filepath.Join(t.TempDir(), "config.json")
		rawCfg, _ := json.Marshal(map[string]any{
			"server": map[string]any{"host": "127.0.0.1", "port": 1},
			"daemon": map[string]any{"mode": "launchd"},
		})
		_ = os.WriteFile(configPath, rawCfg, 0o600)

		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{
			HomeDir:  homeDir,
			Platform: "darwin",
			Stdout:   stdout,
			Stderr:   stderr,
			ReadFile: func(path string) ([]byte, error) {
				if strings.HasSuffix(path, "looperd.state.json") {
					return []byte(`{"schemaVersion":1,"mode":"foreground","pid":999}`), nil
				}
				return nil, os.ErrNotExist
			},
			KillProcess: func(int, int) error { return os.ErrProcessDone },
			RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
				if len(args) > 0 && args[0] == "bootout" {
					bootoutCalled.Store(true)
				}
				return commandExecutionResult{ExitCode: 0}, nil
			},
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode != 0 {
			t.Fatalf("exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
		}
		if bootoutCalled.Load() {
			t.Fatal("launchctl bootout was called after foreground target was confirmed absent")
		}
	})

	t.Run("launchd pid mismatch rejects before seal and never boots out", func(t *testing.T) {
		t.Parallel()
		var sealCalled, bootoutCalled atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req daemonDrainRequestBody
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Seal {
				sealCalled.Store(true)
			}
			writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
				Draining:       true,
				Drained:        true,
				PID:            777, // differs from launchd PID 555
				Epoch:          2,
				AdmissionState: "draining",
			}))
		}))
		defer server.Close()

		parsedURL, _ := url.Parse(server.URL)
		port, _ := strconv.Atoi(parsedURL.Port())
		configPath := filepath.Join(t.TempDir(), "config.json")
		rawCfg, _ := json.Marshal(map[string]any{
			"server": map[string]any{"host": "127.0.0.1", "port": port},
			"daemon": map[string]any{"mode": "launchd"},
		})
		_ = os.WriteFile(configPath, rawCfg, 0o600)

		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{
			HomeDir:  t.TempDir(),
			Platform: "darwin",
			Stdout:   stdout,
			Stderr:   stderr,
			LookPath: func(file string) (string, error) {
				if file == "launchctl" {
					return "/bin/launchctl", nil
				}
				return "", os.ErrNotExist
			},
			ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
			RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
				if len(args) > 0 && args[0] == "print" {
					return commandExecutionResult{Stdout: "pid = 555\n", ExitCode: 0}, nil
				}
				if len(args) > 0 && args[0] == "bootout" {
					bootoutCalled.Store(true)
				}
				return commandExecutionResult{ExitCode: 0}, nil
			},
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode == 0 {
			t.Fatal("expected error when launchd PID disagrees with drained API PID")
		}
		if sealCalled.Load() {
			t.Fatal("seal was called despite launchd PID mismatch")
		}
		if bootoutCalled.Load() {
			t.Fatal("launchctl bootout was called despite launchd PID mismatch")
		}
	})

	t.Run("loaded launchd without running pid fails closed without draining or bootout", func(t *testing.T) {
		t.Parallel()
		var drainCalled, bootoutCalled atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			drainCalled.Store(true)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		parsedURL, _ := url.Parse(server.URL)
		port, _ := strconv.Atoi(parsedURL.Port())
		configPath := filepath.Join(t.TempDir(), "config.json")
		rawCfg, _ := json.Marshal(map[string]any{
			"server": map[string]any{"host": "127.0.0.1", "port": port},
			"daemon": map[string]any{"mode": "launchd"},
		})
		_ = os.WriteFile(configPath, rawCfg, 0o600)

		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{
			HomeDir:  t.TempDir(),
			Platform: "darwin",
			Stdout:   stdout,
			Stderr:   stderr,
			LookPath: func(file string) (string, error) {
				if file == "launchctl" {
					return "/bin/launchctl", nil
				}
				return "", os.ErrNotExist
			},
			ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
			RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
				if len(args) > 0 && args[0] == "print" {
					return commandExecutionResult{Stdout: "state = waiting\n", ExitCode: 0}, nil
				}
				if len(args) > 0 && args[0] == "bootout" {
					bootoutCalled.Store(true)
				}
				return commandExecutionResult{ExitCode: 0}, nil
			},
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode == 0 {
			t.Fatal("expected error when loaded launchd service reports no running PID")
		}
		if drainCalled.Load() || bootoutCalled.Load() {
			t.Fatalf("drainCalled=%v bootoutCalled=%v, want both false", drainCalled.Load(), bootoutCalled.Load())
		}
		if !strings.Contains(stderr.String(), "did not report a running PID") {
			t.Fatalf("stderr = %q, want missing running PID message", stderr.String())
		}
	})

	t.Run("launchd bootout failure after seal is recoverable by retrying --drain", func(t *testing.T) {
		t.Parallel()
		var sealedState atomic.Bool
		var bootoutAttempts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req daemonDrainRequestBody
			_ = json.NewDecoder(r.Body).Decode(&req)
			if sealedState.Load() {
				// Daemon is already drain-sealed: BeginDrainForPID returns sealed=true idempotently.
				writeEnvelope(t, w, pkgapi.Success("req_already_sealed", daemonDrainStatus{
					Draining:       false,
					Drained:        true,
					Sealed:         true,
					PID:            555,
					Epoch:          3,
					AdmissionState: "stopping",
				}))
				return
			}
			if req.Seal {
				sealedState.Store(true)
				writeEnvelope(t, w, pkgapi.Success("req_seal", daemonDrainStatus{
					Draining:       false,
					Drained:        true,
					Sealed:         true,
					PID:            555,
					Epoch:          3,
					AdmissionState: "stopping",
				}))
				return
			}
			writeEnvelope(t, w, pkgapi.Success("req_drain", daemonDrainStatus{
				Draining:       true,
				Drained:        true,
				PID:            555,
				Epoch:          2,
				AdmissionState: "draining",
			}))
		}))
		defer server.Close()

		parsedURL, _ := url.Parse(server.URL)
		port, _ := strconv.Atoi(parsedURL.Port())
		configPath := filepath.Join(t.TempDir(), "config.json")
		rawCfg, _ := json.Marshal(map[string]any{
			"server": map[string]any{"host": "127.0.0.1", "port": port},
			"daemon": map[string]any{"mode": "launchd"},
		})
		_ = os.WriteFile(configPath, rawCfg, 0o600)

		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{
			HomeDir:  t.TempDir(),
			Platform: "darwin",
			Stdout:   stdout,
			Stderr:   stderr,
			LookPath: func(file string) (string, error) {
				if file == "launchctl" {
					return "/bin/launchctl", nil
				}
				return "", os.ErrNotExist
			},
			ReadFile:   func(string) ([]byte, error) { return nil, os.ErrNotExist },
			RemoveFile: func(string) error { return nil },
			RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
				if len(args) > 0 && args[0] == "print" {
					return commandExecutionResult{Stdout: "pid = 555\n", ExitCode: 0}, nil
				}
				if len(args) > 0 && args[0] == "bootout" {
					if bootoutAttempts.Add(1) == 1 {
						return commandExecutionResult{ExitCode: 5, Stderr: "transient bootout error"}, nil
					}
					return commandExecutionResult{ExitCode: 0}, nil
				}
				return commandExecutionResult{ExitCode: 0}, nil
			},
		})

		// Attempt 1: seals daemon, bootout fails with actionable retry guidance.
		exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode == 0 {
			t.Fatal("expected error when first launchctl bootout fails")
		}
		if !strings.Contains(stderr.String(), "daemon is drained and sealed for shutdown; retry `looper daemon stop --drain") {
			t.Fatalf("stderr = %q, want sealed retry guidance", stderr.String())
		}

		// Attempt 2: retrying `daemon stop --drain` recovers the already-sealed launchd daemon.
		stdout.Reset()
		stderr.Reset()
		exitCode = app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode != 0 {
			t.Fatalf("retry daemon stop --drain exitCode = %d, want 0; stderr=%q", exitCode, stderr.String())
		}
		if bootoutAttempts.Load() != 2 {
			t.Fatalf("bootoutAttempts = %d, want 2", bootoutAttempts.Load())
		}
	})

	t.Run("unloaded launchd with live unmanaged local daemon refuses without sealing or bootout", func(t *testing.T) {
		t.Parallel()
		var drainCalled, bootoutCalled atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/daemon/drain" {
				drainCalled.Store(true)
			}
			writeEnvelope(t, w, pkgapi.Success("req_status", map[string]any{
				"service": map[string]any{
					"healthy": true,
					"version": "1.0.0",
					"binary":  map[string]any{"name": "looperd"},
				},
			}))
		}))
		defer server.Close()

		parsedURL, _ := url.Parse(server.URL)
		port, _ := strconv.Atoi(parsedURL.Port())
		configPath := filepath.Join(t.TempDir(), "config.json")
		rawCfg, _ := json.Marshal(map[string]any{
			"server": map[string]any{"host": "127.0.0.1", "port": port},
			"daemon": map[string]any{"mode": "launchd"},
		})
		_ = os.WriteFile(configPath, rawCfg, 0o600)

		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		app := New(Deps{
			HomeDir:  t.TempDir(),
			Platform: "darwin",
			Stdout:   stdout,
			Stderr:   stderr,
			LookPath: func(file string) (string, error) {
				if file == "launchctl" {
					return "/bin/launchctl", nil
				}
				return "", os.ErrNotExist
			},
			ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
			RunCommand: func(ctx context.Context, command string, args []string, timeout time.Duration) (commandExecutionResult, error) {
				if len(args) > 0 && args[0] == "print" {
					return commandExecutionResult{ExitCode: 113, Stderr: "Could not find service"}, nil
				}
				if len(args) > 0 && args[0] == "bootout" {
					bootoutCalled.Store(true)
				}
				return commandExecutionResult{ExitCode: 0}, nil
			},
		})

		exitCode := app.Run(context.Background(), []string{"daemon", "stop", "--drain", "--config", configPath})
		if exitCode == 0 {
			t.Fatal("expected error when launchd is unloaded but unmanaged local looperd is serving")
		}
		if drainCalled.Load() || bootoutCalled.Load() {
			t.Fatalf("drainCalled=%v bootoutCalled=%v, want both false", drainCalled.Load(), bootoutCalled.Load())
		}
	})
}
