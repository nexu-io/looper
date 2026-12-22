package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/config"
	looperdruntime "github.com/nexu-io/looper/internal/runtime"
	"github.com/nexu-io/looper/internal/storage"
	pkgapi "github.com/nexu-io/looper/pkg/api"
)

func TestDaemonDrainHTTPContract(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	cfg, err := config.DefaultConfig(workingDir)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Storage.DBPath = filepath.Join(workingDir, "runtime.sqlite")
	backupDir := filepath.Join(workingDir, "backups")
	cfg.Storage.BackupDir = &backupDir

	rt := looperdruntime.New(looperdruntime.Options{
		Config:        cfg,
		DeferRecovery: true,
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { rt.Stop("test cleanup") })

	var stopAllCalls int
	handler := NewHandler(Context{
		Config:  cfg,
		Runtime: rt,
		StopAll: func(ctx context.Context, reason string) (any, error) {
			stopAllCalls++
			return map[string]any{"stopped": true, "reason": reason}, nil
		},
	})

	// While starting, POST /api/v1/daemon/drain fails with 503.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(`{"reason":"early"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /api/v1/daemon/drain while starting status = %d body=%s, want 503", rec.Code, rec.Body.String())
	}

	if err := rt.CompleteStartup(context.Background()); err != nil {
		t.Fatalf("CompleteStartup() error = %v", err)
	}
	_ = rt.WaitForDeferredReviewerRecovery(context.Background())
	_ = rt.WaitForHumanAttentionRecoveryNotify(context.Background())

	// GET /api/v1/daemon/drain while ready reports draining=false.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/daemon/drain", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/daemon/drain status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var drainEnv pkgapi.Envelope[looperdruntime.DrainStatus]
	if err := json.Unmarshal(rec.Body.Bytes(), &drainEnv); err != nil || drainEnv.Data == nil {
		t.Fatalf("decode drain status failed: err=%v body=%s", err, rec.Body.String())
	}
	if drainEnv.Data.Draining || drainEnv.Data.AdmissionState != looperdruntime.AdmissionReady {
		t.Fatalf("initial drain status = %#v, want draining=false ready", *drainEnv.Data)
	}

	// Hold an active operation lease so drain initially reports activeTasks>=1, drained=false.
	opLease, err := rt.Services().ActiveExecutions.AdmitOperation(context.Background(), looperdruntime.OperationMeta{ClaimedBy: "scheduler"})
	if err != nil {
		t.Fatalf("AdmitOperation() error = %v", err)
	}
	defer opLease.Release()
	loopID := "loop_http_drain"
	if _, err := opLease.BindClaim(storage.QueueItemRecord{ID: "qi_http_drain", LoopID: &loopID}); err != nil {
		t.Fatalf("BindClaim() error = %v", err)
	}

	// Malformed JSON returns 400.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(`{bad json`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST malformed body status = %d body=%s, want 400", rec.Code, rec.Body.String())
	}

	// POST /api/v1/daemon/drain enters draining state.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(`{"reason":"planned restart"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/daemon/drain status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	drainEnv = pkgapi.Envelope[looperdruntime.DrainStatus]{}
	if err := json.Unmarshal(rec.Body.Bytes(), &drainEnv); err != nil || drainEnv.Data == nil {
		t.Fatalf("decode drain response failed: err=%v body=%s", err, rec.Body.String())
	}
	if !drainEnv.Data.Draining || drainEnv.Data.Drained || drainEnv.Data.InFlight.BoundOperations != 1 || drainEnv.Data.ActiveTasks < 1 || drainEnv.Data.Reason != "planned restart" {
		t.Fatalf("drain response = %#v, want draining=true drained=false boundOperations=1 activeTasks>=1", *drainEnv.Data)
	}

	// Idempotent second POST /api/v1/daemon/drain succeeds.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("second POST /api/v1/daemon/drain status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}

	// GET /api/v1/status reflects draining admissionState and drain detail.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/status while draining status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var statusEnv pkgapi.Envelope[map[string]any]
	if err := json.Unmarshal(rec.Body.Bytes(), &statusEnv); err != nil || statusEnv.Data == nil {
		t.Fatalf("decode status failed: err=%v", err)
	}
	service := (*statusEnv.Data)["service"].(map[string]any)
	if service["admissionState"] != "draining" {
		t.Fatalf("service.admissionState = %#v, want draining", service["admissionState"])
	}
	drainObj, ok := service["drain"].(map[string]any)
	if !ok || drainObj["draining"] != true || drainObj["drained"] != false {
		t.Fatalf("service.drain = %#v, want draining=true drained=false", service["drain"])
	}

	// Work-producing mutations return 503 SERVICE_UNAVAILABLE while draining.
	blockedRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/loops", `{}`},
		{http.MethodPost, "/api/v1/workers", `{}`},
		{http.MethodPost, "/api/v1/planners", `{}`},
		{http.MethodPost, "/api/v1/projects", `{}`},
		{http.MethodPatch, "/api/v1/config", `{"revision":"1","set":{},"unset":[]}`},
		{http.MethodPost, "/api/v1/runs/reconcile-stale", `{}`},
		{http.MethodPost, "/webhook/forward", `{}`},
	}
	for _, route := range blockedRoutes {
		rec = httptest.NewRecorder()
		req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
		req.RemoteAddr = "127.0.0.1:54321"
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s while draining status = %d body=%s, want 503", route.method, route.path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "draining") {
			t.Fatalf("%s %s while draining body = %s, want draining reason", route.method, route.path, rec.Body.String())
		}
	}

	// Work-reducing operator controls (stop-all) remain allowed while draining.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/runs/active/stop-all", nil))
	if rec.Code != http.StatusOK || stopAllCalls != 1 {
		t.Fatalf("POST /api/v1/runs/active/stop-all while draining status=%d calls=%d body=%s, want 200 and 1 call", rec.Code, stopAllCalls, rec.Body.String())
	}

	// Releasing the active operation flips GET /api/v1/daemon/drain to drained=true
	// once any background startup tick exits.
	opLease.Release()
	drainDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(drainDeadline) {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/daemon/drain", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/daemon/drain after release status = %d, want 200", rec.Code)
		}
		drainEnv = pkgapi.Envelope[looperdruntime.DrainStatus]{}
		if err := json.Unmarshal(rec.Body.Bytes(), &drainEnv); err != nil || drainEnv.Data == nil {
			t.Fatalf("decode drained status failed: %v", err)
		}
		if drainEnv.Data.Drained {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !drainEnv.Data.Draining || !drainEnv.Data.Drained || drainEnv.Data.ActiveTasks != 0 {
		t.Fatalf("drained status = %#v, want draining=true drained=true activeTasks=0", *drainEnv.Data)
	}

	// POST /api/v1/daemon/undrain resumes ready state and omits service.drain from /api/v1/status.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/undrain", strings.NewReader(`{"reason":"cancel"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/daemon/undrain status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	drainEnv = pkgapi.Envelope[looperdruntime.DrainStatus]{}
	if err := json.Unmarshal(rec.Body.Bytes(), &drainEnv); err != nil || drainEnv.Data == nil {
		t.Fatalf("decode undrain response failed: %v", err)
	}
	if drainEnv.Data.Draining || drainEnv.Data.AdmissionState != looperdruntime.AdmissionReady {
		t.Fatalf("undrain response = %#v, want draining=false ready", *drainEnv.Data)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	statusEnv = pkgapi.Envelope[map[string]any]{}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusEnv); err != nil || statusEnv.Data == nil {
		t.Fatalf("decode status after undrain failed: %v", err)
	}
	service = (*statusEnv.Data)["service"].(map[string]any)
	if service["admissionState"] != "ready" {
		t.Fatalf("service.admissionState after undrain = %#v, want ready", service["admissionState"])
	}
	if _, exists := service["drain"]; exists {
		t.Fatalf("service.drain should be omitted when ready, got %#v", service["drain"])
	}

	// DELETE /api/v1/daemon/drain also undrains.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-drain status = %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/daemon/drain", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/daemon/drain status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if got := rt.AdmissionState(); got != looperdruntime.AdmissionReady {
		t.Fatalf("AdmissionState after DELETE /api/v1/daemon/drain = %q, want ready", got)
	}

	// When degraded, stop-all is STILL blocked with 503 (only draining allows work-reducing controls).
	if err := rt.MarkDegraded("forced degrade"); err != nil {
		t.Fatalf("MarkDegraded() error = %v", err)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/runs/active/stop-all", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /api/v1/runs/active/stop-all while degraded status = %d, want 503", rec.Code)
	}
}

// Contract (review P1 #3, P2 #6, P2 #7):
// - In-flight admitted HTTP mutations keep GET /api/v1/daemon/drain non-idle until complete.
// - GET /api/v1/agent/models suppresses new vendor CLI probes while draining (returns static baseline).
// - POST /api/v1/daemon/drain with seal=true atomically transitions draining → stopping so undrain fails.
func TestDaemonDrainSealInFlightHTTPMutationAndModelProbeSuppression(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	cfg, err := config.DefaultConfig(workingDir)
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Storage.DBPath = filepath.Join(workingDir, "runtime.sqlite")
	backupDir := filepath.Join(workingDir, "backups")
	cfg.Storage.BackupDir = &backupDir

	rt := looperdruntime.New(looperdruntime.Options{Config: cfg})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { rt.Stop("test cleanup") })
	_ = rt.WaitForDeferredReviewerRecovery(context.Background())
	_ = rt.WaitForHumanAttentionRecoveryNotify(context.Background())

	stopEntered := make(chan struct{})
	stopRelease := make(chan struct{})
	handler := NewHandler(Context{
		Config:  cfg,
		Runtime: rt,
		StopAll: func(ctx context.Context, reason string) (any, error) {
			close(stopEntered)
			<-stopRelease
			return map[string]any{"stopped": true}, nil
		},
	})

	// Enter drain mode, then start an in-flight HTTP mutation (stop-all is allowed during draining).
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(`{"reason":"restart"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/daemon/drain status = %d, want 200", rec.Code)
	}
	var startEnv pkgapi.Envelope[looperdruntime.DrainStatus]
	if err := json.Unmarshal(rec.Body.Bytes(), &startEnv); err != nil || startEnv.Data == nil {
		t.Fatalf("decode start drain failed: %v", err)
	}
	drainEpoch := startEnv.Data.Epoch

	stopDone := make(chan int, 1)
	go func() {
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v1/runs/active/stop-all", nil))
		stopDone <- r.Code
	}()
	<-stopEntered

	// While stop-all HTTP mutation is in progress, drain reports httpMutations=1, drained=false.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/daemon/drain", nil))
	var drainEnv pkgapi.Envelope[looperdruntime.DrainStatus]
	if err := json.Unmarshal(rec.Body.Bytes(), &drainEnv); err != nil || drainEnv.Data == nil {
		t.Fatalf("decode drain status failed: %v", err)
	}
	if drainEnv.Data.Drained || drainEnv.Data.InFlight.HTTPMutations != 1 {
		t.Fatalf("drain status during in-flight HTTP mutation = %#v, want drained=false httpMutations=1", *drainEnv.Data)
	}

	// GET /api/v1/agent/models during draining suppresses probes and serves static suggestions.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/agent/models?vendor=codex&refresh=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/agent/models while draining status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var modelsEnv pkgapi.Envelope[map[string]any]
	if err := json.Unmarshal(rec.Body.Bytes(), &modelsEnv); err != nil || modelsEnv.Data == nil {
		t.Fatalf("decode models response failed: %v", err)
	}
	sources, _ := (*modelsEnv.Data)["sources"].(map[string]any)
	if sources["probe"] != "skipped" {
		t.Fatalf("models sources.probe while draining = %#v, want skipped", sources)
	}

	// Release the in-flight HTTP mutation.
	close(stopRelease)
	if code := <-stopDone; code != http.StatusOK {
		t.Fatalf("stop-all status = %d, want 200", code)
	}

	// Wrong expectedPid returns 503 without sealing the daemon.
	rec = httptest.NewRecorder()
	badPIDBody := fmt.Sprintf(`{"reason":"restart","seal":true,"expectedEpoch":%d,"expectedPid":%d}`, drainEpoch, os.Getpid()+99999)
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(badPIDBody)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("seal with wrong expectedPid status = %d body=%s, want 503", rec.Code, rec.Body.String())
	}
	if got := rt.AdmissionState(); got != looperdruntime.AdmissionDraining {
		t.Fatalf("AdmissionState after wrong-PID seal = %q, want still draining", got)
	}

	// Concurrent undrain causes conditional seal with the old epoch to fail with 503 (never silently re-drains).
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/undrain", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("undrain status = %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	staleBody := fmt.Sprintf(`{"reason":"restart","seal":true,"expectedEpoch":%d,"expectedPid":%d}`, drainEpoch, os.Getpid())
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(staleBody)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("seal after concurrent undrain status = %d body=%s, want 503", rec.Code, rec.Body.String())
	}
	if got := rt.AdmissionState(); got != looperdruntime.AdmissionReady {
		t.Fatalf("AdmissionState after rejected seal = %q, want still ready", got)
	}

	// Wrong expectedPid on initial POST /api/v1/daemon/drain fails with 503 without entering drain.
	rec = httptest.NewRecorder()
	wrongInitialBody := fmt.Sprintf(`{"reason":"wrong","expectedPid":%d}`, os.Getpid()+99999)
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(wrongInitialBody)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("initial drain with wrong expectedPid status = %d body=%s, want 503", rec.Code, rec.Body.String())
	}
	if got := rt.AdmissionState(); got != looperdruntime.AdmissionReady {
		t.Fatalf("AdmissionState after wrong-PID initial drain = %q, want still ready", got)
	}

	// Re-drain and conditionally seal with matching epoch and PID.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(`{"reason":"restart"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-drain status = %d, want 200", rec.Code)
	}
	startEnv = pkgapi.Envelope[looperdruntime.DrainStatus]{}
	if err := json.Unmarshal(rec.Body.Bytes(), &startEnv); err != nil || startEnv.Data == nil {
		t.Fatalf("decode re-drain failed: %v", err)
	}
	newEpoch := startEnv.Data.Epoch

	sealBody := fmt.Sprintf(`{"reason":"restart","seal":true,"expectedEpoch":%d,"expectedPid":%d}`, newEpoch, os.Getpid())
	sealDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(sealDeadline) {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", strings.NewReader(sealBody)))
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/daemon/drain seal status = %d body=%s, want 200", rec.Code, rec.Body.String())
		}
		drainEnv = pkgapi.Envelope[looperdruntime.DrainStatus]{}
		if err := json.Unmarshal(rec.Body.Bytes(), &drainEnv); err != nil || drainEnv.Data == nil {
			t.Fatalf("decode sealed drain response failed: %v", err)
		}
		if drainEnv.Data.Sealed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !drainEnv.Data.Sealed || !drainEnv.Data.Drained || drainEnv.Data.AdmissionState != looperdruntime.AdmissionStopping || drainEnv.Data.PID <= 0 {
		t.Fatalf("sealed drain response = %#v, want sealed=true drained=true stopping pid>0", *drainEnv.Data)
	}

	// Undrain after seal must return 503.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/undrain", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /api/v1/daemon/undrain after seal status = %d body=%s, want 503", rec.Code, rec.Body.String())
	}
}

func TestDaemonDrainRouteRequiresAuthAndHandlesUnavailableController(t *testing.T) {
	t.Parallel()

	cfg, err := config.DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	token := "secret-local-token"
	cfg.Server.AuthMode = config.AuthModeLocalToken
	cfg.Server.LocalToken = &token

	// Runtime without drain controller returns 501 once authenticated, and 401 without token.
	handler := NewHandler(Context{
		Config:  cfg,
		Runtime: admissionGateRuntime{err: nil},
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/v1/daemon/drain status = %d, want 401", rec.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/daemon/drain", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("POST /api/v1/daemon/drain without controller status = %d body=%s, want 501", rec.Code, rec.Body.String())
	}
}
