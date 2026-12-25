package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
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

// RSIIssueTriage holds structured read-only triage & plan output for an open GitHub Issue.
type RSIIssueTriage struct {
	Priority     string   `json:"priority"`
	Category     string   `json:"category"`
	BaseBranch   string   `json:"baseBranch"`
	Summary      string   `json:"summary"`
	PlanSteps    []string `json:"planSteps"`
	Risks        []string `json:"risks,omitempty"`
	Executor     string   `json:"executor"`
	CodexVersion string   `json:"codexVersion,omitempty"`
	InputTokens  int64    `json:"inputTokens"`
	OutputTokens int64    `json:"outputTokens"`
}

// RSIBacklogItem captures one open Issue or PR processed by `restate-looper rsi`.
type RSIBacklogItem struct {
	Kind               string                   `json:"kind"` // "pull_request" | "issue"
	Number             int                      `json:"number"`
	Title              string                   `json:"title"`
	Author             string                   `json:"author"`
	HTMLURL            string                   `json:"htmlUrl"`
	Labels             []string                 `json:"labels,omitempty"`
	Status             string                   `json:"status"`
	CharterDecision    string                   `json:"charterDecision"`
	RateLimitAllowed   bool                     `json:"rateLimitAllowed"`
	RateLimitRemaining float64                  `json:"rateLimitRemaining"`
	PRResult           *restateobj.HandleResult `json:"prResult,omitempty"`
	IssueTriage        *RSIIssueTriage          `json:"issueTriage,omitempty"`
	ReportPath         string                   `json:"reportPath,omitempty"`
	Error              string                   `json:"error,omitempty"`
	ProcessedAt        time.Time                `json:"processedAt"`
}

// RSIBacklogReport is the consolidated backlog report written to `.restate-looper/rsi/backlog-report.json`.
type RSIBacklogReport struct {
	SchemaVersion string           `json:"schemaVersion"`
	Repo          string           `json:"repo"`
	BaseBranch    string           `json:"baseBranch"`
	ShadowMode    bool             `json:"shadowMode"`
	LiveCodex     bool             `json:"liveCodex"`
	AuthMode      string           `json:"authMode"`
	Limit         int              `json:"limit"`
	TotalItems    int              `json:"totalItems"`
	PRCount       int              `json:"prCount"`
	IssueCount    int              `json:"issueCount"`
	BlockedCount  int              `json:"blockedCount"`
	Items         []RSIBacklogItem `json:"items"`
	GeneratedAt   time.Time        `json:"generatedAt"`
}

func runRSI(args []string) error {
	fs := flag.NewFlagSet("rsi", flag.ContinueOnError)
	repoSlug := fs.String("repo", "nexu-io/looper", "GitHub repository (owner/repo)")
	baseBranch := fs.String("base-branch", "v2/restate-looper", "Target base branch for RSI implementation plans")
	appCredsPath := fs.String("app-creds", ghclient.DefaultAppCredsPath(), "Path to GitHub App credentials JSON (auto-detected if present)")
	shadow := fs.Bool("shadow", true, "Enforce read-only shadow mode (ZERO GitHub writes)")
	limit := fs.Int("limit", 10, "Maximum number of open issues & PRs to process")
	referenceRepo := fs.String("reference-repo", "", "Optional read-only local git mirror seed (--reference-if-able)")
	liveCodex := fs.Bool("live-codex", false, "Use live shared codex app-server turn/start (false = zero-token read-only triage & dry-run review)")
	model := fs.String("model", "", "Optional Codex model override")
	policiesDir := fs.String("policies-dir", "policies", "Directory containing charter.md, policy.md, review.md")
	workDir := fs.String("work-dir", ".restate-looper", "Working directory for mirrors, worktrees, and RSI reports")
	codexBin := fs.String("codex-bin", codexrpc.DefaultCodexBinary(), "Path to codex binary")
	restateBin := fs.String("restate-bin", "", "Path to restate-server binary (defaults to ./bin/restate-server or PATH)")
	restateAdminFlag := fs.String("restate-admin", "", "Existing Restate Admin URL (empty = auto-spawn local restate-server)")
	restateIngressFlag := fs.String("restate-ingress", "", "Existing Restate Ingress URL (empty = auto-spawn local restate-server)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *limit <= 0 {
		return fmt.Errorf("invalid --limit: %d (must be > 0)", *limit)
	}
	owner, repo, err := splitRepoSlug(*repoSlug)
	if err != nil {
		return err
	}

	appCredsExplicit := flagWasExplicitlySet(fs, "app-creds")
	appCreds, credsFile, err := ghclient.ResolveAppCredentials(*appCredsPath, appCredsExplicit)
	if err != nil {
		return err
	}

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

	absWorkDir, err := filepath.Abs(*workDir)
	if err != nil {
		return fmt.Errorf("resolve work-dir: %w", err)
	}
	rsiDir := filepath.Join(absWorkDir, "rsi")

	fmt.Printf("=== restate-looper rsi (%s | base=%s | shadow=%v | live-codex=%v | auth=%s | limit=%d) ===\n",
		*repoSlug, *baseBranch, *shadow, *liveCodex, rt.GHClient.AuthMode(), *limit)
	if credsFile != "" {
		fmt.Printf("[rsi] loaded GitHub App credentials from %s (%s)\n", credsFile, appCreds.RedactedSummary())
	}

	// Step 1: Fetch open Issues & PRs from GitHub.
	openItems, err := rt.GHClient.ListOpenIssues(ctx, owner, repo, *limit)
	if err != nil {
		return fmt.Errorf("list open issues/PRs for %s: %w", *repoSlug, err)
	}
	fmt.Printf("[rsi] fetched %d open item(s) from %s\n", len(openItems), *repoSlug)

	// Step 2: Start Restate sdk-go service endpoint + connect/spawn restate-server.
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

	if _, err := registerRestateDeployment(ctx, adminURL, svcURI); err != nil {
		return err
	}

	// Step 3: Process each open PR and Issue through Restate + CharterGuard + RateLimiter + Codex.
	charter := restateobj.DefaultCharterConfig()
	charter.ShadowModeOnly = *shadow

	report := RSIBacklogReport{
		SchemaVersion: "1.0",
		Repo:          *repoSlug,
		BaseBranch:    *baseBranch,
		ShadowMode:    *shadow,
		LiveCodex:     *liveCodex,
		AuthMode:      rt.GHClient.AuthMode(),
		Limit:         *limit,
		TotalItems:    len(openItems),
		Items:         make([]RSIBacklogItem, 0, len(openItems)),
		GeneratedAt:   time.Now().UTC(),
	}

	for _, iss := range openItems {
		if iss.IsPullRequest {
			report.PRCount++
			item := processRSIPullRequest(ctx, ingressURL, owner, repo, policyHash, rsiDir, iss)
			if item.Status == "blocked_charter" || item.Status == "rate_limited" {
				report.BlockedCount++
			}
			report.Items = append(report.Items, item)
			fmt.Printf("  [PR #%d] status=%s charter=%s title=%q -> %s\n",
				item.Number, item.Status, item.CharterDecision, truncateStr(item.Title, 64), item.ReportPath)
			continue
		}

		report.IssueCount++
		item := processRSIIssue(ctx, ingressURL, owner, repo, *baseBranch, *policiesDir, *model, *liveCodex, charter, rt, rsiDir, iss)
		if item.Status == "blocked_charter" || item.Status == "rate_limited" {
			report.BlockedCount++
		}
		report.Items = append(report.Items, item)
		fmt.Printf("  [Issue #%d] status=%s charter=%s title=%q -> %s\n",
			item.Number, item.Status, item.CharterDecision, truncateStr(item.Title, 64), item.ReportPath)
	}

	jsonPath, mdPath, err := writeRSIBacklogReports(rsiDir, report)
	if err != nil {
		return err
	}

	fmt.Printf("\n[rsi] completed %d item(s) (%d PRs, %d issues, %d blocked)\n",
		report.TotalItems, report.PRCount, report.IssueCount, report.BlockedCount)
	fmt.Printf("  JSON report:     %s\n", jsonPath)
	fmt.Printf("  Markdown report: %s\n", mdPath)

	select {
	case err := <-svcErrCh:
		return err
	default:
	}
	return nil
}

func processRSIPullRequest(ctx context.Context, ingressURL, owner, repo, policyHash, rsiDir string, iss ghclient.IssueSummary) RSIBacklogItem {
	now := time.Now().UTC()
	item := RSIBacklogItem{
		Kind:        "pull_request",
		Number:      iss.Number,
		Title:       iss.Title,
		Author:      iss.Author,
		HTMLURL:     iss.HTMLURL,
		Labels:      iss.Labels,
		ProcessedAt: now,
	}

	entityKey := restateobj.BuildEntityKey(owner, repo, iss.Number)
	escapedKey := url.PathEscape(entityKey)
	deliveryID := fmt.Sprintf("rsi-%s-%s-pr%d-%s", owner, repo, iss.Number, policyHash)

	ev := restateobj.GitHubEvent{
		DeliveryID: deliveryID,
		EventType:  "pull_request",
		Action:     "rsi_review",
		Owner:      owner,
		Repo:       repo,
		PRNumber:   iss.Number,
		PolicyHash: policyHash,
	}

	res, err := invokeItemLedgerEvent(ctx, ingressURL, escapedKey, deliveryID, ev)
	if err != nil {
		item.Status = "error"
		item.CharterDecision = "unknown"
		item.Error = err.Error()
	} else {
		item.Status = res.Status
		item.PRResult = &res
		if res.Status == "blocked_charter" {
			item.CharterDecision = res.Reason
		} else {
			item.CharterDecision = "ok"
		}
		if res.RateLimit != nil {
			item.RateLimitAllowed = res.RateLimit.Allowed
			item.RateLimitRemaining = res.RateLimit.Remaining
		} else {
			item.RateLimitAllowed = res.Status != "rate_limited"
		}
	}

	if path, werr := writeRSIItemReport(rsiDir, fmt.Sprintf("pr-%d.json", iss.Number), item); werr == nil {
		item.ReportPath = path
	}
	return item
}

func processRSIIssue(
	ctx context.Context,
	ingressURL, owner, repo, baseBranch, policiesDir, model string,
	liveCodex bool,
	charter restateobj.CharterConfig,
	rt *appRuntime,
	rsiDir string,
	iss ghclient.IssueSummary,
) RSIBacklogItem {
	now := time.Now().UTC()
	item := RSIBacklogItem{
		Kind:        "issue",
		Number:      iss.Number,
		Title:       iss.Title,
		Author:      iss.Author,
		HTMLURL:     iss.HTMLURL,
		Labels:      iss.Labels,
		ProcessedAt: now,
	}

	// Enforce CharterGuard on Issue triage as well (read-only triage, never mutating).
	decision := restateobj.EvaluateCharter(charter, restateobj.CharterCheckInput{
		Action:         "triage",
		HeadSHA:        fmt.Sprintf("issue-%d", iss.Number),
		AttemptsForSHA: 0,
		SpentMicros:    0,
		RequestedWrite: false,
	})
	item.CharterDecision = decision.Code
	if !decision.Allowed {
		item.Status = "blocked_charter"
		item.Error = decision.Reason
		if path, werr := writeRSIItemReport(rsiDir, fmt.Sprintf("issue-%d.json", iss.Number), item); werr == nil {
			item.ReportPath = path
		}
		return item
	}

	// Acquire a token from the durable Restate RateLimiter Virtual Object.
	rlResp, err := invokeRateLimiterAcquire(ctx, ingressURL, "llm-global", restateobj.AcquireReq{
		Tokens:        1,
		Capacity:      60,
		RefillPerHour: 60,
		MaxWaitMs:     0,
	})
	if err != nil {
		item.Status = "error"
		item.Error = fmt.Sprintf("rate limiter acquire: %v", err)
		if path, werr := writeRSIItemReport(rsiDir, fmt.Sprintf("issue-%d.json", iss.Number), item); werr == nil {
			item.ReportPath = path
		}
		return item
	}
	item.RateLimitAllowed = rlResp.Allowed
	item.RateLimitRemaining = rlResp.Remaining
	if !rlResp.Allowed {
		item.Status = "rate_limited"
		item.Error = fmt.Sprintf("rate_limit_exceeded (retryAfterMs=%d)", rlResp.RetryAfterMs)
		if path, werr := writeRSIItemReport(rsiDir, fmt.Sprintf("issue-%d.json", iss.Number), item); werr == nil {
			item.ReportPath = path
		}
		return item
	}

	triage, err := triageIssueReadOnly(ctx, owner, repo, baseBranch, policiesDir, model, liveCodex, rt, iss)
	if err != nil {
		item.Status = "error"
		item.Error = err.Error()
	} else {
		item.Status = "triaged"
		item.IssueTriage = triage
	}

	if path, werr := writeRSIItemReport(rsiDir, fmt.Sprintf("issue-%d.json", iss.Number), item); werr == nil {
		item.ReportPath = path
	}
	return item
}

func triageIssueReadOnly(
	ctx context.Context,
	owner, repo, baseBranch, policiesDir, model string,
	liveCodex bool,
	rt *appRuntime,
	iss ghclient.IssueSummary,
) (*RSIIssueTriage, error) {
	if liveCodex && rt != nil && rt.CodexClient != nil {
		exec := &codexrpc.CodexReviewExecutor{
			Client:      rt.CodexClient,
			PoliciesDir: policiesDir,
			Model:       model,
		}
		rep, err := exec.ReviewPR(ctx, codexrpc.ReviewRequest{
			Repo:     fmt.Sprintf("%s/%s", owner, repo),
			PRNumber: iss.Number,
			Title:    fmt.Sprintf("[RSI Issue Triage -> %s] %s", baseBranch, iss.Title),
			Body:     iss.Body,
			Author:   iss.Author,
			HeadSHA:  fmt.Sprintf("issue-%d", iss.Number),
			BaseRef:  baseBranch,
			Diff:     fmt.Sprintf("# Issue #%d (%s)\nLabels: %s\n\n%s\n", iss.Number, iss.HTMLURL, strings.Join(iss.Labels, ", "), iss.Body),
			Model:    model,
		})
		if err != nil {
			return nil, err
		}
		steps := make([]string, 0, len(rep.Findings)+1)
		for _, f := range rep.Findings {
			step := f.Title
			if f.Suggestion != "" {
				step += " — " + f.Suggestion
			}
			steps = append(steps, step)
		}
		if len(steps) == 0 {
			steps = defaultIssuePlanSteps(baseBranch, iss)
		}
		return &RSIIssueTriage{
			Priority:     classifyIssuePriority(iss),
			Category:     classifyIssueCategory(iss),
			BaseBranch:   baseBranch,
			Summary:      rep.Summary,
			PlanSteps:    steps,
			Executor:     rep.Executor,
			CodexVersion: rep.ProtocolVersion,
			InputTokens:  rep.InputTokens,
			OutputTokens: rep.OutputTokens,
		}, nil
	}

	// Deterministic zero-token read-only triage & plan generation.
	priority := classifyIssuePriority(iss)
	category := classifyIssueCategory(iss)
	planSteps := defaultIssuePlanSteps(baseBranch, iss)
	risks := detectIssueRisks(iss)
	return &RSIIssueTriage{
		Priority:     priority,
		Category:     category,
		BaseBranch:   baseBranch,
		Summary:      fmt.Sprintf("Read-only RSI triage for %s/%s#%d (%s/%s): prepared %d-step implementation plan targeting branch %q.", owner, repo, iss.Number, priority, category, len(planSteps), baseBranch),
		PlanSteps:    planSteps,
		Risks:        risks,
		Executor:     "dry-run",
		CodexVersion: codexrpc.PinnedCodexVersion,
	}, nil
}

func classifyIssuePriority(iss ghclient.IssueSummary) string {
	text := strings.ToLower(iss.Title + " " + strings.Join(iss.Labels, " "))
	switch {
	case strings.Contains(text, "p0") || strings.Contains(text, "security") || strings.Contains(text, "critical") || strings.Contains(text, "crash"):
		return "P0"
	case strings.Contains(text, "p1") || strings.Contains(text, "bug") || strings.Contains(text, "regression") || strings.Contains(text, "fix"):
		return "P1"
	default:
		return "P2"
	}
}

func classifyIssueCategory(iss ghclient.IssueSummary) string {
	text := strings.ToLower(iss.Title + " " + strings.Join(iss.Labels, " "))
	switch {
	case strings.Contains(text, "security") || strings.Contains(text, "auth"):
		return "security"
	case strings.Contains(text, "bug") || strings.Contains(text, "fix"):
		return "bugfix"
	case strings.Contains(text, "ci") || strings.Contains(text, "workflow") || strings.Contains(text, "infra"):
		return "infrastructure"
	case strings.Contains(text, "doc"):
		return "docs"
	default:
		return "feature"
	}
}

func defaultIssuePlanSteps(baseBranch string, iss ghclient.IssueSummary) []string {
	return []string{
		fmt.Sprintf("Create isolated feature branch from %s for issue #%d (%s)", baseBranch, iss.Number, truncateStr(iss.Title, 72)),
		"Reproduce or trace affected code paths in a read-only worktree before making edits",
		"Implement minimal, charter-compliant fix/feature with focused unit tests under -race",
		"Run gofmt -l ., go vet ./..., and go test -race before opening a draft PR for human review",
	}
}

func detectIssueRisks(iss ghclient.IssueSummary) []string {
	var risks []string
	text := strings.ToLower(iss.Title + " " + iss.Body)
	if strings.Contains(text, ".github/workflows") || strings.Contains(text, "github actions") {
		risks = append(risks, "Mentions CI workflows (.github/workflows/): requires human charter sign-off")
	}
	if strings.Contains(text, "secret") || strings.Contains(text, "token") || strings.Contains(text, "auth") {
		risks = append(risks, "Touches authentication/secrets: enforce 0600 storage and zero-secret logging")
	}
	return risks
}

func writeRSIItemReport(rsiDir, filename string, item RSIBacklogItem) (string, error) {
	if err := os.MkdirAll(rsiDir, 0o755); err != nil {
		return "", fmt.Errorf("create rsi dir: %w", err)
	}
	data, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	target := filepath.Join(rsiDir, filename)
	if err := writeFileAtomic(target, data, 0o644); err != nil {
		return "", err
	}
	return target, nil
}

func writeRSIBacklogReports(rsiDir string, report RSIBacklogReport) (string, string, error) {
	if err := os.MkdirAll(rsiDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create rsi dir: %w", err)
	}

	jsonBytes, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", "", fmt.Errorf("marshal backlog report: %w", err)
	}
	jsonBytes = append(jsonBytes, '\n')
	jsonPath := filepath.Join(rsiDir, "backlog-report.json")
	if err := writeFileAtomic(jsonPath, jsonBytes, 0o644); err != nil {
		return "", "", err
	}

	md := renderRSIBacklogMarkdown(report)
	mdPath := filepath.Join(rsiDir, "backlog-report.md")
	if err := writeFileAtomic(mdPath, []byte(md), 0o644); err != nil {
		return "", "", err
	}
	return jsonPath, mdPath, nil
}

func renderRSIBacklogMarkdown(report RSIBacklogReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# RSI Backlog Report — `%s`\n\n", report.Repo)
	fmt.Fprintf(&b, "- **Generated At**: %s\n", report.GeneratedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Base Branch**: `%s`\n", report.BaseBranch)
	fmt.Fprintf(&b, "- **Shadow Mode**: `%v` (Live Codex: `%v`)\n", report.ShadowMode, report.LiveCodex)
	fmt.Fprintf(&b, "- **Auth Mode**: `%s`\n", report.AuthMode)
	fmt.Fprintf(&b, "- **Totals**: %d items (%d PRs, %d Issues, %d blocked)\n\n",
		report.TotalItems, report.PRCount, report.IssueCount, report.BlockedCount)

	if len(report.Items) == 0 {
		b.WriteString("_No open issues or pull requests found._\n")
		return b.String()
	}

	b.WriteString("| # | Kind | Status | Charter | Summary |\n")
	b.WriteString("|---|------|--------|---------|---------|\n")
	for _, it := range report.Items {
		summary := it.Title
		if it.PRResult != nil && it.PRResult.Review != nil {
			summary = fmt.Sprintf("%s — verdict: `%s` (%d findings)", it.Title, it.PRResult.Review.Verdict, len(it.PRResult.Review.Findings))
		} else if it.IssueTriage != nil {
			summary = fmt.Sprintf("%s — `%s`/`%s` (%d plan steps)", it.Title, it.IssueTriage.Priority, it.IssueTriage.Category, len(it.IssueTriage.PlanSteps))
		} else if it.Error != "" {
			summary = fmt.Sprintf("%s — error: %s", it.Title, it.Error)
		}
		summary = strings.ReplaceAll(summary, "|", "\\|")
		fmt.Fprintf(&b, "| #%d | %s | `%s` | `%s` | %s |\n", it.Number, it.Kind, it.Status, it.CharterDecision, summary)
	}
	b.WriteString("\n")
	return b.String()
}

func writeFileAtomic(target string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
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
