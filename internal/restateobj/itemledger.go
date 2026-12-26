package restateobj

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	restate "github.com/restatedev/sdk-go"
	"github.com/restatedev/sdk-go/server"

	ghclient "restate-looper/internal/github"
)

const itemLedgerStateKey = "state"

// BuildEntityKey formats the canonical Virtual Object key for a GitHub PR.
func BuildEntityKey(owner, repo string, prNum int) string {
	return fmt.Sprintf("github:%s/%s:pr#%d", owner, repo, prNum)
}

// PRObserver fetches read-only PR metadata and diff (implemented by *github.Client).
type PRObserver interface {
	FetchPRMetadata(ctx context.Context, owner, repo string, prNum int) (*ghclient.PRMetadata, error)
	FetchPRDiff(ctx context.Context, owner, repo string, prNum int) (string, error)
}

// WorktreePreparer materializes a read-only detached git worktree (implemented by *github.MirrorManager).
type WorktreePreparer interface {
	PreparePRWorktree(ctx context.Context, owner, repo string, prNum int, expectedSHA string) (*ghclient.MaterializedWorktree, error)
}

// ReviewInput carries read-only PR context into an injected ReviewFn.
type ReviewInput struct {
	EntityKey    string               `json:"entityKey"`
	Owner        string               `json:"owner"`
	Repo         string               `json:"repo"`
	PRNumber     int                  `json:"prNumber"`
	HeadSHA      string               `json:"headSha"`
	BaseRef      string               `json:"baseRef"`
	Title        string               `json:"title"`
	Body         string               `json:"body"`
	Author       string               `json:"author"`
	PolicyHash   string               `json:"policyHash"`
	WorktreePath string               `json:"worktreePath"`
	ChangedFiles []string             `json:"changedFiles"`
	Diff         string               `json:"diff"`
	Instructions string               `json:"instructions,omitempty"`
	Previous     *ReviewSummary       `json:"previous,omitempty"` // this PR's last review
	PreviousSHA  string               `json:"previousSha,omitempty"`
	Metadata     *ghclient.PRMetadata `json:"metadata,omitempty"`
}

// ReviewFinding is a single structured review finding.
type ReviewFinding struct {
	Severity   string `json:"severity"`
	Blocking   bool   `json:"blocking"`
	File       string `json:"file,omitempty"`
	Line       int    `json:"line,omitempty"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Suggestion string `json:"suggestion,omitempty"`
}

// ReviewSummary is the structured review result stored in Restate durable state
// and written to the local shadow artifact.
type ReviewSummary struct {
	Verdict          string          `json:"verdict"`
	Summary          string          `json:"summary"`
	Enough           bool            `json:"enough"`
	EnoughWhy        string          `json:"enoughWhy,omitempty"`
	Decider          string          `json:"decider,omitempty"` // who should decide the merge: looper or human
	DeciderWhy       string          `json:"deciderWhy,omitempty"`
	Findings         []ReviewFinding `json:"findings"`
	Executor         string          `json:"executor"`
	Model            string          `json:"model,omitempty"`
	InputTokens      int64           `json:"inputTokens"`
	OutputTokens     int64           `json:"outputTokens"`
	CostMicros       int64           `json:"costMicros"`
	BlockedApprovals int             `json:"blockedApprovals,omitempty"`
	CodexVersion     string          `json:"codexVersion,omitempty"`
	GeneratedAt      time.Time       `json:"generatedAt"`
}

// ReviewFn executes a read-only PR review inside a durable restate.Run step.
// Decoupled as a callback so codexrpc.ReviewExecutor plugs in without circular imports.
type ReviewFn func(ctx context.Context, in ReviewInput) (*ReviewSummary, error)

// AuditEntry records a single state transition on an ItemLedger entity.
type AuditEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	DeliveryID string    `json:"deliveryId,omitempty"`
	EventType  string    `json:"eventType,omitempty"`
	HeadSHA    string    `json:"headSha,omitempty"`
	Action     string    `json:"action"`
	Outcome    string    `json:"outcome"`
	Detail     string    `json:"detail,omitempty"`
}

// ItemState is the durable Restate state stored per EntityKey in ItemLedger.
type ItemState struct {
	EntityKey          string         `json:"entityKey"`
	Owner              string         `json:"owner"`
	Repo               string         `json:"repo"`
	PRNumber           int            `json:"prNumber"`
	HeadSHA            string         `json:"headSha"`
	LastReviewedSHA    string         `json:"lastReviewedSha,omitempty"`
	LastETag           string         `json:"lastEtag,omitempty"`
	PolicyHash         string         `json:"policyHash"`
	AttemptsBySHA      map[string]int `json:"attemptsBySha"`
	SpentMicros        int64          `json:"spentMicros"`
	Status             string         `json:"status"`
	LastReview         *ReviewSummary `json:"lastReview,omitempty"`
	ShadowArtifactPath string         `json:"shadowArtifactPath,omitempty"`
	AuditLog           []AuditEntry   `json:"auditLog"`
	UpdatedAt          time.Time      `json:"updatedAt"`
}

// GitHubEvent is the input payload sent to ItemLedger/<EntityKey>/OnGitHubEvent.
type GitHubEvent struct {
	DeliveryID     string `json:"deliveryId"`
	EventType      string `json:"eventType"`
	Action         string `json:"action"`
	Owner          string `json:"owner"`
	Repo           string `json:"repo"`
	PRNumber       int    `json:"prNumber"`
	HeadSHA        string `json:"headSha,omitempty"`
	PolicyHash     string `json:"policyHash,omitempty"`
	RequestedWrite bool   `json:"requestedWrite,omitempty"`
	Instructions   string `json:"instructions,omitempty"` // what the steward wants the review to focus on
}

// HandleResult is returned by ItemLedger.OnGitHubEvent.
type HandleResult struct {
	EntityKey          string         `json:"entityKey"`
	DeliveryID         string         `json:"deliveryId"`
	HeadSHA            string         `json:"headSha"`
	PolicyHash         string         `json:"policyHash"`
	Status             string         `json:"status"`
	Skipped            bool           `json:"skipped"`
	Reason             string         `json:"reason,omitempty"`
	RateLimit          *AcquireResp   `json:"rateLimit,omitempty"`
	Review             *ReviewSummary `json:"review,omitempty"`
	ShadowArtifactPath string         `json:"shadowArtifactPath,omitempty"`
	AttemptsForSHA     int            `json:"attemptsForSha"`
	FromCache          bool           `json:"fromCache"`
}

// ShadowArtifact is the JSON payload persisted to `.restate-looper/shadow/<owner>__<repo>/pr-<N>/review.json`.
type ShadowArtifact struct {
	SchemaVersion string               `json:"schemaVersion"`
	ShadowMode    bool                 `json:"shadowMode"`
	EntityKey     string               `json:"entityKey"`
	DeliveryID    string               `json:"deliveryId"`
	Owner         string               `json:"owner"`
	Repo          string               `json:"repo"`
	PRNumber      int                  `json:"prNumber"`
	HeadSHA       string               `json:"headSha"`
	PolicyHash    string               `json:"policyHash"`
	Metadata      *ghclient.PRMetadata `json:"metadata,omitempty"`
	Review        *ReviewSummary       `json:"review"`
	WrittenAt     time.Time            `json:"writtenAt"`
}

// ItemLedgerConfig configures the ItemLedger Virtual Object.
type ItemLedgerConfig struct {
	Observer         PRObserver
	Worktrees        WorktreePreparer
	ReviewFn         ReviewFn
	Charter          CharterConfig
	PolicyHash       string
	ShadowDir        string // Defaults to ".restate-looper/shadow"
	RateLimitBucket  string // Defaults to "llm-global"
	RateLimitRequest AcquireReq
	MaxAuditEntries  int // Defaults to 100
}

// ItemLedger is a Restate Virtual Object keyed by EntityKey (e.g. "github:nexu-io/looper:pr#719").
// Restate guarantees strict single-writer serialization per EntityKey and durable execution.
type ItemLedger struct {
	cfg ItemLedgerConfig
}

// NewItemLedger creates an ItemLedger Virtual Object with safe shadow defaults.
func NewItemLedger(cfg ItemLedgerConfig) *ItemLedger {
	if cfg.PolicyHash == "" {
		cfg.PolicyHash = "default"
	}
	if cfg.ShadowDir == "" {
		cfg.ShadowDir = filepath.Join(".restate-looper", "shadow")
	}
	if cfg.RateLimitBucket == "" {
		cfg.RateLimitBucket = "llm-global"
	}
	if cfg.RateLimitRequest.Tokens <= 0 {
		cfg.RateLimitRequest.Tokens = 1
	}
	if cfg.RateLimitRequest.Capacity <= 0 {
		cfg.RateLimitRequest.Capacity = 60
	}
	if cfg.RateLimitRequest.RefillPerHour <= 0 {
		cfg.RateLimitRequest.RefillPerHour = 60
	}
	if cfg.MaxAuditEntries <= 0 {
		cfg.MaxAuditEntries = 100
	}
	// If caller passed zero CharterConfig, populate safe read-only defaults.
	if cfg.Charter.MaxAttemptsPerSHA == 0 && cfg.Charter.MaxBudgetMicros == 0 && !cfg.Charter.ShadowModeOnly {
		cfg.Charter = DefaultCharterConfig()
	}
	return &ItemLedger{cfg: cfg}
}

// ServiceName pins the Restate Virtual Object name.
func (*ItemLedger) ServiceName() string {
	return "ItemLedger"
}

type observedPR struct {
	Metadata   *ghclient.PRMetadata `json:"metadata"`
	Diff       string               `json:"diff"`
	ObservedAt time.Time            `json:"observedAt"`
}

type reviewStepResult struct {
	Summary      *ReviewSummary `json:"summary"`
	ArtifactPath string         `json:"artifactPath"`
	CompletedAt  time.Time      `json:"completedAt"`
}

// OnGitHubEvent handles a serialized GitHub event for a single PR entity.
func (l *ItemLedger) OnGitHubEvent(ctx restate.ObjectContext, ev GitHubEvent) (HandleResult, error) {
	entityKey := restate.Key(ctx)
	if strings.TrimSpace(ev.Owner) == "" || strings.TrimSpace(ev.Repo) == "" || ev.PRNumber <= 0 {
		return HandleResult{}, restate.TerminalErrorf("invalid GitHubEvent: owner=%q repo=%q prNumber=%d", ev.Owner, ev.Repo, ev.PRNumber)
	}
	if l.cfg.Observer == nil {
		return HandleResult{}, restate.TerminalErrorf("ItemLedger misconfigured: Observer is nil")
	}

	state, err := restate.Get[ItemState](ctx, itemLedgerStateKey)
	if err != nil {
		return HandleResult{}, err
	}
	if state.EntityKey == "" {
		state.EntityKey = entityKey
	}
	if state.AttemptsBySHA == nil {
		state.AttemptsBySHA = make(map[string]int)
	}

	policyHash := strings.TrimSpace(ev.PolicyHash)
	if policyHash == "" {
		policyHash = l.cfg.PolicyHash
	}

	// Step 1: Durable observation of live PR metadata + diff via internal/github.
	obs, err := restate.Run(ctx, func(runCtx restate.RunContext) (observedPR, error) {
		meta, err := l.cfg.Observer.FetchPRMetadata(runCtx, ev.Owner, ev.Repo, ev.PRNumber)
		if err != nil {
			return observedPR{}, err
		}
		diff, err := l.cfg.Observer.FetchPRDiff(runCtx, ev.Owner, ev.Repo, ev.PRNumber)
		if err != nil {
			return observedPR{}, err
		}
		// The diff is fetched by PR number. If someone pushed in between, look again.
		again, err := l.cfg.Observer.FetchPRMetadata(runCtx, ev.Owner, ev.Repo, ev.PRNumber)
		if err != nil {
			return observedPR{}, err
		}
		if again.HeadRefOID != meta.HeadRefOID {
			return observedPR{}, fmt.Errorf("PR head moved from %s to %s while reading it", meta.HeadRefOID, again.HeadRefOID)
		}
		return observedPR{
			Metadata:   meta,
			Diff:       diff,
			ObservedAt: time.Now().UTC(),
		}, nil
	}, restate.WithName("observe-pr"), restate.WithMaxRetryAttempts(5))
	if err != nil {
		return HandleResult{}, err
	}

	headSHA := obs.Metadata.HeadRefOID
	if headSHA == "" {
		headSHA = ev.HeadSHA
	}
	if ev.EventType == "steward" && ev.HeadSHA != "" && ev.HeadSHA != headSHA {
		// The PR moved on after the steward looked. Its instructions may not fit the new code.
		return HandleResult{EntityKey: entityKey, DeliveryID: ev.DeliveryID, HeadSHA: headSHA, PolicyHash: policyHash, Status: "stale", Skipped: true,
			Reason: fmt.Sprintf("PR head moved from %s to %s before the review started", ev.HeadSHA, headSHA)}, nil
	}
	state.Owner = ev.Owner
	state.Repo = ev.Repo
	state.PRNumber = ev.PRNumber
	state.HeadSHA = headSHA
	state.LastETag = obs.Metadata.ETag
	state.UpdatedAt = obs.ObservedAt

	// Step 2: $0 no-op skip if this HeadSHA was already reviewed under the same PolicyHash.
	if ShouldSkipNoOp(state, headSHA, policyHash) {
		state.Status = "skipped_noop"
		l.appendAudit(&state, AuditEntry{
			Timestamp:  obs.ObservedAt,
			DeliveryID: ev.DeliveryID,
			EventType:  ev.EventType,
			HeadSHA:    headSHA,
			Action:     "noop_skip",
			Outcome:    "skipped",
			Detail:     fmt.Sprintf("headSHA %s already reviewed under policyHash %s", headSHA, policyHash),
		})
		restate.Set(ctx, itemLedgerStateKey, state)
		return HandleResult{
			EntityKey:          entityKey,
			DeliveryID:         ev.DeliveryID,
			HeadSHA:            headSHA,
			PolicyHash:         policyHash,
			Status:             "skipped_noop",
			Skipped:            true,
			Reason:             "head_sha_already_reviewed",
			Review:             state.LastReview,
			ShadowArtifactPath: state.ShadowArtifactPath,
			AttemptsForSHA:     state.AttemptsBySHA[headSHA],
			FromCache:          obs.Metadata.FromCache,
		}, nil
	}

	// Step 3: Hard CharterGuard check before spending rate-limit tokens or running review.
	changedPaths := make([]string, 0, len(obs.Metadata.Files))
	for _, f := range obs.Metadata.Files {
		changedPaths = append(changedPaths, f.Filename)
	}
	decision := EvaluateCharter(l.cfg.Charter, CharterCheckInput{
		Action:         ev.Action,
		HeadSHA:        headSHA,
		AttemptsForSHA: state.AttemptsBySHA[headSHA],
		SpentMicros:    state.SpentMicros,
		RequestedWrite: ev.RequestedWrite,
	})
	if !decision.Allowed {
		state.Status = "blocked_charter"
		l.appendAudit(&state, AuditEntry{
			Timestamp:  obs.ObservedAt,
			DeliveryID: ev.DeliveryID,
			EventType:  ev.EventType,
			HeadSHA:    headSHA,
			Action:     "charter_guard",
			Outcome:    "blocked",
			Detail:     decision.Code + ": " + decision.Reason,
		})
		restate.Set(ctx, itemLedgerStateKey, state)
		return HandleResult{
			EntityKey:      entityKey,
			DeliveryID:     ev.DeliveryID,
			HeadSHA:        headSHA,
			PolicyHash:     policyHash,
			Status:         "blocked_charter",
			Skipped:        true,
			Reason:         decision.Code + ": " + decision.Reason,
			AttemptsForSHA: state.AttemptsBySHA[headSHA],
			FromCache:      obs.Metadata.FromCache,
		}, nil
	}

	// Step 4: Enforce durable fine-grained rate limit via the RateLimiter Virtual Object.
	rlResp, err := restate.Object[AcquireResp](ctx, "RateLimiter", l.cfg.RateLimitBucket, "Acquire").Request(l.cfg.RateLimitRequest)
	if err != nil {
		return HandleResult{}, err
	}
	if !rlResp.Allowed {
		state.Status = "rate_limited"
		l.appendAudit(&state, AuditEntry{
			Timestamp:  obs.ObservedAt,
			DeliveryID: ev.DeliveryID,
			EventType:  ev.EventType,
			HeadSHA:    headSHA,
			Action:     "rate_limiter",
			Outcome:    "denied",
			Detail:     fmt.Sprintf("bucket=%s remaining=%.2f retryAfterMs=%d", rlResp.Bucket, rlResp.Remaining, rlResp.RetryAfterMs),
		})
		restate.Set(ctx, itemLedgerStateKey, state)
		return HandleResult{
			EntityKey:      entityKey,
			DeliveryID:     ev.DeliveryID,
			HeadSHA:        headSHA,
			PolicyHash:     policyHash,
			Status:         "rate_limited",
			Skipped:        true,
			Reason:         "rate_limit_exceeded",
			RateLimit:      &rlResp,
			AttemptsForSHA: state.AttemptsBySHA[headSHA],
			FromCache:      obs.Metadata.FromCache,
		}, nil
	}

	if l.cfg.ReviewFn == nil {
		return HandleResult{}, restate.TerminalErrorf("ItemLedger misconfigured: ReviewFn is nil")
	}

	// Count the attempt before paying for it, so failures count too.
	state.AttemptsBySHA[headSHA]++
	restate.Set(ctx, itemLedgerStateKey, state)

	// Step 5: Durable read-only worktree materialization + review execution + shadow artifact write.
	reviewRes, err := restate.Run(ctx, func(runCtx restate.RunContext) (reviewStepResult, error) {
		var worktreePath string
		if l.cfg.Worktrees != nil {
			wt, err := l.cfg.Worktrees.PreparePRWorktree(runCtx, ev.Owner, ev.Repo, ev.PRNumber, headSHA)
			if err != nil {
				return reviewStepResult{}, err
			}
			defer func() { _ = wt.Cleanup() }()
			if wt.HeadSHA != headSHA {
				return reviewStepResult{}, fmt.Errorf("checked out %s instead of %s", wt.HeadSHA, headSHA)
			}
			worktreePath = wt.WorktreePath
		}

		summary, err := l.cfg.ReviewFn(runCtx, ReviewInput{
			EntityKey:    entityKey,
			Owner:        ev.Owner,
			Repo:         ev.Repo,
			PRNumber:     ev.PRNumber,
			HeadSHA:      headSHA,
			BaseRef:      obs.Metadata.BaseRefName,
			Title:        obs.Metadata.Title,
			Body:         obs.Metadata.Body,
			Author:       obs.Metadata.Author,
			PolicyHash:   policyHash,
			WorktreePath: worktreePath,
			ChangedFiles: changedPaths,
			Diff:         obs.Diff,
			Instructions: ev.Instructions,
			Previous:     state.LastReview,
			PreviousSHA:  state.LastReviewedSHA,
			Metadata:     obs.Metadata,
		})
		if err != nil {
			return reviewStepResult{}, err
		}
		if summary == nil {
			return reviewStepResult{}, fmt.Errorf("ReviewFn returned nil summary")
		}
		now := time.Now().UTC()
		if summary.GeneratedAt.IsZero() {
			summary.GeneratedAt = now
		}

		return reviewStepResult{Summary: summary, CompletedAt: now}, nil
	}, restate.WithName("review-pr"), restate.WithMaxRetryAttempts(1)) // never repeat a paid review on the same quota
	if err != nil {
		return HandleResult{}, err
	}

	// Writing the file is separate, so a full disk never repeats the review.
	reviewRes.ArtifactPath, err = restate.Run(ctx, func(restate.RunContext) (string, error) {
		return WriteShadowArtifact(l.cfg.ShadowDir, ShadowArtifact{
			SchemaVersion: "1.0",
			ShadowMode:    l.cfg.Charter.ShadowModeOnly,
			EntityKey:     entityKey,
			DeliveryID:    ev.DeliveryID,
			Owner:         ev.Owner,
			Repo:          ev.Repo,
			PRNumber:      ev.PRNumber,
			HeadSHA:       headSHA,
			PolicyHash:    policyHash,
			Metadata:      obs.Metadata,
			Review:        reviewRes.Summary,
			WrittenAt:     reviewRes.CompletedAt,
		})
	}, restate.WithName("write-review"), restate.WithMaxRetryAttempts(5))
	if err != nil {
		return HandleResult{}, err
	}

	// Step 6: Persist structured ReviewSummary + HeadSHA + AuditLog in Restate durable state.
	state.LastReviewedSHA = headSHA
	state.PolicyHash = policyHash
	state.SpentMicros += reviewRes.Summary.CostMicros
	state.Status = "reviewed"
	state.LastReview = reviewRes.Summary
	state.ShadowArtifactPath = reviewRes.ArtifactPath
	state.UpdatedAt = reviewRes.CompletedAt
	l.appendAudit(&state, AuditEntry{
		Timestamp:  reviewRes.CompletedAt,
		DeliveryID: ev.DeliveryID,
		EventType:  ev.EventType,
		HeadSHA:    headSHA,
		Action:     "shadow_review",
		Outcome:    "reviewed",
		Detail:     fmt.Sprintf("verdict=%s findings=%d costMicros=%d artifact=%s", reviewRes.Summary.Verdict, len(reviewRes.Summary.Findings), reviewRes.Summary.CostMicros, reviewRes.ArtifactPath),
	})
	restate.Set(ctx, itemLedgerStateKey, state)

	return HandleResult{
		EntityKey:          entityKey,
		DeliveryID:         ev.DeliveryID,
		HeadSHA:            headSHA,
		PolicyHash:         policyHash,
		Status:             "reviewed",
		Skipped:            false,
		RateLimit:          &rlResp,
		Review:             reviewRes.Summary,
		ShadowArtifactPath: reviewRes.ArtifactPath,
		AttemptsForSHA:     state.AttemptsBySHA[headSHA],
		FromCache:          obs.Metadata.FromCache,
	}, nil
}

// Review runs OnGitHubEvent for the steward and reports the result back to it, whatever it is.
func (l *ItemLedger) Review(ctx restate.ObjectContext, ev GitHubEvent) error {
	res, err := l.OnGitHubEvent(ctx, ev)
	if err != nil && !restate.IsTerminalError(err) {
		return err
	}
	sig := Signal{DeliveryID: ev.DeliveryID, Event: reviewFinished, Action: res.Status, Number: ev.PRNumber, HeadSHA: ev.HeadSHA, Sender: "looper", Text: res.Reason}
	if err != nil {
		sig.Action, sig.Text = "failed", err.Error()
	} else if res.Review != nil {
		raw, merr := json.Marshal(res.Review)
		if merr != nil {
			return merr
		}
		sig.Text = fmt.Sprintf("commit %s: %s", res.HeadSHA, raw)
	}
	restate.ObjectSend(ctx, "Steward", strings.ToLower(ev.Owner+"/"+ev.Repo), "OnEvent").Send(sig)
	return nil
}

// GetState returns the entity's durable state using a concurrent shared read
// that does not block or get blocked by exclusive writers.
func (l *ItemLedger) GetState(ctx restate.ObjectSharedContext) (ItemState, error) {
	state, err := restate.Get[ItemState](ctx, itemLedgerStateKey)
	if err != nil {
		return ItemState{}, err
	}
	if state.EntityKey == "" {
		state.EntityKey = restate.Key(ctx)
		state.Status = "idle"
	}
	return state, nil
}

func (l *ItemLedger) appendAudit(state *ItemState, entry AuditEntry) {
	state.AuditLog = append(state.AuditLog, entry)
	if max := l.cfg.MaxAuditEntries; max > 0 && len(state.AuditLog) > max {
		state.AuditLog = state.AuditLog[len(state.AuditLog)-max:]
	}
}

// ShouldSkipNoOp returns true when the given HeadSHA has already been reviewed
// under the exact same PolicyHash, enabling a $0 no-op skip.
func ShouldSkipNoOp(state ItemState, headSHA, policyHash string) bool {
	return headSHA != "" &&
		state.LastReviewedSHA == headSHA &&
		state.PolicyHash == policyHash &&
		state.LastReview != nil
}

// WriteShadowArtifact atomically writes `<shadowDir>/<owner>__<repo>/pr-<N>/review.json`.
func WriteShadowArtifact(shadowDir string, artifact ShadowArtifact) (string, error) {
	if shadowDir == "" {
		shadowDir = filepath.Join(".restate-looper", "shadow")
	}
	prDir := filepath.Join(shadowDir, artifact.Owner+"__"+artifact.Repo, fmt.Sprintf("pr-%d", artifact.PRNumber))
	if err := os.MkdirAll(prDir, 0o755); err != nil {
		return "", fmt.Errorf("create shadow artifact dir: %w", err)
	}
	payload, err := json.MarshalIndent(artifact, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal shadow artifact: %w", err)
	}
	payload = append(payload, '\n')

	targetPath := filepath.Join(prDir, "review.json")
	tmpFile, err := os.CreateTemp(prDir, "review-*.json.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp shadow artifact: %w", err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("write temp shadow artifact: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close temp shadow artifact: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("rename shadow artifact: %w", err)
	}
	return targetPath, nil
}

// BindSteward registers the repo steward.
func BindSteward(srv *server.Restate, s *Steward) {
	srv.Bind(restate.Reflect(s,
		restate.WithInactivityTimeout(10*time.Minute),
		restate.WithAbortTimeout(2*time.Minute),
		restate.WithIdempotencyRetention(96*time.Hour), // longer than GitHub keeps deliveries
	))
}

// BindObjects binds both ItemLedger and RateLimiter Virtual Objects onto a Restate server.
// The ItemLedger inactivity timeout must stay longer than a checkout plus the 15m review limit;
// otherwise Restate stops a slow review and pays for it again.
func BindObjects(srv *server.Restate, ledger *ItemLedger, limiter *RateLimiter) *server.Restate {
	if srv == nil {
		srv = server.NewRestate()
	}
	if ledger != nil {
		srv.Bind(restate.Reflect(ledger,
			restate.WithInactivityTimeout(30*time.Minute),
			restate.WithAbortTimeout(2*time.Minute),
			restate.WithIdempotencyRetention(96*time.Hour), // longer than GitHub keeps deliveries
		))
	}
	if limiter != nil {
		srv.Bind(restate.Reflect(limiter,
			restate.WithIdempotencyRetention(24*time.Hour),
		))
	}
	return srv
}
