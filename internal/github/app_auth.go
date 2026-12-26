package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
)

const defaultGitHubAPIBase = "https://api.github.com"

// AppOwner represents the owner object returned by GitHub's App Manifest conversion API.
// It also tolerates a plain JSON string for manual/test fixtures.
type AppOwner struct {
	Login string `json:"login"`
	ID    int64  `json:"id,omitempty"`
	Type  string `json:"type,omitempty"`
}

// UnmarshalJSON accepts either a GitHub user/org object or a plain login string.
func (o *AppOwner) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var login string
		if err := json.Unmarshal(data, &login); err != nil {
			return err
		}
		o.Login = login
		return nil
	}
	type alias AppOwner
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*o = AppOwner(a)
	return nil
}

// AppCredentials stores the converted GitHub App credentials persisted by `setup-app`.
// Secrets (PEM, WebhookSecret, ClientSecret) are NEVER emitted by String() or RedactedSummary().
type AppCredentials struct {
	ID            int64     `json:"id"`
	Slug          string    `json:"slug"`
	Name          string    `json:"name"`
	Owner         AppOwner  `json:"owner"`
	PEM           string    `json:"pem"`
	WebhookSecret string    `json:"webhook_secret"`
	ClientID      string    `json:"client_id"`
	ClientSecret  string    `json:"client_secret"`
	HTMLURL       string    `json:"html_url"`
	CreatedAt     time.Time `json:"created_at"`
}

// RedactedSummary returns a safe, non-secret summary suitable for logs and stdout.
func (c *AppCredentials) RedactedSummary() string {
	if c == nil {
		return "<nil>"
	}
	owner := c.Owner.Login
	if owner == "" {
		owner = "unknown"
	}
	return fmt.Sprintf("app_id=%d slug=%s name=%q owner=%s webhook_secret_set=%v",
		c.ID, c.Slug, c.Name, owner, strings.TrimSpace(c.WebhookSecret) != "")
}

// String implements fmt.Stringer without ever revealing secrets.
func (c *AppCredentials) String() string {
	return c.RedactedSummary()
}

// InstallURL returns the GitHub App installation URL for this App.
func (c *AppCredentials) InstallURL() string {
	if c == nil {
		return ""
	}
	if slug := strings.TrimSpace(c.Slug); slug != "" {
		return fmt.Sprintf("https://github.com/apps/%s/installations/new", slug)
	}
	return strings.TrimSpace(c.HTMLURL)
}

// DefaultAppCredsPath returns `~/.restate-looper/secrets/github-app.json`.
func DefaultAppCredsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(".restate-looper", "secrets", "github-app.json")
	}
	return filepath.Join(home, ".restate-looper", "secrets", "github-app.json")
}

// ExpandPath expands a leading `~` or `~/` using the current user's home directory.
func ExpandPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if trimmed == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(trimmed, "~/"))
		}
	}
	return trimmed
}

// SaveAppCredentials writes GitHub App credentials atomically with 0700 directory
// and 0600 file permissions.
func SaveAppCredentials(path string, creds *AppCredentials) error {
	if creds == nil {
		return errors.New("app credentials are nil")
	}
	if creds.ID <= 0 {
		return fmt.Errorf("invalid github app credentials: id must be > 0 (got %d)", creds.ID)
	}
	if strings.TrimSpace(creds.PEM) == "" {
		return errors.New("invalid github app credentials: pem private key is empty")
	}
	target := ExpandPath(path)
	if target == "" {
		target = DefaultAppCredsPath()
	}

	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create credentials dir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod 0700 credentials dir %s: %w", dir, err)
	}

	raw, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal app credentials: %w", err)
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(dir, ".github-app-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp credentials file: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod 0600 temp credentials file: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp credentials file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp credentials file: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("install credentials file %s: %w", target, err)
	}
	if err := os.Chmod(target, 0o600); err != nil {
		return fmt.Errorf("chmod 0600 credentials file %s: %w", target, err)
	}
	return nil
}

// LoadAppCredentials reads and validates a GitHub App credentials JSON file.
func LoadAppCredentials(path string) (*AppCredentials, error) {
	resolved := ExpandPath(path)
	if resolved == "" {
		return nil, errors.New("app credentials path is empty")
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("read app credentials %s: %w", resolved, err)
	}
	var creds AppCredentials
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, fmt.Errorf("parse app credentials %s: %w", resolved, err)
	}
	if creds.ID <= 0 {
		return nil, fmt.Errorf("invalid app credentials %s: id must be > 0", resolved)
	}
	if strings.TrimSpace(creds.PEM) == "" {
		return nil, fmt.Errorf("invalid app credentials %s: missing pem private key", resolved)
	}
	// Validate the RSA private key early without exposing key material.
	if _, err := ghinstallation.NewAppsTransport(http.DefaultTransport, creds.ID, []byte(creds.PEM)); err != nil {
		return nil, fmt.Errorf("invalid app credentials %s: invalid RSA private key: %w", resolved, err)
	}
	return &creds, nil
}

// ResolveAppCredentials checks for a GitHub App credentials file.
// When explicitFlagSet is false and the path does not exist, it returns (nil, "", nil)
// so callers can fall back seamlessly to GITHUB_TOKEN / `gh auth token`.
// When explicitFlagSet is true and the file does not exist, it returns an error.
func ResolveAppCredentials(path string, explicitFlagSet bool) (*AppCredentials, string, error) {
	candidate := strings.TrimSpace(path)
	if candidate == "" {
		candidate = DefaultAppCredsPath()
	}
	resolved := ExpandPath(candidate)
	info, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) && !explicitFlagSet {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("github app credentials %s: %w", resolved, err)
	}
	if info.IsDir() {
		return nil, "", fmt.Errorf("github app credentials %s is a directory", resolved)
	}
	creds, err := LoadAppCredentials(resolved)
	if err != nil {
		return nil, "", err
	}
	return creds, resolved, nil
}

// AppAuthTransport authenticates GitHub API requests as a GitHub App installation
// using bradleyfalzon/ghinstallation/v2. Installation IDs are resolved lazily per
// owner/repo via `GET /repos/{owner}/{repo}/installation` and cached in memory.
type AppAuthTransport struct {
	creds         *AppCredentials
	appsTransport *ghinstallation.AppsTransport
	baseRT        http.RoundTripper
	baseURL       string

	mu             sync.RWMutex
	repoInstallIDs map[string]int64
	installTrs     map[int64]*ghinstallation.Transport
	lookupClient   *http.Client
}

// NewAppAuthTransport constructs a GitHub App transport backed by ghinstallation/v2.
func NewAppAuthTransport(creds *AppCredentials, baseURL string, baseRT http.RoundTripper) (*AppAuthTransport, error) {
	if creds == nil {
		return nil, errors.New("app credentials are nil")
	}
	if creds.ID <= 0 {
		return nil, fmt.Errorf("invalid github app id: %d", creds.ID)
	}
	if strings.TrimSpace(creds.PEM) == "" {
		return nil, errors.New("github app PEM private key is empty")
	}
	if baseRT == nil {
		baseRT = http.DefaultTransport
	}

	atr, err := ghinstallation.NewAppsTransport(baseRT, creds.ID, []byte(creds.PEM))
	if err != nil {
		return nil, fmt.Errorf("init ghinstallation AppsTransport (app_id=%d): %w", creds.ID, err)
	}
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedBase != "" {
		atr.BaseURL = trimmedBase
	} else {
		trimmedBase = defaultGitHubAPIBase
	}

	return &AppAuthTransport{
		creds:          creds,
		appsTransport:  atr,
		baseRT:         baseRT,
		baseURL:        trimmedBase,
		repoInstallIDs: make(map[string]int64),
		installTrs:     make(map[int64]*ghinstallation.Transport),
		lookupClient: &http.Client{
			Transport: atr,
			Timeout:   15 * time.Second,
		},
	}, nil
}

// Credentials returns the backing AppCredentials metadata.
func (t *AppAuthTransport) Credentials() *AppCredentials {
	if t == nil {
		return nil
	}
	return t.creds
}

// RoundTrip authenticates repository requests with the repo's installation token
// and non-repo App endpoints with the App JWT.
func (t *AppAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	owner, repo, ok := extractOwnerRepoFromPath(req.URL.Path)
	if !ok && req.URL.Path == graphQLPath {
		owner, repo, ok = strings.Cut(graphQLRepo(req.Context()), "/")
	}
	if ok {
		tr, err := t.transportForRepo(req.Context(), owner, repo)
		if err != nil {
			return nil, err
		}
		return tr.RoundTrip(req)
	}
	return t.appsTransport.RoundTrip(req)
}

// InstallationToken returns a valid installation access token for owner/repo.
func (t *AppAuthTransport) InstallationToken(ctx context.Context, owner, repo string) (string, error) {
	tr, err := t.transportForRepo(ctx, owner, repo)
	if err != nil {
		return "", err
	}
	return tr.Token(ctx)
}

// InstallationIDForRepo resolves and caches the GitHub App installation ID for owner/repo.
func (t *AppAuthTransport) InstallationIDForRepo(ctx context.Context, owner, repo string) (int64, error) {
	key := strings.ToLower(owner + "/" + repo)
	t.mu.RLock()
	if id, ok := t.repoInstallIDs[key]; ok {
		t.mu.RUnlock()
		return id, nil
	}
	t.mu.RUnlock()

	endpoint := fmt.Sprintf("%s/repos/%s/%s/installation", t.baseURL, owner, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, fmt.Errorf("build installation lookup request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := t.lookupClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("lookup installation for %s/%s: %w", owner, repo, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, fmt.Errorf("read installation lookup response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return 0, fmt.Errorf("github app %q (id=%d) is not installed on %s/%s; install it at %s",
			t.creds.Slug, t.creds.ID, owner, repo, t.creds.InstallURL())
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("lookup installation for %s/%s failed (%d): %s",
			owner, repo, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.ID <= 0 {
		return 0, fmt.Errorf("invalid installation response for %s/%s: %s",
			owner, repo, strings.TrimSpace(string(body)))
	}

	t.mu.Lock()
	t.repoInstallIDs[key] = parsed.ID
	t.mu.Unlock()
	return parsed.ID, nil
}

func (t *AppAuthTransport) transportForRepo(ctx context.Context, owner, repo string) (*ghinstallation.Transport, error) {
	installID, err := t.InstallationIDForRepo(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	t.mu.RLock()
	if tr, ok := t.installTrs[installID]; ok {
		t.mu.RUnlock()
		return tr, nil
	}
	t.mu.RUnlock()

	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok := t.installTrs[installID]; ok {
		return tr, nil
	}
	tr := ghinstallation.NewFromAppsTransport(t.appsTransport, installID)
	tr.BaseURL = t.baseURL
	t.installTrs[installID] = tr
	return tr, nil
}

func extractOwnerRepoFromPath(p string) (string, string, bool) {
	trimmed := strings.TrimPrefix(p, "/")
	// Support GitHub Enterprise /api/v3/repos/{owner}/{repo}/... as well as /repos/{owner}/{repo}/...
	if idx := strings.Index(trimmed, "repos/"); idx >= 0 {
		rest := trimmed[idx+len("repos/"):]
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			return parts[0], parts[1], true
		}
	}
	return "", "", false
}
