package cliapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/diffanchor"
	"github.com/nexu-io/looper/internal/disclosure"
	"github.com/nexu-io/looper/internal/domain"
	"github.com/nexu-io/looper/internal/forge"
	"github.com/nexu-io/looper/internal/hostingidentity"
	githubinfra "github.com/nexu-io/looper/internal/infra/github"
	"github.com/nexu-io/looper/internal/infra/shell"
	"github.com/nexu-io/looper/internal/loops"
	"github.com/nexu-io/looper/internal/outboundguard"
	"github.com/nexu-io/looper/internal/projects"
	"github.com/nexu-io/looper/internal/reviewengagement"
	"github.com/nexu-io/looper/internal/storage"
	"github.com/spf13/cobra"
)

// reviewSubmitProxyArgv returns the process argv after the program name for
// trusted review-proxy forwarding.
func reviewSubmitProxyArgv(osArgs []string) []string {
	if len(osArgs) <= 1 {
		return nil
	}
	return append([]string(nil), osArgs[1:]...)
}

type reviewSubmitPayload struct {
	Body     string                `json:"body"`
	Comments []reviewSubmitComment `json:"comments"`
}

type reviewSubmitComment struct {
	Body      string `json:"body"`
	Path      string `json:"path"`
	Line      int64  `json:"line"`
	Side      string `json:"side"`
	StartLine int64  `json:"start_line"`
	StartSide string `json:"start_side"`
	// Looper-only finding contract fields. Validated on actionable comments and
	// stripped before provider SubmitReview (GitHub/Forgejo receive body/path/line/side only).
	Disposition   string `json:"disposition,omitempty"`
	Severity      string `json:"severity,omitempty"`
	ScopeBasis    string `json:"scopeBasis,omitempty"`
	ScopeEvidence string `json:"scopeEvidence,omitempty"`
}

const (
	reviewFindingDispositionMustFix    = "must_fix"
	reviewFindingDispositionFollowUp   = "follow_up"
	reviewFindingDispositionNeedsHuman = "needs_human"

	reviewFindingScopeStatedIntent           = "stated_intent"
	reviewFindingScopeIntroducedRegression   = "introduced_regression"
	reviewFindingScopeRequiredInvariant      = "required_invariant"
	reviewFindingScopeIndependentImprovement = "independent_improvement"
	reviewFindingScopeAmbiguousIntent        = "ambiguous_intent"
)

type reviewSubmitDiagnosticFields struct {
	Repo        string
	PRNumber    int64
	Event       string
	CommitID    string
	Payload     reviewSubmitPayload
	Error       string
	Extra       map[string]any
	RedactPaths bool
}

type reviewSubmitPullRequestViewer interface {
	ViewPullRequest(context.Context, githubinfra.ViewPullRequestInput) (githubinfra.PullRequestDetail, error)
}

type reviewSubmitGateway interface {
	reviewSubmitPullRequestViewer
	GetCurrentUserLogin(context.Context, string) (string, error)
	BuildReviewAnchorIndex(context.Context, githubinfra.BuildReviewAnchorIndexInput) (*diffanchor.Index, string, error)
	SubmitReview(context.Context, githubinfra.SubmitReviewInput) error
}

type forgejoReviewSubmitGateway struct {
	client               *forge.ForgejoClient
	localGit             *githubinfra.Gateway
	stamper              disclosure.Stamper
	requireReviewRequest bool
	labels               []string
	labelMode            config.LabelMode
	rereviewMarker       string
}

func (gateway forgejoReviewSubmitGateway) validateReviewRequest(ctx context.Context, prNumber int64, labels []string, bypass bool) error {
	// bypass must be proven from trusted run/loop metadata by the caller
	// (manual reviewer loop, or enabled follow-up on a new head). The argv
	// --reviewer-manual flag alone is never sufficient to skip the
	// requested-reviewer / label publish gate.
	if gateway.rereviewMarker != "" || bypass || !gateway.requireReviewRequest || forgeReviewSubmitLabelsMatch(labels, gateway.labels, gateway.labelMode) {
		return nil
	}
	identity, err := gateway.client.CurrentUser(ctx)
	if err != nil {
		return err
	}
	requested, err := gateway.client.ListPullRequestReviewers(ctx, prNumber)
	if err != nil {
		return err
	}
	for _, reviewer := range requested {
		if sameGitHubLogin(reviewer.Login, identity.Login) {
			return nil
		}
	}
	return errors.New("review request removed before publish")
}

func forgeReviewSubmitLabelsMatch(actual, required []string, mode config.LabelMode) bool {
	if len(required) == 0 {
		return false
	}
	set := map[string]struct{}{}
	for _, label := range actual {
		set[strings.ToLower(strings.TrimSpace(label))] = struct{}{}
	}
	matches := 0
	for _, label := range required {
		if _, ok := set[strings.ToLower(strings.TrimSpace(label))]; ok {
			matches++
		}
	}
	if mode == config.LabelModeAny {
		return matches > 0
	}
	return matches == len(required)
}

func (gateway forgejoReviewSubmitGateway) ViewPullRequest(ctx context.Context, input githubinfra.ViewPullRequestInput) (githubinfra.PullRequestDetail, error) {
	pr, err := gateway.client.ViewPullRequest(ctx, input.PRNumber)
	if err != nil {
		return githubinfra.PullRequestDetail{}, err
	}
	hasConflicts := false
	if pr.Mergeable != nil && !*pr.Mergeable && strings.EqualFold(strings.TrimSpace(pr.State), "open") {
		// Forgejo's mergeable=false also represents asynchronous CHECKING state
		// right after pushes or base advances; verify actual conflicts via git merge-tree.
		if gateway.localGit == nil {
			hasConflicts = true
		} else if conflicted, mergeErr := gateway.localGit.HasLocalMergeConflicts(ctx, input.CWD, pr.Base.SHA, pr.Base.Name, pr.Head.SHA, pr.Head.Name); mergeErr != nil {
			hasConflicts = true
		} else {
			hasConflicts = conflicted
		}
	}
	return githubinfra.PullRequestDetail{Number: pr.Number, Title: pr.Title, Body: pr.Body, URL: pr.HTMLURL, State: pr.State, IsDraft: pr.IsDraft, Labels: forgeReviewSubmitLabelNames(pr.Labels), HeadRefName: pr.Head.Name, BaseRefName: pr.Base.Name, HeadSHA: pr.Head.SHA, BaseSHA: pr.Base.SHA, HasConflicts: hasConflicts, Author: pr.User.Login}, nil
}

func (gateway forgejoReviewSubmitGateway) GetCurrentUserLogin(ctx context.Context, _ string) (string, error) {
	identity, err := gateway.client.CurrentUser(ctx)
	return identity.Login, err
}

func (gateway forgejoReviewSubmitGateway) BuildReviewAnchorIndex(ctx context.Context, input githubinfra.BuildReviewAnchorIndexInput) (*diffanchor.Index, string, error) {
	return gateway.localGit.BuildReviewAnchorIndex(ctx, input)
}

func (gateway forgejoReviewSubmitGateway) SubmitReview(ctx context.Context, input githubinfra.SubmitReviewInput) error {
	matches := reviewSubmitMarkerRE.FindStringSubmatch(input.Body)
	if gateway.rereviewMarker != "" && (len(matches) != 2 || parseReviewSubmitMarkerFields(matches[1])["id"] != gateway.rereviewMarker) {
		return errors.New("review marker does not match the trusted Forgejo re-review")
	}
	if len(matches) == 2 {
		expected := parseReviewSubmitMarkerFields(matches[1])
		reviews, err := gateway.client.ListPullRequestReviewSummaries(ctx, input.PRNumber)
		if err != nil {
			return err
		}
		identity, err := gateway.client.CurrentUser(ctx)
		if err != nil {
			return err
		}
		requestID := forge.RereviewRequestID(gateway.rereviewMarker)
		var liveRequest bool
		for _, review := range reviews {
			if !sameGitHubLogin(review.User.Login, identity.Login) {
				continue
			}
			if requestID != 0 && review.ID == requestID && review.State == "REQUEST_REVIEW" {
				liveRequest = true
			}
			candidateMatch := reviewSubmitMarkerRE.FindStringSubmatch(review.Body)
			if len(candidateMatch) != 2 {
				continue
			}
			candidate := parseReviewSubmitMarkerFields(candidateMatch[1])
			if candidate["id"] == expected["id"] && candidate["head"] == expected["head"] && candidate["outcome"] == expected["outcome"] && forgeReviewSubmitStateMatchesEvent(review.State, input.Event) {
				return nil
			}
		}
		if requestID != 0 && !liveRequest {
			return errors.New("review request removed before publish")
		}
	}
	// Match the GitHub gateway contract: retarget/downgrade invalid anchors using the
	// live diff index so a bad path/line does not fail the whole native review submit.
	input.Body, input.Comments = githubinfra.NormalizeReviewAnchors(input.Body, input.Comments, input.Anchors)
	comments := make([]forge.PullRequestReviewCommentInput, 0, len(input.Comments))
	for _, comment := range input.Comments {
		comments = append(comments, forge.PullRequestReviewCommentInput{Body: gateway.stamper.ReviewComment(comment.Body, "reviewer"), Path: comment.Path, Line: comment.Line, Side: comment.Side, StartLine: comment.StartLine, StartSide: comment.StartSide})
	}
	body := gateway.stamper.Markdown(input.Body, "reviewer", disclosure.ChannelReviewComment)
	_, err := gateway.client.CreatePullRequestReview(ctx, forge.CreatePullRequestReviewInput{Number: input.PRNumber, Body: body, Event: input.Event, CommitID: input.CommitID, Comments: comments})
	return err
}

func forgeReviewSubmitStateMatchesEvent(state, event string) bool {
	state = strings.ToUpper(strings.TrimSpace(state))
	switch strings.ToUpper(strings.TrimSpace(event)) {
	case "APPROVE":
		return state == "APPROVED"
	case "REQUEST_CHANGES":
		return state == "CHANGES_REQUESTED" || state == "REQUEST_CHANGES"
	case "COMMENT":
		return state == "COMMENTED" || state == "COMMENT"
	default:
		return false
	}
}

func forgeReviewSubmitLabelNames(labels []forge.Label) []string {
	result := make([]string, 0, len(labels))
	for _, label := range labels {
		result = append(result, label.Name)
	}
	return result
}

func reviewSubmitGatewayForConfig(cfg config.Config, repo, cwd string, diagnostic func(string, map[string]any)) (reviewSubmitGateway, error) {
	return reviewSubmitGatewayForContext(context.Background(), cfg, repo, cwd, diagnostic)
}

func reviewSubmitGatewayForContext(ctx context.Context, cfg config.Config, repo, cwd string, diagnostic func(string, map[string]any)) (reviewSubmitGateway, error) {
	gitPath := "git"
	if cfg.Tools.GitPath != nil && strings.TrimSpace(*cfg.Tools.GitPath) != "" {
		gitPath = strings.TrimSpace(*cfg.Tools.GitPath)
	}
	matched, err := reviewSubmitProjectForRepo(cfg, repo, cwd)
	if err != nil {
		return nil, err
	}
	if matched != nil && config.ResolvedProjectProviderKind(cfg, *matched) == config.ProviderKindForgejo {
		var provider *config.ProviderConfig
		for index := range cfg.Providers {
			if strings.TrimSpace(cfg.Providers[index].ID) == strings.TrimSpace(matched.Provider) {
				provider = &cfg.Providers[index]
				break
			}
		}
		if provider == nil {
			return nil, fmt.Errorf("forgejo provider %q is not configured", matched.Provider)
		}
		client, err := forge.NewForgejoClientForContext(ctx, *provider, matched.Repo)
		if err != nil {
			return nil, err
		}
		// Include storage-materialized projects so ProjectRoleConfigs sees
		// project-specific roles instead of falling back to global defaults.
		roleCfg := reviewSubmitConfigWithMatchedProject(cfg, matched)
		roles := config.ProjectRoleConfigs(roleCfg, matched.ID)
		return forgejoReviewSubmitGateway{client: client, localGit: githubinfra.New(githubinfra.Options{GitPath: gitPath, CWD: cwd}), stamper: disclosure.FromConfig(cfg), requireReviewRequest: roles.Reviewer.Discovery.Triggers.RequireReviewRequest, labels: append([]string(nil), roles.Reviewer.Discovery.Triggers.Labels...), labelMode: roles.Reviewer.Discovery.Triggers.LabelMode}, nil
	}
	if cfg.Tools.GHPath == nil || strings.TrimSpace(*cfg.Tools.GHPath) == "" {
		return nil, fmt.Errorf("GitHub CLI (gh) not found; install gh or set --gh-path <path>")
	}
	return githubinfra.New(githubinfra.Options{
		GHPath:                 *cfg.Tools.GHPath,
		GitPath:                gitPath,
		CWD:                    cwd,
		GHRun:                  shell.Run,
		GitRun:                 shell.Run,
		ReviewSubmitDiagnostic: diagnostic,
	}), nil
}

// reviewSubmitProjectForRepo selects the configured project for a review-submit
// repository. When provider-qualified projects share the same owner/repo,
// prefer the project whose registered checkout or worktree contains cwd before
// treating the repository as ambiguous.
//
// File-config and SQLite catalog projects are combined before matching so a
// single file-config same-repo hit cannot hide an API-managed project that CWD
// would otherwise select unambiguously.
func reviewSubmitProjectForRepo(cfg config.Config, repo, cwd string) (*config.ProjectRefConfig, error) {
	candidates := append([]config.ProjectRefConfig(nil), cfg.Projects...)
	seen := make(map[string]struct{}, len(candidates))
	for _, project := range candidates {
		if id := strings.TrimSpace(project.ID); id != "" {
			seen[id] = struct{}{}
		}
	}
	dbProjects, err := loadReviewSubmitProjectsFromStorage(cfg)
	if err != nil {
		return nil, err
	}
	for _, project := range dbProjects {
		id := strings.TrimSpace(project.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		candidates = append(candidates, project)
	}
	return reviewSubmitMatchProject(candidates, repo, cwd)
}

// reviewSubmitConfigWithMatchedProject returns a config snapshot that includes
// the matched project so ProjectRoleConfigs can resolve storage-materialized
// role overrides when the project is absent from file config.
func reviewSubmitConfigWithMatchedProject(cfg config.Config, matched *config.ProjectRefConfig) config.Config {
	if matched == nil {
		return cfg
	}
	matchedID := strings.TrimSpace(matched.ID)
	for _, project := range cfg.Projects {
		if strings.TrimSpace(project.ID) == matchedID {
			return cfg
		}
	}
	cfg.Projects = append(append([]config.ProjectRefConfig(nil), cfg.Projects...), *matched)
	return cfg
}

func reviewSubmitMatchProject(projectList []config.ProjectRefConfig, repo, cwd string) (*config.ProjectRefConfig, error) {
	repo = strings.TrimSpace(repo)
	var matches []*config.ProjectRefConfig
	for index := range projectList {
		project := &projectList[index]
		if !strings.EqualFold(strings.TrimSpace(project.Repo), repo) {
			continue
		}
		matches = append(matches, project)
	}
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		return matches[0], nil
	}
	var cwdMatches []*config.ProjectRefConfig
	for _, project := range matches {
		if reviewSubmitCWDBelongsToProject(*project, cwd) {
			cwdMatches = append(cwdMatches, project)
		}
	}
	if len(cwdMatches) == 1 {
		return cwdMatches[0], nil
	}
	return nil, fmt.Errorf("review submit repository %s matches multiple configured projects", repo)
}

func loadReviewSubmitProjectsFromStorage(cfg config.Config) ([]config.ProjectRefConfig, error) {
	dbPath := strings.TrimSpace(cfg.Storage.DBPath)
	if dbPath == "" {
		return nil, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("stat project database for review submit: %w", err)
	}
	db, err := storage.OpenSQLiteDB(context.Background(), dbPath)
	if err != nil {
		return nil, fmt.Errorf("open project database for review submit: %w", err)
	}
	defer func() { _ = db.Close() }()
	records, err := storage.NewRepositories(db).Projects.List(context.Background())
	if err != nil {
		return nil, fmt.Errorf("list projects for review submit: %w", err)
	}
	materialized, err := projects.MaterializeCatalog(cfg, records)
	if err != nil {
		return nil, fmt.Errorf("materialize project catalog for review submit: %w", err)
	}
	return materialized, nil
}

func reviewSubmitCWDBelongsToProject(project config.ProjectRefConfig, cwd string) bool {
	cwd = filepath.Clean(strings.TrimSpace(cwd))
	if cwd == "." || cwd == "" {
		return false
	}
	repoPath := filepath.Clean(strings.TrimSpace(project.RepoPath))
	if repoPath != "." && cwd == repoPath {
		return true
	}
	worktreeRoot := ""
	if project.WorktreeRoot != nil {
		worktreeRoot = strings.TrimSpace(*project.WorktreeRoot)
	}
	if worktreeRoot == "" {
		resolved, err := config.DefaultProjectWorktreeRoot(project.ID, project.RepoPath)
		if err != nil {
			return false
		}
		worktreeRoot = resolved
	}
	worktreeRoot = filepath.Clean(worktreeRoot)
	relative, err := filepath.Rel(worktreeRoot, cwd)
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (r *commandRuntime) reviewSubmit(cmd *cobra.Command, args []string) error {
	// When a daemon-side trusted review proxy is configured, forward the full
	// invocation there so provider tokens stay out of the agent process and out
	// of any agent-visible wrapper path. The proxy child clears the socket env
	// and re-enters this command with tokens injected.
	if forge.TrustedReviewSockConfigured() {
		raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), (1<<20)+1))
		if err != nil {
			return fmt.Errorf("read review payload from stdin: %w", err)
		}
		if len(raw) > 1<<20 {
			return fmt.Errorf("review payload exceeds size limit")
		}
		cwd, err := r.getwd()
		if err != nil {
			return fmt.Errorf("determine current working directory: %w", err)
		}
		argv := reviewSubmitProxyArgv(os.Args)
		return forge.ProxyReviewSubmitContext(cmd.Context(), argv, raw, cwd)
	}

	repo, prNumber, err := parsePullRequestRef(args[0])
	if err != nil {
		return err
	}
	event, err := validateReviewSubmitEvent(getStringFlag(cmd, "event"))
	if err != nil {
		return err
	}
	commitID := strings.TrimSpace(getStringFlag(cmd, "commit-id"))
	if commitID == "" {
		return fmt.Errorf("review submit requires --commit-id expected PR head SHA")
	}

	raw, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return fmt.Errorf("read review payload from stdin: %w", err)
	}
	var payload reviewSubmitPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("parse review payload JSON from stdin: %w", err)
	}

	var loaded config.LoadedFileConfig
	if forge.TrustedReviewProxyChildConfigured() {
		var resolved *config.ResolvedHostingIdentity
		loaded, resolved, _, err = forge.LoadTrustedHostingSnapshot()
		if err != nil {
			return err
		}
		if resolved != nil {
			if resolved.Role != "reviewer" || !strings.EqualFold(resolved.Target.Repo, repo) {
				return errors.New("trusted review identity does not match the reviewer repository")
			}
			bound, err := hostingidentity.BindResolved(cmd.Context(), *resolved)
			if err != nil {
				return err
			}
			cmd.SetContext(bound)
		}
	} else {
		loaded, err = r.loadConfig()
		if err != nil {
			return err
		}
	}
	policy, err := effectiveReviewSubmitPolicy(
		loaded.Config.Roles.Reviewer.Behavior.ReviewEvents,
		getStringFlag(cmd, "clean-review-event"),
		getStringFlag(cmd, "blocking-review-event"),
	)
	if err != nil {
		return err
	}
	if err := validateReviewSubmitEventAllowed(event, policy); err != nil {
		return err
	}
	cwd, err := r.getwd()
	if err != nil {
		return fmt.Errorf("determine current working directory: %w", err)
	}
	if _, selected := hostingidentity.FromContext(cmd.Context()); !selected {
		matched, err := reviewSubmitProjectForRepo(loaded.Config, repo, cwd)
		if err != nil {
			return err
		}
		if matched != nil {
			bound, err := hostingidentity.Bind(cmd.Context(), reviewSubmitConfigWithMatchedProject(loaded.Config, matched), matched.ID, "reviewer")
			if err != nil {
				return err
			}
			cmd.SetContext(bound)
		}
	}

	diagnosticWriter := func(event string, fields map[string]any) {
		writeReviewSubmitDiagnosticEntry(cmd.ErrOrStderr(), event, fields)
	}
	gateway, err := reviewSubmitGatewayForContext(cmd.Context(), loaded.Config, repo, cwd, diagnosticWriter)
	if err != nil {
		return err
	}
	if marker := getStringFlag(cmd, "forgejo-rereview-marker"); marker != "" {
		native, ok := gateway.(forgejoReviewSubmitGateway)
		if !ok || !forge.TrustedReviewProxyChildConfigured() || forge.RereviewRequestID(marker) == 0 {
			return errors.New("Forgejo re-review marker requires the trusted review proxy")
		}
		native.rereviewMarker = marker
		gateway = native
	}
	detail, err := gateway.ViewPullRequest(cmd.Context(), githubinfra.ViewPullRequestInput{Repo: repo, PRNumber: prNumber, CWD: cwd})
	if err != nil {
		return fmt.Errorf("refresh pull request before review submit: %w", err)
	}
	if err := validateReviewSubmitPullRequestOpen(repo, prNumber, detail); err != nil {
		return err
	}
	if err := validateReviewSubmitHeadCommit(cmd.Context(), reviewSubmitGitPath(loaded.Config), cwd, commitID, detail, event, payload.Comments); err != nil {
		return err
	}
	// Review-request publish bypass for Forgejo is derived from trusted
	// run/loop metadata (manual loop, or enabled follow-up on a new head),
	// never from the agent-controlled argv --reviewer-manual flag alone.
	requestBypass, err := r.trustedReviewRequestSubmitBypassWithComments(cmd, loaded.Config, repo, prNumber, commitID, event, payload.Comments)
	if err != nil {
		return err
	}
	if err := r.validateReviewerReviewSubmitHold(cmd, loaded.Config, repo, prNumber, getBoolFlag(cmd, "reviewer-manual"), getStringFlag(cmd, "reviewer-run-id"), detail.Labels); err != nil {
		return err
	}
	pairActive, err := reviewSubmitIsReviewFixPairActive(cmd.Context(), loaded.Config, repo, prNumber, cwd)
	if err != nil {
		return err
	}
	allowNeedsHuman := !pairActive
	if err := validateReviewSubmitBodyWithOptions(payload.Body, payload.Comments, commitID, event, policy, detail.Author, allowNeedsHuman); err != nil {
		// Always redact paths on pre-gate validation diagnostics: a malformed
		// marker or APPROVE-with-comments path never reaches SubmitReview's
		// content guard, and path may itself be secret-shaped.
		writeReviewSubmitDiagnostic(cmd.ErrOrStderr(), "github_review_submit_validation_failed", reviewSubmitDiagnosticFields{
			Repo: repo, PRNumber: prNumber, Event: event, CommitID: commitID, Payload: payload, Error: err.Error(), RedactPaths: true,
		})
		return err
	}
	if err := validateReviewSubmitCommentDispositionsWithOptions(payload.Comments, allowNeedsHuman); err != nil {
		writeReviewSubmitDiagnostic(cmd.ErrOrStderr(), "github_review_submit_validation_failed", reviewSubmitDiagnosticFields{
			Repo: repo, PRNumber: prNumber, Event: event, CommitID: commitID, Payload: payload, Error: err.Error(), RedactPaths: true,
		})
		return err
	}
	submissionEvent, err := r.effectiveReviewSubmitEvent(cmd, gateway, repo, prNumber, event, detail.Author, cwd)
	if err != nil {
		return err
	}

	// Authority for whether an inline review comment is valid is the complete
	// diff between the exact PR base and submitted head SHAs — not a bounded
	// prefix of `gh pr diff` and not the agent-provided line alone.
	anchors, err := resolveReviewSubmitAnchors(cmd.Context(), gateway, repo, prNumber, cwd, detail, payload.Comments)
	if err != nil {
		// Never reach SubmitReview's content guard on this path: redact paths and
		// never return path-bearing git/remote errors (path may be secret-shaped).
		writeReviewSubmitDiagnostic(cmd.ErrOrStderr(), "github_review_submit_validation_failed", reviewSubmitDiagnosticFields{
			Repo: repo, PRNumber: prNumber, Event: submissionEvent, CommitID: commitID, Payload: payload,
			Error: githubinfra.AnchorValidationUnavailableReason, RedactPaths: true,
			Extra: map[string]any{"reason": githubinfra.AnchorValidationUnavailableReason},
		})
		// Retryable sentinel only — authority errors can embed `git diff ... -- <path>` argv.
		return fmt.Errorf("resolve PR diff anchor authority for review submit: %w", githubinfra.ErrAnchorValidationUnavailable)
	}

	// Fail closed on base/head drift between anchor resolution and mutation.
	freshLabels, err := r.validateLatestReviewerReviewSubmitPublicationWithOptions(cmd, gateway, loaded.Config, repo, prNumber, commitID, detail.BaseSHA, detail.BaseRefName, event, payload.Comments, getBoolFlag(cmd, "reviewer-manual"), getStringFlag(cmd, "reviewer-run-id"), cwd)
	if err != nil {
		return err
	}
	if err := validateForgejoReviewSubmitRequest(cmd.Context(), gateway, prNumber, freshLabels, requestBypass); err != nil {
		return err
	}
	return submitReviewWithAnchors(cmd, r, loaded.Config, gateway, repo, prNumber, submissionEvent, payload, commitID, cwd, loaded.Config.Disclosure, anchors)
}

func validateForgejoReviewSubmitRequest(ctx context.Context, gateway reviewSubmitGateway, prNumber int64, labels []string, bypass bool) error {
	validator, ok := gateway.(interface {
		validateReviewRequest(context.Context, int64, []string, bool) error
	})
	if !ok {
		return nil
	}
	return validator.validateReviewRequest(ctx, prNumber, labels, bypass)
}

// trustedReviewRequestSubmitBypass reports whether Forgejo review-request /
// label publish gates may be skipped. Authority is storage run/loop metadata,
// never the argv --reviewer-manual flag alone.
//
// Bypass applies when:
//   - the current trusted run is a manual reviewer loop (--reviewer-run-id), or
//   - the current trusted reviewer loop is an enabled follow-up reviewing a head
//     that differs from lastPublishedHeadSha (matching requireReviewRequestForLoop
//     / reviewerFollowUpHasNewHead in the reviewer runner). Automatic prompts now
//     pass --reviewer-run-id; the no-flag path still resolves the current running
//     reviewer loop for the PR when the flag is absent.
func (r *commandRuntime) trustedReviewRequestSubmitBypass(cmd *cobra.Command, cfg config.Config, repo string, prNumber int64, headSHA string) (bool, error) {
	return r.trustedReviewRequestSubmitBypassWithComments(cmd, cfg, repo, prNumber, headSHA, "", nil)
}

func (r *commandRuntime) trustedReviewRequestSubmitBypassWithComments(cmd *cobra.Command, cfg config.Config, repo string, prNumber int64, headSHA string, event string, comments []reviewSubmitComment) (bool, error) {
	dbPath := strings.TrimSpace(cfg.Storage.DBPath)
	if dbPath == "" {
		return false, nil
	}
	// Match loadReviewSubmitProjectsFromStorage: only probe an already-
	// materialized daemon DB. OpenSQLiteDB creates missing files without
	// migrations, which would turn an optional authority lookup into
	// "no such table" failures for review-submit callers that only set
	// storage.dbPath (CLI harnesses, one-shot agent config).
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("validate trusted review request bypass: %w", err)
	}
	db, err := storage.OpenSQLiteDB(cmd.Context(), dbPath)
	if err != nil {
		return false, fmt.Errorf("validate trusted review request bypass: %w", err)
	}
	defer func() { _ = db.Close() }()
	repos := storage.NewRepositories(db)
	resolve := func(loop storage.LoopRecord) (bool, error) {
		previous, err := reviewengagement.Resolve(loop.MetadataJSON, headSHA, func() (string, error) {
			cwd, err := r.getwd()
			if err != nil {
				return "", err
			}
			gateway, err := reviewSubmitGatewayForConfig(cfg, repo, cwd, nil)
			if err != nil {
				return "", err
			}
			return recoverReviewSubmitEngagementWithComments(cmd.Context(), gateway, cfg, loop, repo, prNumber, headSHA, cwd, event, comments)
		})
		return previous != "" && previous != strings.TrimSpace(headSHA), err
	}
	runID := strings.TrimSpace(getStringFlag(cmd, "reviewer-run-id"))
	if runID != "" {
		manual, err := trustedManualReviewerRun(cmd.Context(), repos, repo, prNumber, runID)
		if err != nil {
			return false, err
		}
		if manual {
			return true, nil
		}
		return trustedFollowUpNewHeadReviewerRun(cmd.Context(), repos, repo, prNumber, runID, resolve)
	}
	return trustedCurrentFollowUpNewHeadReviewerBypass(cmd.Context(), repos, repo, prNumber, resolve)
}

// Body-only reviews need no diff. Both providers use the same local Git index
// for inline comments at the refreshed PR base/head SHAs.
func resolveReviewSubmitAnchors(ctx context.Context, gateway reviewSubmitGateway, repo string, prNumber int64, cwd string, detail githubinfra.PullRequestDetail, comments []reviewSubmitComment) (*diffanchor.Index, error) {
	if len(comments) == 0 {
		return nil, nil
	}
	paths := make([]string, 0, len(comments))
	for _, comment := range comments {
		paths = append(paths, comment.Path)
	}
	anchors, _, err := gateway.BuildReviewAnchorIndex(ctx, githubinfra.BuildReviewAnchorIndexInput{CWD: cwd, BaseSHA: detail.BaseSHA, BaseRefName: detail.BaseRefName, HeadSHA: detail.HeadSHA, Paths: paths})
	return anchors, err
}

// wrapReviewSubmitError keeps content-safety rejections actionable for agents
// still in-session: surface the gate reason + recovery guidance, never the
// rejected payload, and record a validation diagnostic without raw paths.
func wrapReviewSubmitError(cmd *cobra.Command, repo string, prNumber int64, event string, commitID string, payload reviewSubmitPayload, prefix string, err error) error {
	if outboundguard.IsRejection(err) {
		writeReviewSubmitDiagnostic(cmd.ErrOrStderr(), "github_review_submit_validation_failed", reviewSubmitDiagnosticFields{
			Repo: repo, PRNumber: prNumber, Event: event, CommitID: commitID, Payload: payload, Error: err.Error(), RedactPaths: true,
		})
		return fmt.Errorf("%s blocked by content safety gate: %w", prefix, err)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func (r *commandRuntime) effectiveReviewSubmitEvent(cmd *cobra.Command, gateway reviewSubmitGateway, repo string, prNumber int64, event string, authorLogin string, cwd string) (string, error) {
	_, isForgejo := gateway.(forgejoReviewSubmitGateway)
	isApproval := strings.EqualFold(strings.TrimSpace(event), "APPROVE")
	isForgejoChangeRequest := isForgejo && strings.EqualFold(strings.TrimSpace(event), "REQUEST_CHANGES")
	if (!isApproval && !isForgejoChangeRequest) || strings.TrimSpace(authorLogin) == "" {
		return event, nil
	}
	providerName := "GitHub"
	if isForgejo {
		providerName = "Forgejo"
	}
	currentLogin, err := gateway.GetCurrentUserLogin(cmd.Context(), cwd)
	if err != nil {
		return "", fmt.Errorf("determine authenticated %s user for self-review check: %w", providerName, err)
	}
	if !sameGitHubLogin(currentLogin, authorLogin) {
		return event, nil
	}
	restriction := providerName + " does not allow self-approval"
	if isForgejoChangeRequest {
		restriction = "Forgejo does not allow authors to request changes on their own pull requests"
	}
	// This only adapts native transport. The validated outcome marker and inline
	// findings remain unchanged, including a blocking outcome on a COMMENT review.
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "looper: downgrading %s review to COMMENT for %s#%d because authenticated %s user %q authored the pull request and %s\n", event, repo, prNumber, providerName, strings.TrimSpace(currentLogin), restriction)
	return "COMMENT", nil
}

func sameGitHubLogin(a string, b string) bool {
	a = strings.TrimSpace(strings.TrimPrefix(a, "@"))
	b = strings.TrimSpace(strings.TrimPrefix(b, "@"))
	return a != "" && strings.EqualFold(a, b)
}

func validateReviewSubmitEvent(raw string) (string, error) {
	event := strings.ToUpper(strings.TrimSpace(raw))
	if event == "" {
		return "", fmt.Errorf("review submit requires --event COMMENT, APPROVE, or REQUEST_CHANGES")
	}
	if event != "COMMENT" && event != "APPROVE" && event != "REQUEST_CHANGES" {
		return "", fmt.Errorf("unsupported review event %q", event)
	}
	return event, nil
}

func validateReviewSubmitPolicy(policy config.ReviewerReviewEventsConfig) error {
	if policy.Clean != config.ReviewerReviewEventComment && policy.Clean != config.ReviewerReviewEventApprove {
		return fmt.Errorf("clean review event policy must be COMMENT or APPROVE")
	}
	if policy.Blocking != config.ReviewerReviewEventComment && policy.Blocking != config.ReviewerReviewEventRequestChanges {
		return fmt.Errorf("blocking review event policy must be COMMENT or REQUEST_CHANGES")
	}
	return nil
}

func effectiveReviewSubmitPolicy(base config.ReviewerReviewEventsConfig, cleanOverride string, blockingOverride string) (config.ReviewerReviewEventsConfig, error) {
	if err := validateReviewSubmitPolicy(base); err != nil {
		return config.ReviewerReviewEventsConfig{}, err
	}
	policy := base
	if value := strings.TrimSpace(cleanOverride); value != "" {
		policy.Clean = config.ReviewerReviewEvent(strings.ToUpper(value))
	}
	if value := strings.TrimSpace(blockingOverride); value != "" {
		policy.Blocking = config.ReviewerReviewEvent(strings.ToUpper(value))
	}
	if err := validateReviewSubmitPolicy(policy); err != nil {
		return config.ReviewerReviewEventsConfig{}, err
	}
	return policy, nil
}

func validateReviewSubmitEventAllowed(event string, policy config.ReviewerReviewEventsConfig) error {
	switch strings.ToUpper(strings.TrimSpace(event)) {
	case "APPROVE":
		if policy.Clean != config.ReviewerReviewEventApprove {
			return fmt.Errorf("review submit --event APPROVE requires roles.reviewer.behavior.reviewEvents.clean=APPROVE")
		}
	case "REQUEST_CHANGES":
		if policy.Blocking != config.ReviewerReviewEventRequestChanges {
			return fmt.Errorf("review submit --event REQUEST_CHANGES requires roles.reviewer.behavior.reviewEvents.blocking=REQUEST_CHANGES")
		}
	}
	return nil
}

var reviewSubmitMarkerRE = regexp.MustCompile(`<!--\s*looper:review\s+([^>]*)-->`)
var markdownHTMLCommentRE = regexp.MustCompile(`(?s)<!--.*?-->`)
var markdownReferenceDefinitionRE = regexp.MustCompile(`(?m)^\s{0,3}\[[^\]\n]+\]:[^\n]*(?:\n[ \t]+[^\n]*)*`)
var reviewSubmitSuppressedFindingRE = regexp.MustCompile(`(?i)\b(?:follow_up|needs_human)\b`)
var reviewSubmitFollowUpOnlyRE = regexp.MustCompile(`(?i)\bfollow_up\b`)

// reviewSubmitIsReviewFixPairActive reports whether the target PR operates as a
// review-fix pair (Fixer auto-discovery enabled for the matched project, or an
// active non-terminal Fixer loop exists for this PR in storage). When false
// (standalone reviewer mode), needs_human findings may be surfaced directly on
// the PR so human authors see them without stalling the loop.
func reviewSubmitIsReviewFixPairActive(ctx context.Context, cfg config.Config, repo string, prNumber int64, cwd string) (bool, error) {
	projectID := ""
	if resolved, ok := hostingidentity.FromContext(ctx); ok {
		projectID = strings.TrimSpace(resolved.ProjectID())
	}
	matched, err := reviewSubmitProjectForRepo(cfg, repo, cwd)
	if err != nil {
		return true, err
	}
	if matched != nil && projectID == "" {
		projectID = strings.TrimSpace(matched.ID)
	}
	roleCfg := reviewSubmitConfigWithMatchedProject(cfg, matched)
	if config.ProjectRoleAutoDiscoveryEnabled(roleCfg, projectID, "fixer") {
		return true, nil
	}
	dbPath := strings.TrimSpace(cfg.Storage.DBPath)
	if dbPath == "" {
		return false, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return true, fmt.Errorf("check review-fix pair state: %w", err)
	}
	db, err := storage.OpenSQLiteDB(ctx, dbPath)
	if err != nil {
		return true, fmt.Errorf("check review-fix pair state: %w", err)
	}
	defer func() { _ = db.Close() }()
	all, err := storage.NewRepositories(db).Loops.List(ctx)
	if err != nil {
		return true, fmt.Errorf("check review-fix pair state: %w", err)
	}
	return loops.HasActiveFixerLoopForPR(all, projectID, repo, prNumber), nil
}

func validateReviewSubmitBody(body string, comments []reviewSubmitComment, commitID string, event string, policy config.ReviewerReviewEventsConfig, authorLogin string) error {
	return validateReviewSubmitBodyWithOptions(body, comments, commitID, event, policy, authorLogin, false)
}

func validateReviewSubmitBodyWithOptions(body string, comments []reviewSubmitComment, commitID string, event string, policy config.ReviewerReviewEventsConfig, authorLogin string, allowNeedsHuman bool) error {
	matches := reviewSubmitMarkerRE.FindAllStringSubmatch(body, -1)
	if len(matches) != 1 {
		return fmt.Errorf("review body must contain exactly one well-formed looper review marker")
	}
	fields := parseReviewSubmitMarkerFields(matches[0][1])
	outcome := fields["outcome"]
	if fields["id"] == "" || fields["head"] == "" || !isValidReviewSubmitOutcome(outcome) {
		return fmt.Errorf("review body must contain exactly one well-formed looper review marker")
	}
	if !strings.EqualFold(fields["head"], strings.TrimSpace(commitID)) {
		return fmt.Errorf("review marker head=%s does not match --commit-id %s", fields["head"], strings.TrimSpace(commitID))
	}
	switch event {
	case "APPROVE":
		if outcome != "clean" {
			return fmt.Errorf("review marker outcome=%s does not match APPROVE event", outcome)
		}
		if len(comments) > 0 {
			return fmt.Errorf("APPROVE reviews require clean outcome without inline comments")
		}
		if err := validateCleanApproveBody(body, authorLogin); err != nil {
			return err
		}
	case "REQUEST_CHANGES":
		if outcome != "blocking" {
			return fmt.Errorf("review marker outcome=%s does not match REQUEST_CHANGES event", outcome)
		}
		// Body-only must not be the sole carrier of a blocking finding.
		if len(comments) == 0 {
			return fmt.Errorf("REQUEST_CHANGES requires at least one inline comment; body-only reviews may only be clean COMMENT/APPROVE")
		}
	case "COMMENT":
		if outcome == "clean" && policy.Clean == config.ReviewerReviewEventApprove {
			return fmt.Errorf("review marker outcome=clean requires APPROVE under effective policy")
		}
		if outcome == "blocking" && policy.Blocking == config.ReviewerReviewEventRequestChanges {
			return fmt.Errorf("review marker outcome=blocking requires REQUEST_CHANGES under effective policy")
		}
		// Clean COMMENT is body-only (same as APPROVE); inline comments imply actionable feedback.
		if outcome == "clean" && len(comments) > 0 {
			return fmt.Errorf("COMMENT reviews require clean outcome without inline comments")
		}
		// Actionable/blocking COMMENT with zero comments smuggles findings in body only.
		if outcome != "clean" && len(comments) == 0 {
			return fmt.Errorf("actionable COMMENT reviews require at least one inline comment; body-only reviews may only be clean COMMENT/APPROVE")
		}
	}
	return validateReviewSubmitBodyHasNoSuppressedFindingsWithOptions(body, allowNeedsHuman)
}

// validateReviewSubmitBodyHasNoSuppressedFindings fail-closes when visible
// review prose smuggles suppressed findings. In review-fix pair mode, both
// follow_up and needs_human are suppressed; in standalone reviewer mode (no
// active Fixer), only follow_up is suppressed so human judgment items can be
// surfaced directly on the PR.
func validateReviewSubmitBodyHasNoSuppressedFindings(body string) error {
	return validateReviewSubmitBodyHasNoSuppressedFindingsWithOptions(body, false)
}

func validateReviewSubmitBodyHasNoSuppressedFindingsWithOptions(body string, allowNeedsHuman bool) error {
	visible := cleanReviewHumanBody(body)
	if allowNeedsHuman {
		if reviewSubmitFollowUpOnlyRE.FindString(visible) == "" {
			return nil
		}
		return fmt.Errorf("review body must not include follow_up findings; only must_fix and needs_human may be published remotely in standalone reviewer mode")
	}
	if reviewSubmitSuppressedFindingRE.FindString(visible) == "" {
		return nil
	}
	return fmt.Errorf("review body must not include follow_up or needs_human findings; only must_fix may be published remotely")
}

// validateReviewSubmitCommentDispositions enforces the trusted finding contract on
// actionable inline comments. Clean body-only APPROVE/COMMENT needs no dispositions.
//
// Authority for publishing a finding as remote review feedback is repository
// instructions, PR intent, and spec 7.3 — not this gate. The gate fail-closes on
// the agent's own structured disposition/scope fields so a prompt-only subset
// cannot publish suppressed dispositions or omit the declaration; it does not
// infer disposition from GitHub or other infra state.
func validateReviewSubmitCommentDispositions(comments []reviewSubmitComment) error {
	return validateReviewSubmitCommentDispositionsWithOptions(comments, false)
}

func validateReviewSubmitCommentDispositionsWithOptions(comments []reviewSubmitComment, allowNeedsHuman bool) error {
	if len(comments) == 0 {
		return nil
	}
	for i, comment := range comments {
		disposition := strings.TrimSpace(comment.Disposition)
		scopeBasis := strings.TrimSpace(comment.ScopeBasis)
		if disposition == "" {
			if allowNeedsHuman {
				return fmt.Errorf("actionable review comment %d requires disposition=must_fix|needs_human", i)
			}
			return fmt.Errorf("actionable review comment %d requires disposition=must_fix", i)
		}
		switch disposition {
		case reviewFindingDispositionMustFix:
			// ok
		case reviewFindingDispositionNeedsHuman:
			if !allowNeedsHuman {
				return fmt.Errorf("actionable review comment %d rejects disposition=%s; only must_fix may be submitted as remote feedback", i, disposition)
			}
		case reviewFindingDispositionFollowUp:
			if allowNeedsHuman {
				return fmt.Errorf("actionable review comment %d rejects disposition=%s; only must_fix or needs_human may be submitted as remote feedback", i, disposition)
			}
			return fmt.Errorf("actionable review comment %d rejects disposition=%s; only must_fix may be submitted as remote feedback", i, disposition)
		default:
			if allowNeedsHuman {
				return fmt.Errorf("actionable review comment %d has invalid disposition %q (want must_fix or needs_human)", i, disposition)
			}
			return fmt.Errorf("actionable review comment %d has invalid disposition %q (want must_fix)", i, disposition)
		}
		if scopeBasis != "" {
			switch scopeBasis {
			case reviewFindingScopeStatedIntent, reviewFindingScopeIntroducedRegression, reviewFindingScopeRequiredInvariant, reviewFindingScopeIndependentImprovement, reviewFindingScopeAmbiguousIntent:
				// ok
			default:
				return fmt.Errorf("actionable review comment %d has invalid scopeBasis %q", i, scopeBasis)
			}
		}
	}
	return nil
}

func validateCleanApproveBody(body string, authorLogin string) error {
	visible := cleanReviewHumanBody(body)
	mention := authorMention(authorLogin)
	if mention == "" {
		return fmt.Errorf("APPROVE clean review body requires the PR author login for @mention validation")
	}
	fields := strings.Fields(visible)
	if len(fields) == 0 || !strings.EqualFold(fields[0], mention) {
		return fmt.Errorf("APPROVE clean review body must start with an @mention of the PR author")
	}
	if len(fields) < 12 {
		return fmt.Errorf("APPROVE clean review body must include a short human summary and friendly acknowledgement, not only markers or disclosure")
	}
	return nil
}

func cleanReviewHumanBody(body string) string {
	cleaned := reviewSubmitMarkerRE.ReplaceAllString(body, "")
	cleaned = disclosure.StripMarkdownStamp(cleaned)
	cleaned = markdownHTMLCommentRE.ReplaceAllString(cleaned, "")
	cleaned = markdownReferenceDefinitionRE.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

func authorMention(login string) string {
	login = strings.TrimSpace(strings.TrimPrefix(login, "@"))
	if login == "" {
		return ""
	}
	return "@" + login
}

func isValidReviewSubmitOutcome(outcome string) bool {
	switch outcome {
	case "clean", "non_blocking", "blocking", "actionable":
		return true
	default:
		return false
	}
}

func parseReviewSubmitMarkerFields(segment string) map[string]string {
	fields := map[string]string{}
	for _, field := range strings.Fields(segment) {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		fields[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	return fields
}

func validateExpectedHeadCommit(expected string, actual string) error {
	expected = strings.TrimSpace(expected)
	actual = strings.TrimSpace(actual)
	if expected == "" {
		return fmt.Errorf("review submit requires --commit-id expected PR head SHA")
	}
	if actual == "" {
		return fmt.Errorf("validate expected PR head commit: PR head SHA is empty")
	}
	if !strings.EqualFold(expected, actual) {
		return fmt.Errorf("review submit expected head commit %s but PR head is %s; refresh the review before submitting", expected, actual)
	}
	return nil
}

func (r *commandRuntime) validateReviewerReviewSubmitHold(cmd *cobra.Command, cfg config.Config, repo string, prNumber int64, manual bool, runID string, labels []string) error {
	if !domain.IsAutoLaneHeld(domain.LoopTypeReviewer, labels) {
		return nil
	}
	if manual {
		db, err := storage.OpenSQLiteDB(cmd.Context(), cfg.Storage.DBPath)
		if err != nil {
			return fmt.Errorf("validate held manual reviewer run: %w", err)
		}
		defer func() { _ = db.Close() }()
		trusted, err := trustedManualReviewerRun(cmd.Context(), storage.NewRepositories(db), repo, prNumber, runID)
		if err != nil {
			return err
		}
		if trusted {
			return nil
		}
	}
	return fmt.Errorf("reviewer review submit blocked because %s#%d is currently held", repo, prNumber)
}

func (r *commandRuntime) validateLatestReviewerReviewSubmitHold(cmd *cobra.Command, gh reviewSubmitPullRequestViewer, cfg config.Config, repo string, prNumber int64, manual bool, runID string, cwd string) ([]string, error) {
	detail, err := gh.ViewPullRequest(cmd.Context(), githubinfra.ViewPullRequestInput{Repo: repo, PRNumber: prNumber, CWD: cwd})
	if err != nil {
		return nil, fmt.Errorf("refresh pull request hold labels before review submit: %w", err)
	}
	if err := r.validateReviewerReviewSubmitHold(cmd, cfg, repo, prNumber, manual, runID, detail.Labels); err != nil {
		return nil, err
	}
	// Return the refreshed labels so Forgejo publish authority does not reuse
	// the first PR snapshot (which can still list a trigger label removed mid-run).
	return detail.Labels, nil
}

func reviewSubmitGitPath(cfg config.Config) string {
	if cfg.Tools.GitPath != nil && strings.TrimSpace(*cfg.Tools.GitPath) != "" {
		return strings.TrimSpace(*cfg.Tools.GitPath)
	}
	return "git"
}

func reviewSubmitCommentPaths(comments []reviewSubmitComment) []string {
	paths := make([]string, 0, len(comments))
	for _, comment := range comments {
		paths = append(paths, comment.Path)
	}
	return paths
}

// validateReviewSubmitHeadCommit enforces head-commit freshness. Exact head
// match is always required for APPROVE and body-only (clean) reviews. For
// actionable inline reviews (COMMENT/REQUEST_CHANGES with non-empty comments),
// an additive ancestor head is permitted only when the PR is still OPEN and
// mergeable and git proves oldHead..liveHead touched zero commented paths.
func validateReviewSubmitHeadCommit(ctx context.Context, gitPath, cwd, expected string, detail githubinfra.PullRequestDetail, event string, comments []reviewSubmitComment) error {
	err := validateExpectedHeadCommit(expected, detail.HeadSHA)
	if err == nil {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(event), "APPROVE") || len(comments) == 0 {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(detail.State), "OPEN") {
		return err
	}
	if detail.HasConflicts {
		return err
	}
	disjoint, gitErr := githubinfra.HeadAdvanceDisjointFromPaths(ctx, gitPath, cwd, expected, detail.HeadSHA, detail.HeadRefName, reviewSubmitCommentPaths(comments))
	if gitErr != nil || !disjoint {
		return err
	}
	return nil
}

// validateLatestReviewerReviewSubmitPublication re-reads the PR before mutation
// and fails closed on head/base drift plus hold labels. Refreshed labels are
// returned so Forgejo publish authority uses the latest snapshot.
func (r *commandRuntime) validateLatestReviewerReviewSubmitPublication(cmd *cobra.Command, gh reviewSubmitPullRequestViewer, cfg config.Config, repo string, prNumber int64, commitID string, expectedBaseSHA string, manual bool, runID string, cwd string) ([]string, error) {
	return r.validateLatestReviewerReviewSubmitPublicationWithOptions(cmd, gh, cfg, repo, prNumber, commitID, expectedBaseSHA, "", "", nil, manual, runID, cwd)
}

func (r *commandRuntime) validateLatestReviewerReviewSubmitPublicationWithBaseRef(cmd *cobra.Command, gh reviewSubmitPullRequestViewer, cfg config.Config, repo string, prNumber int64, commitID string, expectedBaseSHA string, expectedBaseRefName string, manual bool, runID string, cwd string) ([]string, error) {
	return r.validateLatestReviewerReviewSubmitPublicationWithOptions(cmd, gh, cfg, repo, prNumber, commitID, expectedBaseSHA, expectedBaseRefName, "", nil, manual, runID, cwd)
}

func (r *commandRuntime) validateLatestReviewerReviewSubmitPublicationWithComments(cmd *cobra.Command, gh reviewSubmitPullRequestViewer, cfg config.Config, repo string, prNumber int64, commitID string, expectedBaseSHA string, event string, comments []reviewSubmitComment, manual bool, runID string, cwd string) ([]string, error) {
	return r.validateLatestReviewerReviewSubmitPublicationWithOptions(cmd, gh, cfg, repo, prNumber, commitID, expectedBaseSHA, "", event, comments, manual, runID, cwd)
}

// validateReviewSubmitPullRequestOpen enforces that the target PR is still OPEN
// before submitting a review for both GitHub and Forgejo.
func validateReviewSubmitPullRequestOpen(repo string, prNumber int64, detail githubinfra.PullRequestDetail) error {
	state := strings.TrimSpace(detail.State)
	if !strings.EqualFold(state, "OPEN") {
		if state == "" {
			return fmt.Errorf("refusing to submit review for %s#%d: pull request state is unknown (must be OPEN)", repo, prNumber)
		}
		return fmt.Errorf("refusing to submit review for %s#%d: pull request is %s (must be OPEN)", repo, prNumber, state)
	}
	return nil
}

func (r *commandRuntime) validateLatestReviewerReviewSubmitPublicationWithOptions(cmd *cobra.Command, gh reviewSubmitPullRequestViewer, cfg config.Config, repo string, prNumber int64, commitID string, expectedBaseSHA string, expectedBaseRefName string, event string, comments []reviewSubmitComment, manual bool, runID string, cwd string) ([]string, error) {
	detail, err := gh.ViewPullRequest(cmd.Context(), githubinfra.ViewPullRequestInput{Repo: repo, PRNumber: prNumber, CWD: cwd})
	if err != nil {
		return nil, fmt.Errorf("refresh pull request before review publish: %w", err)
	}
	if err := validateReviewSubmitPullRequestOpen(repo, prNumber, detail); err != nil {
		return nil, err
	}
	gitPath := reviewSubmitGitPath(cfg)
	if err := validateReviewSubmitHeadCommit(cmd.Context(), gitPath, cwd, commitID, detail, event, comments); err != nil {
		return nil, err
	}
	expectedBaseRefName = strings.TrimSpace(expectedBaseRefName)
	liveBaseRefName := strings.TrimSpace(detail.BaseRefName)
	if expectedBaseRefName != "" && liveBaseRefName != "" && expectedBaseRefName != liveBaseRefName {
		return nil, fmt.Errorf("PR base branch changed before publish: expected %s, got %s", expectedBaseRefName, liveBaseRefName)
	}
	if err := validateExpectedBaseCommit(expectedBaseSHA, detail.BaseSHA); err != nil {
		if detail.HasConflicts || (expectedBaseRefName != "" && liveBaseRefName == "") {
			return nil, err
		}
		preserved, mbErr := githubinfra.BaseAdvancePreservesMergeBase(cmd.Context(), gitPath, cwd, expectedBaseSHA, detail.BaseSHA, detail.HeadSHA, liveBaseRefName)
		if mbErr != nil || !preserved {
			return nil, err
		}
	}
	_, bot := hostingidentity.FromContext(cmd.Context())
	if cfg.Roles.Reviewer.Nono != nil && !bot && runID != "" {
		db, err := storage.OpenSQLiteDB(cmd.Context(), cfg.Storage.DBPath)
		if err != nil {
			return nil, err
		}
		defer db.Close()
		run, err := storage.NewRepositories(db).Runs.GetByID(cmd.Context(), runID)
		if err != nil {
			return nil, err
		}
		if run == nil || run.CheckpointJSON == nil {
			return nil, fmt.Errorf("sandbox review %s has no saved PR context", runID)
		}
		if err := validateSandboxReviewTargetWithComments(cmd.Context(), gitPath, cwd, *run.CheckpointJSON, detail, event, comments); err != nil {
			return nil, err
		}
	}
	if err := r.validateReviewerReviewSubmitHold(cmd, cfg, repo, prNumber, manual, runID, detail.Labels); err != nil {
		return nil, err
	}
	return detail.Labels, nil
}

// The personal-account sandbox cannot query GitHub to repeat this check itself.
func validateSandboxReviewTarget(checkpoint string, live githubinfra.PullRequestDetail) error {
	return validateSandboxReviewTargetWithComments(context.Background(), "", "", checkpoint, live, "", nil)
}

func validateSandboxReviewTargetWithGit(ctx context.Context, gitPath, cwd, checkpoint string, live githubinfra.PullRequestDetail) error {
	return validateSandboxReviewTargetWithComments(ctx, gitPath, cwd, checkpoint, live, "", nil)
}

func validateSandboxReviewTargetWithComments(ctx context.Context, gitPath, cwd, checkpoint string, live githubinfra.PullRequestDetail, event string, comments []reviewSubmitComment) error {
	var seed struct {
		Detail *struct {
			BaseRefName string
			IsDraft     bool
		}
		Snapshot *struct{ HeadSHA, BaseSHA string }
	}
	if err := json.Unmarshal([]byte(checkpoint), &seed); err != nil {
		return err
	}
	if seed.Snapshot == nil || seed.Detail == nil || seed.Snapshot.BaseSHA == "" || seed.Detail.BaseRefName == "" {
		return fmt.Errorf("sandbox review PR context is incomplete")
	}
	if err := validateReviewSubmitHeadCommit(ctx, gitPath, cwd, seed.Snapshot.HeadSHA, live, event, comments); err != nil {
		return err
	}
	if !strings.EqualFold(live.State, "OPEN") || live.IsDraft != seed.Detail.IsDraft || live.BaseRefName != seed.Detail.BaseRefName {
		return fmt.Errorf("PR state, draft status or base changed since the sandbox review started")
	}
	if live.BaseSHA != seed.Snapshot.BaseSHA {
		if live.HasConflicts {
			return fmt.Errorf("PR state, draft status or base changed since the sandbox review started")
		}
		preserved, err := githubinfra.BaseAdvancePreservesMergeBase(ctx, gitPath, cwd, seed.Snapshot.BaseSHA, live.BaseSHA, live.HeadSHA, live.BaseRefName)
		if err != nil || !preserved {
			return fmt.Errorf("PR state, draft status or base changed since the sandbox review started")
		}
	}
	return nil
}

func validateExpectedBaseCommit(expected string, actual string) error {
	expected = strings.TrimSpace(expected)
	actual = strings.TrimSpace(actual)
	if expected == "" || actual == "" {
		// Some fixtures omit base; only enforce when both sides are known.
		return nil
	}
	if !strings.EqualFold(expected, actual) {
		return fmt.Errorf("review submit expected base commit %s but PR base is %s; refresh the review before submitting", expected, actual)
	}
	return nil
}

func trustedManualReviewerRun(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64, runID string) (bool, error) {
	loop, err := trustedCurrentReviewerLoopForRun(ctx, repos, repo, prNumber, runID)
	if err != nil {
		return false, err
	}
	if loop == nil {
		return false, nil
	}
	manualValue, _ := parseReviewSubmitJSONObject(loop.MetadataJSON)["manual"].(bool)
	return manualValue, nil
}

// trustedFollowUpNewHeadReviewerRun reports whether --reviewer-run-id is the
// current running reviewer run for an enabled follow-up loop whose last
// published head differs from the head being submitted.
func trustedFollowUpNewHeadReviewerRun(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64, runID string, resolve func(storage.LoopRecord) (bool, error)) (bool, error) {
	loop, err := trustedCurrentReviewerLoopForRun(ctx, repos, repo, prNumber, runID)
	if err != nil {
		return false, err
	}
	if loop == nil {
		return false, nil
	}
	return resolve(*loop)
}

// trustedCurrentFollowUpNewHeadReviewerBypass honors the runner's
// follow_up_new_head requireReviewRequest bypass when agents submit without
// --reviewer-run-id. Authority is the current running reviewer loop for the PR.
func trustedCurrentFollowUpNewHeadReviewerBypass(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64, resolve func(storage.LoopRecord) (bool, error)) (bool, error) {
	if repos == nil || repos.Runs == nil || repos.Loops == nil {
		return false, fmt.Errorf("validate follow-up review request bypass: storage is not configured")
	}
	currentRun, err := currentRunningReviewerRun(ctx, repos, repo, prNumber)
	if err != nil {
		return false, err
	}
	if currentRun == nil {
		return false, nil
	}
	loop, err := repos.Loops.GetByID(ctx, currentRun.LoopID)
	if err != nil {
		return false, fmt.Errorf("validate follow-up review request bypass: %w", err)
	}
	if loop == nil || loop.Type != string(domain.LoopTypeReviewer) || loop.Status != string(domain.LoopStatusRunning) {
		return false, nil
	}
	loopRepo := ""
	if loop.Repo != nil {
		loopRepo = *loop.Repo
	}
	if !strings.EqualFold(strings.TrimSpace(loopRepo), strings.TrimSpace(repo)) || loop.PRNumber == nil || *loop.PRNumber != prNumber {
		return false, nil
	}
	return resolve(*loop)
}

// trustedCurrentReviewerLoopForRun returns the loop for runID only when that
// run is the current running reviewer run for the given repo/PR.
func trustedCurrentReviewerLoopForRun(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64, runID string) (*storage.LoopRecord, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, nil
	}
	if repos == nil || repos.Runs == nil || repos.Loops == nil {
		return nil, fmt.Errorf("validate held manual reviewer run: storage is not configured")
	}
	run, err := repos.Runs.GetByID(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("validate held manual reviewer run: %w", err)
	}
	if run == nil {
		return nil, nil
	}
	if run.Status != string(domain.RunStatusRunning) {
		return nil, nil
	}
	loop, err := repos.Loops.GetByID(ctx, run.LoopID)
	if err != nil {
		return nil, fmt.Errorf("validate held manual reviewer loop: %w", err)
	}
	loopRepo := ""
	if loop != nil && loop.Repo != nil {
		loopRepo = *loop.Repo
	}
	if loop == nil || loop.Type != string(domain.LoopTypeReviewer) || !strings.EqualFold(strings.TrimSpace(loopRepo), strings.TrimSpace(repo)) || loop.PRNumber == nil || *loop.PRNumber != prNumber {
		return nil, nil
	}
	if loop.Status != string(domain.LoopStatusRunning) {
		return nil, nil
	}
	currentRun, err := currentRunningReviewerRun(ctx, repos, repo, prNumber)
	if err != nil {
		return nil, err
	}
	if currentRun == nil || currentRun.ID != run.ID {
		return nil, nil
	}
	return loop, nil
}

func reviewSubmitFollowUpHasNewHead(metadataJSON *string, headSHA string) bool {
	return reviewengagement.HasNewHead(metadataJSON, headSHA)
}

// Recovery never trusts submitted argv or payload markers. The caller has
// already bound this lookup to the current running reviewer loop in storage.
func recoverReviewSubmitEngagement(ctx context.Context, gateway reviewSubmitGateway, cfg config.Config, loop storage.LoopRecord, repo string, prNumber int64, headSHA, cwd string) (string, error) {
	return recoverReviewSubmitEngagementWithComments(ctx, gateway, cfg, loop, repo, prNumber, headSHA, cwd, "", nil)
}

func recoverReviewSubmitEngagementWithComments(ctx context.Context, gateway reviewSubmitGateway, cfg config.Config, loop storage.LoopRecord, repo string, prNumber int64, headSHA, cwd, event string, comments []reviewSubmitComment) (string, error) {
	login, err := gateway.GetCurrentUserLogin(ctx, cwd)
	if err != nil {
		return "", err
	}
	var detail githubinfra.PullRequestDetail
	switch gh := gateway.(type) {
	case *githubinfra.Gateway:
		detail, err = gh.ViewPullRequestForReviewer(ctx, githubinfra.ViewPullRequestInput{Repo: repo, PRNumber: prNumber, CWD: cwd})
	case forgejoReviewSubmitGateway:
		detail, err = gh.ViewPullRequest(ctx, githubinfra.ViewPullRequestInput{Repo: repo, PRNumber: prNumber, CWD: cwd})
		if err == nil {
			var reviews []forge.PullRequestReview
			reviews, err = gh.client.ListPullRequestReviews(ctx, prNumber)
			for _, review := range reviews {
				detail.Reviews = append(detail.Reviews, map[string]any{"user": map[string]any{"login": review.User.Login}, "state": review.State, "body": review.Body, "commit_id": review.CommitID})
			}
		}
	default:
		return "", fmt.Errorf("review engagement recovery requires a provider review loader")
	}
	if err != nil {
		return "", err
	}
	if err := validateReviewSubmitHeadCommit(ctx, reviewSubmitGitPath(cfg), cwd, headSHA, detail, event, comments); err != nil {
		return "", err
	}
	matched, err := reviewSubmitProjectForRepo(cfg, repo, cwd)
	if err != nil {
		return "", err
	}
	policyCfg := reviewSubmitConfigWithMatchedProject(cfg, matched)
	policy := reviewengagement.Policy(loop.MetadataJSON, config.ProjectRoleConfigs(policyCfg, loop.ProjectID).Reviewer.Behavior.ReviewEvents)
	selfAuthored := sameGitHubLogin(login, detail.Author)
	_, isForgejo := gateway.(forgejoReviewSubmitGateway)
	return githubinfra.ReviewEngagementHead(detail.Reviews, loop.ID, headSHA, login, reviewengagement.AllowedEvents(policy), selfAuthored, selfAuthored && isForgejo), nil
}

func currentRunningReviewerRun(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64) (*storage.RunRecord, error) {
	loops, err := repos.Loops.ListByStatuses(ctx, []string{string(domain.LoopStatusRunning)})
	if err != nil {
		return nil, fmt.Errorf("validate held manual reviewer loops: %w", err)
	}
	loopIDs := make([]string, 0, len(loops))
	for _, loop := range loops {
		loopRepo := ""
		if loop.Repo != nil {
			loopRepo = *loop.Repo
		}
		if loop.Type == string(domain.LoopTypeReviewer) && strings.EqualFold(strings.TrimSpace(loopRepo), strings.TrimSpace(repo)) && loop.PRNumber != nil && *loop.PRNumber == prNumber {
			loopIDs = append(loopIDs, loop.ID)
		}
	}
	if len(loopIDs) == 0 {
		return nil, nil
	}
	runs, err := repos.Runs.ListLatestByLoopIDs(ctx, loopIDs)
	if err != nil {
		return nil, fmt.Errorf("validate held manual reviewer runs: %w", err)
	}
	var current *storage.RunRecord
	for i := range runs {
		if runs[i].Status != string(domain.RunStatusRunning) {
			continue
		}
		if current == nil || reviewerRunNewer(runs[i], *current) {
			run := runs[i]
			current = &run
		}
	}
	return current, nil
}

func reviewerRunNewer(candidate, current storage.RunRecord) bool {
	if candidate.StartedAt != current.StartedAt {
		return candidate.StartedAt > current.StartedAt
	}
	if candidate.CreatedAt != current.CreatedAt {
		return candidate.CreatedAt > current.CreatedAt
	}
	return candidate.ID > current.ID
}

func parseReviewSubmitJSONObject(value *string) map[string]any {
	if value == nil || strings.TrimSpace(*value) == "" {
		return map[string]any{}
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(*value), &parsed); err != nil || parsed == nil {
		return map[string]any{}
	}
	return parsed
}

func submitReviewWithAnchors(cmd *cobra.Command, r *commandRuntime, cfg config.Config, gh reviewSubmitGateway, repo string, prNumber int64, event string, payload reviewSubmitPayload, commitID string, cwd string, disclosureCfg config.DisclosureConfig, anchors *diffanchor.Index) error {
	comments := make([]githubinfra.ReviewComment, 0, len(payload.Comments))
	for _, comment := range payload.Comments {
		// Strip Looper-only disposition/scope fields before the provider Adapter.
		comments = append(comments, githubinfra.ReviewComment{Body: comment.Body, Path: comment.Path, Line: comment.Line, Side: comment.Side, StartLine: comment.StartLine, StartSide: comment.StartSide})
	}
	if err := r.refuseReviewSubmitIfBudgetExhausted(cmd, cfg, repo, prNumber); err != nil {
		return err
	}
	if err := gh.SubmitReview(cmd.Context(), githubinfra.SubmitReviewInput{Repo: repo, PRNumber: prNumber, Event: event, Body: payload.Body, CommitID: commitID, Comments: comments, Anchors: anchors, Disclosure: disclosureCfg, CWD: cwd}); err != nil {
		return wrapReviewSubmitError(cmd, repo, prNumber, event, commitID, payload, "submit validated PR review", err)
	}
	return writeJSON(cmd.OutOrStdout(), map[string]any{"submitted": true})
}

// refuseReviewSubmitIfBudgetExhausted refuses agent-native review publish when the
// authoritative submitting reviewer loop is already at/over the live
// maxPublishesPerPR cap or is on a review-fix budget hold. One-shot manual is
// exempt via ParticipatesInReviewFixBudget. Does not park — daemon owns park.
//
// Authority is the submitting loop only (--reviewer-run-id / active submit
// run, including a budget-paused loop whose run is still running). Other lanes
// and terminal/historical loops are ignored. When no submitting loop can be
// resolved, skip (same optional-authority posture as a missing DB).
//
// Storage probe matches trustedReviewRequestSubmitBypass: only open an already-
// materialized DB; if DB is absent, skip (optional authority lookup).
func (r *commandRuntime) refuseReviewSubmitIfBudgetExhausted(cmd *cobra.Command, cfg config.Config, repo string, prNumber int64) error {
	dbPath := strings.TrimSpace(cfg.Storage.DBPath)
	if dbPath == "" {
		return nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("check review-fix publish budget: %w", err)
	}
	db, err := storage.OpenSQLiteDB(cmd.Context(), dbPath)
	if err != nil {
		return fmt.Errorf("check review-fix publish budget: %w", err)
	}
	defer func() { _ = db.Close() }()
	runID := strings.TrimSpace(getStringFlag(cmd, "reviewer-run-id"))
	return refuseReviewSubmitBudgetAgainstRepos(cmd.Context(), storage.NewRepositories(db), cfg, repo, prNumber, runID)
}

// refuseReviewSubmitBudgetAgainstRepos is the DB-present budget gate used by
// refuseReviewSubmitIfBudgetExhausted and unit tests. runID is the optional
// --reviewer-run-id binding for the submitting loop.
func refuseReviewSubmitBudgetAgainstRepos(ctx context.Context, repos *storage.Repositories, cfg config.Config, repo string, prNumber int64, runID string) error {
	if repos == nil || repos.Loops == nil {
		return nil
	}
	loop, err := submittingReviewerLoopForBudgetGate(ctx, repos, repo, prNumber, runID)
	if err != nil {
		return err
	}
	if loop == nil {
		// No authoritative submitting loop — optional authority, same as missing DB.
		return nil
	}
	if !loops.ParticipatesInReviewFixBudget(*loop) {
		// One-shot manual (and any non-participating lane) is exempt.
		return nil
	}
	if loops.IsReviewFixPairHold(*loop) {
		if loops.IsReviewScopeHumanHold(*loop) && !loops.IsReviewFixBudgetHold(*loop) {
			return fmt.Errorf("review submit refused: review scope requires human judgment for %s#%d; unpause or stop the loop before publishing", repo, prNumber)
		}
		return fmt.Errorf("review submit refused: review-fix budget is held for %s#%d; unpause or stop the loop before publishing", repo, prNumber)
	}
	cap := config.ProjectRoleConfigs(cfg, loop.ProjectID).Reviewer.Behavior.Loop.MaxPublishesPerPR
	count := loops.ReviewerPublishCount(loop.MetadataJSON)
	if loops.BudgetExhausted(count, cap) {
		return fmt.Errorf("review submit refused: review-fix publish budget exhausted for %s#%d (%d/%d); unpause or stop the loop before publishing", repo, prNumber, count, cap)
	}
	return nil
}

// submittingReviewerLoopForBudgetGate resolves only the submitting reviewer loop.
// Prefer --reviewer-run-id via the active run even when sibling parking has
// paused the loop; otherwise the single running reviewer run for the PR,
// including budget-paused and awaiting-human loops. Multiple running reviewer
// runs without a run ID are fail-closed so a held lane cannot be masked.
func submittingReviewerLoopForBudgetGate(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64, runID string) (*storage.LoopRecord, error) {
	runID = strings.TrimSpace(runID)
	if runID != "" {
		loop, err := reviewerLoopForActiveSubmitRun(ctx, repos, repo, prNumber, runID)
		if err != nil {
			return nil, fmt.Errorf("check review-fix publish budget: %w", err)
		}
		return loop, nil
	}
	if repos.Runs == nil {
		return nil, nil
	}
	currentRun, err := currentSubmittingReviewerRunForBudgetGate(ctx, repos, repo, prNumber)
	if err != nil {
		return nil, fmt.Errorf("check review-fix publish budget: %w", err)
	}
	if currentRun == nil {
		return nil, nil
	}
	return reviewerLoopForBudgetGate(ctx, repos, currentRun.LoopID, repo, prNumber)
}

// reviewerLoopForActiveSubmitRun returns the reviewer loop for a still-running
// submit run even when budget parking has paused the loop. Unlike
// trustedCurrentReviewerLoopForRun, it does not require loop status running.
func reviewerLoopForActiveSubmitRun(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64, runID string) (*storage.LoopRecord, error) {
	if repos == nil || repos.Runs == nil || repos.Loops == nil {
		return nil, fmt.Errorf("storage is not configured")
	}
	run, err := repos.Runs.GetByID(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run == nil || run.Status != string(domain.RunStatusRunning) {
		return nil, nil
	}
	return reviewerLoopForBudgetGate(ctx, repos, run.LoopID, repo, prNumber)
}

// currentSubmittingReviewerRunForBudgetGate finds the single running reviewer
// run for the PR even when sibling parking has moved the loop off running.
// Two independently budgeted lanes can both have running runs; recency is not
// authority, so more than one candidate is an error.
func currentSubmittingReviewerRunForBudgetGate(ctx context.Context, repos *storage.Repositories, repo string, prNumber int64) (*storage.RunRecord, error) {
	loops, err := repos.Loops.ListByStatuses(ctx, []string{
		string(domain.LoopStatusRunning),
		string(domain.LoopStatusPaused),
		string(domain.LoopStatusAwaitingHuman),
	})
	if err != nil {
		return nil, err
	}
	loopIDs := make([]string, 0, len(loops))
	for _, loop := range loops {
		if !reviewerLoopMatchesPR(loop, repo, prNumber) {
			continue
		}
		loopIDs = append(loopIDs, loop.ID)
	}
	if len(loopIDs) == 0 {
		return nil, nil
	}
	runs, err := repos.Runs.ListLatestByLoopIDs(ctx, loopIDs)
	if err != nil {
		return nil, err
	}
	var current *storage.RunRecord
	for i := range runs {
		if runs[i].Status != string(domain.RunStatusRunning) {
			continue
		}
		if current != nil {
			return nil, fmt.Errorf("multiple running reviewer runs for %s#%d; pass --reviewer-run-id", repo, prNumber)
		}
		run := runs[i]
		current = &run
	}
	return current, nil
}

func reviewerLoopForBudgetGate(ctx context.Context, repos *storage.Repositories, loopID, repo string, prNumber int64) (*storage.LoopRecord, error) {
	loop, err := repos.Loops.GetByID(ctx, loopID)
	if err != nil {
		return nil, err
	}
	if loop == nil || !reviewerLoopMatchesPR(*loop, repo, prNumber) {
		return nil, nil
	}
	return loop, nil
}

func reviewerLoopMatchesPR(loop storage.LoopRecord, repo string, prNumber int64) bool {
	if loop.Type != string(domain.LoopTypeReviewer) {
		return false
	}
	loopRepo := ""
	if loop.Repo != nil {
		loopRepo = *loop.Repo
	}
	return strings.EqualFold(strings.TrimSpace(loopRepo), strings.TrimSpace(repo)) && loop.PRNumber != nil && *loop.PRNumber == prNumber
}

func writeReviewSubmitDiagnostic(w io.Writer, event string, fields reviewSubmitDiagnosticFields) {
	entry := map[string]any{
		"repo":         fields.Repo,
		"pr_number":    fields.PRNumber,
		"event":        event,
		"review_event": fields.Event,
		"commit_id":    strings.TrimSpace(fields.CommitID),
		"method":       "POST",
		"endpoint":     fmt.Sprintf("repos/%s/pulls/%d/reviews", fields.Repo, fields.PRNumber),
		"payload": map[string]any{
			"body_marker": reviewSubmitPayloadBodyMarker(fields.Payload.Body),
			"comments":    reviewSubmitPayloadComments(fields.Payload.Comments, fields.RedactPaths),
		},
	}
	if strings.TrimSpace(fields.Error) != "" {
		entry["error"] = strings.TrimSpace(fields.Error)
	}
	for key, value := range fields.Extra {
		entry[key] = value
	}
	writeReviewSubmitDiagnosticEntry(w, event, entry)
}

func writeReviewSubmitDiagnosticEntry(w io.Writer, event string, fields map[string]any) {
	if w == nil {
		return
	}
	entry := map[string]any{"event": event}
	for key, value := range fields {
		entry[key] = value
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return
	}
	_, _ = io.Copy(w, bytes.NewReader(append(encoded, '\n')))
}

func reviewSubmitPayloadBodyMarker(body string) map[string]any {
	matches := reviewSubmitMarkerRE.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return map[string]any{}
	}
	fields := parseReviewSubmitMarkerFields(matches[0][1])
	return map[string]any{"id": fields["id"], "head": fields["head"], "outcome": fields["outcome"]}
}

func reviewSubmitPayloadComments(comments []reviewSubmitComment, redactPaths bool) []map[string]any {
	summary := make([]map[string]any, 0, len(comments))
	for idx, comment := range comments {
		entry := map[string]any{"index": idx}
		if comment.Path != "" {
			if redactPaths {
				entry["path_present"] = true
			} else {
				entry["path"] = comment.Path
			}
		}
		if comment.Line > 0 {
			entry["line"] = comment.Line
		}
		if comment.Side != "" {
			entry["side"] = strings.ToUpper(strings.TrimSpace(comment.Side))
		}
		if comment.StartLine > 0 {
			entry["start_line"] = comment.StartLine
		}
		if comment.StartSide != "" {
			entry["start_side"] = strings.ToUpper(strings.TrimSpace(comment.StartSide))
		}
		summary = append(summary, entry)
	}
	return summary
}
