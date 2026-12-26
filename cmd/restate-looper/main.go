package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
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
	fmt.Fprintf(os.Stderr, `restate-looper — looks after GitHub repositories with codex app-server

Usage:
  restate-looper setup-app [flags]   One-click GitHub App Manifest registration & 0600 credentials setup
  restate-looper serve     [flags]   Look after repositories and read GitHub App events

Examples:
  restate-looper setup-app --org nexu-io --name looper-rsi --webhook-url https://looper.example.com --port 18990 --out ~/.restate-looper/secrets/github-app.json
  restate-looper serve --repos nexu-io/looper --app-creds ~/.restate-looper/secrets/github-app.json --shadow=true
`)
}

// --- serve subcommand ---

func runServe(args []string) (err error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	repos := fs.String("repos", "nexu-io/looper", "Comma-separated owner/repo list to handle; events from other repos are ignored")
	pollEvery := fs.Duration("poll-deliveries", 15*time.Second, "How often to pull App webhook deliveries from GitHub (0 disables; needs App credentials)")
	appCredsPath := fs.String("app-creds", ghclient.DefaultAppCredsPath(), "Path to GitHub App credentials JSON (auto-detected if present)")
	referenceRepo := fs.String("reference-repo", "", "Optional read-only local git mirror seed (--reference-if-able)")
	workDir := fs.String("work-dir", ".restate-looper", "Local working directory for mirrors, worktrees, and shadow artifacts")
	policiesDir := fs.String("policies-dir", "policies", "Directory containing charter.md, policy.md, review.md")
	shadow := fs.Bool("shadow", true, "Enforce read-only shadow mode (mutating GitHub actions forbidden)")
	actIn := fs.String("act-in", "", "Comma-separated owner/repo where Looper may make every request in internal/github/rules.go, even in shadow mode")
	mergeInto := fs.String("merge-into", "", "Comma-separated owner/repo:branch where Looper may approve and merge pull requests, through the merge queue or auto-merge only")
	reservedLabels := fs.String("reserved-labels", "", "Comma-separated label prefixes Looper must not touch, e.g. ones that start other automation")
	model := fs.String("model", "", "Optional Codex model override")
	codexBin := fs.String("codex-bin", codexrpc.DefaultCodexBinary(), "Path to codex binary")
	callsPerHour := fs.Int("calls-per-hour", 2000, "Model calls allowed per hour for all repositories together; a review counts twice")

	atOnce := fs.Int("at-once", 40, "Judgments and reviews that may run at the same time; the model service refuses too many")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *callsPerHour < 2 {
		return errors.New("--calls-per-hour must be at least 2, the cost of one review")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	facts, err := ledger.Open(filepath.Join(*workDir, "ledger"))
	if err != nil {
		return err
	}
	ch := &channel{ledger: facts, repos: map[string]bool{}}
	for _, slug := range strings.Split(*repos, ",") {
		ch.repos[strings.ToLower(strings.TrimSpace(slug))] = true
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			ch.report(fmt.Errorf("could not start: %w", err))
		}
	}()
	if err := ch.watchForCrash(filepath.Join(*workDir, "crash")); err != nil {
		return err
	}

	if *atOnce < 1 {
		return errors.New("--at-once must be at least 1")
	}
	appCredsExplicit := flagWasExplicitlySet(fs, "app-creds")
	appCreds, credsFile, err := ghclient.ResolveAppCredentials(*appCredsPath, appCredsExplicit)
	if err != nil {
		return err
	}

	rt, err := buildRuntime(ctx, runtimeConfig{
		AppCreds:       appCreds,
		ReferenceRepo:  *referenceRepo,
		WorkDir:        *workDir,
		ShadowMode:     *shadow,
		ActIn:          strings.Split(*actIn, ","),
		MergeInto:      strings.Split(*mergeInto, ","),
		ReservedLabels: strings.Split(*reservedLabels, ","),
		CodexBin:       *codexBin,
	})
	if err != nil {
		return err
	}
	defer rt.Close()

	ch.self = rt.GHClient.Login()
	ch.pushed = func(repo, ref, sha, by string) error {
		err := final(rt.GHClient.Queued(ctx, repo, ref, sha, by))
		if errors.Is(err, loop.ErrFinal) {
			return fmt.Errorf("%w: %w", errBadEvent, err)
		}
		return err
	}
	l := newLoop(rt, facts, *policiesDir, *model, *workDir)
	l.Report = ch.report
	l.CallsPerHour, l.AtOnce = *callsPerHour, *atOnce
	repoIDs := map[int64]bool{}
	for slug := range ch.repos {
		owner, repo, err := splitRepoSlug(slug)
		if err != nil {
			return err
		}
		id, err := rt.GHClient.RepositoryID(ctx, owner, repo)
		if err != nil {
			return err
		}
		repoIDs[id], l.Repos = true, append(l.Repos, slug)
	}
	// From here on every delivery is kept until it is read, so nothing falls in between.
	var puller *deliveryPuller
	if appCreds != nil && *pollEvery > 0 {
		if puller, err = newDeliveryPuller(rt.GHClient, ch, repoIDs, filepath.Join(*workDir, "delivery-cursor"), time.Now()); err != nil {
			return err
		}
	}
	// What happened before this is history the first time it is read; the rest is news.
	boundary := time.Now().Truncate(time.Second) // as precise as GitHub's times
	if puller != nil && puller.cursor.Before(boundary.Add(deliveryOverlap)) {
		boundary = puller.cursor.Add(-deliveryOverlap).Truncate(time.Second)
	}
	catchUp := func() (err error) {
		for _, slug := range l.Repos {
			err = errors.Join(err, ch.CatchUp(ctx, rt.GHClient, slug, boundary))
		}
		return err
	}
	if err := catchUp(); err != nil {
		return err
	}
	ch.wake = l.Wake
	if err := l.Start(ctx); err != nil {
		return err
	}
	defer l.Wait()
	defer stop()
	fmt.Printf("[serve] looking after %s (auth=%s shadow=%v policy=%s)\n", strings.Join(l.Repos, ", "), rt.GHClient.AuthMode(), *shadow, l.Review.PolicyHash())
	if credsFile != "" {
		fmt.Printf("[serve] loaded GitHub App credentials from %s (%s)\n", credsFile, appCreds.RedactedSummary())
	}
	go func() {
		for tick := time.NewTicker(catchUpEvery); ; {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := catchUp(); err != nil && ctx.Err() == nil {
					ch.report(fmt.Errorf("daily catch-up, will retry tomorrow: %w", err))
				}
			}
		}
	}()
	if puller != nil {
		fmt.Printf("[serve] pulling GitHub App deliveries every %s\n", *pollEvery)
		go puller.Run(ctx, *pollEvery)
	}
	<-ctx.Done()
	fmt.Println("\n[serve] shutting down cleanly...")
	return nil
}

// --- Runtime wiring ---

type runtimeConfig struct {
	AppCreds       *ghclient.AppCredentials
	ReferenceRepo  string
	WorkDir        string
	ShadowMode     bool
	ActIn          []string
	MergeInto      []string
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
		MergeInto:      cfg.MergeInto,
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

	absWorkDir, err := filepath.Abs(cfg.WorkDir)
	if err != nil {
		return nil, fmt.Errorf("resolve work-dir: %w", err)
	}
	mirrors, err := ghclient.NewMirrorManager(ghclient.MirrorConfig{
		BaseDir:       absWorkDir,
		ReferenceRepo: cfg.ReferenceRepo,
		Token:         token,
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

func splitRepoSlug(slug string) (string, string, error) {
	parts := strings.Split(strings.TrimSpace(slug), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid --repo %q: expected owner/repo", slug)
	}
	return parts[0], parts[1], nil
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
