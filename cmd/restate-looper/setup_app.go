package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	ghclient "restate-looper/internal/github"
)

const (
	defaultGitHubWebBase = "https://github.com"
	defaultGitHubAPIBase = "https://api.github.com"
	defaultAppHomepage   = "https://github.com/nexu-io/looper"
)

// AppManifestHookAttributes represents GitHub's hook_attributes manifest section.
type AppManifestHookAttributes struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// AppManifest matches the official GitHub App Manifest specification.
type AppManifest struct {
	Name               string                    `json:"name"`
	URL                string                    `json:"url"`
	HookAttributes     AppManifestHookAttributes `json:"hook_attributes"`
	RedirectURL        string                    `json:"redirect_url"`
	Public             bool                      `json:"public"`
	DefaultPermissions map[string]string         `json:"default_permissions"`
	DefaultEvents      []string                  `json:"default_events"`
}

type setupAppOptions struct {
	Org           string
	Name          string
	WebhookURL    string
	CallbackURL   string
	Port          int
	OutPath       string
	GitHubWebBase string
	GitHubAPIBase string
	HTTPClient    *http.Client
	Stdout        io.Writer
}

func runSetupApp(args []string) error {
	fs := flag.NewFlagSet("setup-app", flag.ContinueOnError)
	org := fs.String("org", "nexu-io", "GitHub organization slug (empty = personal account)")
	name := fs.String("name", "looper-rsi", "GitHub App display name")
	webhookURL := fs.String("webhook-url", "", "Public base URL for webhook delivery (e.g. https://looper.example.com)")
	callbackURL := fs.String("callback-url", "", "Optional public/tailnet callback URL (defaults to http://127.0.0.1:<port>/callback)")
	port := fs.Int("port", 18990, "Localhost HTTP port for the GitHub App Manifest flow")
	outPath := fs.String("out", ghclient.DefaultAppCredsPath(), "Output path for GitHub App credentials JSON (saved with 0600 perms)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*webhookURL) == "" {
		return errors.New("--webhook-url is required (e.g. --webhook-url https://looper.example.com)")
	}
	if *port <= 0 || *port > 65535 {
		return fmt.Errorf("invalid --port: %d", *port)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return executeSetupApp(ctx, setupAppOptions{
		Org:           strings.TrimSpace(*org),
		Name:          strings.TrimSpace(*name),
		WebhookURL:    strings.TrimSpace(*webhookURL),
		CallbackURL:   strings.TrimSpace(*callbackURL),
		Port:          *port,
		OutPath:       ghclient.ExpandPath(*outPath),
		GitHubWebBase: defaultGitHubWebBase,
		GitHubAPIBase: defaultGitHubAPIBase,
		Stdout:        os.Stdout,
	})
}

func buildAppManifest(name, webhookURL string, port int, callbackURL ...string) (AppManifest, error) {
	if strings.TrimSpace(name) == "" {
		name = "looper-rsi"
	}
	hookURL, err := normalizeWebhookEndpoint(webhookURL)
	if err != nil {
		return AppManifest{}, err
	}
	redirectURL := fmt.Sprintf("http://127.0.0.1:%d/callback", port)
	if len(callbackURL) > 0 && strings.TrimSpace(callbackURL[0]) != "" {
		redirectURL = strings.TrimSpace(callbackURL[0])
	}
	return AppManifest{
		Name: name,
		URL:  defaultAppHomepage,
		HookAttributes: AppManifestHookAttributes{
			URL:    hookURL,
			Active: true,
		},
		RedirectURL: redirectURL,
		Public:      false,
		DefaultPermissions: map[string]string{
			"contents":      "write",
			"issues":        "write",
			"pull_requests": "write",
			"checks":        "write",
			"actions":       "write", // to run failed checks again
			"statuses":      "read",
			"metadata":      "read",
		},
		DefaultEvents: []string{
			"issues",
			"issue_comment",
			"pull_request",
			"pull_request_review",
			"pull_request_review_comment",
			"check_suite",
			"check_run",
			"push",
		},
	}, nil
}

func normalizeWebhookEndpoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("webhook URL is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid --webhook-url %q: must be an http(s) URL", raw)
	}
	clean := strings.TrimRight(trimmed, "/")
	if strings.HasSuffix(clean, "/webhooks/github") {
		return clean, nil
	}
	return clean + "/webhooks/github", nil
}

func githubManifestActionURL(webBase, org string) string {
	base := strings.TrimRight(strings.TrimSpace(webBase), "/")
	if base == "" {
		base = defaultGitHubWebBase
	}
	if strings.TrimSpace(org) == "" {
		return base + "/settings/apps/new"
	}
	return fmt.Sprintf("%s/organizations/%s/settings/apps/new", base, url.PathEscape(strings.TrimSpace(org)))
}

type setupAppResult struct {
	Creds      *ghclient.AppCredentials
	SavedPath  string
	InstallURL string
}

var manifestFormTmpl = template.Must(template.New("manifest-form").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Create GitHub App — {{.Name}}</title>
  <style>
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; max-width: 640px; margin: 48px auto; padding: 0 20px; color: #111827; line-height: 1.5; }
    .card { border: 1px solid #e5e7eb; border-radius: 10px; padding: 24px; background: #fff; box-shadow: 0 1px 3px rgba(0,0,0,0.06); }
    button { background: #1f883d; color: #fff; border: 0; border-radius: 6px; padding: 10px 18px; font-size: 15px; font-weight: 600; cursor: pointer; }
    button:hover { background: #1a7f37; }
    code { background: #f3f4f6; padding: 2px 6px; border-radius: 4px; font-size: 13px; }
  </style>
</head>
<body>
  <div class="card">
    <h1>Create GitHub App: {{.Name}}</h1>
    <p>Redirecting to GitHub App Manifest registration at <code>{{.ActionURL}}</code>...</p>
    <form id="manifest-form" method="post" action="{{.ActionURL}}">
      <input type="hidden" name="manifest" value="{{.ManifestJSON}}">
      <button type="submit">Create GitHub App on GitHub</button>
    </form>
  </div>
  <script>
    window.addEventListener('DOMContentLoaded', function () {
      document.getElementById('manifest-form').submit();
    });
  </script>
</body>
</html>
`))

var setupSuccessTmpl = template.Must(template.New("setup-success").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>GitHub App Created — {{.Name}}</title>
  <style>
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; max-width: 640px; margin: 48px auto; padding: 0 20px; color: #111827; line-height: 1.5; }
    .card { border: 1px solid #d1fae5; border-radius: 10px; padding: 24px; background: #f0fdf4; }
    a.btn { display: inline-block; margin-top: 12px; background: #1f883d; color: #fff; text-decoration: none; border-radius: 6px; padding: 10px 18px; font-weight: 600; }
    a.btn:hover { background: #1a7f37; }
    code { background: #e5e7eb; padding: 2px 6px; border-radius: 4px; font-size: 13px; }
  </style>
</head>
<body>
  <div class="card">
    <h1>GitHub App Ready: {{.Name}}</h1>
    <p>App ID: <code>{{.ID}}</code> &middot; Slug: <code>{{.Slug}}</code> &middot; Owner: <code>{{.Owner}}</code></p>
    <p>Credentials saved with <code>0600</code> permissions to <code>{{.SavedPath}}</code>. You may now close this tab after installing the App.</p>
    <a class="btn" href="{{.InstallURL}}">Install {{.Slug}} on Repositories</a>
  </div>
</body>
</html>
`))

func newSetupAppHandler(opts setupAppOptions, doneCh chan<- setupAppResult) (http.Handler, AppManifest, error) {
	manifest, err := buildAppManifest(opts.Name, opts.WebhookURL, opts.Port, opts.CallbackURL)
	if err != nil {
		return nil, AppManifest{}, err
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return nil, AppManifest{}, fmt.Errorf("marshal manifest: %w", err)
	}
	actionURL := githubManifestActionURL(opts.GitHubWebBase, opts.Org)
	apiBase := strings.TrimRight(strings.TrimSpace(opts.GitHubAPIBase), "/")
	if apiBase == "" {
		apiBase = defaultGitHubAPIBase
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	var once sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var buf bytes.Buffer
		if err := manifestFormTmpl.Execute(&buf, struct {
			Name         string
			ActionURL    string
			ManifestJSON string
		}{
			Name:         manifest.Name,
			ActionURL:    actionURL,
			ManifestJSON: string(manifestBytes),
		}); err != nil {
			http.Error(w, "render manifest form failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	})

	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		code := strings.TrimSpace(r.URL.Query().Get("code"))
		if code == "" {
			http.Error(w, "missing required query parameter: code", http.StatusBadRequest)
			return
		}

		creds, err := convertAppManifestCode(r.Context(), httpClient, apiBase, code)
		if err != nil {
			http.Error(w, fmt.Sprintf("manifest conversion failed: %v", err), http.StatusBadGateway)
			return
		}
		if err := ghclient.SaveAppCredentials(opts.OutPath, creds); err != nil {
			http.Error(w, fmt.Sprintf("failed to save app credentials: %v", err), http.StatusInternalServerError)
			return
		}

		installURL := creds.InstallURL()
		var buf bytes.Buffer
		if err := setupSuccessTmpl.Execute(&buf, struct {
			Name       string
			ID         int64
			Slug       string
			Owner      string
			SavedPath  string
			InstallURL string
		}{
			Name:       creds.Name,
			ID:         creds.ID,
			Slug:       creds.Slug,
			Owner:      creds.Owner.Login,
			SavedPath:  opts.OutPath,
			InstallURL: installURL,
		}); err != nil {
			http.Error(w, "render success page failed", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}

		once.Do(func() {
			if doneCh != nil {
				doneCh <- setupAppResult{
					Creds:      creds,
					SavedPath:  opts.OutPath,
					InstallURL: installURL,
				}
			}
		})
	})

	return mux, manifest, nil
}

func convertAppManifestCode(ctx context.Context, httpClient *http.Client, apiBase, code string) (*ghclient.AppCredentials, error) {
	endpoint := fmt.Sprintf("%s/app-manifests/%s/conversions", strings.TrimRight(apiBase, "/"), url.PathEscape(code))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build conversion request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read conversion response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Never echo raw body if it might contain partial credentials; return status + safe message if present.
		var apiErr struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &apiErr)
		if apiErr.Message != "" {
			return nil, fmt.Errorf("GitHub manifest conversion returned HTTP %d: %s", resp.StatusCode, apiErr.Message)
		}
		return nil, fmt.Errorf("GitHub manifest conversion returned HTTP %d", resp.StatusCode)
	}

	var creds ghclient.AppCredentials
	if err := json.Unmarshal(body, &creds); err != nil {
		return nil, fmt.Errorf("decode manifest conversion JSON: %w", err)
	}
	if creds.ID <= 0 || strings.TrimSpace(creds.PEM) == "" {
		return nil, errors.New("manifest conversion response missing required id or pem")
	}
	return &creds, nil
}

func executeSetupApp(ctx context.Context, opts setupAppOptions) error {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	doneCh := make(chan setupAppResult, 1)
	handler, manifest, err := newSetupAppHandler(opts, doneCh)
	if err != nil {
		return err
	}

	addr := fmt.Sprintf("127.0.0.1:%d", opts.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	openURL := fmt.Sprintf("http://%s/", addr)
	if u, err := url.Parse(manifest.RedirectURL); err == nil && u.Scheme != "" && u.Host != "" {
		openURL = fmt.Sprintf("%s://%s/", u.Scheme, u.Host)
	}
	fmt.Fprintf(opts.Stdout, "=== restate-looper setup-app (%s) ===\n", manifest.Name)
	fmt.Fprintf(opts.Stdout, "  Local listen:    http://%s/\n", addr)
	fmt.Fprintf(opts.Stdout, "  Open in browser: %s\n", openURL)
	fmt.Fprintf(opts.Stdout, "  Webhook target:  %s\n", manifest.HookAttributes.URL)
	fmt.Fprintf(opts.Stdout, "  Output file:     %s (mode 0600, dir 0700)\n", opts.OutPath)
	fmt.Fprintf(opts.Stdout, "  Waiting for GitHub App Manifest callback at %s ...\n", manifest.RedirectURL)

	select {
	case res := <-doneCh:
		// Print strictly non-secret summary + installation URL, then shut down gracefully.
		fmt.Fprintf(opts.Stdout, "\n[setup-app] GitHub App created successfully!\n")
		fmt.Fprintf(opts.Stdout, "  Summary:     %s\n", res.Creds.RedactedSummary())
		fmt.Fprintf(opts.Stdout, "  Saved to:    %s (0600)\n", res.SavedPath)
		fmt.Fprintf(opts.Stdout, "  Install URL: %s\n", res.InstallURL)
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return ctx.Err()
	}
}
