package config

type AgentVendor string

const (
	AgentVendorClaudeCode AgentVendor = "claude-code"
	AgentVendorCodex      AgentVendor = "codex"
	AgentVendorOpenCode   AgentVendor = "opencode"
	AgentVendorCursorCLI  AgentVendor = "cursor-cli"
	AgentVendorGrokBuild  AgentVendor = "grok-build"
	AgentVendorPi         AgentVendor = "pi"
	AgentVendorOmp        AgentVendor = "omp"
	AgentVendorAgy        AgentVendor = "agy"
)

type LogLevel string

const (
	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
)

type AuthMode string

const (
	AuthModeNone       AuthMode = "none"
	AuthModeLocalToken AuthMode = "local-token"
)

type DaemonMode string

const (
	DaemonModeForeground DaemonMode = "foreground"
	DaemonModeLaunchd    DaemonMode = "launchd"
)

type DaemonRestartPolicy string

const (
	DaemonRestartNever     DaemonRestartPolicy = "never"
	DaemonRestartOnFailure DaemonRestartPolicy = "on-failure"
	DaemonRestartAlways    DaemonRestartPolicy = "always"
)

type OpenPRStrategy string

const (
	OpenPRStrategyAllDone     OpenPRStrategy = "all_done"
	OpenPRStrategyFirstCommit OpenPRStrategy = "first_commit"
	OpenPRStrategyManual      OpenPRStrategy = "manual"
)

type AddSnapshotMode string

const (
	AddSnapshotModeAsync AddSnapshotMode = "async"
	AddSnapshotModeFull  AddSnapshotMode = "full"
	AddSnapshotModeOff   AddSnapshotMode = "off"
)

type LabelMode string

const (
	LabelModeAll LabelMode = "all"
	LabelModeAny LabelMode = "any"
)

type FixerAuthorFilter string

const (
	FixerAuthorFilterCurrentUser FixerAuthorFilter = "current_user"
	FixerAuthorFilterAny         FixerAuthorFilter = "any"
)

type ReviewerScope string

const (
	ReviewerScopeFullPR        ReviewerScope = "full_pr"
	ReviewerScopeChangedFiles  ReviewerScope = "changed_files"
	ReviewerScopeChangedRanges ReviewerScope = "changed_ranges"
)

type ReviewerPublishMode string

const (
	ReviewerPublishModeSingleReview   ReviewerPublishMode = "single_review"
	ReviewerPublishModeSummaryComment ReviewerPublishMode = "summary_comment"
)

type ReviewerThreadResolutionMode string

const (
	ReviewerThreadResolutionModeReportOnly        ReviewerThreadResolutionMode = "report_only"
	ReviewerThreadResolutionModeCommentOnly       ReviewerThreadResolutionMode = "comment_only"
	ReviewerThreadResolutionModeSuggestResolution ReviewerThreadResolutionMode = "suggest_resolution"
	ReviewerThreadResolutionModeResolveObjective  ReviewerThreadResolutionMode = "resolve_objective"
)

type ReviewerThreadResolutionScope string

const (
	ReviewerThreadResolutionScopeLooperAuthoredOnly ReviewerThreadResolutionScope = "looper_authored_only"
)

type ReviewerThreadResolutionAutoResolve string

const (
	ReviewerThreadResolutionAutoResolveObjectiveOnly ReviewerThreadResolutionAutoResolve = "objective_only"
)

type ReviewerReviewEvent string

const (
	ReviewerReviewEventComment        ReviewerReviewEvent = "COMMENT"
	ReviewerReviewEventApprove        ReviewerReviewEvent = "APPROVE"
	ReviewerReviewEventRequestChanges ReviewerReviewEvent = "REQUEST_CHANGES"
)

type ReviewerAutoMergeStrategy string

const (
	ReviewerAutoMergeStrategySquash ReviewerAutoMergeStrategy = "squash"
	ReviewerAutoMergeStrategyMerge  ReviewerAutoMergeStrategy = "merge"
	ReviewerAutoMergeStrategyRebase ReviewerAutoMergeStrategy = "rebase"
)

type ReviewerAutoMergeScope string

const (
	ReviewerAutoMergeScopeLooperOnly ReviewerAutoMergeScope = "looper-only"
)

type NotificationSoundLevel string

const (
	NotificationSoundLevelActionRequired NotificationSoundLevel = "action_required"
	NotificationSoundLevelFailure        NotificationSoundLevel = "failure"
)

type ServerConfig struct {
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	BaseURL    *string  `json:"baseUrl,omitempty"`
	AuthMode   AuthMode `json:"authMode"`
	LocalToken *string  `json:"localToken,omitempty"`
}

type StorageConfig struct {
	Mode      string  `json:"mode"`
	DBPath    string  `json:"dbPath"`
	BackupDir *string `json:"backupDir,omitempty"`
}

type SchedulerConfig struct {
	PollIntervalSeconds      int `json:"pollIntervalSeconds"`
	MaxConcurrentRuns        int `json:"maxConcurrentRuns"`
	RetryMaxAttempts         int `json:"retryMaxAttempts"`
	RetryBaseDelayMS         int `json:"retryBaseDelayMs"`
	InfraRetryBudgetSeconds  int `json:"infraRetryBudgetSeconds"`
	SlowLaneWarnThresholdMS  int `json:"slowLaneWarnThresholdMs"`
	DiscoveryCacheTTLSeconds int `json:"discoveryCacheTtlSeconds"`
}

type WebhookConfig struct {
	Enabled                     bool        `json:"enabled"`
	Mode                        WebhookMode `json:"mode"`
	ListenPort                  int         `json:"listenPort"`
	PublicBaseURL               string      `json:"publicBaseUrl"`
	FallbackPollIntervalSeconds int         `json:"fallbackPollIntervalSeconds"`
}

type WebhookMode string

const (
	WebhookModeGHForward WebhookMode = "gh-forward"
	WebhookModeTunnel    WebhookMode = "tunnel"
)

type ProviderKind string

const (
	ProviderKindGitHub  ProviderKind = "github"
	ProviderKindForgejo ProviderKind = "forgejo"
	// ProviderKindPlane is a task-source provider: issues (work-items) are read
	// from a Plane project, while pull requests / diffs / reviews are delegated
	// to the project's GitHub code repo. See internal/forge/plane.go.
	ProviderKindPlane ProviderKind = "plane"
)

// ProviderAuthMode selects how a forgejo provider authenticates API calls.
// token-env uses a native HTTP client with a token from the named environment
// variable. tea reuses an explicitly selected tea CLI login as transport and
// never extracts or stores the underlying token.
type ProviderAuthMode string

const (
	ProviderAuthTokenEnv ProviderAuthMode = "token-env"
	ProviderAuthTea      ProviderAuthMode = "tea"
)

type ProviderConfig struct {
	ID         string           `json:"id"`
	Kind       ProviderKind     `json:"kind"`
	BaseURL    string           `json:"baseUrl,omitempty"`
	WebBaseURL *string          `json:"webBaseUrl,omitempty"`
	GHPath     *string          `json:"ghPath,omitempty"`
	Auth       ProviderAuthMode `json:"auth,omitempty"`
	TokenEnv   *string          `json:"tokenEnv,omitempty"`
	// TeaLogin is the explicit tea CLI login name used when Auth is "tea".
	// Required for tea-backed Forgejo providers; never inferred from tea's default.
	TeaLogin *string `json:"teaLogin,omitempty"`
	// TeaPath optionally overrides the tea executable path (otherwise PATH lookup).
	TeaPath *string `json:"teaPath,omitempty"`
	// Workspace and ProjectID identify the Plane project a plane provider reads
	// its work-items from. Ignored for github/forgejo providers.
	Workspace *string `json:"workspace,omitempty"`
	ProjectID *string `json:"projectId,omitempty"`
	// StrictDispatch enables Plane-authoritative owner-only dispatch for this
	// provider. The private key stays in a separate 0600 file, never inline.
	StrictDispatch *PlaneStrictDispatchConfig `json:"strictDispatch,omitempty"`
}

type PlaneStrictDispatchConfig struct {
	MemoryEnabled    bool   `json:"memoryEnabled,omitempty"`
	TelemetryEnabled bool   `json:"telemetryEnabled,omitempty"`
	Enabled          bool   `json:"enabled"`
	BaseURL          string `json:"baseUrl"`
	NodeID           string `json:"nodeId"`
	BindingID        string `json:"bindingId"`
	KeyRevision      uint64 `json:"keyRevision"`
	PrivateKeyFile   string `json:"privateKeyFile"`
}

// AgentBindingConfig is vendor+model only (profiles).
type AgentBindingConfig struct {
	Vendor *AgentVendor `json:"vendor,omitempty"`
	Model  *string      `json:"model,omitempty"` // nil=inherit; non-nil empty=suppress model
}

// RoleAgentConfig is optional per-role overlay (planner/worker/reviewer/fixer only).
type RoleAgentConfig struct {
	Profile *string      `json:"profile,omitempty"`
	Vendor  *AgentVendor `json:"vendor,omitempty"`
	Model   *string      `json:"model,omitempty"`
}

type AgentConfig struct {
	Vendor       *AgentVendor                  `json:"vendor,omitempty"`
	Model        *string                       `json:"model,omitempty"`
	Profiles     map[string]AgentBindingConfig `json:"profiles,omitempty"`
	Params       map[string]any                `json:"params"`
	Env          map[string]string             `json:"env"`
	Timeouts     AgentTimeoutConfig            `json:"timeouts"`
	NativeResume AgentNativeResumeConfig       `json:"nativeResume"`
}

type AgentNativeResumeConfig struct {
	Enabled bool `json:"enabled"`
}

type AgentTimeoutConfig struct {
	PlannerSeconds  int `json:"plannerSeconds"`
	WorkerSeconds   int `json:"workerSeconds"`
	ReviewerSeconds int `json:"reviewerSeconds"`
	FixerSeconds    int `json:"fixerSeconds"`

	PlannerIdleTimeoutSeconds  int `json:"plannerIdleTimeoutSeconds"`
	PlannerMaxRuntimeSeconds   int `json:"plannerMaxRuntimeSeconds"`
	WorkerIdleTimeoutSeconds   int `json:"workerIdleTimeoutSeconds"`
	WorkerMaxRuntimeSeconds    int `json:"workerMaxRuntimeSeconds"`
	ReviewerIdleTimeoutSeconds int `json:"reviewerIdleTimeoutSeconds"`
	ReviewerMaxRuntimeSeconds  int `json:"reviewerMaxRuntimeSeconds"`
	FixerIdleTimeoutSeconds    int `json:"fixerIdleTimeoutSeconds"`
	FixerMaxRuntimeSeconds     int `json:"fixerMaxRuntimeSeconds"`
}

type NotificationConfig struct {
	InApp     bool                        `json:"inApp"`
	Osascript OsascriptNotificationConfig `json:"osascript"`
	Webhook   WebhookNotificationConfig   `json:"webhook"`
}

type DisclosureConfig struct {
	Enabled      bool                     `json:"enabled"`
	IncludeAgent bool                     `json:"includeAgent"`
	IncludeOS    bool                     `json:"includeOS"`
	Channels     DisclosureChannelsConfig `json:"channels"`
}

type DisclosureChannelsConfig struct {
	GitCommit            bool `json:"gitCommit"`
	PullRequest          bool `json:"pullRequest"`
	IssueComment         bool `json:"issueComment"`
	ReviewComment        bool `json:"reviewComment"`
	InlineCommentVisible bool `json:"inlineCommentVisible"`
}

type InstructionsConfig struct {
	Enabled  bool `json:"enabled"`
	MaxBytes int  `json:"maxBytes"`
}

type RoleConfig struct {
	Instructions string `json:"instructions,omitempty"`
}

type OsascriptNotificationConfig struct {
	Enabled               bool                     `json:"enabled"`
	SoundForLevels        []NotificationSoundLevel `json:"soundForLevels"`
	ThrottleWindowSeconds int                      `json:"throttleWindowSeconds"`
}

type WebhookNotificationConfig struct {
	VerificationTokenEnv  string                   `json:"verificationTokenEnv,omitempty"`
	Enabled               bool                     `json:"enabled"`
	URLEnv                string                   `json:"urlEnv"`
	Format                string                   `json:"format"`
	Levels                []NotificationSoundLevel `json:"levels"`
	ThrottleWindowSeconds int                      `json:"throttleWindowSeconds"`
	// Mode selects the delivery transport: "webhook" (default; an incoming-webhook
	// POST to URLEnv) or "app" (a Feishu app bot that posts an interactive card to
	// ChatID via the IM API). App mode reads the app id/secret from AppIDEnv and
	// AppSecretEnv — env var NAMES, never the secret values.
	Mode         string `json:"mode,omitempty"`
	AppIDEnv     string `json:"appIdEnv,omitempty"`
	AppSecretEnv string `json:"appSecretEnv,omitempty"`
	ChatID       string `json:"chatId,omitempty"`
	// MentionOpenIds are Feishu open_ids to @-mention on messages that need a human
	// (the mid-run ask, and failures), so follow-up items aren't missed in a busy
	// group. Plain user ids, not secrets.
	MentionOpenIds []string `json:"mentionOpenIds,omitempty"`
}

type LoggingConfig struct {
	Level     LogLevel `json:"level"`
	MaxSizeMB int      `json:"maxSizeMB"`
	MaxFiles  int      `json:"maxFiles"`
}

type ToolPathsConfig struct {
	GitPath       *string `json:"gitPath,omitempty"`
	GHPath        *string `json:"ghPath,omitempty"`
	LooperPath    *string `json:"looperPath,omitempty"`
	OsascriptPath *string `json:"osascriptPath,omitempty"`
	// PlanePath is the `plane` CLI used to read/write Plane spec documents (§8.2).
	// Optional; auto-detected on PATH when unset.
	PlanePath *string `json:"planePath,omitempty"`
	// BrowserPath optionally pins Chrome/Chromium for restricted design-prototype
	// screenshots. When unset the renderer probes supported local installations.
	BrowserPath *string `json:"browserPath,omitempty"`
}

type ToolDetectionStatus string

const (
	ToolDetectionStatusConfigured ToolDetectionStatus = "configured"
	ToolDetectionStatusDetected   ToolDetectionStatus = "detected"
	ToolDetectionStatusMissing    ToolDetectionStatus = "missing"
)

type DaemonConfig struct {
	Mode                   DaemonMode             `json:"mode"`
	RestartPolicy          DaemonRestartPolicy    `json:"restartPolicy"`
	RestartThrottleSeconds int                    `json:"restartThrottleSeconds"`
	PlistPath              *string                `json:"plistPath,omitempty"`
	LogDir                 string                 `json:"logDir"`
	ShutdownTimeoutMS      int                    `json:"shutdownTimeoutMs"`
	WorkingDirectory       string                 `json:"workingDirectory"`
	Environment            map[string]string      `json:"environment"`
	WorktreeCleanup        WorktreeCleanupConfig  `json:"worktreeCleanup"`
	DiskBackpressure       DiskBackpressureConfig `json:"diskBackpressure"`
}

type WorktreeCleanupConfig struct {
	Enabled        bool   `json:"enabled"`
	Interval       string `json:"interval"`
	RetentionDays  int    `json:"retentionDays"`
	MaxPerTick     int    `json:"maxPerTick"`
	IncludeOrphans bool   `json:"includeOrphans"`
	DryRun         bool   `json:"dryRun"`
}

// DiskBackpressureConfig throttles the scheduler off the disk backing the
// worktrees. WorktreeCleanup reclaims space after the fact; this is the other
// half — it refuses to START new runs once the volume is near full, so the
// daemon never spends an agent turn (and a multi-GB worktree) on work destined
// to fail with ENOSPC. Both thresholds clamp new claims to zero; HardStop only
// differs in that it logs at error severity (a disk emergency, not a warning).
type DiskBackpressureConfig struct {
	Enabled bool `json:"enabled"`
	// Path is the directory whose volume is watched. Empty = the default
	// worktree root. Any path on the same volume yields identical numbers.
	Path string `json:"path,omitempty"`
	// HighWatermarkPercent is the df capacity at/above which new claims pause.
	HighWatermarkPercent float64 `json:"highWatermarkPercent"`
	// HardStopPercent is the capacity at/above which the pause is treated as an
	// emergency (error-level signal). Must be >= HighWatermarkPercent.
	HardStopPercent float64 `json:"hardStopPercent"`
}

type PackageConfig struct {
	Distribution               string `json:"distribution"`
	AutoUpgradeEnabled         bool   `json:"autoUpgradeEnabled"`
	AutoMigrateOnStartup       bool   `json:"autoMigrateOnStartup"`
	RequireBackupBeforeMigrate bool   `json:"requireBackupBeforeMigrate"`
}

type NetworkMode string

const (
	NetworkModeOff    NetworkMode = "off"
	NetworkModeRouted NetworkMode = "routed"
)

type ProjectNetworkMode = NetworkMode

const (
	ProjectNetworkModeOff    = NetworkModeOff
	ProjectNetworkModeRouted = NetworkModeRouted
)

type NetworkConfig struct {
	Enrolled         bool   `json:"enrolled"`
	LoopernetBaseURL string `json:"loopernetBaseUrl"`
	NodeName         string `json:"nodeName"`
	GitHubLogin      string `json:"githubLogin"`
	GitHubUserID     int64  `json:"githubUserId,omitempty"`
}

type ProjectNetworkConfig struct {
	Mode NetworkMode `json:"mode,omitempty"`
}

type DefaultsLoopConfig struct {
	// QuietPeriodSeconds is the shared default settle window for role loops.
	// 0 disables quiet-period debounce. Role overrides win when set.
	// Must be >= 0 and fit in time.Duration when converted from seconds.
	// Design trade-off (failure prevented, costs, alternatives): see
	// docs/configuration.md § Quiet-period debounce → Concept trade-off.
	QuietPeriodSeconds int `json:"quietPeriodSeconds"`
}

type DefaultsConfig struct {
	BaseBranch         string             `json:"baseBranch"`
	AllowAutoCommit    bool               `json:"allowAutoCommit"`
	AllowAutoPush      bool               `json:"allowAutoPush"`
	AllowAutoApprove   bool               `json:"allowAutoApprove"`
	AllowAutoMerge     bool               `json:"allowAutoMerge"`
	AllowRiskyFixes    bool               `json:"allowRiskyFixes"`
	FixAllPullRequests bool               `json:"fixAllPullRequests"`
	OpenPRStrategy     OpenPRStrategy     `json:"openPrStrategy"`
	AddSnapshotMode    AddSnapshotMode    `json:"addSnapshotMode"`
	Loop               DefaultsLoopConfig `json:"loop"`
	WorkerShepherd     bool               `json:"workerShepherd"`
}

type ReviewerLoopConfig struct {
	EnabledByDefault          bool `json:"enabledByDefault"`
	QuietPeriodSeconds        int  `json:"quietPeriodSeconds"`
	MinPublishIntervalSeconds int  `json:"minPublishIntervalSeconds"`
	MaxIterationsPerPR        int  `json:"maxIterationsPerPR"`
	MaxIterationsPerHead      int  `json:"maxIterationsPerHead"`
	MaxWallClockSeconds       int  `json:"maxWallClockSeconds"`
	MaxConsecutiveFailures    int  `json:"maxConsecutiveFailures"`
	MaxAgentExecutionsPerPR   int  `json:"maxAgentExecutionsPerPR"`
	StopOnApproved            bool `json:"stopOnApproved"`
	StopOnReadyLabel          bool `json:"stopOnReadyLabel"`
	StopOnIdenticalOutput     bool `json:"stopOnIdenticalOutput"`
	// MaxPublishesPerPR caps successful reviewer publishes on one PR. 0 disables.
	MaxPublishesPerPR int `json:"maxPublishesPerPR"`
}

type ReviewerConfig struct {
	Loop                    ReviewerLoopConfig              `json:"loop"`
	Retry                   ReviewerRetryConfig             `json:"retry"`
	Scope                   ReviewerScope                   `json:"scope"`
	PublishMode             ReviewerPublishMode             `json:"publishMode"`
	ReviewEvents            ReviewerReviewEventsConfig      `json:"reviewEvents"`
	DetectDuplicateFindings bool                            `json:"detectDuplicateFindings"`
	NativeResume            ReviewerNativeResumeConfig      `json:"nativeResume"`
	ThreadResolution        ReviewerThreadResolutionConfig  `json:"threadResolution"`
	RelatedFileGroups       ReviewerRelatedFileGroupsConfig `json:"relatedFileGroups"`
}

type ReviewerRelatedFileGroupsConfig struct {
	Enabled         bool `json:"enabled"`
	MinChangedFiles int  `json:"minChangedFiles"`
}

type ReviewerRetryConfig struct {
	EnhancedTransientClassification bool     `json:"enhancedTransientClassification"`
	ExtraTransientErrorPatterns     []string `json:"extraTransientErrorPatterns"`
	RecoverExistingMatchedFailures  bool     `json:"recoverExistingMatchedFailures"`
	AutoRecoveryMaxAttempts         int      `json:"autoRecoveryMaxAttempts"`
	MaxDelayMS                      int      `json:"maxDelayMs"`
}

type ReviewerReviewEventsConfig struct {
	Clean    ReviewerReviewEvent `json:"clean"`
	Blocking ReviewerReviewEvent `json:"blocking"`
}

type ReviewerNativeResumeConfig struct {
	OnHeadChange               bool `json:"onHeadChange"`
	ReReviewPromptOnHeadChange bool `json:"reReviewPromptOnHeadChange"`
}

type ReviewerThreadResolutionConfig struct {
	Enabled                     bool                                `json:"enabled"`
	Mode                        ReviewerThreadResolutionMode        `json:"mode"`
	Scope                       ReviewerThreadResolutionScope       `json:"scope"`
	AutoResolve                 ReviewerThreadResolutionAutoResolve `json:"autoResolve"`
	RequireAuditComment         bool                                `json:"requireAuditComment"`
	RequireNewHeadSinceThread   bool                                `json:"requireNewHeadSinceThread"`
	RequireCurrentReviewRequest bool                                `json:"requireCurrentReviewRequest"`
	MaxThreadsPerRun            int                                 `json:"maxThreadsPerRun"`
}

type ReviewerAutoMergeConfig struct {
	Enabled                 bool                      `json:"enabled"`
	Strategy                ReviewerAutoMergeStrategy `json:"strategy"`
	RequireBranchProtection bool                      `json:"requireBranchProtection"`
	TransientRetries        int                       `json:"transientRetries"`
	Scope                   ReviewerAutoMergeScope    `json:"scope"`
}

type ReviewerSkillsMode string

const (
	ReviewerSkillsModeExtend  ReviewerSkillsMode = "extend"
	ReviewerSkillsModeReplace ReviewerSkillsMode = "replace"
)

type ReviewerSkillsConfig struct {
	Mode     ReviewerSkillsMode `json:"mode"`
	Required []string           `json:"required"`
	Optional []string           `json:"optional"`
}

type PartialReviewerSkillsConfig struct {
	Mode     *ReviewerSkillsMode `json:"mode,omitempty"`
	Required *[]string           `json:"required,omitempty"`
	Optional *[]string           `json:"optional,omitempty"`
}

type IssueRoleTriggersConfig struct {
	Labels                     []string  `json:"labels"`
	LabelMode                  LabelMode `json:"labelMode"`
	RequireAssigneeCurrentUser bool      `json:"requireAssigneeCurrentUser"`
	// PlaneAssigneeID scopes discovery on a Plane task-source project to
	// work-items assigned to this Plane member UUID. Plane assignees are UUIDs
	// (not GitHub logins), so RequireAssigneeCurrentUser can't route them; set
	// this per person instead so each looper only picks up its owner's items.
	// Empty = label-only discovery (every watching looper sees every item).
	// Ignored for non-Plane providers.
	PlaneAssigneeID string `json:"planeAssigneeId,omitempty"`
}

type PullRequestRoleTriggersConfig struct {
	IncludeDrafts        bool `json:"includeDrafts"`
	RequireReviewRequest bool `json:"requireReviewRequest"`
}

type ReviewerRoleTriggersConfig struct {
	IncludeDrafts        bool      `json:"includeDrafts"`
	RequireReviewRequest bool      `json:"requireReviewRequest"`
	EnableSelfReview     bool      `json:"enableSelfReview,omitempty"`
	Labels               []string  `json:"labels"`
	LabelMode            LabelMode `json:"labelMode"`
}

type ReviewerSpecReviewConfig struct {
	IncludeReviewingLabel bool   `json:"includeReviewingLabel"`
	ReviewingLabel        string `json:"reviewingLabel"`
	// RequireHumanApproval gates the spec-ready transition on a human APPROVE review
	// (plan §8.6): when true, a clean automated spec review does NOT self-approve to
	// spec-ready — the reviewer adds looper:needs-human and holds until a person
	// approves the spec PR. Default false keeps today's auto-approve behaviour.
	RequireHumanApproval bool `json:"requireHumanApproval"`
}

type ReviewerRoleDiscoveryConfig struct {
	AutoDiscovery bool                       `json:"autoDiscovery"`
	Triggers      ReviewerRoleTriggersConfig `json:"triggers"`
	SpecReview    ReviewerSpecReviewConfig   `json:"specReview"`
	// FollowUpInterval is the minimum time between full follow-up sweeps for one
	// project and repo, as a time.Duration string. Empty sweeps on every tick.
	FollowUpInterval string `json:"followUpInterval,omitempty"`
}

type FixerRoleTriggersConfig struct {
	IncludeDrafts bool              `json:"includeDrafts"`
	AuthorFilter  FixerAuthorFilter `json:"authorFilter"`
	Labels        []string          `json:"labels"`
	LabelMode     LabelMode         `json:"labelMode"`
}

type PlannerRoleConfig struct {
	Identity             string                  `json:"identity,omitempty"`
	AutoDiscovery        bool                    `json:"autoDiscovery"`
	Triggers             IssueRoleTriggersConfig `json:"triggers"`
	Instructions         string                  `json:"instructions,omitempty"`
	Agent                *RoleAgentConfig        `json:"agent,omitempty"`
	PreSpecDecisionGrill bool                    `json:"preSpecDecisionGrill,omitempty"`
}

type WorkerRoleConfig struct {
	Identity      string                  `json:"identity,omitempty"`
	AutoDiscovery bool                    `json:"autoDiscovery"`
	Triggers      IssueRoleTriggersConfig `json:"triggers"`
	Instructions  string                  `json:"instructions,omitempty"`
	Agent         *RoleAgentConfig        `json:"agent,omitempty"`
}

// ReviewerNonoConfig is global operator policy, never a project-level override.
type ReviewerNonoConfig struct {
	Profile string `json:"profile"`
	Command string `json:"command,omitempty"`
}

type ReviewerRoleConfig struct {
	Nono         *ReviewerNonoConfig         `json:"nono,omitempty"`
	Identity     string                      `json:"identity,omitempty"`
	Discovery    ReviewerRoleDiscoveryConfig `json:"discovery"`
	Behavior     ReviewerConfig              `json:"behavior"`
	AutoMerge    ReviewerAutoMergeConfig     `json:"autoMerge"`
	Instructions string                      `json:"instructions,omitempty"`
	Skills       ReviewerSkillsConfig        `json:"skills"`
	Agent        *RoleAgentConfig            `json:"agent,omitempty"`
}

type FixerLoopConfig struct {
	// QuietPeriodSeconds delays fixer work after a new/changed fixable set.
	// 0 disables quiet-period debounce (immediate enqueue). Default is 0.
	QuietPeriodSeconds int `json:"quietPeriodSeconds"`
	// MaxPushesPerPR caps successful fixer pushes on one PR. 0 disables.
	MaxPushesPerPR int `json:"maxPushesPerPR"`
}

type FixerBehaviorConfig struct {
	Loop FixerLoopConfig `json:"loop"`
}

type FixerRoleConfig struct {
	Identity      string                  `json:"identity,omitempty"`
	AutoDiscovery bool                    `json:"autoDiscovery"`
	Triggers      FixerRoleTriggersConfig `json:"triggers"`
	Behavior      FixerBehaviorConfig     `json:"behavior"`
	Instructions  string                  `json:"instructions,omitempty"`
	Agent         *RoleAgentConfig        `json:"agent,omitempty"`
}

type CoordinatorTriageDispositionConfig struct {
	OutOfScopeLabel       string `json:"outOfScopeLabel"`
	UnclearLabel          string `json:"unclearLabel"`
	ReTriageOnAuthorReply bool   `json:"reTriageOnAuthorReply"`
}

type CoordinatorTriageConfig struct {
	TriagedLabel    string                             `json:"triagedLabel"`
	MaxIssueAgeDays int                                `json:"maxIssueAgeDays"`
	MaxPerTick      int                                `json:"maxPerTick"`
	Disposition     CoordinatorTriageDispositionConfig `json:"disposition"`
}

type CoordinatorDispatchHumanGateConfig struct {
	SlashCommands []string `json:"slashCommands"`
	AllowedUsers  []string `json:"allowedUsers"`
}

type CoordinatorDispatchAutonomousConfig struct {
	DelayMinutes int    `json:"delayMinutes"`
	HoldLabel    string `json:"holdLabel"`
}

type CoordinatorDispatchConfig struct {
	Mode       string                              `json:"mode"`
	HumanGate  CoordinatorDispatchHumanGateConfig  `json:"humanGate"`
	Autonomous CoordinatorDispatchAutonomousConfig `json:"autonomous"`
	AssignTo   string                              `json:"assignTo"`
}

type CoordinatorDependenciesConfig struct {
	Enabled           bool `json:"enabled"`
	APITimeoutSeconds int  `json:"apiTimeoutSeconds"`
	APIRetryAttempts  int  `json:"apiRetryAttempts"`
}

type CoordinatorMergeWatchConfig struct {
	TransientRetries         int    `json:"transientRetries"`
	MaxIndeterminateDuration string `json:"maxIndeterminateDuration"`
}

type CoordinatorRoleConfig struct {
	Identity     string                        `json:"identity,omitempty"`
	Enabled      bool                          `json:"enabled"`
	PollInterval string                        `json:"pollInterval"`
	Triage       CoordinatorTriageConfig       `json:"triage"`
	Dispatch     CoordinatorDispatchConfig     `json:"dispatch"`
	Dependencies CoordinatorDependenciesConfig `json:"dependencies"`
	MergeWatch   CoordinatorMergeWatchConfig   `json:"mergeWatch"`
}

type RoleConfigs struct {
	Planner     PlannerRoleConfig     `json:"planner"`
	Reviewer    ReviewerRoleConfig    `json:"reviewer"`
	Fixer       FixerRoleConfig       `json:"fixer"`
	Worker      WorkerRoleConfig      `json:"worker"`
	Coordinator CoordinatorRoleConfig `json:"coordinator"`
}

type ProjectRefConfig struct {
	Identity     string               `json:"identity,omitempty"`
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Provider     string               `json:"provider,omitempty"`
	Repo         string               `json:"repo,omitempty"`
	RepoPath     string               `json:"repoPath"`
	Path         string               `json:"path,omitempty"`
	BaseBranch   *string              `json:"baseBranch,omitempty"`
	WorktreeRoot *string              `json:"worktreeRoot,omitempty"`
	Network      ProjectNetworkConfig `json:"network,omitempty"`
	Webhook      ProjectWebhookConfig `json:"webhook,omitempty"`
	Roles        *PartialRoleConfigs  `json:"roles,omitempty"`
	ProductOwner *ProductOwnerConfig  `json:"productOwner,omitempty"`
	// DesignOwner owns user-interface and interaction decisions surfaced before the
	// technical spec. PlaneID is the answer authority; FeishuOpenID is notification-only.
	DesignOwner *FeishuActorConfig `json:"designOwner,omitempty"`
	// QA is the project's QA validator — @-mentioned in the task thread when a PR the
	// shepherd is driving carries `needs-validation` and hasn't been `validated` yet.
	// Project-level (unified across every deploy of this project).
	QA *FeishuActorConfig `json:"qa,omitempty"`
	// Owner is this looper deploy's owner — @-mentioned to merge once a PR is approved,
	// green, conflict-free and (if it needed validation) validated. Per-deploy: each
	// teammate running looper on their own machine configures their own open_id here.
	Owner *FeishuActorConfig `json:"owner,omitempty"`
}

// ProductOwnerConfig names the person who owns the product spec for a project — who
// looper @-mentions in the task thread when a feature arrives without one (plan §8.3).
type ProductOwnerConfig struct {
	// FeishuOpenID is the product owner's Feishu open_id (ou_...), @-mentioned in the
	// thread to ask for a product spec.
	FeishuOpenID string `json:"feishuOpenId,omitempty"`
	// PlaneID is the product owner's Plane member UUID, for operations that act on
	// their behalf in Plane. Optional.
	PlaneID string `json:"planeId,omitempty"`
}

// FeishuActorConfig names a person by their Feishu open_id for @-mentions in a
// project's task threads. Used for the QA validator and the deploy's looper owner —
// resolved per-project from config so no open_id is ever hardcoded in the source.
type FeishuActorConfig struct {
	// FeishuOpenID is the actor's Feishu open_id (ou_...).
	FeishuOpenID string `json:"feishuOpenId,omitempty"`
	// PlaneID is the actor's Plane member UUID. It is the authority for role answers
	// and, for owner, technical-spec approval.
	PlaneID string `json:"planeId,omitempty"`
}

type ProjectWebhookConfig struct {
	Mode            WebhookMode `json:"mode,omitempty"`
	CallbackBaseURL string      `json:"callbackBaseUrl,omitempty"`
}

type PartialProjectRefConfig struct {
	Identity     *string                      `json:"identity,omitempty"`
	ID           string                       `json:"id"`
	Name         string                       `json:"name"`
	Provider     *string                      `json:"provider,omitempty"`
	Repo         *string                      `json:"repo,omitempty"`
	RepoPath     string                       `json:"repoPath"`
	Path         string                       `json:"path,omitempty"`
	BaseBranch   *string                      `json:"baseBranch,omitempty"`
	WorktreeRoot *string                      `json:"worktreeRoot,omitempty"`
	Network      *PartialProjectNetworkConfig `json:"network,omitempty"`
	Webhook      *PartialProjectWebhookConfig `json:"webhook,omitempty"`
	Instructions map[string]string            `json:"instructions,omitempty"`
	Roles        *PartialRoleConfigs          `json:"roles,omitempty"`
	ProductOwner *ProductOwnerConfig          `json:"productOwner,omitempty"`
	DesignOwner  *FeishuActorConfig           `json:"designOwner,omitempty"`
	QA           *FeishuActorConfig           `json:"qa,omitempty"`
	Owner        *FeishuActorConfig           `json:"owner,omitempty"`
}

type PartialProjectNetworkConfig struct {
	Mode *NetworkMode `json:"mode,omitempty"`
}

type PartialProjectWebhookConfig struct {
	Mode            *WebhookMode `json:"mode,omitempty"`
	CallbackBaseURL string       `json:"callbackBaseUrl,omitempty"`
}

type PartialProviderConfig struct {
	ID             string                     `json:"id"`
	Kind           *ProviderKind              `json:"kind,omitempty"`
	BaseURL        *string                    `json:"baseUrl,omitempty"`
	WebBaseURL     *string                    `json:"webBaseUrl,omitempty"`
	GHPath         *string                    `json:"ghPath,omitempty"`
	Auth           *ProviderAuthMode          `json:"auth,omitempty"`
	TokenEnv       *string                    `json:"tokenEnv,omitempty"`
	TeaLogin       *string                    `json:"teaLogin,omitempty"`
	TeaPath        *string                    `json:"teaPath,omitempty"`
	Workspace      *string                    `json:"workspace,omitempty"`
	ProjectID      *string                    `json:"projectId,omitempty"`
	StrictDispatch *PlaneStrictDispatchConfig `json:"strictDispatch,omitempty"`
}

type CollabConfig struct {
	MemoryEnabled bool `json:"memoryEnabled"`
}

type Config struct {
	Collab *CollabConfig `json:"collab,omitempty"`

	Identities map[string]HostingIdentityConfig `json:"identities,omitempty"`

	Server        ServerConfig       `json:"server"`
	Storage       StorageConfig      `json:"storage"`
	Scheduler     SchedulerConfig    `json:"scheduler"`
	Webhook       WebhookConfig      `json:"webhook"`
	Network       NetworkConfig      `json:"network"`
	Agent         AgentConfig        `json:"agent"`
	Logging       LoggingConfig      `json:"logging"`
	Notifications NotificationConfig `json:"notifications"`
	Disclosure    DisclosureConfig   `json:"disclosure"`
	Tools         ToolPathsConfig    `json:"tools"`
	Daemon        DaemonConfig       `json:"daemon"`
	Package       PackageConfig      `json:"package"`
	Defaults      DefaultsConfig     `json:"defaults"`
	Instructions  InstructionsConfig `json:"instructions"`
	HITL          HITLConfig         `json:"hitl"`
	Roles         RoleConfigs        `json:"roles"`
	Providers     []ProviderConfig   `json:"providers,omitempty"`
	Projects      []ProjectRefConfig `json:"projects"`
}

// HITLConfig gates the mid-run human-in-the-loop feature: when Enabled, agents
// may pause mid-run to ask a human (by writing .looper/ask.json), the loop
// suspends as awaiting_human, and the question is posted to the configured source
// of truth, or to an explicitly scoped private Feishu test chat.
type HITLConfig struct {
	Enabled bool `json:"enabled"`
	// AnswerTransport selects how a mid-run question is delivered and how the
	// human's answer comes back: "github" (PR comment, the default), "respond"
	// (authenticated /respond API), or "feishu" (private test-chat dialogue).
	// Empty defaults to "github".
	AnswerTransport string            `json:"answerTransport,omitempty"`
	GitHub          *HITLGitHubConfig `json:"github,omitempty"`
	Feishu          *HITLFeishuConfig `json:"feishu,omitempty"`
}

// HITLFeishuConfig uses an already authenticated lark-cli. Chat membership is
// open to the collaborators invited into the task group; ownerOpenId is only
// attribution and the default reminder target.
type HITLFeishuConfig struct {
	// Inbound retains the legacy daemon cf-inbox transport. Empty selects the
	// collab/private bridge configuration below.
	Inbound string `json:"inbound,omitempty"`
	// Optional shared-app event inbox. When configured, collab polls this URL
	// instead of opening a competing Feishu WebSocket on every local instance.
	EventInboxURLEnv   string `json:"eventInboxUrlEnv,omitempty"`
	EventInboxTokenEnv string `json:"eventInboxTokenEnv,omitempty"`
	// ChatID is the default/fallback collaboration group. It may be empty when
	// autoCreateTaskChats is enabled; the collab host will create a default group
	// on first use and keep its id in the host state directory.
	ChatID string `json:"chatId,omitempty"`
	// OwnerOpenID is attribution only. It is optional and never limits who may
	// participate in a task thread.
	OwnerOpenID string `json:"ownerOpenId,omitempty"`
	// AutoCreateTaskChats creates one private group for each issue/module key.
	// Unscoped runs still use ChatID (or the persisted default group).
	AutoCreateTaskChats bool     `json:"autoCreateTaskChats,omitempty"`
	InviteOpenIDs       []string `json:"inviteOpenIds,omitempty"`
	ChatNamePrefix      string   `json:"chatNamePrefix,omitempty"`
	CLIPath             string   `json:"cliPath,omitempty"`
}

// HITLGitHubConfig tunes the GitHub PR-comment HITL transport.
type HITLGitHubConfig struct {
	// AwaitingLabel marks a PR whose loop is waiting on a human. Empty defaults to
	// "looper:awaiting-human".
	AwaitingLabel string `json:"awaitingLabel,omitempty"`
	// MentionLogins are GitHub logins to /cc on an ask so a human is notified.
	MentionLogins []string `json:"mentionLogins,omitempty"`
	// AnswerAuthors, when non-empty, restricts who may answer to these logins.
	// Empty means any non-bot commenter.
	AnswerAuthors []string `json:"answerAuthors,omitempty"`
}

type PartialServerConfig struct {
	Host       *string   `json:"host,omitempty"`
	Port       *int      `json:"port,omitempty"`
	BaseURL    *string   `json:"baseUrl,omitempty"`
	AuthMode   *AuthMode `json:"authMode,omitempty"`
	LocalToken *string   `json:"localToken,omitempty"`
}

type PartialStorageConfig struct {
	Mode      *string `json:"mode,omitempty"`
	DBPath    *string `json:"dbPath,omitempty"`
	BackupDir *string `json:"backupDir,omitempty"`
}

type PartialSchedulerConfig struct {
	PollIntervalSeconds      *int `json:"pollIntervalSeconds,omitempty"`
	MaxConcurrentRuns        *int `json:"maxConcurrentRuns,omitempty"`
	RetryMaxAttempts         *int `json:"retryMaxAttempts,omitempty"`
	RetryBaseDelayMS         *int `json:"retryBaseDelayMs,omitempty"`
	InfraRetryBudgetSeconds  *int `json:"infraRetryBudgetSeconds,omitempty"`
	SlowLaneWarnThresholdMS  *int `json:"slowLaneWarnThresholdMs,omitempty"`
	DiscoveryCacheTTLSeconds *int `json:"discoveryCacheTtlSeconds,omitempty"`
}

type PartialWebhookConfig struct {
	Enabled                     *bool        `json:"enabled,omitempty"`
	Mode                        *WebhookMode `json:"mode,omitempty"`
	ListenPort                  *int         `json:"listenPort,omitempty"`
	PublicBaseURL               *string      `json:"publicBaseUrl,omitempty"`
	FallbackPollIntervalSeconds *int         `json:"fallbackPollIntervalSeconds,omitempty"`
}

type PartialAgentConfig struct {
	Vendor       *AgentVendor                    `json:"vendor,omitempty"`
	Model        *string                         `json:"model,omitempty"`
	Profiles     map[string]AgentBindingConfig   `json:"profiles,omitempty"`
	Params       map[string]any                  `json:"params,omitempty"`
	Env          map[string]string               `json:"env,omitempty"`
	Timeouts     *PartialAgentTimeoutConfig      `json:"timeouts,omitempty"`
	NativeResume *PartialAgentNativeResumeConfig `json:"nativeResume,omitempty"`
}

type PartialAgentNativeResumeConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
}

type PartialAgentTimeoutConfig struct {
	PlannerSeconds  *int `json:"plannerSeconds,omitempty"`
	WorkerSeconds   *int `json:"workerSeconds,omitempty"`
	ReviewerSeconds *int `json:"reviewerSeconds,omitempty"`
	FixerSeconds    *int `json:"fixerSeconds,omitempty"`

	PlannerIdleTimeoutSeconds  *int `json:"plannerIdleTimeoutSeconds,omitempty"`
	PlannerMaxRuntimeSeconds   *int `json:"plannerMaxRuntimeSeconds,omitempty"`
	WorkerIdleTimeoutSeconds   *int `json:"workerIdleTimeoutSeconds,omitempty"`
	WorkerMaxRuntimeSeconds    *int `json:"workerMaxRuntimeSeconds,omitempty"`
	ReviewerIdleTimeoutSeconds *int `json:"reviewerIdleTimeoutSeconds,omitempty"`
	ReviewerMaxRuntimeSeconds  *int `json:"reviewerMaxRuntimeSeconds,omitempty"`
	FixerIdleTimeoutSeconds    *int `json:"fixerIdleTimeoutSeconds,omitempty"`
	FixerMaxRuntimeSeconds     *int `json:"fixerMaxRuntimeSeconds,omitempty"`
}

type PartialNotificationConfig struct {
	InApp     *bool                               `json:"inApp,omitempty"`
	Osascript *PartialOsascriptNotificationConfig `json:"osascript,omitempty"`
	Webhook   *PartialWebhookNotificationConfig   `json:"webhook,omitempty"`
}

type PartialDisclosureConfig struct {
	Enabled      *bool                            `json:"enabled,omitempty"`
	IncludeAgent *bool                            `json:"includeAgent,omitempty"`
	IncludeOS    *bool                            `json:"includeOS,omitempty"`
	Channels     *PartialDisclosureChannelsConfig `json:"channels,omitempty"`
}

type PartialDisclosureChannelsConfig struct {
	GitCommit            *bool `json:"gitCommit,omitempty"`
	PullRequest          *bool `json:"pullRequest,omitempty"`
	IssueComment         *bool `json:"issueComment,omitempty"`
	ReviewComment        *bool `json:"reviewComment,omitempty"`
	InlineCommentVisible *bool `json:"inlineCommentVisible,omitempty"`
}

type PartialOsascriptNotificationConfig struct {
	Enabled               *bool                     `json:"enabled,omitempty"`
	SoundForLevels        *[]NotificationSoundLevel `json:"soundForLevels,omitempty"`
	ThrottleWindowSeconds *int                      `json:"throttleWindowSeconds,omitempty"`
}

type PartialWebhookNotificationConfig struct {
	VerificationTokenEnv  *string                   `json:"verificationTokenEnv,omitempty"`
	Enabled               *bool                     `json:"enabled,omitempty"`
	URLEnv                *string                   `json:"urlEnv,omitempty"`
	Format                *string                   `json:"format,omitempty"`
	Levels                *[]NotificationSoundLevel `json:"levels,omitempty"`
	ThrottleWindowSeconds *int                      `json:"throttleWindowSeconds,omitempty"`
	Mode                  *string                   `json:"mode,omitempty"`
	AppIDEnv              *string                   `json:"appIdEnv,omitempty"`
	AppSecretEnv          *string                   `json:"appSecretEnv,omitempty"`
	ChatID                *string                   `json:"chatId,omitempty"`
	MentionOpenIds        *[]string                 `json:"mentionOpenIds,omitempty"`
}

type PartialLoggingConfig struct {
	Level     *LogLevel `json:"level,omitempty"`
	MaxSizeMB *int      `json:"maxSizeMB,omitempty"`
	MaxFiles  *int      `json:"maxFiles,omitempty"`
}

type PartialToolPathsConfig struct {
	GitPath       *string `json:"gitPath,omitempty"`
	GHPath        *string `json:"ghPath,omitempty"`
	LooperPath    *string `json:"looperPath,omitempty"`
	OsascriptPath *string `json:"osascriptPath,omitempty"`
	PlanePath     *string `json:"planePath,omitempty"`
	BrowserPath   *string `json:"browserPath,omitempty"`
}

type PartialDaemonConfig struct {
	Mode                   *DaemonMode                    `json:"mode,omitempty"`
	RestartPolicy          *DaemonRestartPolicy           `json:"restartPolicy,omitempty"`
	RestartThrottleSeconds *int                           `json:"restartThrottleSeconds,omitempty"`
	PlistPath              *string                        `json:"plistPath,omitempty"`
	LogDir                 *string                        `json:"logDir,omitempty"`
	ShutdownTimeoutMS      *int                           `json:"shutdownTimeoutMs,omitempty"`
	WorkingDirectory       *string                        `json:"workingDirectory,omitempty"`
	Environment            map[string]string              `json:"environment,omitempty"`
	WorktreeCleanup        *PartialWorktreeCleanupConfig  `json:"worktreeCleanup,omitempty"`
	DiskBackpressure       *PartialDiskBackpressureConfig `json:"diskBackpressure,omitempty"`
}

type PartialWorktreeCleanupConfig struct {
	Enabled        *bool   `json:"enabled,omitempty"`
	Interval       *string `json:"interval,omitempty"`
	RetentionDays  *int    `json:"retentionDays,omitempty"`
	MaxPerTick     *int    `json:"maxPerTick,omitempty"`
	IncludeOrphans *bool   `json:"includeOrphans,omitempty"`
	DryRun         *bool   `json:"dryRun,omitempty"`
}

type PartialDiskBackpressureConfig struct {
	Enabled              *bool    `json:"enabled,omitempty"`
	Path                 *string  `json:"path,omitempty"`
	HighWatermarkPercent *float64 `json:"highWatermarkPercent,omitempty"`
	HardStopPercent      *float64 `json:"hardStopPercent,omitempty"`
}

type PartialPackageConfig struct {
	Distribution               *string `json:"distribution,omitempty"`
	AutoUpgradeEnabled         *bool   `json:"autoUpgradeEnabled,omitempty"`
	AutoMigrateOnStartup       *bool   `json:"autoMigrateOnStartup,omitempty"`
	RequireBackupBeforeMigrate *bool   `json:"requireBackupBeforeMigrate,omitempty"`
}

type PartialNetworkConfig struct {
	Enrolled         *bool   `json:"enrolled,omitempty"`
	LoopernetBaseURL *string `json:"loopernetBaseUrl,omitempty"`
	NodeName         *string `json:"nodeName,omitempty"`
	GitHubLogin      *string `json:"githubLogin,omitempty"`
	GitHubUserID     *int64  `json:"githubUserId,omitempty"`
}

type PartialDefaultsLoopConfig struct {
	QuietPeriodSeconds *int `json:"quietPeriodSeconds,omitempty"`
}

type PartialDefaultsConfig struct {
	BaseBranch         *string                    `json:"baseBranch,omitempty"`
	AllowAutoCommit    *bool                      `json:"allowAutoCommit,omitempty"`
	AllowAutoPush      *bool                      `json:"allowAutoPush,omitempty"`
	AllowAutoApprove   *bool                      `json:"allowAutoApprove,omitempty"`
	AllowAutoMerge     *bool                      `json:"allowAutoMerge,omitempty"`
	AllowRiskyFixes    *bool                      `json:"allowRiskyFixes,omitempty"`
	FixAllPullRequests *bool                      `json:"fixAllPullRequests,omitempty"`
	OpenPRStrategy     *OpenPRStrategy            `json:"openPrStrategy,omitempty"`
	AddSnapshotMode    *AddSnapshotMode           `json:"addSnapshotMode,omitempty"`
	Loop               *PartialDefaultsLoopConfig `json:"loop,omitempty"`
	WorkerShepherd     *bool                      `json:"workerShepherd,omitempty"`
}

type PartialReviewerLoopConfig struct {
	EnabledByDefault          *bool `json:"enabledByDefault,omitempty"`
	QuietPeriodSeconds        *int  `json:"quietPeriodSeconds,omitempty"`
	MinPublishIntervalSeconds *int  `json:"minPublishIntervalSeconds,omitempty"`
	MaxIterationsPerPR        *int  `json:"maxIterationsPerPR,omitempty"`
	MaxIterationsPerHead      *int  `json:"maxIterationsPerHead,omitempty"`
	MaxWallClockSeconds       *int  `json:"maxWallClockSeconds,omitempty"`
	MaxConsecutiveFailures    *int  `json:"maxConsecutiveFailures,omitempty"`
	MaxAgentExecutionsPerPR   *int  `json:"maxAgentExecutionsPerPR,omitempty"`
	StopOnApproved            *bool `json:"stopOnApproved,omitempty"`
	StopOnReadyLabel          *bool `json:"stopOnReadyLabel,omitempty"`
	StopOnIdenticalOutput     *bool `json:"stopOnIdenticalOutput,omitempty"`
	MaxPublishesPerPR         *int  `json:"maxPublishesPerPR,omitempty"`
}

type PartialReviewerConfig struct {
	Loop                    *PartialReviewerLoopConfig              `json:"loop,omitempty"`
	Retry                   *PartialReviewerRetryConfig             `json:"retry,omitempty"`
	Scope                   *ReviewerScope                          `json:"scope,omitempty"`
	PublishMode             *ReviewerPublishMode                    `json:"publishMode,omitempty"`
	ReviewEvents            *PartialReviewerReviewEventsConfig      `json:"reviewEvents,omitempty"`
	DetectDuplicateFindings *bool                                   `json:"detectDuplicateFindings,omitempty"`
	DedupeFindings          *bool                                   `json:"dedupeFindings,omitempty"`
	NativeResume            *PartialReviewerNativeResumeConfig      `json:"nativeResume,omitempty"`
	ThreadResolution        *PartialReviewerThreadResolutionConfig  `json:"threadResolution,omitempty"`
	RelatedFileGroups       *PartialReviewerRelatedFileGroupsConfig `json:"relatedFileGroups,omitempty"`
}

type PartialReviewerRelatedFileGroupsConfig struct {
	Enabled         *bool `json:"enabled,omitempty"`
	MinChangedFiles *int  `json:"minChangedFiles,omitempty"`
}

type PartialReviewerRetryConfig struct {
	EnhancedTransientClassification *bool     `json:"enhancedTransientClassification,omitempty"`
	ExtraTransientErrorPatterns     *[]string `json:"extraTransientErrorPatterns,omitempty"`
	RecoverExistingMatchedFailures  *bool     `json:"recoverExistingMatchedFailures,omitempty"`
	AutoRecoveryMaxAttempts         *int      `json:"autoRecoveryMaxAttempts,omitempty"`
	MaxDelayMS                      *int      `json:"maxDelayMs,omitempty"`
}

type PartialReviewerReviewEventsConfig struct {
	Clean    *ReviewerReviewEvent `json:"clean,omitempty"`
	Blocking *ReviewerReviewEvent `json:"blocking,omitempty"`
}

type PartialReviewerNativeResumeConfig struct {
	OnHeadChange               *bool `json:"onHeadChange,omitempty"`
	ReReviewPromptOnHeadChange *bool `json:"reReviewPromptOnHeadChange,omitempty"`
}

type PartialReviewerThreadResolutionConfig struct {
	Enabled                     *bool                                `json:"enabled,omitempty"`
	Mode                        *ReviewerThreadResolutionMode        `json:"mode,omitempty"`
	Scope                       *ReviewerThreadResolutionScope       `json:"scope,omitempty"`
	AutoResolve                 *ReviewerThreadResolutionAutoResolve `json:"autoResolve,omitempty"`
	RequireAuditComment         *bool                                `json:"requireAuditComment,omitempty"`
	RequireNewHeadSinceThread   *bool                                `json:"requireNewHeadSinceThread,omitempty"`
	RequireCurrentReviewRequest *bool                                `json:"requireCurrentReviewRequest,omitempty"`
	MaxThreadsPerRun            *int                                 `json:"maxThreadsPerRun,omitempty"`
}

type PartialReviewerAutoMergeConfig struct {
	Enabled                 *bool                      `json:"enabled,omitempty"`
	Strategy                *ReviewerAutoMergeStrategy `json:"strategy,omitempty"`
	RequireBranchProtection *bool                      `json:"requireBranchProtection,omitempty"`
	TransientRetries        *int                       `json:"transientRetries,omitempty"`
	Scope                   *ReviewerAutoMergeScope    `json:"scope,omitempty"`
}

type PartialInstructionsConfig struct {
	Enabled  *bool `json:"enabled,omitempty"`
	MaxBytes *int  `json:"maxBytes,omitempty"`
}

type PartialHITLConfig struct {
	Enabled         *bool                    `json:"enabled,omitempty"`
	AnswerTransport *string                  `json:"answerTransport,omitempty"`
	GitHub          *PartialHITLGitHubConfig `json:"github,omitempty"`
	Feishu          *HITLFeishuConfig        `json:"feishu,omitempty"`
}

type PartialHITLGitHubConfig struct {
	AwaitingLabel *string   `json:"awaitingLabel,omitempty"`
	MentionLogins *[]string `json:"mentionLogins,omitempty"`
	AnswerAuthors *[]string `json:"answerAuthors,omitempty"`
}

type PartialIssueRoleTriggersConfig struct {
	Labels                     *[]string  `json:"labels,omitempty"`
	LabelMode                  *LabelMode `json:"labelMode,omitempty"`
	RequireAssigneeCurrentUser *bool      `json:"requireAssigneeCurrentUser,omitempty"`
	PlaneAssigneeID            *string    `json:"planeAssigneeId,omitempty"`
}

type PartialPullRequestRoleTriggersConfig struct {
	IncludeDrafts        *bool `json:"includeDrafts,omitempty"`
	RequireReviewRequest *bool `json:"requireReviewRequest,omitempty"`
}

type PartialReviewerRoleTriggersConfig struct {
	IncludeDrafts        *bool      `json:"includeDrafts,omitempty"`
	RequireReviewRequest *bool      `json:"requireReviewRequest,omitempty"`
	EnableSelfReview     *bool      `json:"enableSelfReview,omitempty"`
	Labels               *[]string  `json:"labels,omitempty"`
	LabelMode            *LabelMode `json:"labelMode,omitempty"`
}

type PartialReviewerSpecReviewConfig struct {
	IncludeReviewingLabel *bool   `json:"includeReviewingLabel,omitempty"`
	ReviewingLabel        *string `json:"reviewingLabel,omitempty"`
	RequireHumanApproval  *bool   `json:"requireHumanApproval,omitempty"`
}

type PartialReviewerRoleDiscoveryConfig struct {
	AutoDiscovery    *bool                              `json:"autoDiscovery,omitempty"`
	Triggers         *PartialReviewerRoleTriggersConfig `json:"triggers,omitempty"`
	SpecReview       *PartialReviewerSpecReviewConfig   `json:"specReview,omitempty"`
	FollowUpInterval *string                            `json:"followUpInterval,omitempty"`
}

type PartialFixerRoleTriggersConfig struct {
	IncludeDrafts *bool              `json:"includeDrafts,omitempty"`
	AuthorFilter  *FixerAuthorFilter `json:"authorFilter,omitempty"`
	Labels        *[]string          `json:"labels,omitempty"`
	LabelMode     *LabelMode         `json:"labelMode,omitempty"`
}

type PartialPlannerRoleConfig struct {
	Identity             *string                         `json:"identity,omitempty"`
	AutoDiscovery        *bool                           `json:"autoDiscovery,omitempty"`
	Triggers             *PartialIssueRoleTriggersConfig `json:"triggers,omitempty"`
	Instructions         *string                         `json:"instructions,omitempty"`
	Agent                *RoleAgentConfig                `json:"agent,omitempty"`
	PreSpecDecisionGrill *bool                           `json:"preSpecDecisionGrill,omitempty"`
}

type PartialWorkerRoleConfig struct {
	Identity      *string                         `json:"identity,omitempty"`
	AutoDiscovery *bool                           `json:"autoDiscovery,omitempty"`
	Triggers      *PartialIssueRoleTriggersConfig `json:"triggers,omitempty"`
	Instructions  *string                         `json:"instructions,omitempty"`
	Agent         *RoleAgentConfig                `json:"agent,omitempty"`
}

type PartialReviewerRoleConfig struct {
	Nono         *ReviewerNonoConfig                 `json:"nono,omitempty"`
	Identity     *string                             `json:"identity,omitempty"`
	Discovery    *PartialReviewerRoleDiscoveryConfig `json:"discovery,omitempty"`
	Behavior     *PartialReviewerConfig              `json:"behavior,omitempty"`
	AutoMerge    *PartialReviewerAutoMergeConfig     `json:"autoMerge,omitempty"`
	Instructions *string                             `json:"instructions,omitempty"`
	Skills       *PartialReviewerSkillsConfig        `json:"skills,omitempty"`
	Agent        *RoleAgentConfig                    `json:"agent,omitempty"`

	AutoDiscovery *bool                              `json:"autoDiscovery,omitempty"`
	Triggers      *PartialReviewerRoleTriggersConfig `json:"triggers,omitempty"`
	SpecReview    *PartialReviewerSpecReviewConfig   `json:"specReview,omitempty"`
}

type PartialFixerLoopConfig struct {
	QuietPeriodSeconds *int `json:"quietPeriodSeconds,omitempty"`
	MaxPushesPerPR     *int `json:"maxPushesPerPR,omitempty"`
}

type PartialFixerBehaviorConfig struct {
	Loop *PartialFixerLoopConfig `json:"loop,omitempty"`
}

type PartialFixerRoleConfig struct {
	Identity      *string                         `json:"identity,omitempty"`
	AutoDiscovery *bool                           `json:"autoDiscovery,omitempty"`
	Triggers      *PartialFixerRoleTriggersConfig `json:"triggers,omitempty"`
	Behavior      *PartialFixerBehaviorConfig     `json:"behavior,omitempty"`
	Instructions  *string                         `json:"instructions,omitempty"`
	Agent         *RoleAgentConfig                `json:"agent,omitempty"`
}

type PartialCoordinatorTriageDispositionConfig struct {
	OutOfScopeLabel       *string `json:"outOfScopeLabel,omitempty"`
	UnclearLabel          *string `json:"unclearLabel,omitempty"`
	ReTriageOnAuthorReply *bool   `json:"reTriageOnAuthorReply,omitempty"`
}

type PartialCoordinatorTriageConfig struct {
	TriagedLabel    *string                                    `json:"triagedLabel,omitempty"`
	MaxIssueAgeDays *int                                       `json:"maxIssueAgeDays,omitempty"`
	MaxPerTick      *int                                       `json:"maxPerTick,omitempty"`
	Disposition     *PartialCoordinatorTriageDispositionConfig `json:"disposition,omitempty"`
}

type PartialCoordinatorDispatchHumanGateConfig struct {
	SlashCommands *[]string `json:"slashCommands,omitempty"`
	AllowedUsers  *[]string `json:"allowedUsers,omitempty"`
}

type PartialCoordinatorDispatchAutonomousConfig struct {
	DelayMinutes *int    `json:"delayMinutes,omitempty"`
	HoldLabel    *string `json:"holdLabel,omitempty"`
}

type PartialCoordinatorDispatchConfig struct {
	Mode       *string                                     `json:"mode,omitempty"`
	HumanGate  *PartialCoordinatorDispatchHumanGateConfig  `json:"humanGate,omitempty"`
	Autonomous *PartialCoordinatorDispatchAutonomousConfig `json:"autonomous,omitempty"`
	AssignTo   *string                                     `json:"assignTo,omitempty"`
}

type PartialCoordinatorDependenciesConfig struct {
	Enabled           *bool `json:"enabled,omitempty"`
	APITimeoutSeconds *int  `json:"apiTimeoutSeconds,omitempty"`
	APIRetryAttempts  *int  `json:"apiRetryAttempts,omitempty"`
}

type PartialCoordinatorMergeWatchConfig struct {
	TransientRetries         *int    `json:"transientRetries,omitempty"`
	MaxIndeterminateDuration *string `json:"maxIndeterminateDuration,omitempty"`
}

type PartialCoordinatorRoleConfig struct {
	Identity     *string                               `json:"identity,omitempty"`
	Enabled      *bool                                 `json:"enabled,omitempty"`
	PollInterval *string                               `json:"pollInterval,omitempty"`
	Triage       *PartialCoordinatorTriageConfig       `json:"triage,omitempty"`
	Dispatch     *PartialCoordinatorDispatchConfig     `json:"dispatch,omitempty"`
	Dependencies *PartialCoordinatorDependenciesConfig `json:"dependencies,omitempty"`
	MergeWatch   *PartialCoordinatorMergeWatchConfig   `json:"mergeWatch,omitempty"`
}

type PartialRoleConfigs struct {
	Planner     *PartialPlannerRoleConfig     `json:"planner,omitempty"`
	Reviewer    *PartialReviewerRoleConfig    `json:"reviewer,omitempty"`
	Fixer       *PartialFixerRoleConfig       `json:"fixer,omitempty"`
	Worker      *PartialWorkerRoleConfig      `json:"worker,omitempty"`
	Coordinator *PartialCoordinatorRoleConfig `json:"coordinator,omitempty"`
	// Deprecated: sweeper was retired and is ignored when present in older configs.
	Sweeper *map[string]any `json:"sweeper,omitempty"`
}

type PartialConfig struct {
	Collab *CollabConfig `json:"collab,omitempty"`

	Identities *map[string]HostingIdentityConfig `json:"identities,omitempty"`

	Server         *PartialServerConfig       `json:"server,omitempty"`
	Storage        *PartialStorageConfig      `json:"storage,omitempty"`
	Scheduler      *PartialSchedulerConfig    `json:"scheduler,omitempty"`
	Webhook        *PartialWebhookConfig      `json:"webhook,omitempty"`
	Network        *PartialNetworkConfig      `json:"network,omitempty"`
	Agent          *PartialAgentConfig        `json:"agent,omitempty"`
	Logging        *PartialLoggingConfig      `json:"logging,omitempty"`
	Notifications  *PartialNotificationConfig `json:"notifications,omitempty"`
	Disclosure     *PartialDisclosureConfig   `json:"disclosure,omitempty"`
	Tools          *PartialToolPathsConfig    `json:"tools,omitempty"`
	Daemon         *PartialDaemonConfig       `json:"daemon,omitempty"`
	Package        *PartialPackageConfig      `json:"package,omitempty"`
	Defaults       *PartialDefaultsConfig     `json:"defaults,omitempty"`
	LegacyReviewer *PartialReviewerConfig     `json:"reviewer,omitempty"`
	Instructions   *PartialInstructionsConfig `json:"instructions,omitempty"`
	HITL           *PartialHITLConfig         `json:"hitl,omitempty"`
	Roles          *PartialRoleConfigs        `json:"roles,omitempty"`
	Providers      *[]PartialProviderConfig   `json:"providers,omitempty"`
	Projects       *[]PartialProjectRefConfig `json:"projects,omitempty"`
}
