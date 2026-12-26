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
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	case "run-pr":
		err = runPR(args)
	case "rsi":
		err = runRSI(args)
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
	fmt.Fprintf(os.Stderr, `restate-looper — Durable GitHub PR Reviewer & RSI Runner on Restate + codex app-server

Usage:
  restate-looper setup-app [flags]   One-click GitHub App Manifest registration & 0600 credentials setup
  restate-looper serve     [flags]   Run the Restate service and receive GitHub App events (pull by default, push optional)
  restate-looper run-pr    [flags]   Run full live end-to-end PR shadow review against local restate-server
  restate-looper rsi       [flags]   Run read-only RSI backlog triage & review across open Issues & PRs

Examples:
  restate-looper setup-app --org nexu-io --name looper-rsi --webhook-url https://looper.example.com --port 18990 --out ~/.restate-looper/secrets/github-app.json
  restate-looper serve --repos nexu-io/looper --restate-ingress http://127.0.0.1:8080 --app-creds ~/.restate-looper/secrets/github-app.json --shadow=true --live-codex=false
  restate-looper run-pr --repo nexu-io/looper --pr 719 --app-creds ~/.restate-looper/secrets/github-app.json --reference-repo /Users/heggria/code/.repro/looper-src-20261224 --shadow=true --live-codex=false
  restate-looper rsi --repo nexu-io/looper --base-branch v2/restate-looper --app-creds ~/.restate-looper/secrets/github-app.json --shadow=true --limit 10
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
		AppCreds:      appCreds,
		ReferenceRepo: *referenceRepo,
		WorkDir:       *workDir,
		PoliciesDir:   *policiesDir,
		PolicyHash:    policyHash,
		ShadowMode:    *shadow,
		LiveCodex:     *liveCodex,
		Model:         *model,
		CodexBin:      *codexBin,
		RLCapacity:    *rlCapacity,
		RLRefill:      *rlRefill,
	})
	if err != nil {
		return err
	}
	defer rt.Close()

	restateSrv := restateobj.BindObjects(server.NewRestate(), rt.Ledger, rt.Limiter)
	if rt.CodexClient != nil {
		restateobj.BindSteward(restateSrv, newSteward(rt, *policiesDir, *model, *workDir, restateobj.AcquireReq{Tokens: 1, Capacity: *rlCapacity, RefillPerHour: *rlRefill}, policyHash))
	} else {
		return errors.New("serve needs --live-codex=true: the model decides what to do")
	}
	forwarder := newEventForwarder(*restateIngress)
	forwarder.repos = map[string]bool{}
	for _, slug := range strings.Split(*repos, ",") {
		forwarder.repos[strings.ToLower(strings.TrimSpace(slug))] = true
	}
	webhookHandler := newWebhookHandler(forwarder, effectiveSecret)
	webhookHTTP := &http.Server{
		Addr:              *webhookListen,
		Handler:           webhookHandler,
		ReadHeaderTimeout: 10 * time.Second,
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
		if err := waitForHTTPHealth(ctx, *restateAdmin+"/health", time.Minute); err != nil {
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

// --- run-pr subcommand ---

func runPR(args []string) error {
	fs := flag.NewFlagSet("run-pr", flag.ContinueOnError)
	repoSlug := fs.String("repo", "nexu-io/looper", "GitHub repository (owner/repo)")
	prNum := fs.Int("pr", 719, "Pull request number")
	appCredsPath := fs.String("app-creds", ghclient.DefaultAppCredsPath(), "Path to GitHub App credentials JSON (auto-detected if present)")
	referenceRepo := fs.String("reference-repo", "/Users/heggria/code/.repro/looper-src-20261224", "Read-only local git mirror seed (--reference-if-able)")
	shadow := fs.Bool("shadow", true, "Enforce read-only shadow mode (ZERO GitHub writes)")
	liveCodex := fs.Bool("live-codex", false, "Run real codex app-server turn/start review (false = zero-token dry-run + live handshake probe)")
	model := fs.String("model", "", "Optional Codex model override")
	policiesDir := fs.String("policies-dir", "policies", "Directory containing charter.md, policy.md, review.md")
	workDir := fs.String("work-dir", ".restate-looper", "Working directory for mirrors, worktrees, and shadow artifacts")
	codexBin := fs.String("codex-bin", codexrpc.DefaultCodexBinary(), "Path to codex binary")
	restateBin := fs.String("restate-bin", "", "Path to restate-server binary (defaults to ./bin/restate-server or PATH)")
	restateAdminFlag := fs.String("restate-admin", "", "Existing Restate Admin URL (empty = auto-spawn local restate-server)")
	restateIngressFlag := fs.String("restate-ingress", "", "Existing Restate Ingress URL (empty = auto-spawn local restate-server)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	owner, repo, err := splitRepoSlug(*repoSlug)
	if err != nil {
		return err
	}
	if *prNum <= 0 {
		return fmt.Errorf("invalid --pr: %d", *prNum)
	}

	appCredsExplicit := flagWasExplicitlySet(fs, "app-creds")
	appCreds, credsFile, err := ghclient.ResolveAppCredentials(*appCredsPath, appCredsExplicit)
	if err != nil {
		return err
	}

	totalStart := time.Now()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	policyHash := computePolicyHash(*policiesDir, *liveCodex)
	rt, err := buildRuntime(ctx, runtimeConfig{
		Owner:         owner,
		Repo:          repo,
		AppCreds:      appCreds,
		ReferenceRepo: *referenceRepo,
		WorkDir:       *workDir,
		PoliciesDir:   *policiesDir,
		PolicyHash:    policyHash,
		ShadowMode:    *shadow,
		LiveCodex:     *liveCodex,
		Model:         *model,
		CodexBin:      *codexBin,
		RLCapacity:    60,
		RLRefill:      60,
	})
	if err != nil {
		return err
	}
	defer rt.Close()

	// Step (a): Start Restate sdk-go service endpoint on a free localhost port.
	svcPort, err := findFreePort()
	if err != nil {
		return fmt.Errorf("allocate service port: %w", err)
	}
	svcAddr := fmt.Sprintf("127.0.0.1:%d", svcPort)
	svcURI := fmt.Sprintf("http://%s", svcAddr)

	svcCtx, svcCancel := context.WithCancel(ctx)
	defer svcCancel()

	restateSrv := restateobj.BindObjects(server.NewRestate(), rt.Ledger, rt.Limiter)
	svcErrCh := make(chan error, 1)
	go func() {
		if err := restateSrv.Start(svcCtx, svcAddr); err != nil && !errors.Is(err, context.Canceled) {
			svcErrCh <- err
		}
	}()
	if err := waitForTCP(svcCtx, svcAddr, 5*time.Second); err != nil {
		return fmt.Errorf("wait for Restate sdk-go endpoint %s: %w", svcAddr, err)
	}

	adminURL := strings.TrimRight(*restateAdminFlag, "/")
	ingressURL := strings.TrimRight(*restateIngressFlag, "/")
	var managedRS *managedRestateServer
	if adminURL == "" || ingressURL == "" {
		binPath, err := resolveRestateServerBin(*restateBin)
		if err != nil {
			return err
		}
		managedRS, err = startManagedRestateServer(ctx, binPath)
		if err != nil {
			return err
		}
		defer managedRS.Stop()
		adminURL = managedRS.AdminURL
		ingressURL = managedRS.IngressURL
	}

	fmt.Printf("=== restate-looper run-pr (%s#%d | shadow=%v | live-codex=%v | auth=%s) ===\n",
		*repoSlug, *prNum, *shadow, *liveCodex, rt.GHClient.AuthMode())
	if credsFile != "" {
		fmt.Printf("[auth] loaded GitHub App credentials from %s (%s)\n", credsFile, appCreds.RedactedSummary())
	}
	if managedRS != nil {
		fmt.Printf("[step 1] restate-server started (pid=%d, version=%s, admin=%s, ingress=%s, startup=%s)\n",
			managedRS.PID(), managedRS.Version, adminURL, ingressURL, managedRS.StartupDuration.Round(time.Millisecond))
	} else {
		fmt.Printf("[step 1] using existing restate-server (admin=%s, ingress=%s)\n", adminURL, ingressURL)
	}

	// Register deployment with Restate Admin API.
	regStart := time.Now()
	regServices, err := registerRestateDeployment(ctx, adminURL, svcURI)
	if err != nil {
		return err
	}
	fmt.Printf("[step 2] registered deployment %s with Restate Admin API in %s -> services: %s\n",
		svcURI, time.Since(regStart).Round(time.Millisecond), strings.Join(regServices, ", "))

	entityKey := restateobj.BuildEntityKey(owner, repo, *prNum)
	escapedKey := url.PathEscape(entityKey)
	delivery1 := fmt.Sprintf("gh-delivery-pr%d-1", *prNum)
	delivery2 := fmt.Sprintf("gh-delivery-pr%d-2", *prNum)

	ev1 := restateobj.GitHubEvent{
		DeliveryID: delivery1,
		EventType:  "pull_request",
		Action:     "synchronize",
		Owner:      owner,
		Repo:       repo,
		PRNumber:   *prNum,
		PolicyHash: policyHash,
	}

	// Step (b)+(c): Fire real GitHub PR event WITH idempotency-key -> full durable review chain.
	call1Start := time.Now()
	res1, err := invokeItemLedgerEvent(ctx, ingressURL, escapedKey, delivery1, ev1)
	if err != nil {
		return fmt.Errorf("initial OnGitHubEvent failed: %w", err)
	}
	call1Dur := time.Since(call1Start)

	fmt.Printf("[step 3] First delivery (idempotency-key=%s) completed in %s:\n", delivery1, call1Dur.Round(time.Millisecond))
	fmt.Printf("         entity=%s headSHA=%s status=%s skipped=%v attemptsForSHA=%d reviewCalls=%d\n",
		res1.EntityKey, shortSHA(res1.HeadSHA), res1.Status, res1.Skipped, res1.AttemptsForSHA, rt.ReviewCalls())
	if res1.Review != nil {
		fmt.Printf("         executor=%s verdict=%s findings=%d tokens=(in=%d out=%d) blockedApprovals=%d version=%s\n",
			res1.Review.Executor, res1.Review.Verdict, len(res1.Review.Findings),
			res1.Review.InputTokens, res1.Review.OutputTokens, res1.Review.BlockedApprovals, res1.Review.CodexVersion)
		fmt.Printf("         shadowArtifact=%s\n", res1.ShadowArtifactPath)
	}
	if res1.Status != "reviewed" || res1.Skipped || rt.ReviewCalls() != 1 {
		return fmt.Errorf("expected first delivery to complete review once (status=%s skipped=%v calls=%d)",
			res1.Status, res1.Skipped, rt.ReviewCalls())
	}

	// Step (d): Fire EXACT SAME idempotency-key a second time -> Restate native idempotency dedupe.
	call2Start := time.Now()
	res2, err := invokeItemLedgerEvent(ctx, ingressURL, escapedKey, delivery1, ev1)
	if err != nil {
		return fmt.Errorf("idempotent replay OnGitHubEvent failed: %w", err)
	}
	call2Dur := time.Since(call2Start)
	if rt.ReviewCalls() != 1 || res2.Status != res1.Status || res2.HeadSHA != res1.HeadSHA {
		return fmt.Errorf("Restate native idempotency dedupe failed: reviewCalls=%d res2=%+v", rt.ReviewCalls(), res2)
	}
	fmt.Printf("[step 4] Restate native idempotency dedupe (same idempotency-key=%s): %s, reviewCalls=%d (0 re-execution)\n",
		delivery1, call2Dur.Round(time.Millisecond), rt.ReviewCalls())

	// Step (e): Fire DIFFERENT idempotency-key on same headSHA -> ItemLedger state-hash no-op skip.
	ev2 := ev1
	ev2.DeliveryID = delivery2
	call3Start := time.Now()
	res3, err := invokeItemLedgerEvent(ctx, ingressURL, escapedKey, delivery2, ev2)
	if err != nil {
		return fmt.Errorf("state-hash no-op OnGitHubEvent failed: %w", err)
	}
	call3Dur := time.Since(call3Start)
	if !res3.Skipped || res3.Status != "skipped_noop" || rt.ReviewCalls() != 1 {
		return fmt.Errorf("expected ItemLedger state-hash no-op skip, got status=%s skipped=%v reviewCalls=%d",
			res3.Status, res3.Skipped, rt.ReviewCalls())
	}
	ghStats := rt.GHClient.Stats()
	fmt.Printf("[step 5] ItemLedger state-hash no-op skip (new idempotency-key=%s): %s, status=%s reason=%s reviewCalls=%d (GitHub ETag 304=%d cacheHits=%d)\n",
		delivery2, call3Dur.Round(time.Millisecond), res3.Status, res3.Reason, rt.ReviewCalls(), ghStats.NotModified304, ghStats.CacheHits)

	// Step (f): Test RateLimiter Virtual Object burst exceeding bucket capacity.
	rlBucket := fmt.Sprintf("github-write:%s/%s", owner, repo)
	rlStart := time.Now()
	var rlAllowed, rlDenied int
	var lastRetryAfterMs int64
	burstReq := restateobj.AcquireReq{
		Tokens:        1,
		Capacity:      3,
		RefillPerHour: 500, // 500/hr -> exact 7200ms per token
		MaxWaitMs:     0,
	}
	for i := 0; i < 5; i++ {
		resp, err := invokeRateLimiterAcquire(ctx, ingressURL, rlBucket, burstReq)
		if err != nil {
			return fmt.Errorf("RateLimiter.Acquire #%d failed: %w", i+1, err)
		}
		if resp.Allowed {
			rlAllowed++
		} else {
			rlDenied++
			lastRetryAfterMs = resp.RetryAfterMs
		}
	}
	bucketState, err := invokeRateLimiterGetBucket(ctx, ingressURL, rlBucket)
	if err != nil {
		return fmt.Errorf("RateLimiter.GetBucket failed: %w", err)
	}
	if rlAllowed != 3 || rlDenied != 2 || bucketState.TotalAllowed != 3 || bucketState.TotalDenied != 2 {
		return fmt.Errorf("RateLimiter burst assertion failed: allowed=%d denied=%d state=%+v", rlAllowed, rlDenied, bucketState)
	}
	fmt.Printf("[step 6] RateLimiter Virtual Object burst test (%s, cap=3, 500/hr) in %s: allowed=%d denied=%d retryAfterMs=%d (durable totalAllowed=%d totalDenied=%d)\n",
		rlBucket, time.Since(rlStart).Round(time.Millisecond), rlAllowed, rlDenied, lastRetryAfterMs, bucketState.TotalAllowed, bucketState.TotalDenied)

	// Step (g): Query ItemLedger/<key>/GetState (shared read) + measure RSS memory while processes are alive.
	stateStart := time.Now()
	state, err := invokeItemLedgerGetState(ctx, ingressURL, escapedKey)
	if err != nil {
		return fmt.Errorf("ItemLedger.GetState failed: %w", err)
	}
	selfRSSMB := readProcessRSSMB(os.Getpid())
	restateRSSMB := 0.0
	if managedRS != nil {
		restateRSSMB = readProcessRSSMB(managedRS.PID())
	}
	codexRSSMB := 0.0
	if pid := rt.CodexPID(); pid > 0 {
		codexRSSMB = readProcessRSSMB(pid)
	}

	fmt.Printf("[step 7] ItemLedger.GetState (shared read in %s): status=%s headSHA=%s lastReviewedSHA=%s auditEntries=%d\n",
		time.Since(stateStart).Round(time.Millisecond), state.Status, shortSHA(state.HeadSHA), shortSHA(state.LastReviewedSHA), len(state.AuditLog))

	// Print protocol trace and structured findings if available.
	if lastRep := rt.LastReport(); lastRep != nil {
		if len(lastRep.ProtocolTrace) > 0 {
			fmt.Println("\n--- codex app-server protocol trace ---")
			for _, line := range lastRep.ProtocolTrace {
				fmt.Printf("  %s\n", line)
			}
		}
		if lastRep.CodexHandshake != nil {
			fmt.Printf("  handshake: userAgent=%q platform=%s/%s\n",
				lastRep.CodexHandshake.UserAgent, lastRep.CodexHandshake.PlatformFamily, lastRep.CodexHandshake.PlatformOS)
		}
		fmt.Printf("\n--- Review Summary (%s) ---\n", lastRep.Verdict)
		fmt.Printf("%s\n", lastRep.Summary)
		if len(lastRep.Findings) > 0 {
			fmt.Printf("\n--- Findings (%d) ---\n", len(lastRep.Findings))
			for i, f := range lastRep.Findings {
				loc := f.File
				if f.Line > 0 {
					loc = fmt.Sprintf("%s:%d", f.File, f.Line)
				}
				fmt.Printf("  %d. [%s] %s (%s)\n     %s\n", i+1, f.Severity, f.Title, loc, f.Detail)
				if f.Suggestion != "" {
					fmt.Printf("     suggestion: %s\n", f.Suggestion)
				}
			}
		}
	}

	fmt.Printf("\n--- Metrics & Memory Summary ---\n")
	fmt.Printf("  Total elapsed:     %s (review call=%s, idempotency replay=%s, no-op skip=%s)\n",
		time.Since(totalStart).Round(time.Millisecond), call1Dur.Round(time.Millisecond), call2Dur.Round(time.Millisecond), call3Dur.Round(time.Millisecond))
	fmt.Printf("  RSS memory:        restate-looper=%.1f MiB | restate-server=%.1f MiB | codex-app-server=%.1f MiB\n",
		selfRSSMB, restateRSSMB, codexRSSMB)
	fmt.Printf("  GitHub HTTP stats: requests=%d upstream200=%d etag304=%d cacheHits=%d\n",
		ghStats.Requests, ghStats.Upstream200, ghStats.NotModified304, ghStats.CacheHits)
	fmt.Printf("  Shadow artifact:   %s\n", state.ShadowArtifactPath)
	fmt.Printf("  Live Codex 1-liner:\n    go run ./cmd/restate-looper run-pr --repo %s --pr %d --reference-repo %s --shadow=true --live-codex=true\n",
		*repoSlug, *prNum, *referenceRepo)

	select {
	case err := <-svcErrCh:
		return err
	default:
	}
	return nil
}

// --- Runtime wiring ---

type runtimeConfig struct {
	Owner         string
	Repo          string
	AppCreds      *ghclient.AppCredentials
	ReferenceRepo string
	WorkDir       string
	PoliciesDir   string
	PolicyHash    string
	ShadowMode    bool
	LiveCodex     bool
	Model         string
	CodexBin      string
	RLCapacity    float64
	RLRefill      float64
}

type appRuntime struct {
	GHClient    *ghclient.Client
	Mirrors     *ghclient.MirrorManager
	Ledger      *restateobj.ItemLedger
	Limiter     *restateobj.RateLimiter
	CodexClient *codexrpc.AppServerClient

	reviewCalls atomic.Int64
	reportMu    sync.Mutex
	lastReport  *codexrpc.ReviewReport
}

func (r *appRuntime) ReviewCalls() int64 {
	return r.reviewCalls.Load()
}

func (r *appRuntime) LastReport() *codexrpc.ReviewReport {
	r.reportMu.Lock()
	defer r.reportMu.Unlock()
	return r.lastReport
}

func (r *appRuntime) CodexPID() int {
	if r.CodexClient != nil {
		return r.CodexClient.PID()
	}
	return 0
}

func (r *appRuntime) Close() {
	if r.CodexClient != nil {
		_ = r.CodexClient.Close()
	}
}

func buildRuntime(ctx context.Context, cfg runtimeConfig) (*appRuntime, error) {
	ghCfg := ghclient.ClientConfig{
		AppCreds: cfg.AppCreds,
		Shadow:   ghclient.BoolPtr(cfg.ShadowMode),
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

	charter := restateobj.DefaultCharterConfig()
	charter.ShadowModeOnly = cfg.ShadowMode

	reviewFn := func(rctx context.Context, in restateobj.ReviewInput) (*restateobj.ReviewSummary, error) {
		rt.reviewCalls.Add(1)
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
		rt.reportMu.Lock()
		rt.lastReport = rep
		rt.reportMu.Unlock()
		return mapReportToSummary(rep, cfg.Model), nil
	}

	rt.Ledger = restateobj.NewItemLedger(restateobj.ItemLedgerConfig{
		Observer:        gh,
		Worktrees:       mirrors,
		ReviewFn:        reviewFn,
		Charter:         charter,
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
		CostMicros:       0,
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

// --- Managed local restate-server process & HTTP helpers ---

type managedRestateServer struct {
	cmd             *exec.Cmd
	tempDir         string
	AdminURL        string
	IngressURL      string
	Version         string
	StartupDuration time.Duration
	logBuf          bytes.Buffer
	stopOnce        sync.Once
}

func (m *managedRestateServer) PID() int {
	if m != nil && m.cmd != nil && m.cmd.Process != nil {
		return m.cmd.Process.Pid
	}
	return 0
}

func (m *managedRestateServer) Stop() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		if m.cmd != nil && m.cmd.Process != nil {
			pid := m.cmd.Process.Pid
			_ = syscall.Kill(-pid, syscall.SIGTERM)
			done := make(chan struct{})
			go func() {
				_ = m.cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				<-done
			}
		}
		if m.tempDir != "" {
			_ = os.RemoveAll(m.tempDir)
		}
	})
}

func resolveRestateServerBin(explicit string) (string, error) {
	if explicit != "" {
		if st, err := os.Stat(explicit); err == nil && !st.IsDir() {
			return explicit, nil
		}
		return "", fmt.Errorf("restate-server binary not found at %q", explicit)
	}
	candidates := []string{
		filepath.Join("bin", "restate-server"),
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "restate-server"))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			abs, _ := filepath.Abs(c)
			return abs, nil
		}
	}
	if p, err := exec.LookPath("restate-server"); err == nil {
		return p, nil
	}
	return "", errors.New("restate-server binary not found in ./bin/restate-server or PATH")
}

func startManagedRestateServer(ctx context.Context, binPath string) (*managedRestateServer, error) {
	start := time.Now()
	adminPort, err := findFreePort()
	if err != nil {
		return nil, err
	}
	ingressPort, err := findFreePort()
	if err != nil {
		return nil, err
	}
	fabricPort, err := findFreePort()
	if err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "restate-looper-server-*")
	if err != nil {
		return nil, err
	}

	versionOut, _ := exec.CommandContext(ctx, binPath, "--version").Output()
	version := strings.TrimSpace(string(versionOut))

	cmd := exec.Command(binPath,
		"--no-logo",
		"--listen-mode", "tcp",
		"--base-dir", tmpDir,
		"--bind-address", fmt.Sprintf("127.0.0.1:%d", fabricPort),
		"--default-num-partitions", "4",
		"--log-filter", "warn",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("RESTATE_ADMIN__BIND_ADDRESS=127.0.0.1:%d", adminPort),
		fmt.Sprintf("RESTATE_INGRESS__BIND_ADDRESS=127.0.0.1:%d", ingressPort),
	)

	m := &managedRestateServer{
		cmd:        cmd,
		tempDir:    tmpDir,
		AdminURL:   fmt.Sprintf("http://127.0.0.1:%d", adminPort),
		IngressURL: fmt.Sprintf("http://127.0.0.1:%d", ingressPort),
		Version:    version,
	}
	cmd.Stdout = &m.logBuf
	cmd.Stderr = &m.logBuf

	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("start restate-server: %w", err)
	}

	if err := waitForHTTPHealth(ctx, m.AdminURL+"/health", 20*time.Second); err != nil {
		m.Stop()
		return nil, fmt.Errorf("restate-server failed to become healthy: %w\nlogs:\n%s", err, m.logBuf.String())
	}
	m.StartupDuration = time.Since(start)
	return m, nil
}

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

func invokeItemLedgerEvent(ctx context.Context, ingressURL, escapedKey, idempotencyKey string, ev restateobj.GitHubEvent) (restateobj.HandleResult, error) {
	var out restateobj.HandleResult
	err := postRestateJSON(ctx, fmt.Sprintf("%s/ItemLedger/%s/OnGitHubEvent", ingressURL, escapedKey), idempotencyKey, ev, &out)
	return out, err
}

func invokeItemLedgerGetState(ctx context.Context, ingressURL, escapedKey string) (restateobj.ItemState, error) {
	var out restateobj.ItemState
	err := postRestateJSON(ctx, fmt.Sprintf("%s/ItemLedger/%s/GetState", ingressURL, escapedKey), "", nil, &out)
	return out, err
}

func invokeRateLimiterAcquire(ctx context.Context, ingressURL, bucket string, req restateobj.AcquireReq) (restateobj.AcquireResp, error) {
	var out restateobj.AcquireResp
	err := postRestateJSON(ctx, fmt.Sprintf("%s/RateLimiter/%s/Acquire", ingressURL, url.PathEscape(bucket)), "", req, &out)
	return out, err
}

func invokeRateLimiterGetBucket(ctx context.Context, ingressURL, bucket string) (restateobj.BucketState, error) {
	var out restateobj.BucketState
	err := postRestateJSON(ctx, fmt.Sprintf("%s/RateLimiter/%s/GetBucket", ingressURL, url.PathEscape(bucket)), "", nil, &out)
	return out, err
}

func postRestateJSON(ctx context.Context, targetURL, idempotencyKey string, in any, out any) error {
	var bodyReader io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bodyReader)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("idempotency-key", idempotencyKey)
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("POST %s returned %d: %s", targetURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response from %s: %w (body=%s)", targetURL, err, string(raw))
		}
	}
	return nil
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

func splitRepoSlug(slug string) (string, string, error) {
	parts := strings.Split(strings.TrimSpace(slug), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid --repo %q: expected owner/repo", slug)
	}
	return parts[0], parts[1], nil
}

func findFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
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

func readProcessRSSMB(pid int) float64 {
	if pid <= 0 {
		return 0
	}
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	kb, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0
	}
	return kb / 1024.0
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
