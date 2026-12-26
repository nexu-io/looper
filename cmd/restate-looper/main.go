package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/restatedev/sdk-go/server"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch subcmd {
	case "setup-app":
		err = runSetupApp(args)
	case "serve":
		err = runServe(args)
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", subcmd)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `restate-looper — Durable GitHub PR Reviewer on Restate + codex app-server

Usage:
  restate-looper setup-app [flags]   One-click GitHub App Manifest registration & 0600 credentials setup
  restate-looper serve     [flags]   Run the Restate service and receive GitHub App events (pull by default, push optional)

Examples:
  restate-looper setup-app --org nexu-io --name looper-rsi --webhook-url https://looper.example.com --port 18990 --out ~/.restate-looper/secrets/github-app.json
  restate-looper serve --repos nexu-io/looper --restate-ingress http://127.0.0.1:8080 --app-creds ~/.restate-looper/secrets/github-app.json --shadow=true
`)
}

// --- serve subcommand ---

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	repos := fs.String("repos", "nexu-io/looper", "Comma-separated owner/repo list to handle; events from other repos are ignored")
	pollEvery := fs.Duration("poll-deliveries", 15*time.Second, "How often to pull App webhook deliveries from GitHub (0 disables; needs App credentials)")
	restateAdmin := fs.String("restate-admin", "http://127.0.0.1:9070", "Restate Admin URL used to register this service on startup (empty skips)")
	advertiseURL := fs.String("advertise-url", "", "URL Restate uses to reach this service (default: derived from --listen)")
	listenAddr := fs.String("listen", "127.0.0.1:9080", "Restate sdk-go service endpoint listen address")
	webhookListen := fs.String("webhook-listen", "127.0.0.1:8081", "GitHub Webhook HTTP ingress listen address (empty disables push)")
	restateIngress := fs.String("restate-ingress", "http://127.0.0.1:8080", "Restate Ingress base URL")
	appCredsPath := fs.String("app-creds", ghclient.DefaultAppCredsPath(), "Path to GitHub App credentials JSON (auto-detected if present)")
	webhookSecret := fs.String("webhook-secret", os.Getenv("GITHUB_WEBHOOK_SECRET"), "GitHub webhook HMAC-SHA256 secret (defaults to app-creds webhook_secret if present)")
	referenceRepo := fs.String("reference-repo", "", "Optional read-only local git mirror seed (--reference-if-able)")
	workDir := fs.String("work-dir", ".restate-looper", "Local working directory for mirrors, worktrees, and shadow artifacts")
	policiesDir := fs.String("policies-dir", "policies", "Directory containing charter.md, policy.md, review.md")
	shadow := fs.Bool("shadow", true, "Enforce read-only shadow mode (mutating GitHub actions forbidden)")
	actIn := fs.String("act-in", "", "Comma-separated owner/repo where Looper may post comments and change labels, even in shadow mode")
	reservedLabels := fs.String("reserved-labels", "", "Comma-separated label prefixes Looper must not touch, e.g. ones that start other automation")
	model := fs.String("model", "", "Optional Codex model override")
	codexBin := fs.String("codex-bin", codexrpc.DefaultCodexBinary(), "Path to codex binary")
	rlCapacity := fs.Float64("rate-limit-capacity", 60, "Default RateLimiter bucket capacity")
	rlRefill := fs.Float64("rate-limit-refill", 60, "Default RateLimiter refill per hour")

	if err := fs.Parse(args); err != nil {
		return err
	}

	appCredsExplicit := flagWasExplicitlySet(fs, "app-creds")
	appCreds, credsFile, err := ghclient.ResolveAppCredentials(*appCredsPath, appCredsExplicit)
	if err != nil {
		return err
	}
	effectiveSecret, secretSource := resolveWebhookSecret(*webhookSecret, appCreds)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	policyHash := computePolicyHash(*policiesDir)
	rt, err := buildRuntime(ctx, runtimeConfig{
		AppCreds:       appCreds,
		ReferenceRepo:  *referenceRepo,
		WorkDir:        *workDir,
		ShadowMode:     *shadow,
		ActIn:          strings.Split(*actIn, ","),
		ReservedLabels: strings.Split(*reservedLabels, ","),
		CodexBin:       *codexBin,
	})
	if err != nil {
		return err
	}
	defer rt.Close()

	forwarder := newEventForwarder(*restateIngress)
	forwarder.self = rt.GHClient.Login()
	forwarder.repos = map[string]bool{}
	for _, slug := range strings.Split(*repos, ",") {
		forwarder.repos[strings.ToLower(strings.TrimSpace(slug))] = true
	}
	restateSrv := server.NewRestate()
	matter := newMatter(rt, *policiesDir, *model, *workDir, restateobj.AcquireReq{Tokens: 1, Capacity: *rlCapacity, RefillPerHour: *rlRefill}, policyHash)
	matter.Manages = func(repo string) bool { return forwarder.repos[strings.ToLower(repo)] }
	restateobj.BindMatters(restateSrv, matter, restateobj.NewRateLimiter())
	webhookHandler := newWebhookHandler(forwarder, effectiveSecret)
	webhookHTTP := &http.Server{
		Addr:              *webhookListen,
		Handler:           webhookHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if *restateAdmin != "" {
		if err := waitForHTTPHealth(ctx, *restateAdmin+"/health", time.Minute); err != nil {
			return err
		}
		if err := restartWorkOfOlderBuild(ctx, *restateAdmin, filepath.Join(*workDir, "build")); err != nil {
			return err
		}
	}

	errCh := make(chan error, 2)
	go func() {
		fmt.Printf("[serve] Restate service endpoint listening on %s (auth=%s shadow=%v policy=%s)\n",
			*listenAddr, rt.GHClient.AuthMode(), *shadow, policyHash)
		if credsFile != "" {
			fmt.Printf("[serve] loaded GitHub App credentials from %s (%s)\n", credsFile, appCreds.RedactedSummary())
		}
		if err := restateSrv.Start(ctx, *listenAddr); err != nil && !errors.Is(err, context.Canceled) {
			errCh <- fmt.Errorf("restate service endpoint: %w", err)
		}
	}()
	if *restateAdmin != "" {
		if err := waitForTCP(ctx, *listenAddr, 15*time.Second); err != nil {
			return err
		}
		serviceURL := *advertiseURL
		if serviceURL == "" {
			var err error
			if serviceURL, err = localServiceURL(*listenAddr); err != nil {
				return err
			}
		}
		names, err := registerRestateDeployment(ctx, *restateAdmin, serviceURL)
		if err != nil {
			return err
		}
		fmt.Printf("[serve] registered with Restate: %s\n", strings.Join(names, ", "))
	}
	if appCreds != nil && *pollEvery > 0 {
		repoIDs := map[int64]bool{}
		for slug := range forwarder.repos {
			owner, repo, err := splitRepoSlug(slug)
			if err != nil {
				return err
			}
			id, err := rt.GHClient.RepositoryID(ctx, owner, repo)
			if err != nil {
				return err
			}
			repoIDs[id] = true
		}
		puller, err := newDeliveryPuller(rt.GHClient, forwarder, repoIDs, filepath.Join(*workDir, "delivery-cursor"), time.Now())
		if err != nil {
			return err
		}
		fmt.Printf("[serve] pulling GitHub App deliveries every %s for %s\n", *pollEvery, *repos)
		go puller.Run(ctx, *pollEvery)
	}
	if *webhookListen != "" {
		go func() {
			fmt.Printf("[serve] GitHub Webhook ingress listening on %s (/webhooks/github -> %s; hmac=%s)\n",
				*webhookListen, strings.TrimRight(*restateIngress, "/"), secretSource)
			if err := webhookHTTP.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("webhook server: %w", err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		fmt.Println("\n[serve] shutting down cleanly...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = webhookHTTP.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		stop()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = webhookHTTP.Shutdown(shutCtx)
		return err
	}
}

// --- Runtime wiring ---

type runtimeConfig struct {
	Owner          string
	Repo           string
	AppCreds       *ghclient.AppCredentials
	ReferenceRepo  string
	WorkDir        string
	ShadowMode     bool
	ActIn          []string
	ReservedLabels []string
	CodexBin       string
}

type appRuntime struct {
	GHClient    *ghclient.Client
	Mirrors     *ghclient.MirrorManager
	CodexClient *codexrpc.AppServerClient
}

func (r *appRuntime) Close() {
	if r.CodexClient != nil {
		_ = r.CodexClient.Close()
	}
}

func buildRuntime(ctx context.Context, cfg runtimeConfig) (*appRuntime, error) {
	ghCfg := ghclient.ClientConfig{
		AppCreds:       cfg.AppCreds,
		Shadow:         ghclient.BoolPtr(cfg.ShadowMode),
		ActIn:          cfg.ActIn,
		ReservedLabels: cfg.ReservedLabels,
	}
	var token string
	if cfg.AppCreds == nil {
		token = ghclient.ResolveToken(ctx, "", false)
		ghCfg.Token = token
	}
	gh, err := ghclient.NewClient(ctx, ghCfg)
	if err != nil {
		return nil, fmt.Errorf("init github client: %w", err)
	}

	gitToken := token
	if cfg.AppCreds != nil && cfg.Owner != "" && cfg.Repo != "" {
		if installTok, tokErr := gh.InstallationToken(ctx, cfg.Owner, cfg.Repo); tokErr == nil && installTok != "" {
			gitToken = installTok
		}
	}

	absWorkDir, err := filepath.Abs(cfg.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("resolve work-dir: %w", err)
	}
	mirrors, err := ghclient.NewMirrorManager(ghclient.MirrorConfig{
		BaseDir:       absWorkDir,
		ReferenceRepo: cfg.ReferenceRepo,
		Token:         gitToken,
	})
	if err != nil {
		return nil, fmt.Errorf("init mirror manager: %w", err)
	}

	rt := &appRuntime{
		GHClient: gh,
		Mirrors:  mirrors,
	}

	rt.CodexClient, err = codexrpc.StartAppServer(ctx, codexrpc.ClientOptions{Binary: cfg.CodexBin})
	if err != nil {
		return nil, fmt.Errorf("start shared codex app-server: %w", err)
	}
	return rt, nil
}

// --- Thin GitHub Webhook HTTP Ingress ---

func newWebhookHandler(fwd *eventForwarder, secret string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		if secret != "" {
			sig := r.Header.Get("X-Hub-Signature-256")
			if !verifyGitHubSignature(body, secret, sig) {
				http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
				return
			}
		}

		eventType := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
		deliveryID := strings.TrimSpace(r.Header.Get("X-GitHub-Delivery"))
		if deliveryID == "" {
			sum := sha256.Sum256(body)
			deliveryID = "auto-" + hex.EncodeToString(sum[:8])
		}

		if eventType == "ping" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"event":"ping"}`))
			return
		}

		outcome, err := fwd.Forward(r.Context(), eventType, deliveryID, body, time.Now())
		switch {
		case errors.Is(err, errBadEvent):
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if outcome == forwardIgnored {
			_, _ = w.Write([]byte(`{"ignored":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"queued":true}`))
	}

	mux.HandleFunc("/webhooks/github", handler)
	mux.HandleFunc("/webhook/github", handler)
	mux.HandleFunc("/", handler)
	return mux
}

// localServiceURL turns a listen address into a URL, using loopback for wildcard hosts.
func localServiceURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("invalid --listen %q: %w", listen, err)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

func resolveWebhookSecret(flagOrEnvSecret string, appCreds *ghclient.AppCredentials) (secret string, source string) {
	if s := strings.TrimSpace(flagOrEnvSecret); s != "" {
		return s, "flag/env"
	}
	if appCreds != nil {
		if s := strings.TrimSpace(appCreds.WebhookSecret); s != "" {
			return s, "github-app-creds"
		}
	}
	return "", "disabled"
}

func verifyGitHubSignature(payload []byte, secret, header string) bool {
	if !strings.HasPrefix(header, "sha256=") {
		return false
	}
	sigHex := strings.TrimPrefix(header, "sha256=")
	got, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	expected := mac.Sum(nil)
	return hmac.Equal(got, expected)
}

// --- Restate registration ---

func registerRestateDeployment(ctx context.Context, adminURL, serviceURI string) ([]string, error) {
	payload, _ := json.Marshal(map[string]any{
		"uri":   serviceURI,
		"force": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, adminURL+"/deployments", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s/deployments: %w", adminURL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("POST %s/deployments returned %d: %s", adminURL, resp.StatusCode, string(body))
	}

	var parsed struct {
		Services []struct {
			Name string `json:"name"`
		} `json:"services"`
	}
	_ = json.Unmarshal(body, &parsed)
	names := make([]string, 0, len(parsed.Services))
	for _, s := range parsed.Services {
		names = append(names, s.Name)
	}
	return names, nil
}

// --- Small utilities ---

func computePolicyHash(policiesDir string) string {
	h := sha256.New()
	for _, name := range []string{"charter.md", "policy.md", "review.md", "settle.md"} {
		data, err := os.ReadFile(filepath.Join(policiesDir, name))
		if err == nil {
			_, _ = h.Write([]byte(name + "\n"))
			_, _ = h.Write(data)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// restartWorkOfOlderBuild does nothing when the last start used this same executable.
func restartWorkOfOlderBuild(ctx context.Context, adminURL, buildFile string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	build := fmt.Sprintf("%x", sha256.Sum256(raw))
	if last, err := os.ReadFile(buildFile); err == nil && string(last) == build {
		return nil
	}
	n, err := restateobj.RestartUnfinished(ctx, adminURL)
	if err != nil {
		return fmt.Errorf("restart work left by an older build: %w", err)
	}
	fmt.Printf("[serve] new build: restarted %d unfinished tasks\n", n)
	if err := os.MkdirAll(filepath.Dir(buildFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(buildFile, []byte(build), 0o644)
}

func splitRepoSlug(slug string) (string, string, error) {
	parts := strings.Split(strings.TrimSpace(slug), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid --repo %q: expected owner/repo", slug)
	}
	return parts[0], parts[1], nil
}

func waitForTCP(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out waiting for TCP listener %s", addr)
}

func waitForHTTPHealth(ctx context.Context, healthURL string, timeout time.Duration) error {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out waiting for %s", healthURL)
}

func flagWasExplicitlySet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}
