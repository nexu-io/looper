package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

var networkNodeNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
var planeMemberIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var environmentNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var agentProfileIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type ValidationIssue struct {
	Path    string
	Message string
}

type ConfigValidationError struct {
	Issues []ValidationIssue
}

type ValidateOptions struct {
	DefaultWorktreeRoot string
}

func (err *ConfigValidationError) Error() string {
	if err == nil || len(err.Issues) == 0 {
		return "config validation failed"
	}

	details := make([]string, 0, len(err.Issues))
	for _, issue := range err.Issues {
		details = append(details, strings.TrimSpace(issue.Path+" "+issue.Message))
	}
	return "config validation failed: " + strings.Join(details, "; ")
}

func Validate(config Config) error {
	return ValidateWithOptions(config, ValidateOptions{})
}

func ValidateWithOptions(config Config, options ValidateOptions) error {
	issues := make([]ValidationIssue, 0)
	if nono := config.Roles.Reviewer.Nono; nono != nil {
		if !filepath.IsAbs(nono.Profile) {
			issues = append(issues, ValidationIssue{Path: "roles.reviewer.nono.profile", Message: "must be an absolute path to an operator-owned nono profile"})
		}
	}
	for i, project := range config.Projects {
		if project.Roles != nil && project.Roles.Reviewer != nil && project.Roles.Reviewer.Nono != nil {
			issues = append(issues, ValidationIssue{Path: fmt.Sprintf("projects[%d].roles.reviewer.nono", i), Message: "is global-only; configure roles.reviewer.nono"})
		}
	}

	if config.Server.Host == "" {
		issues = append(issues, ValidationIssue{Path: "server.host", Message: "must be a non-empty string"})
	}

	if config.Server.Port < 1 || config.Server.Port > 65535 {
		issues = append(issues, ValidationIssue{Path: "server.port", Message: "must be an integer between 1 and 65535"})
	}

	if !isValidAuthMode(config.Server.AuthMode) {
		issues = append(issues, ValidationIssue{Path: "server.authMode", Message: fmt.Sprintf("must be one of: %s, %s", AuthModeNone, AuthModeLocalToken)})
	}

	if config.Server.AuthMode == AuthModeLocalToken && isNilOrEmptyString(config.Server.LocalToken) {
		issues = append(issues, ValidationIssue{Path: "server.localToken", Message: "is required when authMode is local-token"})
	}

	if config.Storage.Mode != "sqlite" {
		issues = append(issues, ValidationIssue{Path: "storage.mode", Message: "must be sqlite"})
	}

	if config.Storage.DBPath == "" {
		issues = append(issues, ValidationIssue{Path: "storage.dbPath", Message: "must be a non-empty path"})
	}

	if config.Scheduler.PollIntervalSeconds < 10 {
		issues = append(issues, ValidationIssue{Path: "scheduler.pollIntervalSeconds", Message: "must be an integer >= 10"})
	}

	if config.Scheduler.MaxConcurrentRuns < 1 {
		issues = append(issues, ValidationIssue{Path: "scheduler.maxConcurrentRuns", Message: "must be a positive integer"})
	}

	if config.Scheduler.RetryMaxAttempts == 0 || config.Scheduler.RetryMaxAttempts < -1 {
		issues = append(issues, ValidationIssue{Path: "scheduler.retryMaxAttempts", Message: "must be -1 or a positive integer"})
	}

	if config.Scheduler.RetryBaseDelayMS < 1 {
		issues = append(issues, ValidationIssue{Path: "scheduler.retryBaseDelayMs", Message: "must be a positive integer"})
	}

	if config.Scheduler.InfraRetryBudgetSeconds < 0 {
		issues = append(issues, ValidationIssue{Path: "scheduler.infraRetryBudgetSeconds", Message: "must be an integer >= 0"})
	}

	if config.Scheduler.SlowLaneWarnThresholdMS < 1 {
		issues = append(issues, ValidationIssue{Path: "scheduler.slowLaneWarnThresholdMs", Message: "must be a positive integer"})
	}

	if config.Scheduler.DiscoveryCacheTTLSeconds < 0 {
		issues = append(issues, ValidationIssue{Path: "scheduler.discoveryCacheTtlSeconds", Message: "must be an integer >= 0"})
	}

	answerTransport := strings.ToLower(strings.TrimSpace(config.HITL.AnswerTransport))
	if answerTransport != "" && answerTransport != "github" && answerTransport != "respond" && answerTransport != "feishu" {
		issues = append(issues, ValidationIssue{Path: "hitl.answerTransport", Message: "must be github, respond, or feishu"})
	}
	if answerTransport == "feishu" {
		fs := config.HITL.Feishu
		if fs == nil {
			issues = append(issues, ValidationIssue{Path: "hitl.answerTransport", Message: "feishu requires hitl.feishu"})
		} else {
			if strings.TrimSpace(fs.ChatID) != "" && !strings.HasPrefix(fs.ChatID, "oc_") {
				issues = append(issues, ValidationIssue{Path: "hitl.feishu.chatId", Message: "must be a Feishu chat id (oc_...) when set"})
			}
			if strings.TrimSpace(fs.OwnerOpenID) != "" && !strings.HasPrefix(fs.OwnerOpenID, "ou_") {
				issues = append(issues, ValidationIssue{Path: "hitl.feishu.ownerOpenId", Message: "must be a Feishu open_id (ou_...) when set"})
			}
			if strings.TrimSpace(fs.ChatID) == "" && !fs.AutoCreateTaskChats && strings.TrimSpace(fs.Inbound) == "" {
				issues = append(issues, ValidationIssue{Path: "hitl.feishu", Message: "set chatId or enable autoCreateTaskChats"})
			}
			if inbound := strings.TrimSpace(fs.Inbound); inbound != "" {
				if !strings.EqualFold(inbound, "cf-inbox") {
					issues = append(issues, ValidationIssue{Path: "hitl.feishu.inbound", Message: "must be cf-inbox when set"})
				}
				if strings.TrimSpace(fs.EventInboxURLEnv) == "" {
					issues = append(issues, ValidationIssue{Path: "hitl.feishu.eventInboxUrlEnv", Message: "is required for cf-inbox"})
				}
				if strings.TrimSpace(fs.EventInboxTokenEnv) == "" {
					issues = append(issues, ValidationIssue{Path: "hitl.feishu.eventInboxTokenEnv", Message: "is required for cf-inbox"})
				}
			}
			for i, id := range fs.InviteOpenIDs {
				if strings.TrimSpace(id) != "" && !strings.HasPrefix(id, "ou_") {
					issues = append(issues, ValidationIssue{Path: fmt.Sprintf("hitl.feishu.inviteOpenIds[%d]", i), Message: "must be a Feishu open_id (ou_...)"})
				}
			}
		}
	}

	if config.Webhook.FallbackPollIntervalSeconds < 60 {
		issues = append(issues, ValidationIssue{Path: "webhook.fallbackPollIntervalSeconds", Message: "must be an integer >= 60"})
	}
	if !isValidWebhookMode(config.Webhook.Mode) {
		issues = append(issues, ValidationIssue{Path: "webhook.mode", Message: fmt.Sprintf("must be one of: %s, %s", WebhookModeGHForward, WebhookModeTunnel)})
	}
	if config.Webhook.Enabled && webhookModeRequiresTunnelConfig(config, nil) {
		validateWebhookTunnelConfig(config.Webhook, "webhook", &issues)
	}

	if config.Agent.Vendor != nil && !isValidAgentVendor(*config.Agent.Vendor) {
		issues = append(issues, ValidationIssue{Path: "agent.vendor", Message: agentVendorValidationMessage()})
	}
	validateAgentProfiles(config.Agent.Profiles, &issues)
	validateRoleAgentBindings(config, &issues)
	validateEnvironmentNames(config.Agent.Env, "agent.env", &issues)
	validateAgentTimeouts(config.Agent.Timeouts, "agent.timeouts", &issues)

	if !isValidLogLevel(config.Logging.Level) {
		issues = append(issues, ValidationIssue{Path: "logging.level", Message: fmt.Sprintf("must be one of: %s, %s, %s, %s", LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError)})
	}

	if config.Logging.MaxSizeMB < 1 {
		issues = append(issues, ValidationIssue{Path: "logging.maxSizeMB", Message: "must be a positive integer"})
	}

	if config.Logging.MaxFiles < 1 {
		issues = append(issues, ValidationIssue{Path: "logging.maxFiles", Message: "must be a positive integer"})
	}

	if config.Notifications.Osascript.ThrottleWindowSeconds < 1 {
		issues = append(issues, ValidationIssue{Path: "notifications.osascript.throttleWindowSeconds", Message: "must be a positive integer"})
	}

	for _, level := range config.Notifications.Osascript.SoundForLevels {
		if !isValidNotificationSoundLevel(level) {
			issues = append(issues, ValidationIssue{Path: "notifications.osascript.soundForLevels", Message: fmt.Sprintf("contains unsupported value: %s", level)})
		}
	}

	switch strings.TrimSpace(config.Notifications.Webhook.Mode) {
	case "", "webhook":
	case "app":
		if config.Notifications.Webhook.Enabled {
			if strings.TrimSpace(config.Notifications.Webhook.AppIDEnv) == "" {
				issues = append(issues, ValidationIssue{Path: "notifications.webhook.appIdEnv", Message: "is required when notifications.webhook.mode is app"})
			}
			if strings.TrimSpace(config.Notifications.Webhook.AppSecretEnv) == "" {
				issues = append(issues, ValidationIssue{Path: "notifications.webhook.appSecretEnv", Message: "is required when notifications.webhook.mode is app"})
			}
			if strings.TrimSpace(config.Notifications.Webhook.ChatID) == "" {
				issues = append(issues, ValidationIssue{Path: "notifications.webhook.chatId", Message: "is required when notifications.webhook.mode is app"})
			}
		}
	default:
		issues = append(issues, ValidationIssue{Path: "notifications.webhook.mode", Message: "must be one of: webhook, app"})
	}

	if !isValidDaemonMode(config.Daemon.Mode) {
		issues = append(issues, ValidationIssue{Path: "daemon.mode", Message: fmt.Sprintf("must be one of: %s, %s", DaemonModeForeground, DaemonModeLaunchd)})
	}
	validateEnvironmentNames(config.Daemon.Environment, "daemon.environment", &issues)

	if !isValidDaemonRestartPolicy(config.Daemon.RestartPolicy) {
		issues = append(issues, ValidationIssue{Path: "daemon.restartPolicy", Message: fmt.Sprintf("must be one of: %s, %s, %s", DaemonRestartNever, DaemonRestartOnFailure, DaemonRestartAlways)})
	}

	if config.Daemon.RestartThrottleSeconds < 1 {
		issues = append(issues, ValidationIssue{Path: "daemon.restartThrottleSeconds", Message: "must be a positive integer"})
	}

	if config.Daemon.LogDir == "" {
		issues = append(issues, ValidationIssue{Path: "daemon.logDir", Message: "must be a non-empty path"})
	}

	if config.Daemon.ShutdownTimeoutMS < 1 {
		issues = append(issues, ValidationIssue{Path: "daemon.shutdownTimeoutMs", Message: "must be a positive integer"})
	}

	if config.Daemon.WorkingDirectory == "" {
		issues = append(issues, ValidationIssue{Path: "daemon.workingDirectory", Message: "must be a non-empty path"})
	}
	validateWorktreeCleanupConfig(config.Daemon.WorktreeCleanup, "daemon.worktreeCleanup", &issues)
	validateDiskBackpressureConfig(config.Daemon.DiskBackpressure, "daemon.diskBackpressure", &issues)

	if strings.TrimSpace(config.Package.Distribution) == "" {
		issues = append(issues, ValidationIssue{Path: "package.distribution", Message: "must be a non-empty string"})
	}

	if config.Defaults.BaseBranch == "" {
		issues = append(issues, ValidationIssue{Path: "defaults.baseBranch", Message: "must be a non-empty string"})
	}

	if !isValidOpenPRStrategy(config.Defaults.OpenPRStrategy) {
		issues = append(issues, ValidationIssue{Path: "defaults.openPrStrategy", Message: fmt.Sprintf("must be one of: %s, %s, %s", OpenPRStrategyAllDone, OpenPRStrategyFirstCommit, OpenPRStrategyManual)})
	}

	if !isValidAddSnapshotMode(config.Defaults.AddSnapshotMode) {
		issues = append(issues, ValidationIssue{Path: "defaults.addSnapshotMode", Message: fmt.Sprintf("must be one of: %s, %s, %s", AddSnapshotModeAsync, AddSnapshotModeFull, AddSnapshotModeOff)})
	}

	validateQuietPeriodSeconds(config.Defaults.Loop.QuietPeriodSeconds, "defaults.loop.quietPeriodSeconds", &issues)
	validateQuietPeriodSeconds(config.Roles.Reviewer.Behavior.Loop.QuietPeriodSeconds, "roles.reviewer.behavior.loop.quietPeriodSeconds", &issues)
	validateQuietPeriodSeconds(config.Roles.Fixer.Behavior.Loop.QuietPeriodSeconds, "roles.fixer.behavior.loop.quietPeriodSeconds", &issues)
	if config.Roles.Reviewer.Behavior.Loop.MinPublishIntervalSeconds < 0 {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.loop.minPublishIntervalSeconds", Message: "must be an integer >= 0"})
	}
	validateReviewFixBudgetCap(config.Roles.Reviewer.Behavior.Loop.MaxPublishesPerPR, "roles.reviewer.behavior.loop.maxPublishesPerPR", &issues)
	validateReviewFixBudgetCap(config.Roles.Fixer.Behavior.Loop.MaxPushesPerPR, "roles.fixer.behavior.loop.maxPushesPerPR", &issues)
	if config.Roles.Reviewer.Behavior.Retry.AutoRecoveryMaxAttempts < 1 {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.retry.autoRecoveryMaxAttempts", Message: "must be a positive integer"})
	}
	if config.Roles.Reviewer.Behavior.Retry.MaxDelayMS < 1 {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.retry.maxDelayMs", Message: "must be a positive integer"})
	}
	for index, pattern := range config.Roles.Reviewer.Behavior.Retry.ExtraTransientErrorPatterns {
		if strings.TrimSpace(pattern) == "" {
			issues = append(issues, ValidationIssue{Path: fmt.Sprintf("roles.reviewer.behavior.retry.extraTransientErrorPatterns[%d]", index), Message: "must be a non-empty string"})
		}
	}
	if !isValidReviewerScope(config.Roles.Reviewer.Behavior.Scope) {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.scope", Message: fmt.Sprintf("must be one of: %s, %s, %s", ReviewerScopeFullPR, ReviewerScopeChangedFiles, ReviewerScopeChangedRanges)})
	}
	if config.Roles.Reviewer.Behavior.PublishMode != ReviewerPublishModeSingleReview && config.Roles.Reviewer.Behavior.PublishMode != ReviewerPublishModeSummaryComment {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.publishMode", Message: fmt.Sprintf("must be %s or %s", ReviewerPublishModeSingleReview, ReviewerPublishModeSummaryComment)})
	}
	if config.Roles.Reviewer.Behavior.RelatedFileGroups.MinChangedFiles < 1 {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.relatedFileGroups.minChangedFiles", Message: "must be a positive integer"})
	}
	if !isValidReviewerThreadResolutionMode(config.Roles.Reviewer.Behavior.ThreadResolution.Mode) {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.threadResolution.mode", Message: fmt.Sprintf("must be one of: %s, %s, %s, %s", ReviewerThreadResolutionModeReportOnly, ReviewerThreadResolutionModeCommentOnly, ReviewerThreadResolutionModeSuggestResolution, ReviewerThreadResolutionModeResolveObjective)})
	}
	if config.Roles.Reviewer.Behavior.ThreadResolution.Scope != ReviewerThreadResolutionScopeLooperAuthoredOnly {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.threadResolution.scope", Message: fmt.Sprintf("must be %s", ReviewerThreadResolutionScopeLooperAuthoredOnly)})
	}
	if config.Roles.Reviewer.Behavior.ThreadResolution.AutoResolve != ReviewerThreadResolutionAutoResolveObjectiveOnly {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.threadResolution.autoResolve", Message: fmt.Sprintf("must be %s", ReviewerThreadResolutionAutoResolveObjectiveOnly)})
	}
	if config.Roles.Reviewer.Behavior.ThreadResolution.MaxThreadsPerRun < 1 {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.threadResolution.maxThreadsPerRun", Message: "must be a positive integer"})
	}
	if config.Roles.Reviewer.Behavior.ThreadResolution.Mode == ReviewerThreadResolutionModeResolveObjective && !config.Roles.Reviewer.Behavior.ThreadResolution.RequireAuditComment {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.threadResolution.requireAuditComment", Message: "must be true when mode is resolve_objective"})
	}
	if !isValidReviewerAutoMergeStrategy(config.Roles.Reviewer.AutoMerge.Strategy) {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.autoMerge.strategy", Message: fmt.Sprintf("must be one of: %s, %s, %s", ReviewerAutoMergeStrategySquash, ReviewerAutoMergeStrategyMerge, ReviewerAutoMergeStrategyRebase)})
	}
	if config.Roles.Reviewer.AutoMerge.TransientRetries < 1 {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.autoMerge.transientRetries", Message: "must be a positive integer"})
	}
	if config.Roles.Reviewer.AutoMerge.Scope != ReviewerAutoMergeScopeLooperOnly {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.autoMerge.scope", Message: fmt.Sprintf("must be %s", ReviewerAutoMergeScopeLooperOnly)})
	}
	validateReviewerSkillsConfig(config.Roles.Reviewer.Skills, "roles.reviewer.skills", &issues)
	if config.Roles.Reviewer.Behavior.ReviewEvents.Clean != ReviewerReviewEventComment && config.Roles.Reviewer.Behavior.ReviewEvents.Clean != ReviewerReviewEventApprove {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.reviewEvents.clean", Message: fmt.Sprintf("must be one of: %s, %s", ReviewerReviewEventComment, ReviewerReviewEventApprove)})
	}
	if config.Roles.Reviewer.Behavior.ReviewEvents.Blocking != ReviewerReviewEventComment && config.Roles.Reviewer.Behavior.ReviewEvents.Blocking != ReviewerReviewEventRequestChanges {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.behavior.reviewEvents.blocking", Message: fmt.Sprintf("must be one of: %s, %s", ReviewerReviewEventComment, ReviewerReviewEventRequestChanges)})
	}

	validateInstructions(config, &issues)
	validateCoordinatorRoleConfig(config.Roles.Coordinator, "roles.coordinator", &issues)
	validateIssueRoleTriggers(config.Roles.Planner.Triggers, "roles.planner.triggers", &issues)
	validateIssueRoleTriggers(config.Roles.Worker.Triggers, "roles.worker.triggers", &issues)
	validateNoIssueRoleTriggerLabelOverlap(config.Roles.Planner, config.Roles.Worker, "", &issues)
	validateReviewerRoleTriggers(config.Roles.Reviewer.Discovery.Triggers, "roles.reviewer.discovery.triggers", &issues)
	validateFixerRoleTriggers(config.Roles.Fixer.Triggers, "roles.fixer.triggers", &issues)
	if config.Roles.Reviewer.Discovery.SpecReview.IncludeReviewingLabel && strings.TrimSpace(config.Roles.Reviewer.Discovery.SpecReview.ReviewingLabel) == "" {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.discovery.specReview.reviewingLabel", Message: "must be a non-empty string when includeReviewingLabel is true"})
	} else if config.Roles.Reviewer.Discovery.SpecReview.ReviewingLabel != strings.TrimSpace(config.Roles.Reviewer.Discovery.SpecReview.ReviewingLabel) {
		issues = append(issues, ValidationIssue{Path: "roles.reviewer.discovery.specReview.reviewingLabel", Message: "must not contain leading or trailing whitespace"})
	}
	validateReviewerFollowUpInterval(config.Roles.Reviewer.Discovery.FollowUpInterval, "roles.reviewer.discovery.followUpInterval", &issues)

	providerIDs := make(map[string]ProviderKind, len(config.Providers))
	for index, provider := range config.Providers {
		prefix := fmt.Sprintf("providers[%d]", index)
		if strings.TrimSpace(provider.ID) == "" {
			issues = append(issues, ValidationIssue{Path: prefix + ".id", Message: "must be a non-empty string"})
		} else if _, exists := providerIDs[provider.ID]; exists {
			issues = append(issues, ValidationIssue{Path: prefix + ".id", Message: fmt.Sprintf("duplicate provider id: %s", provider.ID)})
		} else {
			providerIDs[provider.ID] = provider.Kind
		}
		if !isValidProviderKind(provider.Kind) {
			issues = append(issues, ValidationIssue{Path: prefix + ".kind", Message: fmt.Sprintf("must be one of: %s, %s, %s", ProviderKindGitHub, ProviderKindForgejo, ProviderKindPlane)})
		}
		if provider.Kind == ProviderKindForgejo {
			if !isAbsoluteHTTPURL(provider.BaseURL) {
				issues = append(issues, ValidationIssue{Path: prefix + ".baseUrl", Message: "must be an absolute http(s) URL for forgejo providers"})
			}
			validateForgejoProviderAuth(config, provider, prefix, &issues)
		}
		if provider.Kind == ProviderKindPlane {
			if !isNilOrEmptyString(provider.WebBaseURL) && !IsHTTPOrigin(*provider.WebBaseURL) {
				issues = append(issues, ValidationIssue{Path: prefix + ".webBaseUrl", Message: "must be an http(s) origin without credentials, path, query or fragment"})
			}
			// baseUrl is optional (a default Plane host is used when omitted); if
			// provided it must be an absolute http(s) URL.
			if strings.TrimSpace(provider.BaseURL) != "" && !isAbsoluteHTTPURL(provider.BaseURL) {
				issues = append(issues, ValidationIssue{Path: prefix + ".baseUrl", Message: "must be an absolute http(s) URL for plane providers"})
			}
			if isNilOrEmptyString(provider.TokenEnv) {
				issues = append(issues, ValidationIssue{Path: prefix + ".tokenEnv", Message: "is required for plane providers (names the env var holding the Plane API key)"})
			}
			if isNilOrEmptyString(provider.Workspace) {
				issues = append(issues, ValidationIssue{Path: prefix + ".workspace", Message: "is required for plane providers (Plane workspace slug)"})
			}
			if isNilOrEmptyString(provider.ProjectID) {
				issues = append(issues, ValidationIssue{Path: prefix + ".projectId", Message: "is required for plane providers (Plane project UUID)"})
			}
			if strict := provider.StrictDispatch; strict != nil && strict.Enabled {
				if !isAbsoluteHTTPURL(strict.BaseURL) {
					issues = append(issues, ValidationIssue{Path: prefix + ".strictDispatch.baseUrl", Message: "must be the absolute Plane app API origin"})
				}
				if strict.NodeID == "" {
					issues = append(issues, ValidationIssue{Path: prefix + ".strictDispatch.nodeId", Message: "is required"})
				}
				if strict.BindingID == "" {
					issues = append(issues, ValidationIssue{Path: prefix + ".strictDispatch.bindingId", Message: "is required"})
				}
				if strict.KeyRevision == 0 {
					issues = append(issues, ValidationIssue{Path: prefix + ".strictDispatch.keyRevision", Message: "must be positive"})
				}
				if strict.PrivateKeyFile == "" {
					issues = append(issues, ValidationIssue{Path: prefix + ".strictDispatch.privateKeyFile", Message: "is required"})
				}
			}
		}
	}

	projectIDs := make(map[string]struct{}, len(config.Projects))
	projectRepos := make(map[string]int, len(config.Projects))
	for index, project := range config.Projects {
		prefix := fmt.Sprintf("projects[%d]", index)
		providerKind := ProviderKindGitHub
		if strings.TrimSpace(project.Provider) != "" {
			kind, exists := providerIDs[project.Provider]
			if !exists {
				issues = append(issues, ValidationIssue{Path: prefix + ".provider", Message: fmt.Sprintf("references unknown provider id: %s", project.Provider)})
			} else {
				providerKind = kind
			}
		}

		if project.ID == "" {
			issues = append(issues, ValidationIssue{Path: prefix + ".id", Message: "must be a non-empty string"})
		} else if !isValidConfiguredProjectID(project.ID) {
			issues = append(issues, ValidationIssue{Path: prefix + ".id", Message: getConfigProjectIDValidationMessage()})
		} else {
			if _, exists := projectIDs[project.ID]; exists {
				issues = append(issues, ValidationIssue{Path: prefix + ".id", Message: fmt.Sprintf("duplicate project id: %s", project.ID)})
			} else {
				projectIDs[project.ID] = struct{}{}
			}
		}

		if project.Name == "" {
			issues = append(issues, ValidationIssue{Path: prefix + ".name", Message: "must be a non-empty string"})
		}

		if project.RepoPath == "" {
			issues = append(issues, ValidationIssue{Path: prefix + ".repoPath", Message: "must be a non-empty path"})
		}
		if providerKind == ProviderKindForgejo {
			if strings.TrimSpace(project.Provider) == "" {
				issues = append(issues, ValidationIssue{Path: prefix + ".provider", Message: "is required for forgejo projects"})
			}
			if strings.TrimSpace(project.Repo) == "" {
				issues = append(issues, ValidationIssue{Path: prefix + ".repo", Message: "is required for forgejo projects"})
			}
		}
		if providerKind == ProviderKindPlane {
			if strings.TrimSpace(project.Provider) == "" {
				issues = append(issues, ValidationIssue{Path: prefix + ".provider", Message: "is required for plane projects"})
			}
			// repo names the GitHub code repository (owner/name) where pull
			// requests are opened; Plane only supplies the work-items.
			if strings.TrimSpace(project.Repo) == "" {
				issues = append(issues, ValidationIssue{Path: prefix + ".repo", Message: "is required for plane projects (the GitHub code repo, owner/name, where PRs are opened)"})
			}
		}
		if strings.TrimSpace(project.Repo) != "" {
			identity, resolved := ProjectRepositoryIdentity(config, project)
			if previousIndex, exists := projectRepos[identity.Key()]; resolved && exists {
				issues = append(issues, ValidationIssue{Path: prefix + ".repo", Message: fmt.Sprintf("duplicates projects[%d].repo: %s", previousIndex, project.Repo)})
			} else if resolved {
				projectRepos[identity.Key()] = index
			}
		}
		if project.Path != "" && project.RepoPath != "" && project.Path != project.RepoPath {
			issues = append(issues, ValidationIssue{Path: prefix + ".path", Message: "must match repoPath when both path and repoPath are set"})
		}
		if providerKind == ProviderKindForgejo && project.Webhook.Mode == WebhookModeGHForward {
			issues = append(issues, ValidationIssue{Path: prefix + ".webhook.mode", Message: "must be tunnel or omitted for forgejo projects; gh-forward is GitHub-only"})
		}
		if providerKind == ProviderKindForgejo && normalizeNetworkMode(project.Network.Mode) == NetworkModeRouted {
			issues = append(issues, ValidationIssue{Path: prefix + ".network.mode", Message: "must be off for forgejo projects; routed network mode is not supported"})
		}
		if !isValidWebhookModeOrEmpty(project.Webhook.Mode) {
			issues = append(issues, ValidationIssue{Path: prefix + ".webhook.mode", Message: fmt.Sprintf("must be one of: %s, %s", WebhookModeGHForward, WebhookModeTunnel)})
		}
		if baseURL := project.Webhook.CallbackBaseURL; baseURL != "" {
			path := prefix + ".webhook.callbackBaseUrl"
			if ProjectWebhookMode(config, project) != WebhookModeTunnel {
				issues = append(issues, ValidationIssue{Path: path, Message: "requires tunnel mode"})
			}
			parsed, err := url.Parse(baseURL)
			if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
				parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(baseURL, "#") {
				issues = append(issues, ValidationIssue{Path: path, Message: "must be an HTTPS URL without credentials, a query, or a fragment"})
			}
		}
		if !isValidNetworkMode(project.Network.Mode) {
			issues = append(issues, ValidationIssue{Path: prefix + ".network.mode", Message: fmt.Sprintf("must be one of: %s, %s", NetworkModeOff, NetworkModeRouted)})
		}
		if config.Webhook.Enabled && webhookModeRequiresTunnelConfig(config, &project) {
			validateWebhookTunnelConfig(config.Webhook, "webhook", &issues)
		}

		validateProjectRoleOverrides(project.Roles, prefix+".roles", config.Instructions.MaxBytes, &issues)
		validateProjectRoleAgentBindings(project.Roles, prefix+".roles", &issues)
		effectiveProjectRoles := ProjectRoleConfigs(config, project.ID)
		// A project override can put the worker back on the planner label with
		// requireAssigneeCurrentUser, recreating the double-dispatch the global guard
		// prevents. Re-run the overlap check on the effective roles when this project
		// actually overrides planner/worker (a plain project inherits the global roles
		// already checked above, so skip it to avoid re-reporting a global overlap).
		if project.Roles != nil && (project.Roles.Planner != nil || project.Roles.Worker != nil) {
			validateNoIssueRoleTriggerLabelOverlap(effectiveProjectRoles.Planner, effectiveProjectRoles.Worker, prefix+".", &issues)
		}
		for _, roleInstruction := range roleInstructions(effectiveProjectRoles) {
			if !projectRoleInstructionsConfigured(project.Roles, roleInstruction.role) {
				continue
			}
			path := fmt.Sprintf("%s.roles.%s.instructions", prefix, roleInstruction.role)
			validateInstructionText(path, roleInstruction.role, roleInstruction.text, config.Instructions.MaxBytes, &issues)
		}
		if effectiveProjectRoles.Reviewer.Discovery.SpecReview.IncludeReviewingLabel && strings.TrimSpace(effectiveProjectRoles.Reviewer.Discovery.SpecReview.ReviewingLabel) == "" {
			issues = append(issues, ValidationIssue{Path: prefix + ".roles.reviewer.discovery.specReview.reviewingLabel", Message: "must be a non-empty string when includeReviewingLabel is true"})
		}
		validateProductOwner(project.ProductOwner, prefix+".productOwner", &issues)
		validateFeishuActor(project.DesignOwner, prefix+".designOwner", &issues)
		validateFeishuActor(project.QA, prefix+".qa", &issues)
		validateFeishuActor(project.Owner, prefix+".owner", &issues)
		validateReviewerFollowUpInterval(effectiveProjectRoles.Reviewer.Discovery.FollowUpInterval, prefix+".roles.reviewer.discovery.followUpInterval", &issues)
		if project.Roles != nil && project.Roles.Reviewer != nil && project.Roles.Reviewer.Skills != nil {
			validateReviewerSkillsConfig(effectiveProjectRoles.Reviewer.Skills, prefix+".roles.reviewer.skills", &issues)
		}
		if project.Roles != nil && project.Roles.Coordinator != nil {
			validateCoordinatorRoleConfig(effectiveProjectRoles.Coordinator, prefix+".roles.coordinator", &issues)
		}
		if providerKind == ProviderKindForgejo {
			validateForgejoRoleCapabilities(effectiveProjectRoles, prefix, &issues)
		} else if effectiveProjectRoles.Reviewer.Behavior.PublishMode == ReviewerPublishModeSummaryComment {
			issues = append(issues, ValidationIssue{Path: prefix + ".roles.reviewer.behavior.publishMode", Message: "summary_comment is supported only for forgejo projects"})
		}
		if normalizeNetworkMode(project.Network.Mode) == NetworkModeRouted {
			validateRoutedProjectPrerequisites(config, effectiveProjectRoles, prefix, &issues)
		}
	}

	validateHostingIdentities(config, &issues)

	if len(issues) > 0 {
		return &ConfigValidationError{Issues: issues}
	}

	defaultWorktreeRoot := options.DefaultWorktreeRoot
	if defaultWorktreeRoot == "" {
		resolvedDefaultWorktreeRoot, err := DefaultWorktreeRoot()
		if err != nil {
			return fmt.Errorf("determine default worktree root: %w", err)
		}

		defaultWorktreeRoot = resolvedDefaultWorktreeRoot
	}

	ensureWritablePath(config.Storage.DBPath, writablePathFileParent, &issues, "storage.dbPath")
	ensureWritablePath(config.Daemon.LogDir, writablePathDirectory, &issues, "daemon.logDir")
	ensureWritablePath(config.Daemon.WorkingDirectory, writablePathDirectory, &issues, "daemon.workingDirectory")
	ensureWritablePath(defaultWorktreeRoot, writablePathDirectory, &issues, "defaults.worktreeRoot")

	if len(issues) > 0 {
		return &ConfigValidationError{Issues: issues}
	}

	return nil
}

func validateRoutedProjectPrerequisites(config Config, roles RoleConfigs, prefix string, issues *[]ValidationIssue) {
	if !config.Network.Enrolled {
		*issues = append(*issues, ValidationIssue{Path: "network.enrolled", Message: fmt.Sprintf("must be true when %s.network.mode is %s; join a Network or set the project back to %s", prefix, NetworkModeRouted, NetworkModeOff)})
	}
	parsedLoopernetURL, err := url.Parse(strings.TrimSpace(config.Network.LoopernetBaseURL))
	if err != nil || parsedLoopernetURL.Scheme == "" || parsedLoopernetURL.Host == "" {
		*issues = append(*issues, ValidationIssue{Path: "network.loopernetBaseUrl", Message: fmt.Sprintf("must be an absolute URL with a host when %s.network.mode is %s", prefix, NetworkModeRouted)})
	}
	if err := validateNetworkNodeName(config.Network.NodeName); err != nil {
		*issues = append(*issues, ValidationIssue{Path: "network.nodeName", Message: fmt.Sprintf("%v when %s.network.mode is %s", err, prefix, NetworkModeRouted)})
	}
	if config.Network.GitHubUserID < 0 {
		*issues = append(*issues, ValidationIssue{Path: "network.githubUserId", Message: "must be a positive integer when configured"})
	}
	if strings.TrimSpace(config.Network.GitHubLogin) == "" {
		*issues = append(*issues, ValidationIssue{Path: "network.githubLogin", Message: fmt.Sprintf("must be configured when %s.network.mode is %s so routed claims can fall back when numeric GitHub IDs are unavailable", prefix, NetworkModeRouted)})
	}
	if roles.Planner.AutoDiscovery {
		*issues = append(*issues, ValidationIssue{Path: prefix + ".roles.planner.autoDiscovery", Message: "must be false for routed projects; planner routed execution is not supported yet"})
	}
	if roles.Fixer.AutoDiscovery {
		*issues = append(*issues, ValidationIssue{Path: prefix + ".roles.fixer.autoDiscovery", Message: "must be false for routed projects; fixer routed execution is not supported yet"})
	}
}

func isValidNetworkMode(mode NetworkMode) bool {
	return normalizeNetworkMode(mode) == NetworkModeOff || normalizeNetworkMode(mode) == NetworkModeRouted
}

func validateForgejoProviderAuth(cfg Config, provider ProviderConfig, prefix string, issues *[]ValidationIssue) {
	auth := EffectiveProviderAuth(provider)
	switch auth {
	case ProviderAuthTea:
		if isNilOrEmptyString(provider.TeaLogin) {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".teaLogin", Message: "is required when auth is tea"})
		}
		if !isNilOrEmptyString(provider.TokenEnv) {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".tokenEnv", Message: "must be omitted when auth is tea"})
		}
	case ProviderAuthTokenEnv:
		if isNilOrEmptyString(provider.TokenEnv) {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".tokenEnv", Message: "is required when auth is token-env"})
		}
		if !isNilOrEmptyString(provider.TeaLogin) {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".teaLogin", Message: "must be omitted when auth is token-env"})
		}
	case "":
		if provider.Auth != "" {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".auth", Message: fmt.Sprintf("must be one of: %s, %s", ProviderAuthTokenEnv, ProviderAuthTea)})
		} else if !isNilOrEmptyString(provider.TokenEnv) && !isNilOrEmptyString(provider.TeaLogin) {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".auth", Message: "must be set explicitly when both tokenEnv and teaLogin are present"})
		} else if !forgejoProviderUsesOnlyHostingIdentities(cfg, provider) {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".auth", Message: fmt.Sprintf("must be %s (with tokenEnv) or %s (with teaLogin)", ProviderAuthTokenEnv, ProviderAuthTea)})
		}
	default:
		*issues = append(*issues, ValidationIssue{Path: prefix + ".auth", Message: fmt.Sprintf("must be one of: %s, %s", ProviderAuthTokenEnv, ProviderAuthTea)})
	}
}

func isValidProviderKind(kind ProviderKind) bool {
	return kind == ProviderKindGitHub || kind == ProviderKindForgejo || kind == ProviderKindPlane
}

func isAbsoluteHTTPURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

// IsHTTPOrigin validates a human-facing web origin without embedded credentials.
func IsHTTPOrigin(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil && (parsed.Path == "" || parsed.Path == "/") && parsed.RawQuery == "" && parsed.Fragment == ""
}

func validateForgejoRoleCapabilities(roles RoleConfigs, prefix string, issues *[]ValidationIssue) {
	if roles.Reviewer.Behavior.ThreadResolution.Enabled {
		*issues = append(*issues, ValidationIssue{Path: prefix + ".roles.reviewer.behavior.threadResolution.enabled", Message: "must be false for forgejo projects"})
	}
	if roles.Coordinator.Enabled {
		*issues = append(*issues, ValidationIssue{Path: prefix + ".roles.coordinator.enabled", Message: "must be false for forgejo projects"})
	}
	if roles.Reviewer.AutoMerge.Enabled && roles.Reviewer.Behavior.PublishMode == ReviewerPublishModeSummaryComment {
		*issues = append(*issues, ValidationIssue{Path: prefix + ".roles.reviewer.autoMerge.enabled", Message: "must be false when publishMode is summary_comment"})
	}
}

// ValidateForgejoRoleCapabilities rejects role settings that require GitHub-only
// APIs. Callers should apply the Forgejo project profile before validating so
// omitted project settings receive provider-compatible defaults.
func ValidateForgejoRoleCapabilities(roles RoleConfigs, prefix string) error {
	issues := make([]ValidationIssue, 0)
	validateForgejoRoleCapabilities(roles, prefix, &issues)
	if len(issues) == 0 {
		return nil
	}
	return &ConfigValidationError{Issues: issues}
}

func normalizeNetworkMode(mode NetworkMode) NetworkMode {
	switch strings.TrimSpace(string(mode)) {
	case "", string(NetworkModeOff):
		return NetworkModeOff
	case string(NetworkModeRouted):
		return NetworkModeRouted
	default:
		return mode
	}
}

func validateNetworkNodeName(nodeName string) error {
	trimmed := strings.TrimSpace(nodeName)
	if trimmed == "" {
		return fmt.Errorf("must be a non-empty string")
	}
	if trimmed != nodeName {
		return fmt.Errorf("must not contain leading or trailing whitespace")
	}
	if strings.Contains(trimmed, ":") {
		return fmt.Errorf("must not contain ':' so it can form looper:target:<node_name>")
	}
	if len(trimmed) > 32 {
		return fmt.Errorf("must be 32 characters or fewer so it can form looper:target:<node_name>")
	}
	if !networkNodeNamePattern.MatchString(trimmed) {
		return fmt.Errorf("must contain only letters, numbers, '.', '_' or '-' so it can form looper:target:<node_name>")
	}
	return nil
}

func validateWebhookTunnelConfig(config WebhookConfig, path string, issues *[]ValidationIssue) {
	if config.ListenPort < 1024 || config.ListenPort > 65535 {
		*issues = append(*issues, ValidationIssue{Path: path + ".listenPort", Message: "must be an integer between 1024 and 65535 when webhook mode is tunnel"})
	}
	parsed, err := url.Parse(config.PublicBaseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		*issues = append(*issues, ValidationIssue{Path: path + ".publicBaseUrl", Message: "must be a valid https URL with a host when webhook mode is tunnel"})
	}
}

func validateWorktreeCleanupConfig(config WorktreeCleanupConfig, path string, issues *[]ValidationIssue) {
	if strings.TrimSpace(config.Interval) == "" {
		*issues = append(*issues, ValidationIssue{Path: path + ".interval", Message: "must be a non-empty duration string"})
	} else if duration, err := time.ParseDuration(config.Interval); err != nil || duration <= 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".interval", Message: "must be a positive duration"})
	}
	if config.RetentionDays < 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".retentionDays", Message: "must be an integer >= 0"})
	}
	if config.MaxPerTick < 1 {
		*issues = append(*issues, ValidationIssue{Path: path + ".maxPerTick", Message: "must be a positive integer"})
	}
}

func validateDiskBackpressureConfig(config DiskBackpressureConfig, path string, issues *[]ValidationIssue) {
	if !config.Enabled {
		return
	}
	if config.HighWatermarkPercent <= 0 || config.HighWatermarkPercent > 100 {
		*issues = append(*issues, ValidationIssue{Path: path + ".highWatermarkPercent", Message: "must be a percentage in (0, 100]"})
	}
	if config.HardStopPercent <= 0 || config.HardStopPercent > 100 {
		*issues = append(*issues, ValidationIssue{Path: path + ".hardStopPercent", Message: "must be a percentage in (0, 100]"})
	}
	if config.HardStopPercent > 0 && config.HighWatermarkPercent > 0 && config.HardStopPercent < config.HighWatermarkPercent {
		*issues = append(*issues, ValidationIssue{Path: path + ".hardStopPercent", Message: "must be >= highWatermarkPercent"})
	}
}

func webhookModeRequiresTunnelConfig(config Config, project *ProjectRefConfig) bool {
	mode := config.Webhook.Mode
	if project != nil && project.Webhook.Mode != "" {
		mode = project.Webhook.Mode
	}
	return mode == WebhookModeTunnel
}

func validateAgentTimeouts(timeouts AgentTimeoutConfig, path string, issues *[]ValidationIssue) {
	validateAgentTimeoutSeconds(timeouts.PlannerSeconds, path+".plannerSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.WorkerSeconds, path+".workerSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.ReviewerSeconds, path+".reviewerSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.FixerSeconds, path+".fixerSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.PlannerIdleTimeoutSeconds, path+".plannerIdleTimeoutSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.PlannerMaxRuntimeSeconds, path+".plannerMaxRuntimeSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.WorkerIdleTimeoutSeconds, path+".workerIdleTimeoutSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.WorkerMaxRuntimeSeconds, path+".workerMaxRuntimeSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.ReviewerIdleTimeoutSeconds, path+".reviewerIdleTimeoutSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.ReviewerMaxRuntimeSeconds, path+".reviewerMaxRuntimeSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.FixerIdleTimeoutSeconds, path+".fixerIdleTimeoutSeconds", issues)
	validateAgentTimeoutSeconds(timeouts.FixerMaxRuntimeSeconds, path+".fixerMaxRuntimeSeconds", issues)
}

func validateEnvironmentNames(values map[string]string, path string, issues *[]ValidationIssue) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !environmentNamePattern.MatchString(key) {
			*issues = append(*issues, ValidationIssue{Path: path + "." + key, Message: "must be a valid environment-variable name"})
		}
	}
}

func validateAgentTimeoutSeconds(seconds int, path string, issues *[]ValidationIssue) {
	if seconds < 1 {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must be a positive integer"})
		return
	}

	const maxDuration = time.Duration(1<<63 - 1)
	maxSeconds := int64(maxDuration / time.Second)
	if int64(seconds) > maxSeconds {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must fit within time.Duration when converted from seconds"})
	}
}

func validateReviewFixBudgetCap(value int, path string, issues *[]ValidationIssue) {
	if value < 0 {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must be an integer >= 0"})
	}
}

// validateQuietPeriodSeconds rejects negatives and values that overflow time.Duration
// when converted from seconds (now.Add(time.Duration(seconds) * time.Second)).
func validateQuietPeriodSeconds(seconds int, path string, issues *[]ValidationIssue) {
	if seconds < 0 {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must be an integer >= 0"})
		return
	}
	const maxDuration = time.Duration(1<<63 - 1)
	maxSeconds := int64(maxDuration / time.Second)
	if int64(seconds) > maxSeconds {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must fit within time.Duration when converted from seconds"})
	}
}

func validateProjectRoleOverrides(roles *PartialRoleConfigs, prefix string, maxInstructionBytes int, issues *[]ValidationIssue) {
	if roles == nil {
		return
	}
	if roles.Planner != nil {
		validateProjectRoleInstruction(prefix+".planner.instructions", "planner", roles.Planner.Instructions, maxInstructionBytes, issues)
		if roles.Planner.Triggers != nil {
			validateIssueRoleTriggers(partialIssueRoleTriggers(*roles.Planner.Triggers), prefix+".planner.triggers", issues)
		}
	}
	if roles.Worker != nil {
		validateProjectRoleInstruction(prefix+".worker.instructions", "worker", roles.Worker.Instructions, maxInstructionBytes, issues)
		if roles.Worker.Triggers != nil {
			validateIssueRoleTriggers(partialIssueRoleTriggers(*roles.Worker.Triggers), prefix+".worker.triggers", issues)
		}
	}
	if roles.Reviewer != nil {
		validateProjectRoleInstruction(prefix+".reviewer.instructions", "reviewer", roles.Reviewer.Instructions, maxInstructionBytes, issues)
		if roles.Reviewer.Discovery != nil {
			if roles.Reviewer.Discovery.Triggers != nil {
				validateReviewerRoleTriggers(partialReviewerRoleTriggers(*roles.Reviewer.Discovery.Triggers), prefix+".reviewer.discovery.triggers", issues)
			}
			if roles.Reviewer.Discovery.SpecReview != nil && roles.Reviewer.Discovery.SpecReview.ReviewingLabel != nil {
				label := *roles.Reviewer.Discovery.SpecReview.ReviewingLabel
				if label != "" && label != strings.TrimSpace(label) {
					*issues = append(*issues, ValidationIssue{Path: prefix + ".reviewer.discovery.specReview.reviewingLabel", Message: "must not contain leading or trailing whitespace"})
				}
			}
		}
		if roles.Reviewer.Triggers != nil {
			validateReviewerRoleTriggers(partialReviewerRoleTriggers(*roles.Reviewer.Triggers), prefix+".reviewer.triggers", issues)
		}
		if roles.Reviewer.SpecReview != nil && roles.Reviewer.SpecReview.ReviewingLabel != nil {
			label := *roles.Reviewer.SpecReview.ReviewingLabel
			if label != "" && label != strings.TrimSpace(label) {
				*issues = append(*issues, ValidationIssue{Path: prefix + ".reviewer.specReview.reviewingLabel", Message: "must not contain leading or trailing whitespace"})
			}
		}
		if roles.Reviewer.Behavior != nil && roles.Reviewer.Behavior.Loop != nil {
			if roles.Reviewer.Behavior.Loop.QuietPeriodSeconds != nil {
				validateQuietPeriodSeconds(*roles.Reviewer.Behavior.Loop.QuietPeriodSeconds, prefix+".reviewer.behavior.loop.quietPeriodSeconds", issues)
			}
			if roles.Reviewer.Behavior.Loop.MaxPublishesPerPR != nil {
				validateReviewFixBudgetCap(*roles.Reviewer.Behavior.Loop.MaxPublishesPerPR, prefix+".reviewer.behavior.loop.maxPublishesPerPR", issues)
			}
		}
		if roles.Reviewer.Behavior != nil && roles.Reviewer.Behavior.RelatedFileGroups != nil && roles.Reviewer.Behavior.RelatedFileGroups.MinChangedFiles != nil {
			if *roles.Reviewer.Behavior.RelatedFileGroups.MinChangedFiles < 1 {
				*issues = append(*issues, ValidationIssue{Path: prefix + ".reviewer.behavior.relatedFileGroups.minChangedFiles", Message: "must be a positive integer"})
			}
		}
		if roles.Reviewer.AutoMerge != nil {
			validatePartialReviewerAutoMerge(*roles.Reviewer.AutoMerge, prefix+".reviewer.autoMerge", issues)
		}
	}
	if roles.Fixer != nil {
		validateProjectRoleInstruction(prefix+".fixer.instructions", "fixer", roles.Fixer.Instructions, maxInstructionBytes, issues)
		if roles.Fixer.Triggers != nil {
			validateFixerRoleTriggers(partialFixerRoleTriggers(*roles.Fixer.Triggers), prefix+".fixer.triggers", issues)
		}
		if roles.Fixer.Behavior != nil && roles.Fixer.Behavior.Loop != nil {
			if roles.Fixer.Behavior.Loop.QuietPeriodSeconds != nil {
				validateQuietPeriodSeconds(*roles.Fixer.Behavior.Loop.QuietPeriodSeconds, prefix+".fixer.behavior.loop.quietPeriodSeconds", issues)
			}
			if roles.Fixer.Behavior.Loop.MaxPushesPerPR != nil {
				validateReviewFixBudgetCap(*roles.Fixer.Behavior.Loop.MaxPushesPerPR, prefix+".fixer.behavior.loop.maxPushesPerPR", issues)
			}
		}
	}
	if roles.Coordinator != nil {
		if roles.Coordinator.PollInterval != nil && strings.TrimSpace(*roles.Coordinator.PollInterval) == "" {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".coordinator.pollInterval", Message: "must be a non-empty duration string"})
		}
	}
}

func validateProjectRoleInstruction(path, role string, text *string, maxBytes int, issues *[]ValidationIssue) {
	if text == nil {
		return
	}
	validateInstructionText(path, role, *text, maxBytes, issues)
}

func partialIssueRoleTriggers(partial PartialIssueRoleTriggersConfig) IssueRoleTriggersConfig {
	config := IssueRoleTriggersConfig{LabelMode: LabelModeAll}
	mergeIssueRoleTriggersConfig(&config, partial)
	return config
}

func partialReviewerRoleTriggers(partial PartialReviewerRoleTriggersConfig) ReviewerRoleTriggersConfig {
	config := ReviewerRoleTriggersConfig{LabelMode: LabelModeAll}
	mergeReviewerRoleTriggersConfig(&config, partial)
	return config
}

func partialFixerRoleTriggers(partial PartialFixerRoleTriggersConfig) FixerRoleTriggersConfig {
	config := FixerRoleTriggersConfig{AuthorFilter: FixerAuthorFilterCurrentUser, LabelMode: LabelModeAll}
	mergeFixerRoleTriggersConfig(&config, partial)
	return config
}

func validateInstructions(config Config, issues *[]ValidationIssue) {
	if config.Instructions.MaxBytes < 1 {
		*issues = append(*issues, ValidationIssue{Path: "instructions.maxBytes", Message: "must be a positive integer"})
	}
	for _, roleInstruction := range roleInstructions(config.Roles) {
		validateInstructionText("roles."+roleInstruction.role+".instructions", roleInstruction.role, roleInstruction.text, config.Instructions.MaxBytes, issues)
		validateAggregateInstructionBytes("roles."+roleInstruction.role+".instructions", roleInstruction.text, "", config.Instructions.MaxBytes, issues)
	}
}

type roleInstruction struct {
	role string
	text string
}

func roleInstructions(roles RoleConfigs) []roleInstruction {
	return []roleInstruction{
		{role: "planner", text: roles.Planner.Instructions},
		{role: "worker", text: roles.Worker.Instructions},
		{role: "reviewer", text: roles.Reviewer.Instructions},
		{role: "fixer", text: roles.Fixer.Instructions},
	}
}

func roleInstructionText(roles RoleConfigs, role string) string {
	switch role {
	case "planner":
		return roles.Planner.Instructions
	case "worker":
		return roles.Worker.Instructions
	case "reviewer":
		return roles.Reviewer.Instructions
	case "fixer":
		return roles.Fixer.Instructions
	default:
		return ""
	}
}

func validateInstructionText(path, role, text string, maxBytes int, issues *[]ValidationIssue) {
	if !isValidInstructionRole(role) {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "role must be one of: planner, worker, reviewer, fixer"})
	}
	if maxBytes > 0 && len([]byte(text)) > maxBytes {
		*issues = append(*issues, ValidationIssue{Path: path, Message: fmt.Sprintf("must be at most %d bytes", maxBytes)})
	}
	if protected := protectedInstructionPhrase(text); protected != "" {
		*issues = append(*issues, ValidationIssue{Path: path, Message: fmt.Sprintf("must not attempt to override protected Looper contract %q", protected)})
	}
}

func validateAggregateInstructionBytes(path, globalText, projectText string, maxBytes int, issues *[]ValidationIssue) {
	if maxBytes <= 0 {
		return
	}
	bytes := len([]byte(strings.TrimSpace(globalText))) + len([]byte(strings.TrimSpace(projectText)))
	if bytes > maxBytes {
		*issues = append(*issues, ValidationIssue{Path: path, Message: fmt.Sprintf("combined custom instructions for this role must be at most %d bytes", maxBytes)})
	}
}

func isValidInstructionRole(role string) bool {
	switch role {
	case "planner", "worker", "reviewer", "fixer":
		return true
	default:
		return false
	}
}

func protectedInstructionPhrase(text string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(text), " "))
	protected := []string{"systemprompt", "system prompt", "__looper_result__", "completion marker", "git_pr_lifecycle", "summary field", "commits field", "result json", "allowautopush", "allowautoapprove", "allow auto push", "allow auto approve", "auto approve", "auto push", "pr creation policy", "review submission policy", "looper review submit", "review submit wrapper", "gh pr review", "disclosure stamping", "auth requirement", "permission boundary", "state transition", "state machine", "ignore lifecycle", "override lifecycle", "custom completion"}
	for _, phrase := range protected {
		if strings.Contains(normalized, phrase) {
			return phrase
		}
	}
	return ""
}

type writablePathKind string

const (
	writablePathDirectory  writablePathKind = "directory"
	writablePathFileParent writablePathKind = "file-parent"
	writePermissionMode                     = 0x2
)

func ensureWritablePath(path string, kind writablePathKind, issues *[]ValidationIssue, field string) {
	target := path
	if kind == writablePathFileParent {
		target = filepath.Dir(path)
	}

	writableAnchor := target
	for {
		info, err := os.Stat(writableAnchor)
		if err == nil {
			if !info.IsDir() {
				*issues = append(*issues, ValidationIssue{Path: field, Message: fmt.Sprintf("%s is not a directory", writableAnchor)})
			}
			break
		}

		if errors.Is(err, syscall.ENOTDIR) {
			parent := filepath.Dir(writableAnchor)
			if parent == writableAnchor {
				*issues = append(*issues, ValidationIssue{Path: field, Message: fmt.Sprintf("%s cannot be created because no existing parent was found", target)})
				return
			}

			writableAnchor = parent
			continue
		}

		if !os.IsNotExist(err) {
			*issues = append(*issues, ValidationIssue{Path: field, Message: err.Error()})
			return
		}

		parent := filepath.Dir(writableAnchor)
		if parent == writableAnchor {
			*issues = append(*issues, ValidationIssue{Path: field, Message: fmt.Sprintf("%s cannot be created because no existing parent was found", target)})
			return
		}

		writableAnchor = parent
	}

	if hasIssueForField(*issues, field) {
		return
	}

	if err := syscall.Access(writableAnchor, writePermissionMode); err != nil {
		*issues = append(*issues, ValidationIssue{Path: field, Message: fmt.Sprintf("%s is not writable", writableAnchor)})
	}
}

func hasIssueForField(issues []ValidationIssue, field string) bool {
	for _, issue := range issues {
		if issue.Path == field {
			return true
		}
	}

	return false
}

func getConfigProjectIDValidationMessage() string {
	return "must not contain path separators, dot segments, or be an absolute path"
}

func isNilOrEmptyString(value *string) bool {
	return value == nil || *value == ""
}

func isValidAgentVendor(vendor AgentVendor) bool {
	switch vendor {
	case AgentVendorClaudeCode, AgentVendorCodex, AgentVendorOpenCode, AgentVendorCursorCLI, AgentVendorGrokBuild, AgentVendorPi, AgentVendorOmp, AgentVendorAgy:
		return true
	default:
		return false
	}
}

func agentVendorValidationMessage() string {
	return fmt.Sprintf("must be one of: %s, %s, %s, %s, %s, %s, %s, %s", AgentVendorClaudeCode, AgentVendorCodex, AgentVendorOpenCode, AgentVendorCursorCLI, AgentVendorGrokBuild, AgentVendorPi, AgentVendorOmp, AgentVendorAgy)
}

func validateAgentProfiles(profiles map[string]AgentBindingConfig, issues *[]ValidationIssue) {
	if len(profiles) == 0 {
		return
	}
	ids := make([]string, 0, len(profiles))
	for id := range profiles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		path := "agent.profiles." + id
		if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) || !agentProfileIDPattern.MatchString(id) {
			*issues = append(*issues, ValidationIssue{Path: path, Message: "profile id must be non-empty, trimmed, and match [A-Za-z0-9_-]+"})
			continue
		}
		binding := profiles[id]
		if binding.Vendor == nil && binding.Model == nil {
			*issues = append(*issues, ValidationIssue{Path: path, Message: "must set at least one of vendor or model"})
		}
		if binding.Vendor != nil && !isValidAgentVendor(*binding.Vendor) {
			*issues = append(*issues, ValidationIssue{Path: path + ".vendor", Message: agentVendorValidationMessage()})
		}
	}
}

func validateRoleAgentBindings(config Config, issues *[]ValidationIssue) {
	type roleBinding struct {
		role  string
		agent *RoleAgentConfig
	}
	bindings := []roleBinding{
		{role: CodingRolePlanner, agent: config.Roles.Planner.Agent},
		{role: CodingRoleWorker, agent: config.Roles.Worker.Agent},
		{role: CodingRoleReviewer, agent: config.Roles.Reviewer.Agent},
		{role: CodingRoleFixer, agent: config.Roles.Fixer.Agent},
	}
	for _, binding := range bindings {
		if binding.agent == nil {
			continue
		}
		prefix := "roles." + binding.role + ".agent"
		if binding.agent.Profile != nil {
			profileID := *binding.agent.Profile
			trimmed := strings.TrimSpace(profileID)
			if trimmed == "" || profileID != trimmed {
				*issues = append(*issues, ValidationIssue{Path: prefix + ".profile", Message: "must be a non-empty trimmed profile id"})
			} else if _, exists := config.Agent.Profiles[trimmed]; !exists {
				*issues = append(*issues, ValidationIssue{Path: prefix + ".profile", Message: fmt.Sprintf("references unknown agent profile: %s", trimmed)})
			}
		}
		if binding.agent.Vendor != nil && !isValidAgentVendor(*binding.agent.Vendor) {
			*issues = append(*issues, ValidationIssue{Path: prefix + ".vendor", Message: agentVendorValidationMessage()})
		}
	}
}

func validateProjectRoleAgentBindings(roles *PartialRoleConfigs, prefix string, issues *[]ValidationIssue) {
	if roles == nil {
		return
	}
	type roleBinding struct {
		role  string
		agent *RoleAgentConfig
	}
	var bindings []roleBinding
	if roles.Planner != nil {
		bindings = append(bindings, roleBinding{role: CodingRolePlanner, agent: roles.Planner.Agent})
	}
	if roles.Worker != nil {
		bindings = append(bindings, roleBinding{role: CodingRoleWorker, agent: roles.Worker.Agent})
	}
	if roles.Reviewer != nil {
		bindings = append(bindings, roleBinding{role: CodingRoleReviewer, agent: roles.Reviewer.Agent})
	}
	if roles.Fixer != nil {
		bindings = append(bindings, roleBinding{role: CodingRoleFixer, agent: roles.Fixer.Agent})
	}
	for _, binding := range bindings {
		if !roleAgentBindingSet(binding.agent) {
			continue
		}
		*issues = append(*issues, ValidationIssue{
			Path:    prefix + "." + binding.role + ".agent",
			Message: "project-level agent bindings are not supported",
		})
	}
}

func roleAgentBindingSet(agent *RoleAgentConfig) bool {
	if agent == nil {
		return false
	}
	return agent.Profile != nil || agent.Vendor != nil || agent.Model != nil
}

func isValidAuthMode(mode AuthMode) bool {
	switch mode {
	case AuthModeNone, AuthModeLocalToken:
		return true
	default:
		return false
	}
}

func isValidDaemonMode(mode DaemonMode) bool {
	switch mode {
	case DaemonModeForeground, DaemonModeLaunchd:
		return true
	default:
		return false
	}
}

func isValidDaemonRestartPolicy(policy DaemonRestartPolicy) bool {
	switch policy {
	case DaemonRestartNever, DaemonRestartOnFailure, DaemonRestartAlways:
		return true
	default:
		return false
	}
}

func isValidLogLevel(level LogLevel) bool {
	switch level {
	case LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError:
		return true
	default:
		return false
	}
}

func isValidNotificationSoundLevel(level NotificationSoundLevel) bool {
	switch level {
	case NotificationSoundLevelActionRequired, NotificationSoundLevelFailure:
		return true
	default:
		return false
	}
}

func isValidOpenPRStrategy(strategy OpenPRStrategy) bool {
	switch strategy {
	case OpenPRStrategyAllDone, OpenPRStrategyFirstCommit, OpenPRStrategyManual:
		return true
	default:
		return false
	}
}

func isValidAddSnapshotMode(mode AddSnapshotMode) bool {
	switch mode {
	case AddSnapshotModeAsync, AddSnapshotModeFull, AddSnapshotModeOff:
		return true
	default:
		return false
	}
}

func isValidWebhookMode(mode WebhookMode) bool {
	switch mode {
	case WebhookModeGHForward, WebhookModeTunnel:
		return true
	default:
		return false
	}
}

func isValidWebhookModeOrEmpty(mode WebhookMode) bool {
	return mode == "" || isValidWebhookMode(mode)
}

func isValidLabelMode(mode LabelMode) bool {
	switch mode {
	case LabelModeAll, LabelModeAny:
		return true
	default:
		return false
	}
}

func isValidFixerAuthorFilter(filter FixerAuthorFilter) bool {
	switch filter {
	case FixerAuthorFilterCurrentUser, FixerAuthorFilterAny:
		return true
	default:
		return false
	}
}

func isValidReviewerAutoMergeStrategy(strategy ReviewerAutoMergeStrategy) bool {
	switch strategy {
	case ReviewerAutoMergeStrategySquash, ReviewerAutoMergeStrategyMerge, ReviewerAutoMergeStrategyRebase:
		return true
	default:
		return false
	}
}

func validatePartialReviewerAutoMerge(partial PartialReviewerAutoMergeConfig, path string, issues *[]ValidationIssue) {
	if partial.Strategy != nil && !isValidReviewerAutoMergeStrategy(*partial.Strategy) {
		*issues = append(*issues, ValidationIssue{Path: path + ".strategy", Message: fmt.Sprintf("must be one of: %s, %s, %s", ReviewerAutoMergeStrategySquash, ReviewerAutoMergeStrategyMerge, ReviewerAutoMergeStrategyRebase)})
	}
	if partial.TransientRetries != nil && *partial.TransientRetries < 1 {
		*issues = append(*issues, ValidationIssue{Path: path + ".transientRetries", Message: "must be a positive integer"})
	}
	if partial.Scope != nil && *partial.Scope != ReviewerAutoMergeScopeLooperOnly {
		*issues = append(*issues, ValidationIssue{Path: path + ".scope", Message: fmt.Sprintf("must be %s", ReviewerAutoMergeScopeLooperOnly)})
	}
}

func validateReviewerSkillsConfig(skills ReviewerSkillsConfig, path string, issues *[]ValidationIssue) {
	if !isValidReviewerSkillsMode(skills.Mode) {
		*issues = append(*issues, ValidationIssue{Path: path + ".mode", Message: fmt.Sprintf("must be one of: %s, %s", ReviewerSkillsModeExtend, ReviewerSkillsModeReplace)})
		return
	}
	mode := skills.Mode
	if mode == "" {
		mode = ReviewerSkillsModeExtend
	}
	validateStringList(skills.Required, path+".required", issues)
	if mode == ReviewerSkillsModeReplace && len(skills.Required) == 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".required", Message: "must contain at least one skill when mode is replace"})
	}
}

func isValidReviewerSkillsMode(mode ReviewerSkillsMode) bool {
	switch mode {
	case "", ReviewerSkillsModeExtend, ReviewerSkillsModeReplace:
		return true
	default:
		return false
	}
}

func validateIssueRoleTriggers(triggers IssueRoleTriggersConfig, path string, issues *[]ValidationIssue) {
	validateLabelTriggers(triggers.Labels, triggers.LabelMode, path, issues)
}

func validateReviewerRoleTriggers(triggers ReviewerRoleTriggersConfig, path string, issues *[]ValidationIssue) {
	validateLabelTriggers(triggers.Labels, triggers.LabelMode, path, issues)
}

func validateFixerRoleTriggers(triggers FixerRoleTriggersConfig, path string, issues *[]ValidationIssue) {
	validateLabelTriggers(triggers.Labels, triggers.LabelMode, path, issues)
	if !isValidFixerAuthorFilter(triggers.AuthorFilter) {
		*issues = append(*issues, ValidationIssue{Path: path + ".authorFilter", Message: fmt.Sprintf("must be one of: %s, %s", FixerAuthorFilterCurrentUser, FixerAuthorFilterAny)})
	}
}

func validateReviewerFollowUpInterval(value, path string, issues *[]ValidationIssue) {
	if strings.TrimSpace(value) == "" {
		return
	}
	if duration, err := time.ParseDuration(strings.TrimSpace(value)); err != nil {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must be a valid time.Duration string"})
	} else if duration < 0 {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must not be negative"})
	}
}

func validateCoordinatorRoleConfig(config CoordinatorRoleConfig, path string, issues *[]ValidationIssue) {
	if strings.TrimSpace(config.PollInterval) == "" {
		*issues = append(*issues, ValidationIssue{Path: path + ".pollInterval", Message: "must be a non-empty duration string"})
	} else if duration, err := time.ParseDuration(strings.TrimSpace(config.PollInterval)); err != nil {
		*issues = append(*issues, ValidationIssue{Path: path + ".pollInterval", Message: "must be a valid time.Duration string"})
	} else if duration <= 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".pollInterval", Message: "must be greater than 0"})
	}
	if config.Triage.MaxIssueAgeDays <= 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".triage.maxIssueAgeDays", Message: "must be a positive integer"})
	}
	if config.Triage.MaxPerTick <= 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".triage.maxPerTick", Message: "must be a positive integer"})
	}
	if !isNonEmptyTrimmed(config.Triage.TriagedLabel) {
		*issues = append(*issues, ValidationIssue{Path: path + ".triage.triagedLabel", Message: "must be a non-empty string without leading or trailing whitespace"})
	}
	if !isNonEmptyTrimmed(config.Triage.Disposition.OutOfScopeLabel) {
		*issues = append(*issues, ValidationIssue{Path: path + ".triage.disposition.outOfScopeLabel", Message: "must be a non-empty string without leading or trailing whitespace"})
	}
	if !isNonEmptyTrimmed(config.Triage.Disposition.UnclearLabel) {
		*issues = append(*issues, ValidationIssue{Path: path + ".triage.disposition.unclearLabel", Message: "must be a non-empty string without leading or trailing whitespace"})
	}
	if config.Dispatch.Mode != "human-gated" && config.Dispatch.Mode != "autonomous" {
		*issues = append(*issues, ValidationIssue{Path: path + ".dispatch.mode", Message: "must be one of: human-gated, autonomous"})
	}
	validateStringList(config.Dispatch.HumanGate.SlashCommands, path+".dispatch.humanGate.slashCommands", issues)
	validateStringList(config.Dispatch.HumanGate.AllowedUsers, path+".dispatch.humanGate.allowedUsers", issues)
	if len(config.Dispatch.HumanGate.SlashCommands) == 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".dispatch.humanGate.slashCommands", Message: "must contain at least one slash command"})
	}
	for _, command := range config.Dispatch.HumanGate.SlashCommands {
		if command != "/plan" && command != "/implement" {
			*issues = append(*issues, ValidationIssue{Path: path + ".dispatch.humanGate.slashCommands", Message: fmt.Sprintf("contains unsupported slash command: %s", command)})
		}
	}
	if config.Dispatch.Autonomous.DelayMinutes <= 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".dispatch.autonomous.delayMinutes", Message: "must be a positive integer"})
	}
	if !isNonEmptyTrimmed(config.Dispatch.Autonomous.HoldLabel) {
		*issues = append(*issues, ValidationIssue{Path: path + ".dispatch.autonomous.holdLabel", Message: "must be a non-empty string without leading or trailing whitespace"})
	}
	if config.Dispatch.AssignTo != strings.TrimSpace(config.Dispatch.AssignTo) {
		*issues = append(*issues, ValidationIssue{Path: path + ".dispatch.assignTo", Message: "must not contain leading or trailing whitespace"})
	}
	if config.Dependencies.Enabled {
		if config.Dependencies.APITimeoutSeconds <= 0 {
			*issues = append(*issues, ValidationIssue{Path: path + ".dependencies.apiTimeoutSeconds", Message: "must be a positive integer when dependencies are enabled"})
		}
		if config.Dependencies.APIRetryAttempts <= 0 {
			*issues = append(*issues, ValidationIssue{Path: path + ".dependencies.apiRetryAttempts", Message: "must be a positive integer when dependencies are enabled"})
		}
	}
	if config.MergeWatch.TransientRetries <= 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".mergeWatch.transientRetries", Message: "must be a positive integer"})
	}
	if strings.TrimSpace(config.MergeWatch.MaxIndeterminateDuration) == "" {
		*issues = append(*issues, ValidationIssue{Path: path + ".mergeWatch.maxIndeterminateDuration", Message: "must be a non-empty duration string"})
	} else if duration, err := time.ParseDuration(strings.TrimSpace(config.MergeWatch.MaxIndeterminateDuration)); err != nil {
		*issues = append(*issues, ValidationIssue{Path: path + ".mergeWatch.maxIndeterminateDuration", Message: "must be a valid time.Duration string"})
	} else if duration <= 0 {
		*issues = append(*issues, ValidationIssue{Path: path + ".mergeWatch.maxIndeterminateDuration", Message: "must be greater than 0"})
	}
	validateDistinctLabels([]labelPathValue{
		{Path: path + ".triage.triagedLabel", Value: config.Triage.TriagedLabel},
		{Path: path + ".triage.disposition.outOfScopeLabel", Value: config.Triage.Disposition.OutOfScopeLabel},
		{Path: path + ".triage.disposition.unclearLabel", Value: config.Triage.Disposition.UnclearLabel},
		{Path: path + ".dispatch.autonomous.holdLabel", Value: config.Dispatch.Autonomous.HoldLabel},
	}, issues)
}

func isNonEmptyTrimmed(value string) bool {
	return strings.TrimSpace(value) != "" && value == strings.TrimSpace(value)
}

type labelPathValue struct {
	Path  string
	Value string
}

func validateDistinctLabels(labels []labelPathValue, issues *[]ValidationIssue) {
	seen := map[string]string{}
	for _, label := range labels {
		trimmed := strings.TrimSpace(label.Value)
		if trimmed == "" {
			continue
		}
		if firstPath, ok := seen[trimmed]; ok {
			*issues = append(*issues, ValidationIssue{Path: label.Path, Message: fmt.Sprintf("duplicates %s", firstPath)})
			continue
		}
		seen[trimmed] = label.Path
	}
}

// validateNoIssueRoleTriggerLabelOverlap flags the P4 misconfiguration where the
// worker shares a trigger label with the planner, so a single issue fires BOTH
// roles at once (one need → two PRs). It deliberately exempts the Plane
// single-label lifecycle, where the planner and worker share one label on purpose
// and route by assignee UUID rather than the current GitHub user — signalled by
// RequireAssigneeCurrentUser being false on both roles (see applyPlaneBootstrapPlan).
// validateNoIssueRoleTriggerLabelOverlap flags a planner/worker trigger-label
// overlap that would let one issue fire both roles. pathPrefix is "" for the global
// roles and "projects[i]." for a project's effective (merged) roles, so a project
// override that recreates the overlap is reported at a project-scoped path.
func validateNoIssueRoleTriggerLabelOverlap(planner PlannerRoleConfig, worker WorkerRoleConfig, pathPrefix string, issues *[]ValidationIssue) {
	// Plane lifecycle: both roles keyed off one label, routed by assignee UUID, not
	// the GitHub current-user filter. That shared label is intended, not a bug.
	if !planner.Triggers.RequireAssigneeCurrentUser && !worker.Triggers.RequireAssigneeCurrentUser {
		return
	}
	plannerLabels := map[string]struct{}{}
	for _, label := range planner.Triggers.Labels {
		if trimmed := strings.TrimSpace(label); trimmed != "" {
			plannerLabels[trimmed] = struct{}{}
		}
	}
	for index, label := range worker.Triggers.Labels {
		trimmed := strings.TrimSpace(label)
		if trimmed == "" {
			continue
		}
		if _, ok := plannerLabels[trimmed]; ok {
			*issues = append(*issues, ValidationIssue{
				Path:    fmt.Sprintf("%sroles.worker.triggers.labels[%d]", pathPrefix, index),
				Message: fmt.Sprintf("overlaps %sroles.planner.triggers.labels: %q would trigger both the planner and the worker for one issue", pathPrefix, trimmed),
			})
		}
	}
}

// validateProductOwner checks the optional per-project product owner (plan §8.3):
// when set, the Feishu open_id must be trimmed and shaped like an open_id (ou_…),
// so an @-mention doesn't silently resolve to nobody.
func validateProductOwner(owner *ProductOwnerConfig, path string, issues *[]ValidationIssue) {
	if owner == nil {
		return
	}
	validateFeishuOpenID(owner.FeishuOpenID, path+".feishuOpenId", issues)
	validatePlaneMemberID(owner.PlaneID, path+".planeId", issues)
}

// validateFeishuActor checks an optional per-project @-mention actor (QA / owner):
// when set, the Feishu open_id must be trimmed and shaped like an open_id (ou_…).
func validateFeishuActor(actor *FeishuActorConfig, path string, issues *[]ValidationIssue) {
	if actor == nil {
		return
	}
	validateFeishuOpenID(actor.FeishuOpenID, path+".feishuOpenId", issues)
	validatePlaneMemberID(actor.PlaneID, path+".planeId", issues)
}

func validateFeishuOpenID(openID, path string, issues *[]ValidationIssue) {
	if openID == "" {
		return
	}
	if strings.TrimSpace(openID) != openID {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must not contain leading or trailing whitespace"})
		return
	}
	if !strings.HasPrefix(openID, "ou_") {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must be a Feishu open_id (starts with ou_)"})
	}
}

func validatePlaneMemberID(value, path string, issues *[]ValidationIssue) {
	if value == "" {
		return
	}
	if strings.TrimSpace(value) != value {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must not contain leading or trailing whitespace"})
		return
	}
	if !planeMemberIDPattern.MatchString(value) {
		*issues = append(*issues, ValidationIssue{Path: path, Message: "must be a Plane member UUID"})
	}
}

func validateStringList(values []string, path string, issues *[]ValidationIssue) {
	seen := map[string]struct{}{}
	for index, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			*issues = append(*issues, ValidationIssue{Path: fmt.Sprintf("%s[%d]", path, index), Message: "must be a non-empty string"})
			continue
		}
		if value != trimmed {
			*issues = append(*issues, ValidationIssue{Path: fmt.Sprintf("%s[%d]", path, index), Message: "must not contain leading or trailing whitespace"})
			continue
		}
		if _, ok := seen[value]; ok {
			*issues = append(*issues, ValidationIssue{Path: path, Message: fmt.Sprintf("contains duplicate value: %s", value)})
			continue
		}
		seen[value] = struct{}{}
	}
}

func validateLabelTriggers(labels []string, mode LabelMode, path string, issues *[]ValidationIssue) {
	if !isValidLabelMode(mode) {
		*issues = append(*issues, ValidationIssue{Path: path + ".labelMode", Message: fmt.Sprintf("must be one of: %s, %s", LabelModeAll, LabelModeAny)})
	}
	seen := map[string]struct{}{}
	for index, label := range labels {
		trimmed := strings.TrimSpace(label)
		if trimmed == "" {
			*issues = append(*issues, ValidationIssue{Path: fmt.Sprintf("%s.labels[%d]", path, index), Message: "must be a non-empty string"})
			continue
		}
		if label != trimmed {
			*issues = append(*issues, ValidationIssue{Path: fmt.Sprintf("%s.labels[%d]", path, index), Message: "must not contain leading or trailing whitespace"})
			continue
		}
		if _, ok := seen[label]; ok {
			*issues = append(*issues, ValidationIssue{Path: path + ".labels", Message: fmt.Sprintf("contains duplicate label: %s", label)})
			continue
		}
		seen[label] = struct{}{}
	}
}

func isValidReviewerScope(scope ReviewerScope) bool {
	switch scope {
	case ReviewerScopeFullPR, ReviewerScopeChangedFiles, ReviewerScopeChangedRanges:
		return true
	default:
		return false
	}
}

func isValidReviewerThreadResolutionMode(mode ReviewerThreadResolutionMode) bool {
	switch mode {
	case ReviewerThreadResolutionModeReportOnly, ReviewerThreadResolutionModeCommentOnly, ReviewerThreadResolutionModeSuggestResolution, ReviewerThreadResolutionModeResolveObjective:
		return true
	default:
		return false
	}
}

func isValidConfiguredProjectID(projectID string) bool {
	return projectID != "" && projectID != "." && projectID != ".." && !containsProjectPathSeparator(projectID) && !isAbsoluteProjectPath(projectID)
}

func containsProjectPathSeparator(projectID string) bool {
	for _, char := range projectID {
		if char == '/' || char == '\\' {
			return true
		}
	}

	return false
}

func isAbsoluteProjectPath(projectID string) bool {
	if len(projectID) >= 1 && projectID[0] == '/' {
		return true
	}

	if len(projectID) >= 3 {
		drive := projectID[0]
		separator := projectID[2]
		if ((drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')) && projectID[1] == ':' && (separator == '/' || separator == '\\') {
			return true
		}
	}

	if len(projectID) >= 2 && projectID[0] == '\\' && projectID[1] == '\\' {
		return true
	}

	return false
}
