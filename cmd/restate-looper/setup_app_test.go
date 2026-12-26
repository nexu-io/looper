package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
)

func generateCmdTestPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
}

func TestSetupAppManifestJSONAndOrgActionURL(t *testing.T) {
	t.Parallel()

	manifest, err := buildAppManifest("looper-rsi", "https://looper.example.com", 18990)
	if err != nil {
		t.Fatalf("buildAppManifest: %v", err)
	}

	if manifest.Name != "looper-rsi" {
		t.Fatalf("expected name=looper-rsi, got %q", manifest.Name)
	}
	if manifest.URL != "https://github.com/nexu-io/looper" {
		t.Fatalf("expected url=https://github.com/nexu-io/looper, got %q", manifest.URL)
	}
	if manifest.HookAttributes.URL != "https://looper.example.com/webhooks/github" || !manifest.HookAttributes.Active {
		t.Fatalf("unexpected hook_attributes: %+v", manifest.HookAttributes)
	}
	if manifest.RedirectURL != "http://127.0.0.1:18990/callback" {
		t.Fatalf("unexpected redirect_url: %q", manifest.RedirectURL)
	}
	if manifest.Public {
		t.Fatalf("expected public=false")
	}

	wantPerms := map[string]string{
		"contents":      "write",
		"issues":        "write",
		"pull_requests": "write",
		"checks":        "read",
		"statuses":      "read",
		"metadata":      "read",
	}
	if len(manifest.DefaultPermissions) != len(wantPerms) {
		t.Fatalf("unexpected permissions count: got %v want %v", manifest.DefaultPermissions, wantPerms)
	}
	for k, want := range wantPerms {
		if got := manifest.DefaultPermissions[k]; got != want {
			t.Fatalf("permission %q: got %q want %q", k, got, want)
		}
	}

	wantEvents := []string{
		"issues",
		"issue_comment",
		"pull_request",
		"pull_request_review",
		"pull_request_review_comment",
		"check_suite",
		"check_run",
	}
	if strings.Join(manifest.DefaultEvents, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("default_events mismatch:\ngot:  %v\nwant: %v", manifest.DefaultEvents, wantEvents)
	}

	// Verify both org and personal GitHub App creation URLs.
	if got := githubManifestActionURL("", "nexu-io"); got != "https://github.com/organizations/nexu-io/settings/apps/new" {
		t.Fatalf("unexpected org action URL: %q", got)
	}
	if got := githubManifestActionURL("", ""); got != "https://github.com/settings/apps/new" {
		t.Fatalf("unexpected personal action URL: %q", got)
	}

	// Verify idempotent /webhooks/github suffix handling.
	m2, err := buildAppManifest("looper-rsi", "https://looper.example.com/webhooks/github", 18990)
	if err != nil || m2.HookAttributes.URL != "https://looper.example.com/webhooks/github" {
		t.Fatalf("unexpected normalized hook url: %+v err=%v", m2.HookAttributes, err)
	}
}

func TestSetupAppFullFlowWithHTTPTestServer(t *testing.T) {
	t.Parallel()

	const (
		manifestCode  = "manifest-code-xyz-789"
		webhookSecret = "whsec_super_secret_do_not_log_98765"
		clientSecret  = "cli_super_secret_do_not_log_54321"
	)
	testPEM := generateCmdTestPEM(t)

	var conversionHits atomic.Int64
	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app-manifests/"+manifestCode+"/conversions" {
			t.Errorf("unexpected GitHub API request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("expected Accept: application/vnd.github+json, got %q", r.Header.Get("Accept"))
		}
		conversionHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":             1234567,
			"slug":           "looper-rsi",
			"name":           "looper-rsi",
			"owner":          map[string]any{"login": "nexu-io", "id": 99, "type": "Organization"},
			"pem":            testPEM,
			"webhook_secret": webhookSecret,
			"client_id":      "Iv23liExampleID",
			"client_secret":  clientSecret,
			"html_url":       "https://github.com/apps/looper-rsi",
			"created_at":     "2026-12-25T18:00:00Z",
		})
	}))
	defer ghMock.Close()

	port, err := findFreePort()
	if err != nil {
		t.Fatalf("findFreePort: %v", err)
	}
	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "secrets", "github-app.json")

	var stdoutBuf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- executeSetupApp(ctx, setupAppOptions{
			Org:           "nexu-io",
			Name:          "looper-rsi",
			WebhookURL:    "https://looper.example.com",
			Port:          port,
			OutPath:       outPath,
			GitHubWebBase: "https://github.com",
			GitHubAPIBase: ghMock.URL,
			Stdout:        &stdoutBuf,
		})
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if err := waitForTCP(ctx, addr, 5*time.Second); err != nil {
		t.Fatalf("waitForTCP setup-app: %v", err)
	}

	// 1. Fetch GET / and verify manifest form & embedded manifest JSON.
	resp, err := http.Get("http://" + addr + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	indexBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / returned %d: %s", resp.StatusCode, string(indexBytes))
	}
	indexHTML := string(indexBytes)
	if !strings.Contains(indexHTML, `action="https://github.com/organizations/nexu-io/settings/apps/new"`) {
		t.Fatalf("expected org manifest action URL in HTML, got:\n%s", indexHTML)
	}
	re := regexp.MustCompile(`name="manifest"\s+value="([^"]+)"`)
	match := re.FindStringSubmatch(indexHTML)
	if len(match) != 2 {
		t.Fatalf("manifest hidden input not found in HTML:\n%s", indexHTML)
	}
	var parsedManifest AppManifest
	if err := json.Unmarshal([]byte(html.UnescapeString(match[1])), &parsedManifest); err != nil {
		t.Fatalf("decode embedded manifest JSON: %v", err)
	}
	if parsedManifest.Name != "looper-rsi" || parsedManifest.RedirectURL != fmt.Sprintf("http://127.0.0.1:%d/callback", port) {
		t.Fatalf("unexpected embedded manifest: %+v", parsedManifest)
	}

	// 2. Hit GET /callback?code=... and verify conversion, saved 0600 file, success HTML, and clean exit!
	cbResp, err := http.Get(fmt.Sprintf("http://%s/callback?code=%s", addr, manifestCode))
	if err != nil {
		t.Fatalf("GET /callback: %v", err)
	}
	cbBytes, _ := io.ReadAll(cbResp.Body)
	_ = cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /callback returned %d: %s", cbResp.StatusCode, string(cbBytes))
	}
	cbHTML := string(cbBytes)
	if !strings.Contains(cbHTML, "https://github.com/apps/looper-rsi/installations/new") {
		t.Fatalf("expected install URL button in callback HTML:\n%s", cbHTML)
	}

	// Wait for executeSetupApp to exit cleanly.
	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("executeSetupApp returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for executeSetupApp to exit after callback")
	}

	if conversionHits.Load() != 1 {
		t.Fatalf("expected 1 GitHub manifest conversion POST, got %d", conversionHits.Load())
	}

	// Verify saved file permissions (0700 dir, 0600 file) and contents.
	dirInfo, err := os.Stat(filepath.Dir(outPath))
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 dir perms, got err=%v perm=%04o", err, dirInfo.Mode().Perm())
	}
	fileInfo, err := os.Stat(outPath)
	if err != nil || fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 file perms, got err=%v perm=%04o", err, fileInfo.Mode().Perm())
	}
	loaded, err := ghclient.LoadAppCredentials(outPath)
	if err != nil {
		t.Fatalf("LoadAppCredentials: %v", err)
	}
	if loaded.ID != 1234567 || loaded.Slug != "looper-rsi" || loaded.WebhookSecret != webhookSecret {
		t.Fatalf("saved credentials mismatch: %s", loaded.RedactedSummary())
	}

	// Verify neither stdout nor callback HTML ever leaked secrets!
	stdoutText := stdoutBuf.String()
	if !strings.Contains(stdoutText, "https://github.com/apps/looper-rsi/installations/new") {
		t.Fatalf("expected install URL in stdout:\n%s", stdoutText)
	}
	for _, secret := range []string{"BEGIN RSA PRIVATE KEY", webhookSecret, clientSecret, testPEM[:40]} {
		if strings.Contains(stdoutText, secret) {
			t.Fatalf("stdout leaked secret %q", secret)
		}
		if strings.Contains(cbHTML, secret) {
			t.Fatalf("callback HTML leaked secret %q", secret)
		}
	}
}

func TestWebhookHandlerHMACFromAppCreds(t *testing.T) {
	t.Parallel()

	creds := &ghclient.AppCredentials{
		ID:            9001,
		Slug:          "looper-rsi",
		WebhookSecret: "app-derived-secret-value",
	}
	secret, source := resolveWebhookSecret("", creds)
	if secret != creds.WebhookSecret || source != "github-app-creds" {
		t.Fatalf("expected webhook secret from app creds, got secret=%q source=%q", secret, source)
	}

	var forwardedDelivery string
	var forwardedPath string
	restateMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwardedDelivery = r.Header.Get("idempotency-key")
		forwardedPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"reviewed"}`))
	}))
	defer restateMock.Close()

	h := newWebhookHandler(newEventForwarder(restateMock.URL, "policy-abc"), secret)
	payload := []byte(`{"action":"synchronize","pull_request":{"number":719,"head":{"sha":"abc123"}},"repository":{"name":"looper","owner":{"login":"nexu-io"}}}`)

	// Missing/invalid HMAC signature -> 401 Unauthorized.
	badReq := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	badReq.Header.Set("X-GitHub-Event", "pull_request")
	badReq.Header.Set("X-GitHub-Delivery", "deliv-1")
	badReq.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", badRec.Code)
	}

	// Valid HMAC-SHA256 signature on /webhooks/github -> forwarded with idempotency-key!
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	validSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	goodReq := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	goodReq.Header.Set("X-GitHub-Event", "pull_request")
	goodReq.Header.Set("X-GitHub-Delivery", "deliv-719-valid")
	goodReq.Header.Set("X-Hub-Signature-256", validSig)
	goodRec := httptest.NewRecorder()
	h.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for valid signed webhook, got %d: %s", goodRec.Code, goodRec.Body.String())
	}
	if forwardedDelivery != "deliv-719-valid" {
		t.Fatalf("expected idempotency-key deliv-719-valid, got %q", forwardedDelivery)
	}
	if !strings.Contains(forwardedPath, "/ItemLedger/") || !strings.HasSuffix(forwardedPath, "/OnGitHubEvent/send") {
		t.Fatalf("unexpected Restate target path: %q", forwardedPath)
	}
}

func TestRSIBacklogReportGenerationAndIssueTriage(t *testing.T) {
	t.Parallel()

	iss := ghclient.IssueSummary{
		Number:  725,
		Title:   "fix: harden auth token refresh under concurrency",
		Body:    "Ensure GitHub App auth token refresh does not race.",
		Author:  "alice",
		Labels:  []string{"bug", "security"},
		HTMLURL: "https://github.com/nexu-io/looper/issues/725",
	}

	triage, err := triageIssueReadOnly(context.Background(), "nexu-io", "looper", "v2/restate-looper", "", "", false, nil, iss)
	if err != nil {
		t.Fatalf("triageIssueReadOnly: %v", err)
	}
	if triage.Priority != "P0" || triage.Category != "security" || triage.BaseBranch != "v2/restate-looper" {
		t.Fatalf("unexpected triage classification: %+v", triage)
	}
	if len(triage.PlanSteps) < 3 || len(triage.Risks) == 0 {
		t.Fatalf("expected structured plan steps and auth risk warning, got %+v", triage)
	}

	rsiDir := filepath.Join(t.TempDir(), "rsi")
	report := RSIBacklogReport{
		SchemaVersion: "1.0",
		Repo:          "nexu-io/looper",
		BaseBranch:    "v2/restate-looper",
		ShadowMode:    true,
		LiveCodex:     false,
		AuthMode:      "github-app:looper-rsi(id=12345)",
		Limit:         10,
		TotalItems:    1,
		IssueCount:    1,
		Items: []RSIBacklogItem{
			{
				Kind:               "issue",
				Number:             725,
				Title:              iss.Title,
				Author:             iss.Author,
				Status:             "triaged",
				CharterDecision:    "ok",
				RateLimitAllowed:   true,
				RateLimitRemaining: 59,
				IssueTriage:        triage,
				ProcessedAt:        time.Now().UTC(),
			},
		},
		GeneratedAt: time.Now().UTC(),
	}

	jsonPath, mdPath, err := writeRSIBacklogReports(rsiDir, report)
	if err != nil {
		t.Fatalf("writeRSIBacklogReports: %v", err)
	}
	jsonBytes, err := os.ReadFile(jsonPath)
	if err != nil || !strings.Contains(string(jsonBytes), "v2/restate-looper") {
		t.Fatalf("unexpected json report: err=%v content=%s", err, string(jsonBytes))
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(mdBytes), "#725") || !strings.Contains(string(mdBytes), "v2/restate-looper") {
		t.Fatalf("unexpected markdown report: err=%v content=%s", err, string(mdBytes))
	}
}
