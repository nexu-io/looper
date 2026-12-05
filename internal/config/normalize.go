package config

import (
	"fmt"
	"net/url"
	"strings"
)

func Normalize(cwd string, partials ...PartialConfig) (Config, error) {
	config, err := DefaultConfig(cwd)
	if err != nil {
		return Config{}, err
	}

	for _, partial := range partials {
		if issues := validateLegacyProjectInstructionRoleKeys(partial); len(issues) > 0 {
			return Config{}, &ConfigValidationError{Issues: issues}
		}
		mergeConfig(&config, normalizeLayerPartial(partial))
	}

	if err := applyProviderProfiles(&config, partials...); err != nil {
		return Config{}, err
	}

	applyQuietPeriodInheritance(&config, partials...)
	if err := normalizeHostingIdentityPaths(&config, cwd); err != nil {
		return Config{}, err
	}

	return config, nil
}

// applyQuietPeriodInheritance resolves role quiet-period values when the role
// field is unset but defaults.loop.quietPeriodSeconds was set in a partial:
//
//	role override ?? defaults.loop ?? role-specific DefaultConfig value
//
// Reviewer keeps 60 and fixer keeps 0 when neither defaults.loop nor the role
// field is present in any partial (DefaultConfig values).
func applyQuietPeriodInheritance(cfg *Config, partials ...PartialConfig) {
	defaultsExplicit := false
	reviewerExplicit := false
	fixerExplicit := false
	for _, partial := range partials {
		if partial.Defaults != nil && partial.Defaults.Loop != nil && partial.Defaults.Loop.QuietPeriodSeconds != nil {
			defaultsExplicit = true
		}
		if quietPeriodExplicitInReviewerPartial(partial) {
			reviewerExplicit = true
		}
		if quietPeriodExplicitInFixerPartial(partial) {
			fixerExplicit = true
		}
	}
	if !defaultsExplicit {
		return
	}
	if !reviewerExplicit {
		cfg.Roles.Reviewer.Behavior.Loop.QuietPeriodSeconds = cfg.Defaults.Loop.QuietPeriodSeconds
	}
	if !fixerExplicit {
		cfg.Roles.Fixer.Behavior.Loop.QuietPeriodSeconds = cfg.Defaults.Loop.QuietPeriodSeconds
	}
}

func quietPeriodExplicitInReviewerPartial(partial PartialConfig) bool {
	if partial.LegacyReviewer != nil && partial.LegacyReviewer.Loop != nil && partial.LegacyReviewer.Loop.QuietPeriodSeconds != nil {
		return true
	}
	if partial.Roles == nil || partial.Roles.Reviewer == nil || partial.Roles.Reviewer.Behavior == nil {
		return false
	}
	loop := partial.Roles.Reviewer.Behavior.Loop
	return loop != nil && loop.QuietPeriodSeconds != nil
}

func quietPeriodExplicitInFixerPartial(partial PartialConfig) bool {
	if partial.Roles == nil || partial.Roles.Fixer == nil || partial.Roles.Fixer.Behavior == nil {
		return false
	}
	loop := partial.Roles.Fixer.Behavior.Loop
	return loop != nil && loop.QuietPeriodSeconds != nil
}

func CanonicalizePartialForMigration(partial PartialConfig) PartialConfig {
	normalized := normalizeLayerPartial(clonePartialConfig(partial))
	normalized.LegacyReviewer = nil
	if normalized.Agent != nil && normalized.Agent.Timeouts != nil {
		normalized.Agent.Timeouts.PlannerSeconds = nil
		normalized.Agent.Timeouts.WorkerSeconds = nil
		normalized.Agent.Timeouts.ReviewerSeconds = nil
		normalized.Agent.Timeouts.FixerSeconds = nil
	}

	if normalized.Defaults != nil {
		normalized.Defaults.AllowAutoApprove = nil
		normalized.Defaults.FixAllPullRequests = nil
	}

	if normalized.Roles != nil && normalized.Roles.Reviewer != nil {
		normalized.Roles.Reviewer.AutoDiscovery = nil
		normalized.Roles.Reviewer.Triggers = nil
		normalized.Roles.Reviewer.SpecReview = nil
	}

	if normalized.Projects != nil {
		projects := *normalized.Projects
		for i := range projects {
			projects[i].Path = ""
			projects[i].Instructions = nil
			if projects[i].Roles != nil && projects[i].Roles.Reviewer != nil {
				projects[i].Roles.Reviewer.AutoDiscovery = nil
				projects[i].Roles.Reviewer.Triggers = nil
				projects[i].Roles.Reviewer.SpecReview = nil
			}
		}
		normalized.Projects = &projects
	}

	return normalized
}

func normalizeLayerPartial(partial PartialConfig) PartialConfig {
	normalized := partial
	if normalized.Agent != nil && normalized.Agent.Timeouts != nil {
		agent := *normalized.Agent
		timeouts := *agent.Timeouts
		agent.Timeouts = &timeouts
		normalized.Agent = &agent
		if timeouts.PlannerMaxRuntimeSeconds == nil {
			timeouts.PlannerMaxRuntimeSeconds = timeouts.PlannerSeconds
		}
		if timeouts.WorkerMaxRuntimeSeconds == nil {
			timeouts.WorkerMaxRuntimeSeconds = timeouts.WorkerSeconds
		}
		if timeouts.ReviewerMaxRuntimeSeconds == nil {
			timeouts.ReviewerMaxRuntimeSeconds = timeouts.ReviewerSeconds
		}
		if timeouts.FixerMaxRuntimeSeconds == nil {
			timeouts.FixerMaxRuntimeSeconds = timeouts.FixerSeconds
		}
	}

	if normalized.LegacyReviewer != nil {
		reviewer := ensureReviewerRoleConfig(&normalized)
		reviewer.Behavior = mergePartialReviewerConfigWithCanonicalPriority(reviewer.Behavior, normalized.LegacyReviewer)
	}

	if normalized.Roles != nil && normalized.Roles.Reviewer != nil {
		normalizeReviewerRoleLegacyShape(normalized.Roles.Reviewer)
	}
	canonicalizePartialRoleAgentBindings(normalized.Roles)
	if normalized.Projects != nil {
		projects := *normalized.Projects
		for i := range projects {
			if projects[i].Provider != nil {
				provider := strings.TrimSpace(*projects[i].Provider)
				projects[i].Provider = &provider
			}
			if projects[i].Repo != nil {
				repo := strings.TrimSpace(*projects[i].Repo)
				projects[i].Repo = &repo
			}
			if projects[i].RepoPath == "" {
				projects[i].RepoPath = projects[i].Path
			}
			projects[i].Roles = mergeLegacyProjectInstructionsIntoRoles(projects[i].Roles, projects[i].Instructions)
			if projects[i].Roles != nil && projects[i].Roles.Reviewer != nil {
				normalizeReviewerRoleLegacyShape(projects[i].Roles.Reviewer)
			}
			canonicalizePartialRoleAgentBindings(projects[i].Roles)
		}
		normalized.Projects = &projects
	}
	if normalized.Providers != nil {
		providers := cloneProviderConfigs(*normalized.Providers)
		partials := make([]PartialProviderConfig, len(providers))
		for i, provider := range providers {
			partials[i] = PartialProviderConfig{
				ID:             provider.ID,
				Kind:           &provider.Kind,
				BaseURL:        &provider.BaseURL,
				WebBaseURL:     cloneStringPtr(provider.WebBaseURL),
				GHPath:         provider.GHPath,
				Auth:           providerAuthModePtr(provider.Auth),
				TokenEnv:       provider.TokenEnv,
				TeaLogin:       provider.TeaLogin,
				TeaPath:        provider.TeaPath,
				Workspace:      provider.Workspace,
				ProjectID:      provider.ProjectID,
				StrictDispatch: clonePlaneStrictDispatchConfig(provider.StrictDispatch),
			}
		}
		normalized.Providers = &partials
	}

	if normalized.Defaults != nil {
		if normalized.Defaults.AllowAutoApprove != nil {
			reviewEvents := ensureReviewerReviewEventsConfig(&normalized)
			if reviewEvents.Clean == nil {
				event := ReviewerReviewEventComment
				if *normalized.Defaults.AllowAutoApprove {
					event = ReviewerReviewEventApprove
				}
				reviewEvents.Clean = &event
			}
		}
		if normalized.Defaults.FixAllPullRequests != nil {
			triggers := ensureFixerRoleTriggersConfig(&normalized)
			if triggers.AuthorFilter == nil {
				authorFilter := FixerAuthorFilterCurrentUser
				if *normalized.Defaults.FixAllPullRequests {
					authorFilter = FixerAuthorFilterAny
				}
				triggers.AuthorFilter = &authorFilter
			}
		}
	}

	return normalized
}

func validateLegacyProjectInstructionRoleKeys(partial PartialConfig) []ValidationIssue {
	if partial.Projects == nil {
		return nil
	}

	issues := make([]ValidationIssue, 0)
	for index, project := range *partial.Projects {
		for role := range project.Instructions {
			if isValidInstructionRole(role) || role == "sweeper" {
				continue
			}
			issues = append(issues, ValidationIssue{
				Path:    fmt.Sprintf("projects[%d].instructions.%s", index, role),
				Message: "role must be one of: planner, worker, reviewer, fixer",
			})
		}
	}

	return issues
}

func normalizeReviewerRoleLegacyShape(reviewer *PartialReviewerRoleConfig) {
	if reviewer == nil {
		return
	}
	reviewer.Discovery = mergePartialReviewerRoleDiscoveryWithCanonicalPriority(reviewer.Discovery, reviewer.AutoDiscovery, reviewer.Triggers, reviewer.SpecReview)
}

func mergePartialReviewerConfigWithCanonicalPriority(canonical *PartialReviewerConfig, legacy *PartialReviewerConfig) *PartialReviewerConfig {
	if canonical == nil {
		return legacy
	}
	if legacy == nil {
		return canonical
	}
	if canonical.Loop == nil {
		canonical.Loop = legacy.Loop
	}
	if canonical.Retry == nil {
		canonical.Retry = legacy.Retry
	}
	if canonical.Scope == nil {
		canonical.Scope = legacy.Scope
	}
	if canonical.PublishMode == nil {
		canonical.PublishMode = legacy.PublishMode
	}
	if canonical.ReviewEvents == nil {
		canonical.ReviewEvents = legacy.ReviewEvents
	} else if legacy.ReviewEvents != nil {
		if canonical.ReviewEvents.Clean == nil {
			canonical.ReviewEvents.Clean = legacy.ReviewEvents.Clean
		}
		if canonical.ReviewEvents.Blocking == nil {
			canonical.ReviewEvents.Blocking = legacy.ReviewEvents.Blocking
		}
		if canonical.ReviewEvents.Clean == nil && canonical.ReviewEvents.Blocking == nil {
			canonical.ReviewEvents = legacy.ReviewEvents
		}
	}
	if canonical.DetectDuplicateFindings == nil {
		canonical.DetectDuplicateFindings = legacy.DetectDuplicateFindings
	}
	if canonical.DedupeFindings == nil {
		canonical.DedupeFindings = legacy.DedupeFindings
	}
	if canonical.NativeResume == nil {
		canonical.NativeResume = legacy.NativeResume
	}
	if canonical.ThreadResolution == nil {
		canonical.ThreadResolution = legacy.ThreadResolution
	}
	return canonical
}

func mergePartialReviewerRoleDiscoveryWithCanonicalPriority(canonical *PartialReviewerRoleDiscoveryConfig, legacyAutoDiscovery *bool, legacyTriggers *PartialReviewerRoleTriggersConfig, legacySpecReview *PartialReviewerSpecReviewConfig) *PartialReviewerRoleDiscoveryConfig {
	if canonical == nil && legacyAutoDiscovery == nil && legacyTriggers == nil && legacySpecReview == nil {
		return nil
	}
	if canonical == nil {
		canonical = &PartialReviewerRoleDiscoveryConfig{}
	}
	if canonical.AutoDiscovery == nil {
		canonical.AutoDiscovery = legacyAutoDiscovery
	}
	if canonical.Triggers == nil {
		canonical.Triggers = legacyTriggers
	} else if legacyTriggers != nil {
		if canonical.Triggers.IncludeDrafts == nil {
			canonical.Triggers.IncludeDrafts = legacyTriggers.IncludeDrafts
		}
		if canonical.Triggers.RequireReviewRequest == nil {
			canonical.Triggers.RequireReviewRequest = legacyTriggers.RequireReviewRequest
		}
		if canonical.Triggers.EnableSelfReview == nil {
			canonical.Triggers.EnableSelfReview = legacyTriggers.EnableSelfReview
		}
		if canonical.Triggers.Labels == nil {
			canonical.Triggers.Labels = legacyTriggers.Labels
		}
		if canonical.Triggers.LabelMode == nil {
			canonical.Triggers.LabelMode = legacyTriggers.LabelMode
		}
	}
	if canonical.SpecReview == nil {
		canonical.SpecReview = legacySpecReview
	} else if legacySpecReview != nil {
		if canonical.SpecReview.IncludeReviewingLabel == nil {
			canonical.SpecReview.IncludeReviewingLabel = legacySpecReview.IncludeReviewingLabel
		}
		if canonical.SpecReview.ReviewingLabel == nil {
			canonical.SpecReview.ReviewingLabel = legacySpecReview.ReviewingLabel
		}
	}
	return canonical
}

func mergeConfig(config *Config, partial PartialConfig) {
	if partial.Collab != nil {
		collab := *partial.Collab
		config.Collab = &collab
	}

	if partial.Server != nil {
		mergeServerConfig(&config.Server, *partial.Server)
	}

	if partial.Storage != nil {
		mergeStorageConfig(&config.Storage, *partial.Storage)
	}

	if partial.Scheduler != nil {
		mergeSchedulerConfig(&config.Scheduler, *partial.Scheduler)
	}

	if partial.Webhook != nil {
		mergeWebhookConfig(&config.Webhook, *partial.Webhook)
	}

	if partial.Network != nil {
		mergeNetworkConfig(&config.Network, *partial.Network)
	}

	if partial.Agent != nil {
		mergeAgentConfig(&config.Agent, *partial.Agent)
	}

	if partial.Logging != nil {
		mergeLoggingConfig(&config.Logging, *partial.Logging)
	}

	if partial.Notifications != nil {
		mergeNotificationConfig(&config.Notifications, *partial.Notifications)
	}

	if partial.Disclosure != nil {
		mergeDisclosureConfig(&config.Disclosure, *partial.Disclosure)
	}

	if partial.Tools != nil {
		mergeToolPathsConfig(&config.Tools, *partial.Tools)
	}

	if partial.Daemon != nil {
		mergeDaemonConfig(&config.Daemon, *partial.Daemon)
	}

	if partial.Package != nil {
		mergePackageConfig(&config.Package, *partial.Package)
	}

	if partial.Defaults != nil {
		mergeDefaultsConfig(&config.Defaults, *partial.Defaults)
	}

	if partial.LegacyReviewer != nil {
		mergeReviewerConfig(&config.Roles.Reviewer.Behavior, *partial.LegacyReviewer)
	}

	if partial.Instructions != nil {
		mergeInstructionsConfig(&config.Instructions, *partial.Instructions)
	}

	if partial.HITL != nil {
		if partial.HITL.Enabled != nil {
			config.HITL.Enabled = *partial.HITL.Enabled
		}
		if partial.HITL.AnswerTransport != nil {
			config.HITL.AnswerTransport = strings.TrimSpace(*partial.HITL.AnswerTransport)
		}
		if fs := partial.HITL.Feishu; fs != nil {
			copied := *fs
			copied.ChatID = strings.TrimSpace(copied.ChatID)
			copied.OwnerOpenID = strings.TrimSpace(copied.OwnerOpenID)
			copied.ChatNamePrefix = strings.TrimSpace(copied.ChatNamePrefix)
			if copied.InviteOpenIDs != nil {
				copied.InviteOpenIDs = append([]string(nil), copied.InviteOpenIDs...)
				for i := range copied.InviteOpenIDs {
					copied.InviteOpenIDs[i] = strings.TrimSpace(copied.InviteOpenIDs[i])
				}
			}
			copied.CLIPath = strings.TrimSpace(copied.CLIPath)
			copied.EventInboxURLEnv = strings.TrimSpace(copied.EventInboxURLEnv)
			copied.EventInboxTokenEnv = strings.TrimSpace(copied.EventInboxTokenEnv)
			config.HITL.Feishu = &copied
		}
		if gh := partial.HITL.GitHub; gh != nil {
			if config.HITL.GitHub == nil {
				config.HITL.GitHub = &HITLGitHubConfig{}
			}
			if gh.AwaitingLabel != nil {
				config.HITL.GitHub.AwaitingLabel = strings.TrimSpace(*gh.AwaitingLabel)
			}
			if gh.MentionLogins != nil {
				config.HITL.GitHub.MentionLogins = append([]string(nil), (*gh.MentionLogins)...)
			}
			if gh.AnswerAuthors != nil {
				config.HITL.GitHub.AnswerAuthors = append([]string(nil), (*gh.AnswerAuthors)...)
			}
		}
	}

	if partial.Roles != nil {
		mergeRoleConfigs(&config.Roles, *partial.Roles)
	}

	if partial.Projects != nil {
		config.Projects = cloneProjects(*partial.Projects)
	}

	if partial.Providers != nil {
		config.Providers = cloneProviderConfigs(*partial.Providers)
	}
	if partial.Identities != nil {
		if config.Identities == nil {
			config.Identities = make(map[string]HostingIdentityConfig, len(*partial.Identities))
		}
		for name, definition := range *partial.Identities {
			config.Identities[name] = normalizeHostingIdentity(definition)
		}
	}
}

func applyProviderProfiles(config *Config, partials ...PartialConfig) error {
	if config == nil || !hasForgejoProject(*config) {
		return nil
	}
	for index := range config.Projects {
		project := &config.Projects[index]
		if resolvedProjectProviderKind(*config, *project) != ProviderKindForgejo {
			continue
		}
		ApplyForgejoProjectProfile(project)
	}
	return nil
}

func hasForgejoProject(config Config) bool {
	for _, project := range config.Projects {
		if resolvedProjectProviderKind(config, project) == ProviderKindForgejo {
			return true
		}
	}
	return false
}

func resolvedProjectProviderKind(config Config, project ProjectRefConfig) ProviderKind {
	providerID := strings.TrimSpace(project.Provider)
	if providerID == "" {
		return ProviderKindGitHub
	}
	for _, provider := range config.Providers {
		if provider.ID == providerID {
			return provider.Kind
		}
	}
	return ""
}

func ResolvedProjectProviderKind(config Config, project ProjectRefConfig) ProviderKind {
	return resolvedProjectProviderKind(config, project)
}

// ApplyForgejoProjectProfile fills provider-specific role defaults without
// replacing explicit project overrides.
func ApplyForgejoProjectProfile(project *ProjectRefConfig) {
	roles := project.Roles
	if roles == nil {
		roles = &PartialRoleConfigs{}
		project.Roles = roles
	}
	if roles.Reviewer == nil {
		roles.Reviewer = &PartialReviewerRoleConfig{}
	}
	if roles.Reviewer.Discovery == nil {
		roles.Reviewer.Discovery = &PartialReviewerRoleDiscoveryConfig{}
	}
	if roles.Reviewer.Discovery.Triggers == nil {
		roles.Reviewer.Discovery.Triggers = &PartialReviewerRoleTriggersConfig{}
	}
	if roles.Reviewer.Behavior == nil {
		roles.Reviewer.Behavior = &PartialReviewerConfig{}
	}
	if roles.Reviewer.Behavior.ThreadResolution == nil {
		roles.Reviewer.Behavior.ThreadResolution = &PartialReviewerThreadResolutionConfig{}
	}
	if roles.Reviewer.Behavior.ThreadResolution.Enabled == nil {
		roles.Reviewer.Behavior.ThreadResolution.Enabled = boolPtr(false)
	}
	if roles.Reviewer.AutoMerge == nil {
		roles.Reviewer.AutoMerge = &PartialReviewerAutoMergeConfig{}
	}
	if roles.Reviewer.AutoMerge.Enabled == nil {
		roles.Reviewer.AutoMerge.Enabled = boolPtr(false)
	}
	if roles.Fixer == nil {
		roles.Fixer = &PartialFixerRoleConfig{}
	}
	if roles.Coordinator == nil {
		roles.Coordinator = &PartialCoordinatorRoleConfig{}
	}
	if roles.Coordinator.Enabled == nil {
		roles.Coordinator.Enabled = boolPtr(false)
	}
	if roles.Coordinator.Dependencies == nil {
		roles.Coordinator.Dependencies = &PartialCoordinatorDependenciesConfig{}
	}
	if roles.Coordinator.Dependencies.Enabled == nil {
		roles.Coordinator.Dependencies.Enabled = boolPtr(false)
	}
}

func normalizeProviderConfig(provider *ProviderConfig) {
	provider.ID = strings.TrimSpace(provider.ID)
	provider.BaseURL = normalizeBaseURL(provider.BaseURL)
	provider.Auth = ProviderAuthMode(strings.TrimSpace(string(provider.Auth)))
	if provider.GHPath != nil {
		provider.GHPath = stringPtr(strings.TrimSpace(*provider.GHPath))
	}
	if provider.TokenEnv != nil {
		provider.TokenEnv = stringPtr(strings.TrimSpace(*provider.TokenEnv))
	}
	if provider.TeaLogin != nil {
		provider.TeaLogin = stringPtr(strings.TrimSpace(*provider.TeaLogin))
	}
	if provider.TeaPath != nil {
		provider.TeaPath = stringPtr(strings.TrimSpace(*provider.TeaPath))
	}
	if provider.Workspace != nil {
		provider.Workspace = stringPtr(strings.TrimSpace(*provider.Workspace))
	}
	if provider.ProjectID != nil {
		provider.ProjectID = stringPtr(strings.TrimSpace(*provider.ProjectID))
	}
	if provider.StrictDispatch != nil {
		provider.StrictDispatch.BaseURL = normalizeBaseURL(provider.StrictDispatch.BaseURL)
		provider.StrictDispatch.NodeID = strings.TrimSpace(provider.StrictDispatch.NodeID)
		provider.StrictDispatch.BindingID = strings.TrimSpace(provider.StrictDispatch.BindingID)
		provider.StrictDispatch.PrivateKeyFile = strings.TrimSpace(provider.StrictDispatch.PrivateKeyFile)
	}
}

func clonePlaneStrictDispatchConfig(value *PlaneStrictDispatchConfig) *PlaneStrictDispatchConfig {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

// EffectiveProviderAuth resolves the authentication strategy for a provider.
// Explicit auth wins; otherwise teaLogin alone implies tea, tokenEnv alone
// implies token-env. Both set without auth is invalid and left empty for
// validation to reject.
func EffectiveProviderAuth(provider ProviderConfig) ProviderAuthMode {
	if provider.Auth != "" {
		return provider.Auth
	}
	hasTea := provider.TeaLogin != nil && strings.TrimSpace(*provider.TeaLogin) != ""
	hasToken := provider.TokenEnv != nil && strings.TrimSpace(*provider.TokenEnv) != ""
	switch {
	case hasTea && !hasToken:
		return ProviderAuthTea
	case hasToken && !hasTea:
		return ProviderAuthTokenEnv
	default:
		return ""
	}
}

func providerAuthModePtr(value ProviderAuthMode) *ProviderAuthMode {
	if value == "" {
		return nil
	}
	cloned := value
	return &cloned
}

func normalizeBaseURL(value string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(value), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return trimmed
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String()
}

func reviewerReviewEventPtr(value ReviewerReviewEvent) *ReviewerReviewEvent { return &value }

func mergeServerConfig(config *ServerConfig, partial PartialServerConfig) {
	if partial.Host != nil {
		config.Host = *partial.Host
	}

	if partial.Port != nil {
		config.Port = *partial.Port
	}

	if partial.BaseURL != nil {
		config.BaseURL = stringPtr(*partial.BaseURL)
	}

	if partial.AuthMode != nil {
		config.AuthMode = *partial.AuthMode
	}

	if partial.LocalToken != nil {
		config.LocalToken = stringPtr(*partial.LocalToken)
	}
}

func mergeStorageConfig(config *StorageConfig, partial PartialStorageConfig) {
	if partial.Mode != nil {
		config.Mode = *partial.Mode
	}

	if partial.DBPath != nil {
		config.DBPath = *partial.DBPath
	}

	if partial.BackupDir != nil {
		config.BackupDir = stringPtr(*partial.BackupDir)
	}
}

func mergeSchedulerConfig(config *SchedulerConfig, partial PartialSchedulerConfig) {
	if partial.PollIntervalSeconds != nil {
		config.PollIntervalSeconds = *partial.PollIntervalSeconds
	}

	if partial.MaxConcurrentRuns != nil {
		config.MaxConcurrentRuns = *partial.MaxConcurrentRuns
	}

	if partial.RetryMaxAttempts != nil {
		config.RetryMaxAttempts = *partial.RetryMaxAttempts
	}

	if partial.RetryBaseDelayMS != nil {
		config.RetryBaseDelayMS = *partial.RetryBaseDelayMS
	}

	if partial.InfraRetryBudgetSeconds != nil {
		config.InfraRetryBudgetSeconds = *partial.InfraRetryBudgetSeconds
	}

	if partial.SlowLaneWarnThresholdMS != nil {
		config.SlowLaneWarnThresholdMS = *partial.SlowLaneWarnThresholdMS
	}

	if partial.DiscoveryCacheTTLSeconds != nil {
		config.DiscoveryCacheTTLSeconds = *partial.DiscoveryCacheTTLSeconds
	}
}

func mergeWebhookConfig(config *WebhookConfig, partial PartialWebhookConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}

	if partial.Mode != nil {
		config.Mode = *partial.Mode
	}

	if partial.ListenPort != nil {
		config.ListenPort = *partial.ListenPort
	}

	if partial.PublicBaseURL != nil {
		config.PublicBaseURL = *partial.PublicBaseURL
	}

	if partial.FallbackPollIntervalSeconds != nil {
		config.FallbackPollIntervalSeconds = *partial.FallbackPollIntervalSeconds
	}
}

func mergeNetworkConfig(config *NetworkConfig, partial PartialNetworkConfig) {
	if partial.Enrolled != nil {
		config.Enrolled = *partial.Enrolled
	}
	if partial.LoopernetBaseURL != nil {
		config.LoopernetBaseURL = *partial.LoopernetBaseURL
	}
	if partial.NodeName != nil {
		config.NodeName = *partial.NodeName
	}
	if partial.GitHubLogin != nil {
		config.GitHubLogin = *partial.GitHubLogin
	}
	if partial.GitHubUserID != nil {
		config.GitHubUserID = *partial.GitHubUserID
	}
}

func mergeAgentConfig(config *AgentConfig, partial PartialAgentConfig) {
	if partial.Vendor != nil {
		vendor := *partial.Vendor
		config.Vendor = &vendor
	}

	if partial.Model != nil {
		config.Model = stringPtr(*partial.Model)
	}

	if partial.Profiles != nil {
		config.Profiles = mergeAgentProfiles(config.Profiles, partial.Profiles)
	}

	if partial.Params != nil {
		config.Params = mergeAnyMap(config.Params, partial.Params)
	}

	if partial.Env != nil {
		config.Env = mergeStringMap(config.Env, partial.Env)
	}

	if partial.Timeouts != nil {
		mergeAgentTimeoutConfig(&config.Timeouts, *partial.Timeouts)
	}

	if partial.NativeResume != nil && partial.NativeResume.Enabled != nil {
		config.NativeResume.Enabled = *partial.NativeResume.Enabled
	}
}

func mergeAgentProfiles(base map[string]AgentBindingConfig, override map[string]AgentBindingConfig) map[string]AgentBindingConfig {
	if override == nil {
		return base
	}
	merged := make(map[string]AgentBindingConfig, len(base)+len(override))
	for id, binding := range base {
		merged[id] = cloneAgentBindingConfig(binding)
	}
	for id, binding := range override {
		existing := merged[id]
		if binding.Vendor != nil {
			vendor := *binding.Vendor
			existing.Vendor = &vendor
		}
		if binding.Model != nil {
			existing.Model = stringPtr(*binding.Model)
		}
		merged[id] = existing
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

func cloneAgentBindingConfig(binding AgentBindingConfig) AgentBindingConfig {
	cloned := AgentBindingConfig{}
	if binding.Vendor != nil {
		vendor := *binding.Vendor
		cloned.Vendor = &vendor
	}
	if binding.Model != nil {
		cloned.Model = stringPtr(*binding.Model)
	}
	return cloned
}

func mergeRoleAgentConfig(config **RoleAgentConfig, partial *RoleAgentConfig) {
	if partial == nil {
		return
	}
	if *config == nil {
		*config = &RoleAgentConfig{}
	}
	if partial.Profile != nil {
		(*config).Profile = stringPtr(*partial.Profile)
	}
	if partial.Vendor != nil {
		vendor := *partial.Vendor
		(*config).Vendor = &vendor
	}
	if partial.Model != nil {
		(*config).Model = stringPtr(*partial.Model)
	}
	if isEmptyRoleAgentConfig(*config) {
		*config = nil
	}
}

// isEmptyRoleAgentConfig reports whether a role agent binding has no semantic fields.
// Empty/whitespace profile text is non-semantic; a non-nil empty model is intentional
// suppression and keeps the binding non-empty.
func isEmptyRoleAgentConfig(agent *RoleAgentConfig) bool {
	if agent == nil {
		return true
	}
	profileEmpty := agent.Profile == nil || strings.TrimSpace(*agent.Profile) == ""
	return profileEmpty && agent.Vendor == nil && agent.Model == nil
}

// canonicalizePartialRoleAgentBindings nils empty agent objects on coding roles
// (including project role partials) so `{}` does not linger as a non-nil pointer.
func canonicalizePartialRoleAgentBindings(roles *PartialRoleConfigs) {
	if roles == nil {
		return
	}
	if roles.Planner != nil && isEmptyRoleAgentConfig(roles.Planner.Agent) {
		roles.Planner.Agent = nil
	}
	if roles.Worker != nil && isEmptyRoleAgentConfig(roles.Worker.Agent) {
		roles.Worker.Agent = nil
	}
	if roles.Reviewer != nil && isEmptyRoleAgentConfig(roles.Reviewer.Agent) {
		roles.Reviewer.Agent = nil
	}
	if roles.Fixer != nil && isEmptyRoleAgentConfig(roles.Fixer.Agent) {
		roles.Fixer.Agent = nil
	}
}

func cloneRoleAgentConfig(agent *RoleAgentConfig) *RoleAgentConfig {
	if agent == nil {
		return nil
	}
	cloned := &RoleAgentConfig{
		Profile: cloneStringPtr(agent.Profile),
		Model:   cloneStringPtr(agent.Model),
	}
	if agent.Vendor != nil {
		vendor := *agent.Vendor
		cloned.Vendor = &vendor
	}
	return cloned
}

func mergeAgentTimeoutConfig(config *AgentTimeoutConfig, partial PartialAgentTimeoutConfig) {
	if partial.PlannerSeconds != nil {
		config.PlannerSeconds = *partial.PlannerSeconds
		config.PlannerMaxRuntimeSeconds = *partial.PlannerSeconds
	}
	if partial.WorkerSeconds != nil {
		config.WorkerSeconds = *partial.WorkerSeconds
		config.WorkerMaxRuntimeSeconds = *partial.WorkerSeconds
	}
	if partial.ReviewerSeconds != nil {
		config.ReviewerSeconds = *partial.ReviewerSeconds
		config.ReviewerMaxRuntimeSeconds = *partial.ReviewerSeconds
	}
	if partial.FixerSeconds != nil {
		config.FixerSeconds = *partial.FixerSeconds
		config.FixerMaxRuntimeSeconds = *partial.FixerSeconds
	}
	if partial.PlannerIdleTimeoutSeconds != nil {
		config.PlannerIdleTimeoutSeconds = *partial.PlannerIdleTimeoutSeconds
	}
	if partial.PlannerMaxRuntimeSeconds != nil {
		config.PlannerMaxRuntimeSeconds = *partial.PlannerMaxRuntimeSeconds
		config.PlannerSeconds = *partial.PlannerMaxRuntimeSeconds
	}
	if partial.WorkerIdleTimeoutSeconds != nil {
		config.WorkerIdleTimeoutSeconds = *partial.WorkerIdleTimeoutSeconds
	}
	if partial.WorkerMaxRuntimeSeconds != nil {
		config.WorkerMaxRuntimeSeconds = *partial.WorkerMaxRuntimeSeconds
		config.WorkerSeconds = *partial.WorkerMaxRuntimeSeconds
	}
	if partial.ReviewerIdleTimeoutSeconds != nil {
		config.ReviewerIdleTimeoutSeconds = *partial.ReviewerIdleTimeoutSeconds
	}
	if partial.ReviewerMaxRuntimeSeconds != nil {
		config.ReviewerMaxRuntimeSeconds = *partial.ReviewerMaxRuntimeSeconds
		config.ReviewerSeconds = *partial.ReviewerMaxRuntimeSeconds
	}
	if partial.FixerIdleTimeoutSeconds != nil {
		config.FixerIdleTimeoutSeconds = *partial.FixerIdleTimeoutSeconds
	}
	if partial.FixerMaxRuntimeSeconds != nil {
		config.FixerMaxRuntimeSeconds = *partial.FixerMaxRuntimeSeconds
		config.FixerSeconds = *partial.FixerMaxRuntimeSeconds
	}
}

func mergeLoggingConfig(config *LoggingConfig, partial PartialLoggingConfig) {
	if partial.Level != nil {
		config.Level = *partial.Level
	}

	if partial.MaxSizeMB != nil {
		config.MaxSizeMB = *partial.MaxSizeMB
	}

	if partial.MaxFiles != nil {
		config.MaxFiles = *partial.MaxFiles
	}
}

func mergeNotificationConfig(config *NotificationConfig, partial PartialNotificationConfig) {
	if partial.InApp != nil {
		config.InApp = *partial.InApp
	}

	if partial.Osascript != nil {
		mergeOsascriptNotificationConfig(&config.Osascript, *partial.Osascript)
	}

	if partial.Webhook != nil {
		mergeWebhookNotificationConfig(&config.Webhook, *partial.Webhook)
	}
}

func mergeWebhookNotificationConfig(config *WebhookNotificationConfig, partial PartialWebhookNotificationConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}

	if partial.URLEnv != nil {
		config.URLEnv = *partial.URLEnv
	}

	if partial.Format != nil {
		config.Format = *partial.Format
	}

	if partial.Levels != nil {
		config.Levels = cloneSoundLevels(*partial.Levels)
	}

	if partial.ThrottleWindowSeconds != nil {
		config.ThrottleWindowSeconds = *partial.ThrottleWindowSeconds
	}

	if partial.Mode != nil {
		config.Mode = strings.TrimSpace(*partial.Mode)
	}

	if partial.AppIDEnv != nil {
		config.AppIDEnv = strings.TrimSpace(*partial.AppIDEnv)
	}

	if partial.AppSecretEnv != nil {
		config.AppSecretEnv = strings.TrimSpace(*partial.AppSecretEnv)
	}

	if partial.ChatID != nil {
		config.ChatID = strings.TrimSpace(*partial.ChatID)
	}

	if partial.MentionOpenIds != nil {
		ids := make([]string, 0, len(*partial.MentionOpenIds))
		for _, id := range *partial.MentionOpenIds {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				ids = append(ids, trimmed)
			}
		}
		config.MentionOpenIds = ids
	}
}

func mergeOsascriptNotificationConfig(config *OsascriptNotificationConfig, partial PartialOsascriptNotificationConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}

	if partial.SoundForLevels != nil {
		config.SoundForLevels = cloneSoundLevels(*partial.SoundForLevels)
	}

	if partial.ThrottleWindowSeconds != nil {
		config.ThrottleWindowSeconds = *partial.ThrottleWindowSeconds
	}
}

func mergeDisclosureConfig(config *DisclosureConfig, partial PartialDisclosureConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}

	if partial.IncludeAgent != nil {
		config.IncludeAgent = *partial.IncludeAgent
	}

	if partial.IncludeOS != nil {
		config.IncludeOS = *partial.IncludeOS
	}

	if partial.Channels != nil {
		mergeDisclosureChannelsConfig(&config.Channels, *partial.Channels)
	}
}

func mergeDisclosureChannelsConfig(config *DisclosureChannelsConfig, partial PartialDisclosureChannelsConfig) {
	if partial.GitCommit != nil {
		config.GitCommit = *partial.GitCommit
	}
	if partial.PullRequest != nil {
		config.PullRequest = *partial.PullRequest
	}
	if partial.IssueComment != nil {
		config.IssueComment = *partial.IssueComment
	}
	if partial.ReviewComment != nil {
		config.ReviewComment = *partial.ReviewComment
	}
	if partial.InlineCommentVisible != nil {
		config.InlineCommentVisible = *partial.InlineCommentVisible
	}
}

func mergeToolPathsConfig(config *ToolPathsConfig, partial PartialToolPathsConfig) {
	if partial.GitPath != nil {
		config.GitPath = stringPtr(*partial.GitPath)
	}

	if partial.GHPath != nil {
		config.GHPath = stringPtr(*partial.GHPath)
	}

	if partial.LooperPath != nil {
		config.LooperPath = stringPtr(*partial.LooperPath)
	}

	if partial.OsascriptPath != nil {
		config.OsascriptPath = stringPtr(*partial.OsascriptPath)
	}

	if partial.PlanePath != nil {
		config.PlanePath = stringPtr(*partial.PlanePath)
	}

	if partial.BrowserPath != nil {
		config.BrowserPath = stringPtr(*partial.BrowserPath)
	}
}

func mergeDaemonConfig(config *DaemonConfig, partial PartialDaemonConfig) {
	if partial.Mode != nil {
		config.Mode = *partial.Mode
	}

	if partial.RestartPolicy != nil {
		config.RestartPolicy = *partial.RestartPolicy
	}

	if partial.RestartThrottleSeconds != nil {
		config.RestartThrottleSeconds = *partial.RestartThrottleSeconds
	}

	if partial.PlistPath != nil {
		config.PlistPath = stringPtr(*partial.PlistPath)
	}

	if partial.LogDir != nil {
		config.LogDir = *partial.LogDir
	}

	if partial.ShutdownTimeoutMS != nil {
		config.ShutdownTimeoutMS = *partial.ShutdownTimeoutMS
	}

	if partial.WorkingDirectory != nil {
		config.WorkingDirectory = *partial.WorkingDirectory
	}

	if partial.Environment != nil {
		config.Environment = mergeStringMap(config.Environment, partial.Environment)
	}

	if partial.WorktreeCleanup != nil {
		mergeWorktreeCleanupConfig(&config.WorktreeCleanup, *partial.WorktreeCleanup)
	}

	if partial.DiskBackpressure != nil {
		mergeDiskBackpressureConfig(&config.DiskBackpressure, *partial.DiskBackpressure)
	}
}

func mergeDiskBackpressureConfig(config *DiskBackpressureConfig, partial PartialDiskBackpressureConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}
	if partial.Path != nil {
		config.Path = *partial.Path
	}
	if partial.HighWatermarkPercent != nil {
		config.HighWatermarkPercent = *partial.HighWatermarkPercent
	}
	if partial.HardStopPercent != nil {
		config.HardStopPercent = *partial.HardStopPercent
	}
}

func mergeWorktreeCleanupConfig(config *WorktreeCleanupConfig, partial PartialWorktreeCleanupConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}
	if partial.Interval != nil {
		config.Interval = *partial.Interval
	}
	if partial.RetentionDays != nil {
		config.RetentionDays = *partial.RetentionDays
	}
	if partial.MaxPerTick != nil {
		config.MaxPerTick = *partial.MaxPerTick
	}
	if partial.IncludeOrphans != nil {
		config.IncludeOrphans = *partial.IncludeOrphans
	}
	if partial.DryRun != nil {
		config.DryRun = *partial.DryRun
	}
}

func mergePackageConfig(config *PackageConfig, partial PartialPackageConfig) {
	if partial.Distribution != nil {
		config.Distribution = *partial.Distribution
	}

	if partial.AutoUpgradeEnabled != nil {
		config.AutoUpgradeEnabled = *partial.AutoUpgradeEnabled
	}

	if partial.AutoMigrateOnStartup != nil {
		config.AutoMigrateOnStartup = *partial.AutoMigrateOnStartup
	}

	if partial.RequireBackupBeforeMigrate != nil {
		config.RequireBackupBeforeMigrate = *partial.RequireBackupBeforeMigrate
	}
}

func mergeDefaultsConfig(config *DefaultsConfig, partial PartialDefaultsConfig) {
	if partial.BaseBranch != nil {
		config.BaseBranch = *partial.BaseBranch
	}

	if partial.AllowAutoCommit != nil {
		config.AllowAutoCommit = *partial.AllowAutoCommit
	}

	if partial.AllowAutoPush != nil {
		config.AllowAutoPush = *partial.AllowAutoPush
	}

	if partial.WorkerShepherd != nil {
		config.WorkerShepherd = *partial.WorkerShepherd
	}

	if partial.AllowAutoApprove != nil {
		config.AllowAutoApprove = *partial.AllowAutoApprove
	}

	if partial.AllowAutoMerge != nil {
		config.AllowAutoMerge = *partial.AllowAutoMerge
	}

	if partial.AllowRiskyFixes != nil {
		config.AllowRiskyFixes = *partial.AllowRiskyFixes
	}

	if partial.FixAllPullRequests != nil {
		config.FixAllPullRequests = *partial.FixAllPullRequests
	}

	if partial.OpenPRStrategy != nil {
		config.OpenPRStrategy = *partial.OpenPRStrategy
	}

	if partial.AddSnapshotMode != nil {
		config.AddSnapshotMode = *partial.AddSnapshotMode
	}

	if partial.Loop != nil {
		mergeDefaultsLoopConfig(&config.Loop, *partial.Loop)
	}
}

func mergeDefaultsLoopConfig(config *DefaultsLoopConfig, partial PartialDefaultsLoopConfig) {
	if partial.QuietPeriodSeconds != nil {
		config.QuietPeriodSeconds = *partial.QuietPeriodSeconds
	}
}

func mergeReviewerConfig(config *ReviewerConfig, partial PartialReviewerConfig) {
	if partial.Loop != nil {
		mergeReviewerLoopConfig(&config.Loop, *partial.Loop)
	}
	if partial.Retry != nil {
		mergeReviewerRetryConfig(&config.Retry, *partial.Retry)
	}
	if partial.Scope != nil {
		config.Scope = *partial.Scope
	}
	if partial.PublishMode != nil {
		config.PublishMode = *partial.PublishMode
	}
	if partial.ReviewEvents != nil {
		mergeReviewerReviewEventsConfig(&config.ReviewEvents, *partial.ReviewEvents)
	}
	if partial.DetectDuplicateFindings != nil {
		config.DetectDuplicateFindings = *partial.DetectDuplicateFindings
	} else if partial.DedupeFindings != nil {
		config.DetectDuplicateFindings = *partial.DedupeFindings
	}
	if partial.NativeResume != nil {
		mergeReviewerNativeResumeConfig(&config.NativeResume, *partial.NativeResume)
	}
	if partial.ThreadResolution != nil {
		mergeReviewerThreadResolutionConfig(&config.ThreadResolution, *partial.ThreadResolution)
	}
	if partial.RelatedFileGroups != nil {
		if partial.RelatedFileGroups.Enabled != nil {
			config.RelatedFileGroups.Enabled = *partial.RelatedFileGroups.Enabled
		}
		if partial.RelatedFileGroups.MinChangedFiles != nil {
			config.RelatedFileGroups.MinChangedFiles = *partial.RelatedFileGroups.MinChangedFiles
		}
	}
}

func mergeReviewerRetryConfig(config *ReviewerRetryConfig, partial PartialReviewerRetryConfig) {
	if partial.EnhancedTransientClassification != nil {
		config.EnhancedTransientClassification = *partial.EnhancedTransientClassification
	}
	if partial.ExtraTransientErrorPatterns != nil {
		config.ExtraTransientErrorPatterns = append([]string(nil), (*partial.ExtraTransientErrorPatterns)...)
	}
	if partial.RecoverExistingMatchedFailures != nil {
		config.RecoverExistingMatchedFailures = *partial.RecoverExistingMatchedFailures
	}
	if partial.AutoRecoveryMaxAttempts != nil {
		config.AutoRecoveryMaxAttempts = *partial.AutoRecoveryMaxAttempts
	}
	if partial.MaxDelayMS != nil {
		config.MaxDelayMS = *partial.MaxDelayMS
	}
	*config = NormalizeReviewerRetryConfig(*config)
}

func mergeReviewerNativeResumeConfig(config *ReviewerNativeResumeConfig, partial PartialReviewerNativeResumeConfig) {
	if partial.OnHeadChange != nil {
		config.OnHeadChange = *partial.OnHeadChange
	}
	if partial.ReReviewPromptOnHeadChange != nil {
		config.ReReviewPromptOnHeadChange = *partial.ReReviewPromptOnHeadChange
	}
}

func mergeReviewerThreadResolutionConfig(config *ReviewerThreadResolutionConfig, partial PartialReviewerThreadResolutionConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}
	if partial.Mode != nil {
		config.Mode = *partial.Mode
	}
	if partial.Scope != nil {
		config.Scope = *partial.Scope
	}
	if partial.AutoResolve != nil {
		config.AutoResolve = *partial.AutoResolve
	}
	if partial.RequireAuditComment != nil {
		config.RequireAuditComment = *partial.RequireAuditComment
	}
	if partial.RequireNewHeadSinceThread != nil {
		config.RequireNewHeadSinceThread = *partial.RequireNewHeadSinceThread
	}
	if partial.RequireCurrentReviewRequest != nil {
		config.RequireCurrentReviewRequest = *partial.RequireCurrentReviewRequest
	}
	if partial.MaxThreadsPerRun != nil {
		config.MaxThreadsPerRun = *partial.MaxThreadsPerRun
	}
}

func mergeReviewerReviewEventsConfig(config *ReviewerReviewEventsConfig, partial PartialReviewerReviewEventsConfig) {
	if partial.Clean != nil {
		config.Clean = *partial.Clean
	}
	if partial.Blocking != nil {
		config.Blocking = *partial.Blocking
	}
}

func mergeReviewerLoopConfig(config *ReviewerLoopConfig, partial PartialReviewerLoopConfig) {
	if partial.EnabledByDefault != nil {
		config.EnabledByDefault = *partial.EnabledByDefault
	}
	if partial.QuietPeriodSeconds != nil {
		config.QuietPeriodSeconds = *partial.QuietPeriodSeconds
	}
	if partial.MinPublishIntervalSeconds != nil {
		config.MinPublishIntervalSeconds = *partial.MinPublishIntervalSeconds
	}
	if partial.MaxIterationsPerPR != nil {
		config.MaxIterationsPerPR = *partial.MaxIterationsPerPR
	}
	if partial.MaxIterationsPerHead != nil {
		config.MaxIterationsPerHead = *partial.MaxIterationsPerHead
	}
	if partial.MaxWallClockSeconds != nil {
		config.MaxWallClockSeconds = *partial.MaxWallClockSeconds
	}
	if partial.MaxConsecutiveFailures != nil {
		config.MaxConsecutiveFailures = *partial.MaxConsecutiveFailures
	}
	if partial.MaxAgentExecutionsPerPR != nil {
		config.MaxAgentExecutionsPerPR = *partial.MaxAgentExecutionsPerPR
	}
	if partial.StopOnApproved != nil {
		config.StopOnApproved = *partial.StopOnApproved
	}
	if partial.StopOnReadyLabel != nil {
		config.StopOnReadyLabel = *partial.StopOnReadyLabel
	}
	if partial.StopOnIdenticalOutput != nil {
		config.StopOnIdenticalOutput = *partial.StopOnIdenticalOutput
	}
	if partial.MaxPublishesPerPR != nil {
		config.MaxPublishesPerPR = *partial.MaxPublishesPerPR
	}
}

func mergeInstructionsConfig(config *InstructionsConfig, partial PartialInstructionsConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}
	if partial.MaxBytes != nil {
		config.MaxBytes = *partial.MaxBytes
	}
}

func mergeRoleConfigs(config *RoleConfigs, partial PartialRoleConfigs) {
	if partial.Coordinator != nil {
		mergeCoordinatorRoleConfig(&config.Coordinator, *partial.Coordinator)
	}
	if partial.Planner != nil {
		mergePlannerRoleConfig(&config.Planner, *partial.Planner)
	}
	if partial.Reviewer != nil {
		mergeReviewerRoleConfig(&config.Reviewer, *partial.Reviewer)
	}
	if partial.Fixer != nil {
		mergeFixerRoleConfig(&config.Fixer, *partial.Fixer)
	}
	if partial.Worker != nil {
		mergeWorkerRoleConfig(&config.Worker, *partial.Worker)
	}
}

func mergeCoordinatorRoleConfig(config *CoordinatorRoleConfig, partial PartialCoordinatorRoleConfig) {
	if partial.Identity != nil {
		config.Identity = strings.TrimSpace(*partial.Identity)
	}
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}
	if partial.PollInterval != nil {
		config.PollInterval = *partial.PollInterval
	}
	if partial.Triage != nil {
		mergeCoordinatorTriageConfig(&config.Triage, *partial.Triage)
	}
	if partial.Dispatch != nil {
		mergeCoordinatorDispatchConfig(&config.Dispatch, *partial.Dispatch)
	}
	if partial.Dependencies != nil {
		mergeCoordinatorDependenciesConfig(&config.Dependencies, *partial.Dependencies)
	}
	if partial.MergeWatch != nil {
		mergeCoordinatorMergeWatchConfig(&config.MergeWatch, *partial.MergeWatch)
	}
}

func mergeCoordinatorTriageConfig(config *CoordinatorTriageConfig, partial PartialCoordinatorTriageConfig) {
	if partial.TriagedLabel != nil {
		config.TriagedLabel = *partial.TriagedLabel
	}
	if partial.MaxIssueAgeDays != nil {
		config.MaxIssueAgeDays = *partial.MaxIssueAgeDays
	}
	if partial.MaxPerTick != nil {
		config.MaxPerTick = *partial.MaxPerTick
	}
	if partial.Disposition != nil {
		mergeCoordinatorTriageDispositionConfig(&config.Disposition, *partial.Disposition)
	}
}

func mergeCoordinatorTriageDispositionConfig(config *CoordinatorTriageDispositionConfig, partial PartialCoordinatorTriageDispositionConfig) {
	if partial.OutOfScopeLabel != nil {
		config.OutOfScopeLabel = *partial.OutOfScopeLabel
	}
	if partial.UnclearLabel != nil {
		config.UnclearLabel = *partial.UnclearLabel
	}
	if partial.ReTriageOnAuthorReply != nil {
		config.ReTriageOnAuthorReply = *partial.ReTriageOnAuthorReply
	}
}

func mergeCoordinatorDispatchConfig(config *CoordinatorDispatchConfig, partial PartialCoordinatorDispatchConfig) {
	if partial.Mode != nil {
		config.Mode = *partial.Mode
	}
	if partial.HumanGate != nil {
		mergeCoordinatorDispatchHumanGateConfig(&config.HumanGate, *partial.HumanGate)
	}
	if partial.Autonomous != nil {
		mergeCoordinatorDispatchAutonomousConfig(&config.Autonomous, *partial.Autonomous)
	}
	if partial.AssignTo != nil {
		config.AssignTo = *partial.AssignTo
	}
}

func mergeCoordinatorDispatchHumanGateConfig(config *CoordinatorDispatchHumanGateConfig, partial PartialCoordinatorDispatchHumanGateConfig) {
	if partial.SlashCommands != nil {
		config.SlashCommands = cloneStrings(*partial.SlashCommands)
	}
	if partial.AllowedUsers != nil {
		config.AllowedUsers = cloneStrings(*partial.AllowedUsers)
	}
}

func mergeCoordinatorDispatchAutonomousConfig(config *CoordinatorDispatchAutonomousConfig, partial PartialCoordinatorDispatchAutonomousConfig) {
	if partial.DelayMinutes != nil {
		config.DelayMinutes = *partial.DelayMinutes
	}
	if partial.HoldLabel != nil {
		config.HoldLabel = *partial.HoldLabel
	}
}

func mergeCoordinatorDependenciesConfig(config *CoordinatorDependenciesConfig, partial PartialCoordinatorDependenciesConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}
	if partial.APITimeoutSeconds != nil {
		config.APITimeoutSeconds = *partial.APITimeoutSeconds
	}
	if partial.APIRetryAttempts != nil {
		config.APIRetryAttempts = *partial.APIRetryAttempts
	}
}

func mergeCoordinatorMergeWatchConfig(config *CoordinatorMergeWatchConfig, partial PartialCoordinatorMergeWatchConfig) {
	if partial.TransientRetries != nil {
		config.TransientRetries = *partial.TransientRetries
	}
	if partial.MaxIndeterminateDuration != nil {
		config.MaxIndeterminateDuration = *partial.MaxIndeterminateDuration
	}
}

func mergePlannerRoleConfig(config *PlannerRoleConfig, partial PartialPlannerRoleConfig) {
	if partial.Identity != nil {
		config.Identity = strings.TrimSpace(*partial.Identity)
	}
	if partial.AutoDiscovery != nil {
		config.AutoDiscovery = *partial.AutoDiscovery
	}
	if partial.PreSpecDecisionGrill != nil {
		config.PreSpecDecisionGrill = *partial.PreSpecDecisionGrill
	}
	if partial.Triggers != nil {
		mergeIssueRoleTriggersConfig(&config.Triggers, *partial.Triggers)
	}
	if partial.Instructions != nil {
		config.Instructions = *partial.Instructions
	}
	if partial.Agent != nil {
		mergeRoleAgentConfig(&config.Agent, partial.Agent)
	}
}

func mergeWorkerRoleConfig(config *WorkerRoleConfig, partial PartialWorkerRoleConfig) {
	if partial.Identity != nil {
		config.Identity = strings.TrimSpace(*partial.Identity)
	}
	if partial.AutoDiscovery != nil {
		config.AutoDiscovery = *partial.AutoDiscovery
	}
	if partial.Triggers != nil {
		mergeIssueRoleTriggersConfig(&config.Triggers, *partial.Triggers)
	}
	if partial.Instructions != nil {
		config.Instructions = *partial.Instructions
	}
	if partial.Agent != nil {
		mergeRoleAgentConfig(&config.Agent, partial.Agent)
	}
}

func mergeReviewerRoleConfig(config *ReviewerRoleConfig, partial PartialReviewerRoleConfig) {
	if partial.Nono != nil {
		nono := *partial.Nono
		config.Nono = &nono
	}
	if partial.Identity != nil {
		config.Identity = strings.TrimSpace(*partial.Identity)
	}
	if partial.AutoDiscovery != nil || partial.Triggers != nil || partial.SpecReview != nil {
		mergeReviewerRoleDiscoveryConfig(&config.Discovery, PartialReviewerRoleDiscoveryConfig{
			AutoDiscovery: partial.AutoDiscovery,
			Triggers:      partial.Triggers,
			SpecReview:    partial.SpecReview,
		})
	}
	if partial.Discovery != nil {
		mergeReviewerRoleDiscoveryConfig(&config.Discovery, *partial.Discovery)
	}
	if partial.Behavior != nil {
		mergeReviewerConfig(&config.Behavior, *partial.Behavior)
	}
	if partial.AutoMerge != nil {
		mergeReviewerAutoMergeConfig(&config.AutoMerge, *partial.AutoMerge)
	}
	if partial.Instructions != nil {
		config.Instructions = *partial.Instructions
	}
	if partial.Skills != nil {
		mergeReviewerSkillsConfig(&config.Skills, *partial.Skills)
	}
	if partial.Agent != nil {
		mergeRoleAgentConfig(&config.Agent, partial.Agent)
	}
}

func mergeReviewerAutoMergeConfig(config *ReviewerAutoMergeConfig, partial PartialReviewerAutoMergeConfig) {
	if partial.Enabled != nil {
		config.Enabled = *partial.Enabled
	}
	if partial.Strategy != nil {
		config.Strategy = *partial.Strategy
	}
	if partial.RequireBranchProtection != nil {
		config.RequireBranchProtection = *partial.RequireBranchProtection
	}
	if partial.TransientRetries != nil {
		config.TransientRetries = *partial.TransientRetries
	}
	if partial.Scope != nil {
		config.Scope = *partial.Scope
	}
}

func mergeReviewerSkillsConfig(config *ReviewerSkillsConfig, partial PartialReviewerSkillsConfig) {
	if partial.Mode != nil {
		config.Mode = *partial.Mode
	}
	if partial.Required != nil {
		config.Required = cloneStrings(*partial.Required)
	}
	if partial.Optional != nil {
		config.Optional = cloneStrings(*partial.Optional)
	}
}

func mergeReviewerRoleDiscoveryConfig(config *ReviewerRoleDiscoveryConfig, partial PartialReviewerRoleDiscoveryConfig) {
	if partial.AutoDiscovery != nil {
		config.AutoDiscovery = *partial.AutoDiscovery
	}
	if partial.Triggers != nil {
		mergeReviewerRoleTriggersConfig(&config.Triggers, *partial.Triggers)
	}
	if partial.SpecReview != nil {
		mergeReviewerSpecReviewConfig(&config.SpecReview, *partial.SpecReview)
	}
	if partial.FollowUpInterval != nil {
		config.FollowUpInterval = strings.TrimSpace(*partial.FollowUpInterval)
	}
}

func mergeFixerRoleConfig(config *FixerRoleConfig, partial PartialFixerRoleConfig) {
	if partial.Identity != nil {
		config.Identity = strings.TrimSpace(*partial.Identity)
	}
	if partial.AutoDiscovery != nil {
		config.AutoDiscovery = *partial.AutoDiscovery
	}
	if partial.Triggers != nil {
		mergeFixerRoleTriggersConfig(&config.Triggers, *partial.Triggers)
	}
	if partial.Behavior != nil {
		mergeFixerBehaviorConfig(&config.Behavior, *partial.Behavior)
	}
	if partial.Instructions != nil {
		config.Instructions = *partial.Instructions
	}
	if partial.Agent != nil {
		mergeRoleAgentConfig(&config.Agent, partial.Agent)
	}
}

func mergeFixerBehaviorConfig(config *FixerBehaviorConfig, partial PartialFixerBehaviorConfig) {
	if partial.Loop != nil {
		mergeFixerLoopConfig(&config.Loop, *partial.Loop)
	}
}

func mergeFixerLoopConfig(config *FixerLoopConfig, partial PartialFixerLoopConfig) {
	if partial.QuietPeriodSeconds != nil {
		config.QuietPeriodSeconds = *partial.QuietPeriodSeconds
	}
	if partial.MaxPushesPerPR != nil {
		config.MaxPushesPerPR = *partial.MaxPushesPerPR
	}
}

func mergeIssueRoleTriggersConfig(config *IssueRoleTriggersConfig, partial PartialIssueRoleTriggersConfig) {
	if partial.Labels != nil {
		config.Labels = cloneStrings(*partial.Labels)
	}
	if partial.LabelMode != nil {
		config.LabelMode = *partial.LabelMode
	}
	if partial.RequireAssigneeCurrentUser != nil {
		config.RequireAssigneeCurrentUser = *partial.RequireAssigneeCurrentUser
	}
	if partial.PlaneAssigneeID != nil {
		config.PlaneAssigneeID = *partial.PlaneAssigneeID
	}
}

func mergePullRequestRoleTriggersConfig(config *PullRequestRoleTriggersConfig, partial PartialPullRequestRoleTriggersConfig) {
	if partial.IncludeDrafts != nil {
		config.IncludeDrafts = *partial.IncludeDrafts
	}
	if partial.RequireReviewRequest != nil {
		config.RequireReviewRequest = *partial.RequireReviewRequest
	}
}

func mergeReviewerRoleTriggersConfig(config *ReviewerRoleTriggersConfig, partial PartialReviewerRoleTriggersConfig) {
	if partial.IncludeDrafts != nil {
		config.IncludeDrafts = *partial.IncludeDrafts
	}
	if partial.RequireReviewRequest != nil {
		config.RequireReviewRequest = *partial.RequireReviewRequest
	}
	if partial.EnableSelfReview != nil {
		config.EnableSelfReview = *partial.EnableSelfReview
	}
	if partial.Labels != nil {
		config.Labels = cloneStrings(*partial.Labels)
	}
	if partial.LabelMode != nil {
		config.LabelMode = *partial.LabelMode
	}
}

func mergeReviewerSpecReviewConfig(config *ReviewerSpecReviewConfig, partial PartialReviewerSpecReviewConfig) {
	if partial.IncludeReviewingLabel != nil {
		config.IncludeReviewingLabel = *partial.IncludeReviewingLabel
	}
	if partial.ReviewingLabel != nil {
		config.ReviewingLabel = *partial.ReviewingLabel
	}
	if partial.RequireHumanApproval != nil {
		config.RequireHumanApproval = *partial.RequireHumanApproval
	}
}

func mergeFixerRoleTriggersConfig(config *FixerRoleTriggersConfig, partial PartialFixerRoleTriggersConfig) {
	if partial.IncludeDrafts != nil {
		config.IncludeDrafts = *partial.IncludeDrafts
	}
	if partial.AuthorFilter != nil {
		config.AuthorFilter = *partial.AuthorFilter
	}
	if partial.Labels != nil {
		config.Labels = cloneStrings(*partial.Labels)
	}
	if partial.LabelMode != nil {
		config.LabelMode = *partial.LabelMode
	}
}

func mergeAnyMap(base map[string]any, override map[string]any) map[string]any {
	merged := make(map[string]any, len(base)+len(override))
	for key, value := range base {
		merged[key] = cloneAnyValue(value)
	}

	for key, value := range override {
		if baseValue, ok := merged[key]; ok {
			merged[key] = mergeAnyValue(baseValue, value)
			continue
		}

		merged[key] = cloneAnyValue(value)
	}

	return merged
}

func mergeAnyValue(base any, override any) any {
	baseMap, baseIsMap := base.(map[string]any)
	overrideMap, overrideIsMap := override.(map[string]any)
	if baseIsMap && overrideIsMap {
		return mergeAnyMap(baseMap, overrideMap)
	}

	return cloneAnyValue(override)
}

func mergeStringMap(base map[string]string, override map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(override))
	for key, value := range base {
		merged[key] = value
	}

	for key, value := range override {
		merged[key] = value
	}

	return merged
}

func cloneAnyValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return mergeAnyMap(nil, typed)
	case []any:
		cloned := make([]any, len(typed))
		for index, item := range typed {
			cloned[index] = cloneAnyValue(item)
		}

		return cloned
	default:
		return typed
	}
}

func cloneSoundLevels(levels []NotificationSoundLevel) []NotificationSoundLevel {
	if levels == nil {
		return nil
	}

	cloned := make([]NotificationSoundLevel, len(levels))
	copy(cloned, levels)
	return cloned
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	cloned := make([]string, len(values))
	copy(cloned, values)
	return cloned
}

func clonePartialConfig(partial PartialConfig) PartialConfig {
	cloned := partial
	if partial.Collab != nil {
		collab := *partial.Collab
		cloned.Collab = &collab
	}
	if partial.Identities != nil {
		identities := make(map[string]HostingIdentityConfig, len(*partial.Identities))
		for name, definition := range *partial.Identities {
			identities[name] = definition
		}
		cloned.Identities = &identities
	}
	if partial.Network != nil {
		network := *partial.Network
		cloned.Network = &network
	}
	if partial.Agent != nil {
		cloned.Agent = clonePartialAgentConfig(partial.Agent)
	}
	if partial.Defaults != nil {
		defaults := *partial.Defaults
		cloned.Defaults = &defaults
	}
	if partial.HITL != nil {
		hitl := *partial.HITL
		if partial.HITL.Enabled != nil {
			enabled := *partial.HITL.Enabled
			hitl.Enabled = &enabled
		}
		cloned.HITL = &hitl
	}
	if partial.LegacyReviewer != nil {
		cloned.LegacyReviewer = clonePartialReviewerConfig(partial.LegacyReviewer)
	}
	if partial.Roles != nil {
		cloned.Roles = clonePartialRoleConfigs(partial.Roles)
	}
	if partial.Projects != nil {
		projects := clonePartialProjects(*partial.Projects)
		cloned.Projects = &projects
	}
	if partial.Providers != nil {
		providers := make([]PartialProviderConfig, len(*partial.Providers))
		copy(providers, *partial.Providers)
		for i := range providers {
			providers[i].Kind = cloneProviderKindPtr(providers[i].Kind)
			providers[i].BaseURL = cloneStringPtr(providers[i].BaseURL)
			providers[i].WebBaseURL = cloneStringPtr(providers[i].WebBaseURL)
			providers[i].GHPath = cloneStringPtr(providers[i].GHPath)
			providers[i].Auth = cloneProviderAuthModePtr(providers[i].Auth)
			providers[i].TokenEnv = cloneStringPtr(providers[i].TokenEnv)
			providers[i].TeaLogin = cloneStringPtr(providers[i].TeaLogin)
			providers[i].TeaPath = cloneStringPtr(providers[i].TeaPath)
			providers[i].Workspace = cloneStringPtr(providers[i].Workspace)
			providers[i].ProjectID = cloneStringPtr(providers[i].ProjectID)
		}
		cloned.Providers = &providers
	}
	return cloned
}

func clonePartialProjects(projects []PartialProjectRefConfig) []PartialProjectRefConfig {
	if projects == nil {
		return nil
	}
	cloned := make([]PartialProjectRefConfig, len(projects))
	for index, project := range projects {
		cloned[index] = PartialProjectRefConfig{
			Identity:     cloneStringPtr(project.Identity),
			ID:           project.ID,
			Name:         project.Name,
			Provider:     cloneStringPtr(project.Provider),
			Repo:         cloneStringPtr(project.Repo),
			RepoPath:     project.RepoPath,
			Path:         project.Path,
			BaseBranch:   cloneStringPtr(project.BaseBranch),
			WorktreeRoot: cloneStringPtr(project.WorktreeRoot),
			Network:      clonePartialProjectNetworkConfig(project.Network),
			Webhook:      clonePartialProjectWebhookConfig(project.Webhook),
			Instructions: cloneStringMap(project.Instructions),
			Roles:        clonePartialRoleConfigs(project.Roles),
			ProductOwner: cloneProductOwner(project.ProductOwner),
			DesignOwner:  cloneFeishuActor(project.DesignOwner),
			QA:           cloneFeishuActor(project.QA),
			Owner:        cloneFeishuActor(project.Owner),
		}
	}
	return cloned
}

func cloneProductOwner(owner *ProductOwnerConfig) *ProductOwnerConfig {
	if owner == nil {
		return nil
	}
	cloned := *owner
	return &cloned
}

func cloneFeishuActor(actor *FeishuActorConfig) *FeishuActorConfig {
	if actor == nil {
		return nil
	}
	cloned := *actor
	return &cloned
}

func clonePartialProjectNetworkConfig(config *PartialProjectNetworkConfig) *PartialProjectNetworkConfig {
	if config == nil {
		return nil
	}
	cloned := *config
	return &cloned
}

func clonePartialProjectWebhookConfig(config *PartialProjectWebhookConfig) *PartialProjectWebhookConfig {
	if config == nil {
		return nil
	}
	cloned := *config
	return &cloned
}

func clonePartialReviewerConfig(config *PartialReviewerConfig) *PartialReviewerConfig {
	if config == nil {
		return nil
	}
	cloned := *config
	if config.Loop != nil {
		loop := *config.Loop
		cloned.Loop = &loop
	}
	if config.Retry != nil {
		retry := *config.Retry
		if config.Retry.ExtraTransientErrorPatterns != nil {
			patterns := append([]string(nil), (*config.Retry.ExtraTransientErrorPatterns)...)
			retry.ExtraTransientErrorPatterns = &patterns
		}
		cloned.Retry = &retry
	}
	if config.ReviewEvents != nil {
		reviewEvents := *config.ReviewEvents
		cloned.ReviewEvents = &reviewEvents
	}
	if config.NativeResume != nil {
		nativeResume := *config.NativeResume
		cloned.NativeResume = &nativeResume
	}
	if config.ThreadResolution != nil {
		threadResolution := *config.ThreadResolution
		cloned.ThreadResolution = &threadResolution
	}
	return &cloned
}

func cloneProjects(projects []PartialProjectRefConfig) []ProjectRefConfig {
	if projects == nil {
		return nil
	}

	cloned := make([]ProjectRefConfig, len(projects))
	for index, project := range projects {
		roles := mergeLegacyProjectInstructionsIntoRoles(clonePartialRoleConfigs(project.Roles), project.Instructions)
		canonicalizePartialRoleAgentBindings(roles)
		repoPath := firstNonEmpty(project.RepoPath, project.Path)

		cloned[index] = ProjectRefConfig{
			ID:       project.ID,
			Name:     project.Name,
			RepoPath: repoPath,
			Path:     project.Path,
			Network:  ProjectNetworkConfig{Mode: NetworkModeOff},
			Roles:    roles,
		}
		if project.Identity != nil {
			cloned[index].Identity = strings.TrimSpace(*project.Identity)
		}
		if project.Provider != nil {
			cloned[index].Provider = strings.TrimSpace(*project.Provider)
		}
		if project.Repo != nil {
			cloned[index].Repo = strings.TrimSpace(*project.Repo)
		}
		if project.Network != nil && project.Network.Mode != nil {
			cloned[index].Network.Mode = *project.Network.Mode
		}
		if project.Webhook != nil {
			if project.Webhook.Mode != nil {
				cloned[index].Webhook.Mode = *project.Webhook.Mode
			}
			cloned[index].Webhook.CallbackBaseURL = strings.TrimSpace(project.Webhook.CallbackBaseURL)
		}
		cloned[index].ProductOwner = cloneProductOwner(project.ProductOwner)
		cloned[index].DesignOwner = cloneFeishuActor(project.DesignOwner)
		cloned[index].QA = cloneFeishuActor(project.QA)
		cloned[index].Owner = cloneFeishuActor(project.Owner)

		if project.BaseBranch != nil {
			cloned[index].BaseBranch = stringPtr(*project.BaseBranch)
		}

		if project.WorktreeRoot != nil {
			cloned[index].WorktreeRoot = stringPtr(*project.WorktreeRoot)
		}
	}

	return cloned
}

func cloneProviderKindPtr(value *ProviderKind) *ProviderKind {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneProviderConfigs(providers []PartialProviderConfig) []ProviderConfig {
	if providers == nil {
		return nil
	}
	cloned := make([]ProviderConfig, len(providers))
	for index, provider := range providers {
		kind := ProviderKindGitHub
		if provider.Kind != nil {
			kind = *provider.Kind
		}
		cloned[index] = ProviderConfig{
			ID:             strings.TrimSpace(provider.ID),
			Kind:           kind,
			GHPath:         cloneStringPtr(provider.GHPath),
			WebBaseURL:     cloneStringPtr(provider.WebBaseURL),
			TokenEnv:       cloneStringPtr(provider.TokenEnv),
			TeaLogin:       cloneStringPtr(provider.TeaLogin),
			TeaPath:        cloneStringPtr(provider.TeaPath),
			Workspace:      cloneStringPtr(provider.Workspace),
			ProjectID:      cloneStringPtr(provider.ProjectID),
			StrictDispatch: clonePlaneStrictDispatchConfig(provider.StrictDispatch),
		}
		if provider.Auth != nil {
			cloned[index].Auth = *provider.Auth
		}
		if provider.BaseURL != nil {
			cloned[index].BaseURL = normalizeBaseURL(*provider.BaseURL)
		}
		normalizeProviderConfig(&cloned[index])
	}
	return cloned
}

func cloneProviderAuthModePtr(value *ProviderAuthMode) *ProviderAuthMode {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneProjectNetworkConfig(config *ProjectNetworkConfig) *ProjectNetworkConfig {
	if config == nil {
		return nil
	}
	cloned := *config
	return &cloned
}

func mergeLegacyProjectInstructionsIntoRoles(roles *PartialRoleConfigs, instructions map[string]string) *PartialRoleConfigs {
	if len(instructions) == 0 {
		return roles
	}
	if roles == nil {
		roles = &PartialRoleConfigs{}
	}
	for role, text := range instructions {
		switch role {
		case "planner":
			if roles.Planner == nil {
				roles.Planner = &PartialPlannerRoleConfig{}
			}
			if roles.Planner.Instructions == nil {
				roles.Planner.Instructions = stringPtr(text)
			}
		case "worker":
			if roles.Worker == nil {
				roles.Worker = &PartialWorkerRoleConfig{}
			}
			if roles.Worker.Instructions == nil {
				roles.Worker.Instructions = stringPtr(text)
			}
		case "reviewer":
			if roles.Reviewer == nil {
				roles.Reviewer = &PartialReviewerRoleConfig{}
			}
			if roles.Reviewer.Instructions == nil {
				roles.Reviewer.Instructions = stringPtr(text)
			}
		case "fixer":
			if roles.Fixer == nil {
				roles.Fixer = &PartialFixerRoleConfig{}
			}
			if roles.Fixer.Instructions == nil {
				roles.Fixer.Instructions = stringPtr(text)
			}
		}
	}
	return roles
}

func clonePartialAgentConfig(agent *PartialAgentConfig) *PartialAgentConfig {
	if agent == nil {
		return nil
	}
	cloned := *agent
	cloned.Vendor = nil
	if agent.Vendor != nil {
		vendor := *agent.Vendor
		cloned.Vendor = &vendor
	}
	cloned.Model = cloneStringPtr(agent.Model)
	cloned.Profiles = cloneAgentProfiles(agent.Profiles)
	if agent.Params != nil {
		cloned.Params = mergeAnyMap(nil, agent.Params)
	}
	if agent.Env != nil {
		cloned.Env = cloneStringMap(agent.Env)
	}
	if agent.Timeouts != nil {
		timeouts := *agent.Timeouts
		cloned.Timeouts = &timeouts
	}
	if agent.NativeResume != nil {
		nativeResume := *agent.NativeResume
		cloned.NativeResume = &nativeResume
	}
	return &cloned
}

func cloneAgentProfiles(profiles map[string]AgentBindingConfig) map[string]AgentBindingConfig {
	if profiles == nil {
		return nil
	}
	cloned := make(map[string]AgentBindingConfig, len(profiles))
	for id, binding := range profiles {
		cloned[id] = cloneAgentBindingConfig(binding)
	}
	return cloned
}

func clonePartialRoleConfigs(configs *PartialRoleConfigs) *PartialRoleConfigs {
	if configs == nil {
		return nil
	}
	cloned := PartialRoleConfigs{}
	if configs.Planner != nil {
		planner := *configs.Planner
		planner.Identity = cloneStringPtr(configs.Planner.Identity)
		if configs.Planner.Triggers != nil {
			triggers := *configs.Planner.Triggers
			if triggers.Labels != nil {
				labels := cloneStrings(*triggers.Labels)
				triggers.Labels = &labels
			}
			planner.Triggers = &triggers
		}
		planner.Agent = cloneRoleAgentConfig(configs.Planner.Agent)
		cloned.Planner = &planner
	}
	if configs.Worker != nil {
		worker := *configs.Worker
		worker.Identity = cloneStringPtr(configs.Worker.Identity)
		if configs.Worker.Triggers != nil {
			triggers := *configs.Worker.Triggers
			if triggers.Labels != nil {
				labels := cloneStrings(*triggers.Labels)
				triggers.Labels = &labels
			}
			worker.Triggers = &triggers
		}
		worker.Agent = cloneRoleAgentConfig(configs.Worker.Agent)
		cloned.Worker = &worker
	}
	if configs.Coordinator != nil {
		coordinator := *configs.Coordinator
		coordinator.Identity = cloneStringPtr(configs.Coordinator.Identity)
		if configs.Coordinator.Triage != nil {
			triage := *configs.Coordinator.Triage
			if configs.Coordinator.Triage.Disposition != nil {
				disposition := *configs.Coordinator.Triage.Disposition
				triage.Disposition = &disposition
			}
			coordinator.Triage = &triage
		}
		if configs.Coordinator.Dispatch != nil {
			dispatch := *configs.Coordinator.Dispatch
			if configs.Coordinator.Dispatch.HumanGate != nil {
				humanGate := *configs.Coordinator.Dispatch.HumanGate
				if humanGate.SlashCommands != nil {
					slashCommands := cloneStrings(*humanGate.SlashCommands)
					humanGate.SlashCommands = &slashCommands
				}
				if humanGate.AllowedUsers != nil {
					allowedUsers := cloneStrings(*humanGate.AllowedUsers)
					humanGate.AllowedUsers = &allowedUsers
				}
				dispatch.HumanGate = &humanGate
			}
			if configs.Coordinator.Dispatch.Autonomous != nil {
				autonomous := *configs.Coordinator.Dispatch.Autonomous
				dispatch.Autonomous = &autonomous
			}
			coordinator.Dispatch = &dispatch
		}
		cloned.Coordinator = &coordinator
	}
	if configs.Reviewer != nil {
		reviewer := *configs.Reviewer
		reviewer.Identity = cloneStringPtr(configs.Reviewer.Identity)
		if configs.Reviewer.Discovery != nil {
			discovery := *configs.Reviewer.Discovery
			if configs.Reviewer.Discovery.Triggers != nil {
				triggers := *configs.Reviewer.Discovery.Triggers
				if triggers.Labels != nil {
					labels := cloneStrings(*triggers.Labels)
					triggers.Labels = &labels
				}
				discovery.Triggers = &triggers
			}
			if configs.Reviewer.Discovery.SpecReview != nil {
				specReview := *configs.Reviewer.Discovery.SpecReview
				discovery.SpecReview = &specReview
			}
			reviewer.Discovery = &discovery
		}
		if configs.Reviewer.Triggers != nil {
			triggers := *configs.Reviewer.Triggers
			if triggers.Labels != nil {
				labels := cloneStrings(*triggers.Labels)
				triggers.Labels = &labels
			}
			reviewer.Triggers = &triggers
		}
		if configs.Reviewer.SpecReview != nil {
			specReview := *configs.Reviewer.SpecReview
			reviewer.SpecReview = &specReview
		}
		if configs.Reviewer.Behavior != nil {
			behavior := *configs.Reviewer.Behavior
			if configs.Reviewer.Behavior.Loop != nil {
				loop := *configs.Reviewer.Behavior.Loop
				behavior.Loop = &loop
			}
			if configs.Reviewer.Behavior.Retry != nil {
				retry := *configs.Reviewer.Behavior.Retry
				if configs.Reviewer.Behavior.Retry.ExtraTransientErrorPatterns != nil {
					patterns := append([]string(nil), (*configs.Reviewer.Behavior.Retry.ExtraTransientErrorPatterns)...)
					retry.ExtraTransientErrorPatterns = &patterns
				}
				behavior.Retry = &retry
			}
			if configs.Reviewer.Behavior.ReviewEvents != nil {
				reviewEvents := *configs.Reviewer.Behavior.ReviewEvents
				behavior.ReviewEvents = &reviewEvents
			}
			if configs.Reviewer.Behavior.NativeResume != nil {
				nativeResume := *configs.Reviewer.Behavior.NativeResume
				behavior.NativeResume = &nativeResume
			}
			if configs.Reviewer.Behavior.ThreadResolution != nil {
				threadResolution := *configs.Reviewer.Behavior.ThreadResolution
				behavior.ThreadResolution = &threadResolution
			}
			reviewer.Behavior = &behavior
		}
		if configs.Reviewer.Skills != nil {
			skills := *configs.Reviewer.Skills
			if skills.Required != nil {
				required := cloneStrings(*skills.Required)
				skills.Required = &required
			}
			if skills.Optional != nil {
				optional := cloneStrings(*skills.Optional)
				skills.Optional = &optional
			}
			reviewer.Skills = &skills
		}
		reviewer.Agent = cloneRoleAgentConfig(configs.Reviewer.Agent)
		if configs.Reviewer.Nono != nil {
			nono := *configs.Reviewer.Nono
			reviewer.Nono = &nono
		}
		cloned.Reviewer = &reviewer
	}
	if configs.Fixer != nil {
		fixer := *configs.Fixer
		fixer.Identity = cloneStringPtr(configs.Fixer.Identity)
		if configs.Fixer.Triggers != nil {
			triggers := *configs.Fixer.Triggers
			if triggers.Labels != nil {
				labels := cloneStrings(*triggers.Labels)
				triggers.Labels = &labels
			}
			fixer.Triggers = &triggers
		}
		fixer.Agent = cloneRoleAgentConfig(configs.Fixer.Agent)
		cloned.Fixer = &fixer
	}
	return &cloned
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
