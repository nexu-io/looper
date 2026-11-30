package projects

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexu-io/looper/internal/bootstrap"
	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/eventlog"
	"github.com/nexu-io/looper/internal/storage"
)

const legacyProjectIDPrefix = "legacy-id-"

var nonProjectIDPattern = regexp.MustCompile(`[^a-z0-9]+`)

type DetectedRepo struct {
	Repo     string
	Provider string
}

type DetectRepoFunc func(context.Context, string) (DetectedRepo, error)

type ListWorktreesFunc func(context.Context, string) ([]WorktreeListEntry, error)

type ListOpenPullRequestsFunc func(context.Context, ListOpenPullRequestsInput) ([]PullRequestSummary, error)

type CapturePullRequestSnapshotFunc func(context.Context, CapturePullRequestSnapshotInput) (storage.PullRequestSnapshotRecord, error)

type SnapshotMode string

const (
	SnapshotModeAsync SnapshotMode = "async"
	SnapshotModeFull  SnapshotMode = "full"
	SnapshotModeOff   SnapshotMode = "off"
	queueTypeSnapshot              = "snapshot"
)

type WorktreeListEntry struct {
	Path    string
	Branch  string
	HeadSHA string
	Bare    bool
}

type ListOpenPullRequestsInput struct {
	Repo    string
	CWD     string
	Limit   int
	Timeout time.Duration
}

type PullRequestSummary struct {
	Number  int64
	State   string
	IsDraft bool
}

type CapturePullRequestSnapshotInput struct {
	ProjectID  string
	Repo       string
	PRNumber   int64
	CWD        string
	CapturedAt string
}

type Service struct {
	mutationMu   sync.Mutex
	DB           *sql.DB
	Repos        *storage.Repositories
	Logger       bootstrap.Logger
	Config       config.Config
	ConfigSource ConfigSource
	// ConfigBoundary serializes project materialization/commit/publication with
	// global config validation/publication. It prevents a valid mutation on each
	// side from combining into an invalid catalog snapshot.
	ConfigBoundary             *sync.RWMutex
	Now                        func() time.Time
	DetectRepo                 DetectRepoFunc
	GetRepositorySettings      GetRepositorySettingsFunc
	GetBranchProtection        GetBranchProtectionFunc
	ListWorktrees              ListWorktreesFunc
	ListOpenPullRequests       ListOpenPullRequestsFunc
	CapturePullRequestSnapshot CapturePullRequestSnapshotFunc
	AsyncSnapshotQueueEnabled  func() bool
	PublishProjects            func([]config.ProjectRefConfig)
	// AfterPublishProjects runs after ConfigBoundary is released. Keep any
	// external reconciliation or other potentially blocking follow-up here;
	// PublishProjects itself is part of the atomic config/catalog publication.
	AfterPublishProjects func()
}

type AddInput struct {
	Identity     *string
	ID           string
	Name         string
	RepoPath     string
	BaseBranch   string
	IDSource     string
	WorktreeRoot *string
	Repo         *string
	Provider     *string
	SnapshotMode SnapshotMode
}

type AddResult struct {
	Project                storage.ProjectRecord
	Repo                   *string
	Provider               *string
	DiscoveredPullRequests int
	DiscoveredWorktrees    int
	PendingSnapshots       int
	CapturedSnapshots      int
	Warnings               []string
}

type ProjectIDCollisionError struct{ ProjectID string }

func (e ProjectIDCollisionError) Error() string {
	return fmt.Sprintf("Derived project id collides with an existing explicit project: %s", e.ProjectID)
}

type ProjectNotFoundError struct{ Identifier string }

func (e ProjectNotFoundError) Error() string {
	return fmt.Sprintf("project not found: %s", e.Identifier)
}

type AmbiguousProjectIdentifierError struct{ Identifier string }

func (e AmbiguousProjectIdentifierError) Error() string {
	return fmt.Sprintf("project identifier matches multiple projects: %s", e.Identifier)
}

type ProjectValidationError struct{ Message string }

func (e ProjectValidationError) Error() string { return e.Message }

func (s *Service) AddProject(ctx context.Context, input AddInput) (AddResult, error) {
	if s.Repos == nil || s.Repos.Projects == nil {
		return AddResult{}, fmt.Errorf("projects repository is not configured")
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	existing, err := s.Repos.Projects.GetByID(ctx, input.ID)
	if err != nil {
		return AddResult{}, err
	}
	if existing != nil && metadataString(parseMetadata(existing.MetadataJSON), "source") == "config" {
		return AddResult{}, ProjectValidationError{Message: fmt.Sprintf("project %s is managed by config and cannot be changed through the project API", existing.ID)}
	}
	if existing != nil && !existing.Archived && input.IDSource != "derived" {
		return AddResult{}, ProjectIDCollisionError{ProjectID: input.ID}
	}
	projectID := input.ID
	if existing == nil {
		projectID = normalizeProjectID(input)
	}
	if existing == nil && projectID != input.ID {
		normalizedExisting, err := s.Repos.Projects.GetByID(ctx, projectID)
		if err != nil {
			return AddResult{}, err
		}
		if normalizedExisting != nil {
			metadata := parseMetadata(normalizedExisting.MetadataJSON)
			if normalized, _ := metadata["normalizedDerivedId"].(bool); !normalized {
				return AddResult{}, ProjectIDCollisionError{ProjectID: projectID}
			}
			existing = normalizedExisting
		}
	}

	if existing == nil {
		if err := assertValidProjectID(projectID); err != nil {
			return AddResult{}, err
		}
	}

	cfg := s.currentConfig()
	repo := input.Repo
	provider := normalizeOptionalProvider(input.Provider)
	warnings := []string{}
	if (repo == nil || provider == nil) && s.DetectRepo != nil {
		detected, detectErr := s.DetectRepo(ctx, input.RepoPath)
		if detectErr != nil {
			warnings = append(warnings, fmt.Sprintf("Could not detect repository from git remote: %s", detectErr.Error()))
		} else {
			if repo == nil && strings.TrimSpace(detected.Repo) != "" {
				if provider != nil && strings.TrimSpace(detected.Provider) != strings.TrimSpace(*provider) {
					detectedProvider := strings.TrimSpace(detected.Provider)
					if detectedProvider == "" {
						detectedProvider = "the GitHub default"
					}
					return AddResult{}, ProjectValidationError{Message: fmt.Sprintf("detected origin belongs to %s, not provider %q; pass --repo owner/name explicitly or use a checkout whose origin matches the provider", detectedProvider, strings.TrimSpace(*provider))}
				}
				value := strings.TrimSpace(detected.Repo)
				repo = &value
				if provider == nil && strings.TrimSpace(detected.Provider) != "" {
					return AddResult{}, ProjectValidationError{Message: fmt.Sprintf("non-GitHub origin matches provider %q; rerun with --provider %s to confirm the binding", strings.TrimSpace(detected.Provider), strings.TrimSpace(detected.Provider))}
				}
			}
		}
	}
	if err := validateExplicitProvider(cfg, provider); err != nil {
		return AddResult{}, err
	}
	if provider != nil && (repo == nil || strings.TrimSpace(*repo) == "") {
		return AddResult{}, ProjectValidationError{Message: "provider is set but repo is missing; pass --repo owner/name or use a checkout with a detectable origin remote"}
	}

	nowISO := currentISO(s.Now)
	metadata := parseMetadata(nil)
	if existing != nil {
		metadata = parseMetadata(existing.MetadataJSON)
	}
	derivedProjectID := deriveProjectIDFromRepoPath(input.RepoPath)
	normalizedDerivedID := false
	if normalized, _ := metadata["normalizedDerivedId"].(bool); normalized {
		normalizedDerivedID = true
	}
	if input.IDSource == "derived" && strings.HasPrefix(derivedProjectID, legacyProjectIDPrefix) && input.ID == normalizeDerivedProjectID(derivedProjectID) {
		normalizedDerivedID = true
	}
	metadata["repo"] = nil
	if repo != nil {
		metadata["repo"] = *repo
	}
	if provider != nil {
		metadata["provider"] = *provider
	} else {
		delete(metadata, "provider")
	}
	if input.Identity != nil {
		if identity := strings.TrimSpace(*input.Identity); identity != "" {
			metadata["identity"] = identity
		} else {
			delete(metadata, "identity")
		}
	}
	var previousRoles *config.PartialRoleConfigs
	if err := decodeMetadataValue(metadata, "roles", &previousRoles); err != nil {
		return AddResult{}, ProjectValidationError{Message: fmt.Sprintf("decode existing project role policy: %v", err)}
	}
	roles := projectRoleIdentityOverrides(previousRoles)
	if isForgejoProvider(cfg, provider) {
		profile := config.ProjectRefConfig{Roles: roles}
		config.ApplyForgejoProjectProfile(&profile)
		metadata["roles"] = profile.Roles
	} else if roles != nil {
		metadata["roles"] = roles
	} else {
		delete(metadata, "roles")
	}
	if input.WorktreeRoot != nil {
		metadata["worktreeRoot"] = *input.WorktreeRoot
	} else if _, ok := metadata["worktreeRoot"]; !ok {
		metadata["worktreeRoot"] = nil
	}
	if normalizedDerivedID {
		metadata["normalizedDerivedId"] = true
	}
	if existing != nil {
		if _, ok := metadata["source"]; !ok {
			metadata["source"] = "api"
		}
	} else {
		metadata["source"] = "api"
	}
	metadataJSON, err := buildAddProjectMetadataJSON(metadata)
	if err != nil {
		return AddResult{}, fmt.Errorf("marshal project metadata: %w", err)
	}

	record := storage.ProjectRecord{
		ID:           projectID,
		Name:         input.Name,
		RepoPath:     input.RepoPath,
		BaseBranch:   stringPointer(input.BaseBranch),
		Archived:     false,
		MetadataJSON: stringPointer(metadataJSON),
		CreatedAt:    nowISO,
		UpdatedAt:    nowISO,
	}
	if existing != nil {
		record.CreatedAt = existing.CreatedAt
	}
	validationProjects, validationErr := s.materializeCandidate(ctx, &record, "")
	if validationErr != nil {
		return AddResult{}, ProjectValidationError{Message: validationErr.Error()}
	}
	validationConfig := cfg
	validationConfig.Projects = validationProjects
	warning, validationErr := s.validateHostingReviewerAutoMerge(ctx, projectID, repo, input.BaseBranch, validationConfig)
	if validationErr != nil {
		return AddResult{}, validationErr
	}
	if warning != "" {
		warnings = append(warnings, warning)
	}
	var nextProjects []config.ProjectRefConfig
	publishedProjects := false
	err = s.withConfigBoundary(func() error {
		var materializeErr error
		nextProjects, materializeErr = s.materializeCandidate(ctx, &record, "")
		if materializeErr != nil {
			return ProjectValidationError{Message: materializeErr.Error()}
		}
		if upsertErr := s.Repos.Projects.Upsert(ctx, record); upsertErr != nil {
			return upsertErr
		}
		if s.PublishProjects != nil {
			s.PublishProjects(nextProjects)
			publishedProjects = true
		}
		return nil
	})
	if err != nil {
		return AddResult{}, err
	}
	if publishedProjects && s.AfterPublishProjects != nil {
		s.AfterPublishProjects()
	}

	discoveredWorktrees, err := s.discoverWorktrees(ctx, record, nowISO, &warnings)
	if err != nil {
		return AddResult{}, err
	}
	var discoveredPullRequests, pendingSnapshots, capturedSnapshots int
	if !isForgejoProvider(cfg, provider) {
		discoveredPullRequests, pendingSnapshots, capturedSnapshots, err = s.discoverPullRequests(ctx, record, repo, snapshotModeOrDefault(input.SnapshotMode), &warnings)
		if err != nil {
			return AddResult{}, err
		}
	}
	return AddResult{
		Project:                record,
		Repo:                   repo,
		Provider:               provider,
		DiscoveredPullRequests: discoveredPullRequests,
		DiscoveredWorktrees:    discoveredWorktrees,
		PendingSnapshots:       pendingSnapshots,
		CapturedSnapshots:      capturedSnapshots,
		Warnings:               warnings,
	}, nil
}

// Re-adding a project keeps explicit hosting selections while the existing
// provider-specific role profile continues to be rebuilt from its provider.
func projectRoleIdentityOverrides(previous *config.PartialRoleConfigs) *config.PartialRoleConfigs {
	if previous == nil {
		return nil
	}
	roles := &config.PartialRoleConfigs{}
	set := false
	if previous.Planner != nil && previous.Planner.Identity != nil {
		roles.Planner = &config.PartialPlannerRoleConfig{Identity: cloneStringPointer(previous.Planner.Identity)}
		set = true
	}
	if previous.Reviewer != nil && previous.Reviewer.Identity != nil {
		roles.Reviewer = &config.PartialReviewerRoleConfig{Identity: cloneStringPointer(previous.Reviewer.Identity)}
		set = true
	}
	if previous.Worker != nil && previous.Worker.Identity != nil {
		roles.Worker = &config.PartialWorkerRoleConfig{Identity: cloneStringPointer(previous.Worker.Identity)}
		set = true
	}
	if previous.Fixer != nil && previous.Fixer.Identity != nil {
		roles.Fixer = &config.PartialFixerRoleConfig{Identity: cloneStringPointer(previous.Fixer.Identity)}
		set = true
	}
	if previous.Coordinator != nil && previous.Coordinator.Identity != nil {
		roles.Coordinator = &config.PartialCoordinatorRoleConfig{Identity: cloneStringPointer(previous.Coordinator.Identity)}
		set = true
	}
	if !set {
		return nil
	}
	return roles
}

func (s *Service) Get(ctx context.Context, id string) (*storage.ProjectRecord, error) {
	if s.Repos == nil || s.Repos.Projects == nil {
		return nil, fmt.Errorf("projects repository is not configured")
	}
	return s.Repos.Projects.GetByID(ctx, id)
}

func (s *Service) List(ctx context.Context) ([]storage.ProjectRecord, error) {
	if s.Repos == nil || s.Repos.Projects == nil {
		return nil, fmt.Errorf("projects repository is not configured")
	}
	items, err := s.Repos.Projects.List(ctx)
	if err != nil {
		return nil, err
	}
	active := make([]storage.ProjectRecord, 0, len(items))
	for _, item := range items {
		if !item.Archived {
			active = append(active, item)
		}
	}
	return active, nil
}

func (s *Service) RemoveProject(ctx context.Context, identifier string) (storage.ProjectRecord, error) {
	if s.Repos == nil || s.Repos.Projects == nil {
		return storage.ProjectRecord{}, fmt.Errorf("projects repository is not configured")
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	trimmed := strings.TrimSpace(identifier)
	if trimmed == "" {
		return storage.ProjectRecord{}, ProjectValidationError{Message: "project identifier is required"}
	}

	project, err := s.resolveActiveProjectForRemoval(ctx, trimmed)
	if err != nil {
		return storage.ProjectRecord{}, err
	}
	if project == nil {
		return storage.ProjectRecord{}, ProjectNotFoundError{Identifier: trimmed}
	}
	if source, _ := parseMetadata(project.MetadataJSON)["source"].(string); source == "config" {
		return storage.ProjectRecord{}, ProjectValidationError{Message: fmt.Sprintf("project %s is managed by config and cannot be removed from the CLI", project.ID)}
	}

	nowISO := currentISO(s.Now)
	cancelReason := "project archived"
	var archived bool
	publishedProjects := false
	err = s.withConfigBoundary(func() error {
		nextProjects, materializeErr := s.materializeCandidate(ctx, nil, project.ID)
		if materializeErr != nil {
			return materializeErr
		}
		var transactionErr error
		archived, transactionErr = storage.WithTransactionValue(ctx, s.DB, nil, func(tx *sql.Tx) (bool, error) {
			repos := storage.NewRepositories(tx)
			archived, archiveErr := repos.Projects.Archive(ctx, project.ID, nowISO)
			if archiveErr != nil {
				return false, archiveErr
			}
			if !archived {
				return false, nil
			}
			if _, terminateErr := repos.Loops.TerminateByProject(ctx, project.ID, nowISO); terminateErr != nil {
				return false, terminateErr
			}
			if _, cancelErr := repos.Queue.CancelByProject(ctx, project.ID, nowISO, &cancelReason); cancelErr != nil {
				return false, cancelErr
			}
			return true, nil
		})
		if transactionErr != nil || !archived {
			return transactionErr
		}
		if s.PublishProjects != nil {
			s.PublishProjects(nextProjects)
			publishedProjects = true
		}
		return nil
	})
	if err != nil {
		return storage.ProjectRecord{}, err
	}
	if publishedProjects && s.AfterPublishProjects != nil {
		s.AfterPublishProjects()
	}
	if !archived {
		return storage.ProjectRecord{}, ProjectNotFoundError{Identifier: trimmed}
	}
	project.Archived = true
	project.UpdatedAt = nowISO
	return *project, nil
}

func (s *Service) withConfigBoundary(action func() error) error {
	if s.ConfigBoundary == nil {
		return action()
	}
	s.ConfigBoundary.Lock()
	defer s.ConfigBoundary.Unlock()
	return action()
}

func (s *Service) resolveActiveProjectForRemoval(ctx context.Context, identifier string) (*storage.ProjectRecord, error) {
	project, err := s.Repos.Projects.GetByID(ctx, identifier)
	if err != nil {
		return nil, err
	}
	if project != nil {
		if project.Archived {
			return nil, nil
		}
		return project, nil
	}

	items, err := s.Repos.Projects.List(ctx)
	if err != nil {
		return nil, err
	}

	var matched *storage.ProjectRecord
	for index := range items {
		if items[index].Archived || !strings.EqualFold(strings.TrimSpace(items[index].Name), identifier) {
			continue
		}
		if matched != nil {
			return nil, AmbiguousProjectIdentifierError{Identifier: identifier}
		}
		matched = &items[index]
	}
	return matched, nil
}

func (s *Service) SyncConfigured(ctx context.Context, cfg config.Config, now time.Time) error {
	if s.Repos == nil || s.Repos.Projects == nil {
		return fmt.Errorf("projects repository is not configured")
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	// Explicit-identity external diagnostics share one startup budget across
	// projects; independent legacy validation retains its existing behavior.
	botProbeCtx, cancelBotProbes := context.WithTimeout(ctx, 3*time.Second)
	defer cancelBotProbes()

	nowISO := currentISO(func() time.Time { return now })
	cancelReason := "project archived"
	existingProjects, err := s.Repos.Projects.List(ctx)
	if err != nil {
		return err
	}
	desiredIDs := make(map[string]struct{}, len(cfg.Projects))
	existingByID := make(map[string]*storage.ProjectRecord, len(existingProjects))
	for index := range existingProjects {
		existingByID[existingProjects[index].ID] = &existingProjects[index]
	}
	desiredRecords := make([]storage.ProjectRecord, 0, len(cfg.Projects))
	for _, project := range cfg.Projects {
		desiredIDs[project.ID] = struct{}{}
		if existing := existingByID[project.ID]; existing != nil {
			if source, _ := parseMetadata(existing.MetadataJSON)["source"].(string); source == "api" {
				return ProjectValidationError{Message: fmt.Sprintf("configured project %s conflicts with an API-managed project", project.ID)}
			}
		}
	}

	for _, project := range cfg.Projects {
		existing := existingByID[project.ID]

		repo, err := s.detectConfiguredProjectRepo(ctx, existing, project)
		if err != nil {
			return fmt.Errorf("detect repo for %s: %w", project.ID, err)
		}

		metadataJSONValue, err := buildProjectMetadataJSON(existing, project, repo)
		if err != nil {
			return fmt.Errorf("build project metadata for %s: %w", project.ID, err)
		}

		baseBranch := cfg.Defaults.BaseBranch
		if project.BaseBranch != nil {
			baseBranch = *project.BaseBranch
		}
		validationCtx := ctx
		if _, selected, resolveErr := config.ResolveHostingIdentity(cfg, project.ID, "reviewer"); resolveErr != nil {
			return resolveErr
		} else if selected {
			validationCtx = botProbeCtx
		}
		warning, validationErr := s.validateHostingReviewerAutoMerge(validationCtx, project.ID, repo, baseBranch, cfg)
		if validationErr != nil {
			return validationErr
		}
		if warning != "" && s.Logger != nil {
			s.Logger.Warn("project hosting identity probe failed", map[string]any{"projectId": project.ID, "role": "reviewer", "error": warning})
		}

		createdAt := nowISO
		if existing != nil {
			createdAt = existing.CreatedAt
		}

		record := storage.ProjectRecord{
			ID:           project.ID,
			Name:         project.Name,
			RepoPath:     project.RepoPath,
			BaseBranch:   &baseBranch,
			Archived:     false,
			MetadataJSON: &metadataJSONValue,
			CreatedAt:    createdAt,
			UpdatedAt:    nowISO,
		}
		desiredRecords = append(desiredRecords, record)
	}

	applyImport := func(repos *storage.Repositories) error {
		for _, record := range desiredRecords {
			if err := repos.Projects.Upsert(ctx, record); err != nil {
				return err
			}
		}
		for index := range existingProjects {
			existing := existingProjects[index]
			if existing.Archived {
				continue
			}
			if source, _ := parseMetadata(existing.MetadataJSON)["source"].(string); source != "config" {
				continue
			}
			if _, configured := desiredIDs[existing.ID]; configured {
				continue
			}
			if _, err := repos.Loops.TerminateByProject(ctx, existing.ID, nowISO); err != nil {
				return err
			}
			if _, err := repos.Queue.CancelByProject(ctx, existing.ID, nowISO, &cancelReason); err != nil {
				return err
			}
			if _, err := repos.Projects.Archive(ctx, existing.ID, nowISO); err != nil {
				return err
			}
		}
		return nil
	}
	if s.DB == nil {
		return applyImport(s.Repos)
	}
	_, err = storage.WithTransactionValue(ctx, s.DB, nil, func(tx *sql.Tx) (struct{}, error) {
		if err := applyImport(storage.NewRepositories(tx)); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
	return err
}

func (s *Service) detectConfiguredProjectRepo(ctx context.Context, existing *storage.ProjectRecord, project config.ProjectRefConfig) (*string, error) {
	if repo := strings.TrimSpace(project.Repo); repo != "" {
		return &repo, nil
	}
	if config.ResolvedProjectProviderKind(s.currentConfig(), project) != config.ProviderKindGitHub {
		if existing != nil && existing.RepoPath == project.RepoPath {
			return stringMetadataPtr(existing.MetadataJSON, "repo"), nil
		}
		return nil, nil
	}
	if s.DetectRepo != nil {
		detected, err := s.DetectRepo(ctx, project.RepoPath)
		if err != nil {
			if existing != nil && existing.RepoPath == project.RepoPath {
				if repo := stringMetadataPtr(existing.MetadataJSON, "repo"); repo != nil {
					if s.Logger != nil {
						s.Logger.Warn("preserving existing project repo metadata after detection failure", map[string]any{"projectId": project.ID, "repoPath": project.RepoPath, "error": err.Error()})
					}
					return repo, nil
				}
			}
			if s.Logger != nil {
				s.Logger.Warn("skipping configured project repo detection after failure", map[string]any{"projectId": project.ID, "repoPath": project.RepoPath, "error": err.Error()})
			}
			return nil, nil
		}
		if strings.TrimSpace(detected.Provider) != "" {
			return nil, nil
		}
		detectedRepo := strings.TrimSpace(detected.Repo)
		if detectedRepo == "" {
			if existing != nil && existing.RepoPath == project.RepoPath {
				if repo := stringMetadataPtr(existing.MetadataJSON, "repo"); repo != nil {
					return repo, nil
				}
			}
			return nil, nil
		}
		return &detectedRepo, nil
	}

	if existing != nil && existing.RepoPath == project.RepoPath {
		return stringMetadataPtr(existing.MetadataJSON, "repo"), nil
	}
	return nil, nil
}

func normalizeProjectID(input AddInput) string {
	if input.IDSource != "derived" {
		return input.ID
	}
	if input.ID != deriveProjectIDFromRepoPath(input.RepoPath) {
		return input.ID
	}
	if !strings.HasPrefix(input.ID, legacyProjectIDPrefix) {
		return input.ID
	}
	return normalizeDerivedProjectID(input.ID)
}

func normalizeDerivedProjectID(projectID string) string {
	if !strings.HasPrefix(projectID, legacyProjectIDPrefix) {
		return projectID
	}
	return "project_" + projectID
}

func deriveProjectIDFromRepoPath(repoPath string) string {
	segments := strings.FieldsFunc(repoPath, func(r rune) bool { return r == '/' || r == '\\' })
	lastSegment := "project"
	if len(segments) > 0 {
		lastSegment = segments[len(segments)-1]
	}
	normalized := strings.Trim(nonProjectIDPattern.ReplaceAllString(strings.ToLower(lastSegment), "-"), "-")
	if normalized == "" {
		return "project"
	}
	return normalized
}

func assertValidProjectID(projectID string) error {
	if projectID == "" || projectID == "." || projectID == ".." || strings.HasPrefix(projectID, legacyProjectIDPrefix) || containsProjectPathSeparator(projectID) || filepath.IsAbs(projectID) || isWindowsAbsolute(projectID) {
		return fmt.Errorf("invalid project id %q: must not contain path separators, dot segments, be an absolute path, or start with legacy-id-", projectID)
	}
	return nil
}

func containsProjectPathSeparator(projectID string) bool {
	return strings.Contains(projectID, "/") || strings.Contains(projectID, `\`)
}

func isWindowsAbsolute(projectID string) bool {
	if len(projectID) >= 3 {
		drive := projectID[0]
		sep := projectID[2]
		if ((drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')) && projectID[1] == ':' && (sep == '/' || sep == '\\') {
			return true
		}
	}
	if len(projectID) >= 2 && strings.HasPrefix(projectID, `\\`) {
		return true
	}
	return false
}

func parseMetadata(metadataJSON *string) map[string]any {
	if metadataJSON == nil || *metadataJSON == "" {
		return map[string]any{}
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(*metadataJSON), &metadata); err != nil || metadata == nil {
		return map[string]any{}
	}
	return metadata
}

func buildProjectMetadataJSON(existing *storage.ProjectRecord, project config.ProjectRefConfig, repo *string) (string, error) {
	extras := map[string]json.RawMessage{}
	repoRaw := json.RawMessage("null")

	if existing != nil {
		existingMetadata := parseMetadata(existing.MetadataJSON)
		for key, value := range existingMetadata {
			switch key {
			case "repo":
				continue
			case "worktreeRoot", "source":
				continue
			default:
				encoded, err := json.Marshal(value)
				if err != nil {
					return "", err
				}
				extras[key] = encoded
			}
		}
	}
	if repo != nil && strings.TrimSpace(*repo) != "" {
		encoded, err := json.Marshal(strings.TrimSpace(*repo))
		if err != nil {
			return "", err
		}
		repoRaw = encoded
	}
	setProjectMetadata := func(key string, value any, keep bool) error {
		if !keep {
			delete(extras, key)
			return nil
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		extras[key] = encoded
		return nil
	}
	if err := setProjectMetadata("provider", strings.TrimSpace(project.Provider), strings.TrimSpace(project.Provider) != ""); err != nil {
		return "", err
	}
	if err := setProjectMetadata("identity", strings.TrimSpace(project.Identity), strings.TrimSpace(project.Identity) != ""); err != nil {
		return "", err
	}
	if err := setProjectMetadata("path", strings.TrimSpace(project.Path), strings.TrimSpace(project.Path) != ""); err != nil {
		return "", err
	}
	if err := setProjectMetadata("network", project.Network, project.Network.Mode != ""); err != nil {
		return "", err
	}
	if err := setProjectMetadata("webhook", project.Webhook, project.Webhook != (config.ProjectWebhookConfig{})); err != nil {
		return "", err
	}
	if err := setProjectMetadata("roles", project.Roles, project.Roles != nil); err != nil {
		return "", err
	}

	entries := make([]orderedJSONEntry, 0, len(extras)+3)
	extraKeys := make([]string, 0, len(extras))
	for key := range extras {
		extraKeys = append(extraKeys, key)
	}
	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		entries = append(entries, orderedJSONEntry{Key: key, Raw: extras[key]})
	}
	entries = append(entries, orderedJSONEntry{Key: "repo", Raw: repoRaw})
	if project.WorktreeRoot != nil {
		encoded, err := json.Marshal(*project.WorktreeRoot)
		if err != nil {
			return "", err
		}
		entries = append(entries, orderedJSONEntry{Key: "worktreeRoot", Raw: encoded})
	} else {
		entries = append(entries, orderedJSONEntry{Key: "worktreeRoot", Raw: json.RawMessage("null")})
	}
	entries = append(entries, orderedJSONEntry{Key: "source", Raw: json.RawMessage(`"config"`)})

	return marshalOrderedJSONObject(entries)
}

func buildAddProjectMetadataJSON(metadata map[string]any) (string, error) {
	entries := make([]orderedJSONEntry, 0, len(metadata))
	extraKeys := make([]string, 0, len(metadata))
	for key := range metadata {
		switch key {
		case "normalizedDerivedId", "provider", "repo", "worktreeRoot", "source":
			continue
		default:
			extraKeys = append(extraKeys, key)
		}
	}
	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		encoded, err := json.Marshal(metadata[key])
		if err != nil {
			return "", err
		}
		entries = append(entries, orderedJSONEntry{Key: key, Raw: encoded})
	}
	if value, ok := metadata["normalizedDerivedId"]; ok {
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		entries = append(entries, orderedJSONEntry{Key: "normalizedDerivedId", Raw: encoded})
	}
	if value, ok := metadata["provider"]; ok {
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		entries = append(entries, orderedJSONEntry{Key: "provider", Raw: encoded})
	}
	repoEncoded, err := json.Marshal(metadata["repo"])
	if err != nil {
		return "", err
	}
	entries = append(entries, orderedJSONEntry{Key: "repo", Raw: repoEncoded})
	worktreeRootEncoded, err := json.Marshal(metadata["worktreeRoot"])
	if err != nil {
		return "", err
	}
	entries = append(entries, orderedJSONEntry{Key: "worktreeRoot", Raw: worktreeRootEncoded})
	sourceEncoded, err := json.Marshal(metadata["source"])
	if err != nil {
		return "", err
	}
	entries = append(entries, orderedJSONEntry{Key: "source", Raw: sourceEncoded})
	return marshalOrderedJSONObject(entries)
}

func normalizeOptionalProvider(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func validateExplicitProvider(cfg config.Config, provider *string) error {
	if provider == nil {
		return nil
	}
	providerID := strings.TrimSpace(*provider)
	for _, configured := range cfg.Providers {
		if configured.ID == providerID {
			if configured.Kind != config.ProviderKindForgejo {
				return ProjectValidationError{Message: fmt.Sprintf("provider %q has kind %q; project add currently supports provider bindings only for Forgejo", providerID, configured.Kind)}
			}
			return nil
		}
	}
	return ProjectValidationError{Message: fmt.Sprintf("unknown provider id %q; configure it under [[providers]] first", providerID)}
}

func isForgejoProvider(cfg config.Config, provider *string) bool {
	if provider == nil {
		return false
	}
	providerID := strings.TrimSpace(*provider)
	for _, configured := range cfg.Providers {
		if configured.ID == providerID {
			return configured.Kind == config.ProviderKindForgejo
		}
	}
	return false
}

type orderedJSONEntry struct {
	Key string
	Raw json.RawMessage
}

func marshalOrderedJSONObject(entries []orderedJSONEntry) (string, error) {
	buffer := &bytes.Buffer{}
	buffer.WriteByte('{')
	for index, entry := range entries {
		if index > 0 {
			buffer.WriteByte(',')
		}
		keyJSON, err := json.Marshal(entry.Key)
		if err != nil {
			return "", err
		}
		buffer.Write(keyJSON)
		buffer.WriteByte(':')
		buffer.Write(entry.Raw)
	}
	buffer.WriteByte('}')
	return buffer.String(), nil
}

func currentISO(now func() time.Time) string {
	if now == nil {
		now = time.Now
	}
	return eventlog.FormatJavaScriptISOString(now())
}

func stringMetadataPtr(metadataJSON *string, key string) *string {
	metadata := parseMetadata(metadataJSON)
	value, _ := metadata[key].(string)
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func stringPointer(value string) *string {
	return &value
}

func (s *Service) discoverWorktrees(ctx context.Context, project storage.ProjectRecord, nowISO string, warnings *[]string) (int, error) {
	if s.ListWorktrees == nil || s.Repos == nil || s.Repos.Worktrees == nil {
		return 0, nil
	}

	worktrees, err := s.ListWorktrees(ctx, project.RepoPath)
	if err != nil {
		message := err.Error()
		if s.Logger != nil {
			s.Logger.Warn("failed to discover worktrees for project", map[string]any{"projectId": project.ID, "repoPath": project.RepoPath, "message": message})
		}
		*warnings = append(*warnings, fmt.Sprintf("Could not discover worktrees: %s", message))
		return 0, nil
	}

	discovered := 0
	for _, worktree := range worktrees {
		if worktree.Bare || strings.TrimSpace(worktree.Branch) == "" {
			continue
		}

		existing, err := s.Repos.Worktrees.GetByBranch(ctx, project.ID, worktree.Branch)
		if err != nil {
			return 0, err
		}

		baseBranch := stringPointer(worktree.Branch)
		if project.BaseBranch != nil && strings.TrimSpace(*project.BaseBranch) != "" {
			baseBranch = project.BaseBranch
		}
		if existing != nil && existing.BaseBranch != nil && strings.TrimSpace(*existing.BaseBranch) != "" {
			baseBranch = existing.BaseBranch
		}

		headSHA := existingHeadSHA(existing)
		if strings.TrimSpace(worktree.HeadSHA) != "" {
			headSHA = stringPointer(worktree.HeadSHA)
		}

		metadataJSON := `{"discovered":true}`
		record := storage.WorktreeRecord{
			ID:           worktreeID(existing, s.Now),
			ProjectID:    project.ID,
			RepoPath:     project.RepoPath,
			WorktreePath: worktree.Path,
			Branch:       worktree.Branch,
			BaseBranch:   baseBranch,
			Status:       "active",
			HeadSHA:      headSHA,
			MetadataJSON: &metadataJSON,
			CreatedAt:    worktreeCreatedAt(existing, nowISO),
			UpdatedAt:    nowISO,
			CleanedAt:    nil,
		}
		if err := s.Repos.Worktrees.Upsert(ctx, record); err != nil {
			return 0, err
		}
		discovered++
	}

	return discovered, nil
}

func (s *Service) discoverPullRequests(ctx context.Context, project storage.ProjectRecord, repo *string, mode SnapshotMode, warnings *[]string) (int, int, int, error) {
	if mode == SnapshotModeOff || repo == nil || strings.TrimSpace(*repo) == "" || s.ListOpenPullRequests == nil {
		return 0, 0, 0, nil
	}
	if mode == SnapshotModeAsync && !s.asyncSnapshotQueueEnabled() {
		mode = SnapshotModeFull
		*warnings = append(*warnings, "Async snapshot mode requires the scheduler; capturing snapshots synchronously instead.")
	}

	listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pullRequests, err := s.ListOpenPullRequests(listCtx, ListOpenPullRequestsInput{Repo: *repo, CWD: project.RepoPath, Limit: 1000, Timeout: 15 * time.Second})
	if err != nil {
		message := err.Error()
		if s.Logger != nil {
			s.Logger.Warn("failed to discover pull requests for project", map[string]any{"projectId": project.ID, "repo": *repo, "message": message})
		}
		*warnings = append(*warnings, fmt.Sprintf("Could not discover pull requests: %s", message))
		return 0, 0, 0, nil
	}

	discovered := 0
	pending := 0
	captured := 0
	for _, pullRequest := range pullRequests {
		if pullRequest.IsDraft || normalizePRState(pullRequest.State) != "open" {
			continue
		}
		discovered++
		if mode == SnapshotModeAsync {
			queued, err := s.enqueuePullRequestSnapshot(ctx, project, *repo, pullRequest.Number)
			if err != nil {
				return 0, 0, 0, err
			}
			if queued {
				pending++
			}
			continue
		}
		if s.CapturePullRequestSnapshot == nil || s.Repos == nil || s.Repos.PullRequestSnapshots == nil {
			continue
		}

		snapshot, err := s.CapturePullRequestSnapshot(ctx, CapturePullRequestSnapshotInput{
			ProjectID:  project.ID,
			Repo:       *repo,
			PRNumber:   pullRequest.Number,
			CWD:        project.RepoPath,
			CapturedAt: currentISO(s.Now),
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return 0, 0, 0, err
			}
			if ctxErr := ctx.Err(); errors.Is(ctxErr, context.Canceled) || errors.Is(ctxErr, context.DeadlineExceeded) {
				return 0, 0, 0, ctxErr
			}
			message := err.Error()
			if s.Logger != nil {
				s.Logger.Warn("failed to snapshot pull request for project", map[string]any{"projectId": project.ID, "repo": *repo, "pullRequestNumber": pullRequest.Number, "message": message})
			}
			*warnings = append(*warnings, fmt.Sprintf("Could not snapshot pull request #%d: %s", pullRequest.Number, message))
			continue
		}
		if err := s.Repos.PullRequestSnapshots.Upsert(ctx, snapshot); err != nil {
			return 0, 0, 0, err
		}
		captured++
	}

	return discovered, pending, captured, nil
}

func (s *Service) asyncSnapshotQueueEnabled() bool {
	if s.AsyncSnapshotQueueEnabled == nil {
		return true
	}
	return s.AsyncSnapshotQueueEnabled()
}

func (s *Service) enqueuePullRequestSnapshot(ctx context.Context, project storage.ProjectRecord, repo string, prNumber int64) (bool, error) {
	if s.Repos == nil || s.Repos.Queue == nil {
		return false, nil
	}
	dedupeKey := fmt.Sprintf("snapshot:%s:%s:%d", project.ID, repo, prNumber)
	existing, err := s.Repos.Queue.FindActiveByDedupe(ctx, dedupeKey)
	if err != nil {
		return false, err
	}
	if existing != nil {
		return true, nil
	}
	nowISO := currentISO(s.Now)
	payload, err := json.Marshal(map[string]any{"cwd": project.RepoPath})
	if err != nil {
		return false, err
	}
	record := storage.QueueItemRecord{
		ID:          fmt.Sprintf("snapshot_%s_%d_%d", project.ID, prNumber, currentTime(s.Now).UnixNano()),
		ProjectID:   &project.ID,
		Type:        queueTypeSnapshot,
		TargetType:  "pull_request_snapshot",
		TargetID:    fmt.Sprintf("%s#%d", repo, prNumber),
		Repo:        &repo,
		PRNumber:    &prNumber,
		DedupeKey:   dedupeKey,
		Priority:    storage.QueuePrioritySnapshot,
		Status:      "queued",
		AvailableAt: nowISO,
		MaxAttempts: s.snapshotRetryMaxAttempts(),
		PayloadJSON: stringPointer(string(payload)),
		CreatedAt:   nowISO,
		UpdatedAt:   nowISO,
	}
	_, _, err = s.Repos.Queue.CreateOrGetActiveByDedupe(ctx, record)
	return true, err
}

func (s *Service) snapshotRetryMaxAttempts() int64 {
	cfg := s.currentConfig()
	if cfg.Scheduler.RetryMaxAttempts == 0 {
		return -1
	}
	return int64(cfg.Scheduler.RetryMaxAttempts)
}

func (s *Service) currentConfig() config.Config {
	if s != nil && s.ConfigSource != nil {
		return s.ConfigSource.Snapshot()
	}
	if s == nil {
		return config.Config{}
	}
	return s.Config
}

func (s *Service) materializeCandidate(ctx context.Context, replacement *storage.ProjectRecord, archiveID string) ([]config.ProjectRefConfig, error) {
	if s == nil || s.Repos == nil || s.Repos.Projects == nil {
		return nil, fmt.Errorf("projects repository is not configured")
	}
	records, err := s.Repos.Projects.List(ctx)
	if err != nil {
		return nil, err
	}
	replaced := false
	for index := range records {
		if replacement != nil && records[index].ID == replacement.ID {
			records[index] = *replacement
			replaced = true
		}
		if records[index].ID == archiveID {
			records[index].Archived = true
		}
	}
	if replacement != nil && !replaced {
		records = append(records, *replacement)
	}
	return MaterializeCatalog(s.currentConfig(), records)
}

func snapshotModeOrDefault(mode SnapshotMode) SnapshotMode {
	switch mode {
	case SnapshotModeFull, SnapshotModeOff:
		return mode
	default:
		return SnapshotModeAsync
	}
}

func normalizePRState(state string) string {
	trimmed := strings.TrimSpace(strings.ToLower(state))
	if trimmed == "" {
		return "open"
	}
	return trimmed
}

func worktreeID(existing *storage.WorktreeRecord, now func() time.Time) string {
	if existing != nil && strings.TrimSpace(existing.ID) != "" {
		return existing.ID
	}

	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("worktree_%d", currentTime(now).UnixNano())
	}
	return "worktree_" + hex.EncodeToString(raw)
}

func currentTime(now func() time.Time) time.Time {
	if now == nil {
		return time.Now()
	}
	return now()
}

func existingHeadSHA(existing *storage.WorktreeRecord) *string {
	if existing == nil {
		return nil
	}
	return existing.HeadSHA
}

func worktreeCreatedAt(existing *storage.WorktreeRecord, nowISO string) string {
	if existing != nil && strings.TrimSpace(existing.CreatedAt) != "" {
		return existing.CreatedAt
	}
	return nowISO
}
