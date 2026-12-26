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
	"sync"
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
	liveCodex := fs.Bool("live-codex", true, "Use live shared codex app-server turn/start (false = zero-token dry-run + live handshake probe)")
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

	policyHash := computePolicyHash(*policiesDir, *liveCodex)
	rt, err := buildRuntime(ctx, runtimeConfig{
		AppCreds:       appCreds,
		ReferenceRepo:  *referenceRepo,
		WorkDir:        *workDir,
		PoliciesDir:    *policiesDir,
		PolicyHash:     policyHash,
		ShadowMode:     *shadow,
		ActIn:          strings.Split(*actIn, ","),
		ReservedLabels: strings.Split(*reservedLabels, ","),
		LiveCodex:      *liveCodex,
		Model:          *model,
		CodexBin:       *codexBin,
		RLCapacity:     *rlCapacity,
		RLRefill:       *rlRefill,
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
	restateSrv := restateobj.BindObjects(server.NewRestate(), rt.Ledger, rt.Limiter)
	if rt.CodexClient != nil {
		steward := newSteward(rt, *policiesDir, *model, *workDir, restateobj.AcquireReq{Tokens: 1, Capacity: *rlCapacity, RefillPerHour: *rlRefill}, policyHash)
		steward.Manages = func(repo string) bool { return forwarder.repos[strings.ToLower(repo)] }
		restateobj.BindSteward(restateSrv, steward)
	} else {
		return errors.New("serve needs --live-codex=true: the model decides what to do")
	}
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
		fmt.Printf("[serve] Restate service endpoint listening on %s (ItemLedger, RateLimiter; auth=%s shadow=%v live-codex=%v policy=%s)\n",
			*listenAddr, rt.GHClient.AuthMode(), *shadow, *liveCodex, policyHash)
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
	PoliciesDir    string
	PolicyHash     string
	ShadowMode     bool
	ActIn          []string
	ReservedLabels []string
	LiveCodex      bool
	Model          string
	CodexBin       string
	RLCapacity     float64
	RLRefill       float64
}

type appRuntime struct {
	GHClient    *ghclient.Client
	Mirrors     *ghclient.MirrorManager
	Ledger      *restateobj.ItemLedger
	Limiter     *restateobj.RateLimiter
	CodexClient *codexrpc.AppServerClient

	reportMu   sync.Mutex
	lastReport *codexrpc.ReviewReport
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
		Limiter:  restateobj.NewRateLimiter(),
	}

	var executor codexrpc.ReviewExecutor
	if cfg.LiveCodex {
		client, err := codexrpc.StartAppServer(ctx, codexrpc.ClientOptions{
			Binary: cfg.CodexBin,
		})
		if err != nil {
			return nil, fmt.Errorf("start shared codex app-server: %w", err)
		}
		rt.CodexClient = client
		executor = &codexrpc.CodexReviewExecutor{
			Client:      client,
			PoliciesDir: cfg.PoliciesDir,
			Model:       cfg.Model,
		}
	} else {
		executor = &codexrpc.DryRunExecutor{
			ProbeCodexBinary: true,
			CodexBinary:      cfg.CodexBin,
		}
	}

	reviewFn := func(rctx context.Context, in restateobj.ReviewInput) (*restateobj.ReviewSummary, error) {
		role, err := gh.Permission(rctx, in.Owner, in.Repo, in.Author)
		if err != nil {
			role = "" // the reviewer then treats the author as unknown
		}
		rep, err := executor.ReviewPR(rctx, codexrpc.ReviewRequest{
			AuthorRole:   role,
			Repo:         fmt.Sprintf("%s/%s", in.Owner, in.Repo),
			PRNumber:     in.PRNumber,
			Title:        in.Title,
			Body:         in.Body,
			Author:       in.Author,
			HeadSHA:      in.HeadSHA,
			BaseRef:      in.BaseRef,
			WorktreePath: in.WorktreePath,
			Diff:         in.Diff,
			Instructions: in.Instructions,
			Previous:     previousReview(in.Previous),
			PreviousSHA:  in.PreviousSHA,
			ChangedFiles: in.ChangedFiles,
			PoliciesDir:  cfg.PoliciesDir,
			Model:        cfg.Model,
		})
		if err != nil {
			return nil, err
		}
		return mapReportToSummary(rep, cfg.Model), nil
	}

	rt.Ledger = restateobj.NewItemLedger(restateobj.ItemLedgerConfig{
		Observer:        gh,
		Worktrees:       mirrors,
		ReviewFn:        reviewFn,
		ShadowMode:      cfg.ShadowMode,
		PolicyHash:      cfg.PolicyHash,
		ShadowDir:       filepath.Join(absWorkDir, "shadow"),
		RateLimitBucket: modelBucket,
		RateLimitRequest: restateobj.AcquireReq{
			Tokens:        reviewTurns,
			Capacity:      cfg.RLCapacity,
			RefillPerHour: cfg.RLRefill,
			MaxWaitMs:     0,
		},
	})

	return rt, nil
}

// reviewTurns is what one review can cost: the review, then the maintainer's second look.
const reviewTurns = 2

// previousReview keeps only what the reviewer said, not run metadata.
func previousReview(r *restateobj.ReviewSummary) string {
	if r == nil {
		return ""
	}
	raw, err := json.MarshalIndent(map[string]any{
		"verdict": r.Verdict, "summary": r.Summary, "findings": r.Findings, "enough": r.Enough, "enoughWhy": r.EnoughWhy,
		"decider": r.Decider, "deciderWhy": r.DeciderWhy,
	}, "", "  ")
	if err != nil {
		return ""
	}
	return string(raw)
}

func mapReportToSummary(rep *codexrpc.ReviewReport, model string) *restateobj.ReviewSummary {
	findings := make([]restateobj.ReviewFinding, 0, len(rep.Findings))
	for _, f := range rep.Findings {
		findings = append(findings, restateobj.ReviewFinding{
			Severity:   f.Severity,
			Blocking:   f.Blocking,
			File:       f.File,
			Line:       f.Line,
			Title:      f.Title,
			Detail:     f.Detail,
			Suggestion: f.Suggestion,
		})
	}
	return &restateobj.ReviewSummary{
		Verdict:          rep.Verdict,
		Summary:          rep.Summary,
		Enough:           rep.Enough,
		EnoughWhy:        rep.EnoughWhy,
		Decider:          rep.Decider,
		DeciderWhy:       rep.DeciderWhy,
		Findings:         findings,
		Executor:         rep.Executor,
		Model:            model,
		InputTokens:      rep.InputTokens,
		OutputTokens:     rep.OutputTokens,
		BlockedApprovals: len(rep.BlockedApprovals),
		CodexVersion:     rep.ProtocolVersion,
		GeneratedAt:      rep.GeneratedAt,
	}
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

func computePolicyHash(policiesDir string, liveCodex bool) string {
	h := sha256.New()
	if liveCodex {
		_, _ = h.Write([]byte("mode:live-codex\n"))
	} else {
		_, _ = h.Write([]byte("mode:dry-run\n"))
	}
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
