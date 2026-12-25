package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func generateTestRSAKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	block := &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}
	return string(pem.EncodeToMemory(block))
}

func TestSaveLoadAppCredentialsPermissionsAndRedaction(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	credsPath := filepath.Join(tmp, "secrets", "github-app.json")
	testPEM := generateTestRSAKeyPEM(t)

	creds := &AppCredentials{
		ID:            424242,
		Slug:          "looper-rsi",
		Name:          "looper-rsi",
		Owner:         AppOwner{Login: "nexu-io", ID: 1001, Type: "Organization"},
		PEM:           testPEM,
		WebhookSecret: "super-secret-webhook-hmac-value",
		ClientID:      "Iv23liTestClientID",
		ClientSecret:  "super-secret-client-secret-value",
		HTMLURL:       "https://github.com/apps/looper-rsi",
		CreatedAt:     time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC),
	}

	if err := SaveAppCredentials(credsPath, creds); err != nil {
		t.Fatalf("SaveAppCredentials: %v", err)
	}

	dirInfo, err := os.Stat(filepath.Dir(credsPath))
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("expected secrets dir perm 0700, got %04o", perm)
	}

	fileInfo, err := os.Stat(credsPath)
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected secrets file perm 0600, got %04o", perm)
	}

	loaded, err := LoadAppCredentials(credsPath)
	if err != nil {
		t.Fatalf("LoadAppCredentials: %v", err)
	}
	if loaded.ID != creds.ID || loaded.Slug != creds.Slug || loaded.Owner.Login != "nexu-io" || loaded.WebhookSecret != creds.WebhookSecret {
		t.Fatalf("loaded credentials mismatch: got %+v", loaded.RedactedSummary())
	}
	if got := loaded.InstallURL(); got != "https://github.com/apps/looper-rsi/installations/new" {
		t.Fatalf("unexpected InstallURL: %q", got)
	}

	// Ensure String() and RedactedSummary() never leak secrets.
	summary := loaded.String()
	for _, secret := range []string{"BEGIN RSA PRIVATE KEY", creds.WebhookSecret, creds.ClientSecret, testPEM[:40]} {
		if strings.Contains(summary, secret) {
			t.Fatalf("RedactedSummary leaked secret %q: %s", secret, summary)
		}
	}

	// Auto-detection returns nil when default/non-explicit path does not exist.
	missingPath := filepath.Join(tmp, "does-not-exist.json")
	autoCreds, resolved, err := ResolveAppCredentials(missingPath, false)
	if err != nil || autoCreds != nil || resolved != "" {
		t.Fatalf("expected (nil, \"\", nil) for missing non-explicit path, got (%v, %q, %v)", autoCreds, resolved, err)
	}
	// Explicit path must error if missing.
	if _, _, err := ResolveAppCredentials(missingPath, true); err == nil {
		t.Fatalf("expected error for missing explicit --app-creds path")
	}
	// Existing file loads cleanly regardless of explicitFlagSet.
	foundCreds, foundPath, err := ResolveAppCredentials(credsPath, false)
	if err != nil || foundCreds == nil || foundPath != credsPath {
		t.Fatalf("expected existing creds to auto-load, got creds=%v path=%q err=%v", foundCreds, foundPath, err)
	}
}

func TestClientGitHubAppAuthListOpenIssuesAndShadowWriteGate(t *testing.T) {
	t.Parallel()

	const (
		appID          = int64(777888)
		installationID = int64(999001)
		installToken   = "ghs_test_installation_token_0123456789"
	)

	testPEM := generateTestRSAKeyPEM(t)
	tmp := t.TempDir()
	credsPath := filepath.Join(tmp, "github-app.json")
	creds := &AppCredentials{
		ID:            appID,
		Slug:          "looper-rsi",
		Name:          "looper-rsi",
		Owner:         AppOwner{Login: "nexu-io"},
		PEM:           testPEM,
		WebhookSecret: "test-webhook-secret",
	}
	if err := SaveAppCredentials(credsPath, creds); err != nil {
		t.Fatalf("SaveAppCredentials: %v", err)
	}

	var (
		installLookups atomic.Int64
		tokenMints     atomic.Int64
		issueListCalls atomic.Int64
		reviewPosts    atomic.Int64
		commentPosts   atomic.Int64
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/repos/nexu-io/looper/installation", func(w http.ResponseWriter, r *http.Request) {
		installLookups.Add(1)
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") || strings.Count(strings.TrimPrefix(auth, "Bearer "), ".") != 2 {
			t.Errorf("expected App JWT Bearer header on installation lookup, got %q", auth)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": installationID})
	})

	mux.HandleFunc("/app/installations/999001/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		tokenMints.Add(1)
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("expected App JWT Bearer header on access_tokens, got %q", auth)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      installToken,
			"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		})
	})

	mux.HandleFunc("/repos/nexu-io/looper/issues", func(w http.ResponseWriter, r *http.Request) {
		issueListCalls.Add(1)
		auth := r.Header.Get("Authorization")
		if auth != "token "+installToken && auth != "Bearer "+installToken {
			t.Errorf("expected installation token header on ListOpenIssues, got %q", auth)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"number":   719,
				"title":    "fix: prevent reviewer truncation",
				"body":     "PR body",
				"state":    "open",
				"html_url": "https://github.com/nexu-io/looper/pull/719",
				"user":     map[string]any{"login": "alice"},
				"labels":   []map[string]any{{"name": "bug"}},
				"comments": 2,
				"pull_request": map[string]any{
					"url": "https://api.github.com/repos/nexu-io/looper/pulls/719",
				},
			},
			{
				"number":   715,
				"title":    "feat: support GitHub App Manifest onboarding",
				"body":     "Allow one-click setup-app.",
				"state":    "open",
				"html_url": "https://github.com/nexu-io/looper/issues/715",
				"user":     map[string]any{"login": "bob"},
				"labels":   []map[string]any{{"name": "enhancement"}, {"name": "rsi"}},
				"comments": 1,
			},
		})
	})

	mux.HandleFunc("/repos/nexu-io/looper/pulls/719/reviews", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		reviewPosts.Add(1)
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "Advisory review") {
			t.Errorf("unexpected review body: %s", string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       55501,
			"state":    "COMMENTED",
			"html_url": "https://github.com/nexu-io/looper/pull/719#pullrequestreview-55501",
		})
	})

	mux.HandleFunc("/repos/nexu-io/looper/issues/715/comments", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		commentPosts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       55502,
			"html_url": "https://github.com/nexu-io/looper/issues/715#issuecomment-55502",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 1. Default client (Shadow == true): GitHub App auth works for reads, writes strictly blocked!
	shadowClient, err := NewClient(context.Background(), ClientConfig{
		AppCredsPath: credsPath,
		BaseURL:      srv.URL,
		DisableGHCLI: true,
	})
	if err != nil {
		t.Fatalf("NewClient(shadow): %v", err)
	}
	if !shadowClient.Shadow {
		t.Fatalf("expected default Client.Shadow == true")
	}
	if !strings.Contains(shadowClient.AuthMode(), "github-app:looper-rsi") {
		t.Fatalf("unexpected AuthMode: %q", shadowClient.AuthMode())
	}

	items, err := shadowClient.ListOpenIssues(context.Background(), "nexu-io", "looper", 10)
	if err != nil {
		t.Fatalf("ListOpenIssues: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 open items, got %d", len(items))
	}
	if !items[0].IsPullRequest || items[0].Number != 719 {
		t.Fatalf("expected first item to be PR #719, got %+v", items[0])
	}
	if items[1].IsPullRequest || items[1].Number != 715 || len(items[1].Labels) != 2 {
		t.Fatalf("expected second item to be Issue #715 with 2 labels, got %+v", items[1])
	}

	tok, err := shadowClient.InstallationToken(context.Background(), "nexu-io", "looper")
	if err != nil || tok != installToken {
		t.Fatalf("expected cached installation token %q, got %q err=%v", installToken, tok, err)
	}
	if installLookups.Load() != 1 || tokenMints.Load() != 1 {
		t.Fatalf("expected 1 installation lookup and 1 token mint (cached), got lookups=%d mints=%d",
			installLookups.Load(), tokenMints.Load())
	}

	// Write methods MUST fail closed with ErrWriteBlocked when Shadow == true.
	if _, err := shadowClient.PostReview(context.Background(), "nexu-io", "looper", 719, ReviewPublishRequest{
		Body:  "Advisory review",
		Event: "COMMENT",
	}); !errors.Is(err, ErrWriteBlocked) {
		t.Fatalf("expected ErrWriteBlocked from PostReview in shadow mode, got %v", err)
	}
	if _, err := shadowClient.PostComment(context.Background(), "nexu-io", "looper", 715, "Triage plan"); !errors.Is(err, ErrWriteBlocked) {
		t.Fatalf("expected ErrWriteBlocked from PostComment in shadow mode, got %v", err)
	}
	if reviewPosts.Load() != 0 || commentPosts.Load() != 0 {
		t.Fatalf("expected 0 write HTTP calls in shadow mode, got reviews=%d comments=%d",
			reviewPosts.Load(), commentPosts.Load())
	}

	// 2. Explicit Shadow == false client: PostReview and PostComment succeed via GitHub App auth.
	writeClient, err := NewClient(context.Background(), ClientConfig{
		AppCredsPath: credsPath,
		Shadow:       BoolPtr(false),
		BaseURL:      srv.URL,
		DisableGHCLI: true,
	})
	if err != nil {
		t.Fatalf("NewClient(write): %v", err)
	}
	if writeClient.Shadow {
		t.Fatalf("expected writeClient.Shadow == false")
	}

	rev, err := writeClient.PostReview(context.Background(), "nexu-io", "looper", 719, ReviewPublishRequest{
		CommitID: "abc123",
		Body:     "Advisory review from looper-rsi",
		Event:    "COMMENT",
		Comments: []ReviewCommentDraft{
			{Path: "internal/foo.go", Line: 10, Body: "Check error handling."},
		},
	})
	if err != nil {
		t.Fatalf("PostReview(Shadow=false): %v", err)
	}
	if rev.ID != 55501 || rev.State != "COMMENTED" {
		t.Fatalf("unexpected PublishedReview: %+v", rev)
	}

	cm, err := writeClient.PostComment(context.Background(), "nexu-io", "looper", 715, "RSI triage complete.")
	if err != nil {
		t.Fatalf("PostComment(Shadow=false): %v", err)
	}
	if cm.ID != 55502 {
		t.Fatalf("unexpected PublishedComment: %+v", cm)
	}
	if reviewPosts.Load() != 1 || commentPosts.Load() != 1 {
		t.Fatalf("expected 1 review POST and 1 comment POST, got reviews=%d comments=%d",
			reviewPosts.Load(), commentPosts.Load())
	}
}
