package cliapp

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

type tableRow map[string]any

type statusOutput struct {
	Service struct {
		Healthy        bool               `json:"healthy"`
		Version        string             `json:"version"`
		DaemonMode     string             `json:"daemonMode"`
		AdmissionState string             `json:"admissionState"`
		Drain          *daemonDrainStatus `json:"drain"`
		StartedAt      *string            `json:"startedAt"`
	} `json:"service"`
	Storage struct {
		DBPath            string   `json:"dbPath"`
		SchemaVersion     string   `json:"schemaVersion"`
		PendingMigrations []string `json:"pendingMigrations"`
		Healthy           bool     `json:"healthy"`
	} `json:"storage"`
	Scheduler struct {
		Healthy      bool `json:"healthy"`
		QueuedItems  int  `json:"queuedItems"`
		RunningItems int  `json:"runningItems"`
	} `json:"scheduler"`
	Agent   *statusAgentOutput `json:"agent"`
	Webhook struct {
		Enabled                     bool     `json:"enabled"`
		EndpointURL                 string   `json:"endpointUrl"`
		FallbackPollIntervalSeconds int      `json:"fallbackPollIntervalSeconds"`
		Degraded                    bool     `json:"degraded"`
		DegradedReasons             []string `json:"degradedReasons"`
		ConfiguredForwarders        int      `json:"configuredForwarders"`
		RunningForwarders           int      `json:"runningForwarders"`
	} `json:"webhook"`
	Loops struct {
		Planner  statusLoopSummary `json:"planner"`
		Reviewer statusLoopSummary `json:"reviewer"`
		Worker   statusLoopSummary `json:"worker"`
		Fixer    statusLoopSummary `json:"fixer"`
	} `json:"loops"`
	Notifications struct {
		InAppEnabled     bool `json:"inAppEnabled"`
		OsascriptEnabled bool `json:"osascriptEnabled"`
	} `json:"notifications"`
	Tools struct {
		Git       bool `json:"git"`
		GH        bool `json:"gh"`
		Osascript bool `json:"osascript"`
	} `json:"tools"`
	Providers []statusProviderOutput `json:"providers"`
}

type statusProviderOutput struct {
	ProviderID     string `json:"providerId"`
	Kind           string `json:"kind"`
	Reachability   string `json:"reachability"`
	Authentication string `json:"authentication"`
	Identity       *struct {
		Login string `json:"login"`
	} `json:"identity"`
	Version      string                            `json:"version"`
	VersionState string                            `json:"versionState"`
	Capabilities map[string]statusCapabilityOutput `json:"capabilities"`
	Projects     []statusProviderProjectOutput     `json:"projects"`
}

type statusCapabilityOutput struct {
	Configured      string `json:"configured"`
	ConfiguredScope string `json:"configuredScope"`
	Observed        string `json:"observed"`
	Effective       string `json:"effective"`
	Degraded        bool   `json:"degraded"`
	Reason          string `json:"reason"`
}

type statusProviderProjectOutput struct {
	ProjectID  string `json:"projectId"`
	Repository string `json:"repository"`
	Access     string `json:"access"`
}

type statusAgentOutput struct {
	Vendor              *string `json:"vendor"`
	Model               *string `json:"model"`
	NativeResumeEnabled bool    `json:"nativeResumeEnabled"`
	Timeouts            struct {
		Planner  statusAgentRoleTimeoutOutput `json:"planner"`
		Worker   statusAgentRoleTimeoutOutput `json:"worker"`
		Reviewer statusAgentRoleTimeoutOutput `json:"reviewer"`
		Fixer    statusAgentRoleTimeoutOutput `json:"fixer"`
	} `json:"timeouts"`
}

type statusLoopSummary struct {
	Queued     int `json:"queued"`
	Running    int `json:"running"`
	Waiting    int `json:"waiting"`
	Paused     int `json:"paused"`
	Failed     int `json:"failed"`
	Terminated int `json:"terminated"`
	Stopped    int `json:"stopped"`
}

type statusAgentRoleTimeoutOutput struct {
	IdleTimeoutSeconds int `json:"idleTimeoutSeconds"`
	MaxRuntimeSeconds  int `json:"maxRuntimeSeconds"`
}

type projectsListOutput struct {
	Items []projectOutput `json:"items"`
}

type projectOutput struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	RepoPath               string   `json:"repoPath"`
	BaseBranch             string   `json:"baseBranch"`
	Archived               bool     `json:"archived"`
	Provider               string   `json:"provider"`
	Repo                   *string  `json:"repo"`
	UpdatedAt              string   `json:"updatedAt"`
	DiscoveredPullRequests int      `json:"discoveredPullRequests"`
	DiscoveredWorktrees    int      `json:"discoveredWorktrees"`
	PendingSnapshots       int      `json:"pendingSnapshots"`
	CapturedSnapshots      int      `json:"capturedSnapshots"`
	Warnings               []string `json:"warnings"`
}

type loopsListOutput struct {
	Items []loopOutput `json:"items"`
}

type loopOutput struct {
	ID         string  `json:"id"`
	Seq        int64   `json:"seq"`
	ProjectID  string  `json:"projectId"`
	Type       string  `json:"type"`
	TargetType string  `json:"targetType"`
	TargetID   *string `json:"targetId"`
	Repo       *string `json:"repo"`
	PRNumber   *int64  `json:"prNumber"`
	Status     string  `json:"status"`
}

type loopRetryWorktreeDiscardOutput struct {
	WorktreePath *string `json:"worktreePath"`
	Discarded    bool    `json:"discarded"`
	NoOp         bool    `json:"noOp"`
	Reason       string  `json:"reason"`
}

type loopRetryWorktreeClearUnusableOutput struct {
	WorktreePath *string `json:"worktreePath"`
	Cleared      bool    `json:"cleared"`
	NoOp         bool    `json:"noOp"`
	Reason       string  `json:"reason"`
}

type loopRetryOutput struct {
	Loop                   loopOutput `json:"loop"`
	QueueItemID            *string    `json:"queueItemId"`
	Mode                   string     `json:"mode"`
	ResetAttempts          bool       `json:"resetAttempts"`
	DiscardWorktreeChanges bool       `json:"discardWorktreeChanges"`
	// ClearUnusableWorktreePath is a pointer so field presence is preserved.
	// Older daemons omit the key (nil); true is the only acknowledgement that
	// clear-unusable was understood by the daemon.
	ClearUnusableWorktreePath *bool                                 `json:"clearUnusableWorktreePath"`
	WorktreeDiscard           *loopRetryWorktreeDiscardOutput       `json:"worktreeDiscard"`
	WorktreeClearUnusable     *loopRetryWorktreeClearUnusableOutput `json:"worktreeClearUnusable"`
}

type reviewRepairOutput struct {
	Repo           string `json:"repo"`
	PRNumber       int64  `json:"prNumber"`
	ProjectID      string `json:"projectId"`
	LoopID         string `json:"loopId"`
	LoopSeq        int64  `json:"loopSeq"`
	Apply          bool   `json:"apply"`
	Applied        bool   `json:"applied"`
	AppliedChanges int    `json:"appliedChanges"`
	GitHub         struct {
		CurrentLogin         string   `json:"currentLogin"`
		State                string   `json:"state"`
		IsDraft              bool     `json:"isDraft"`
		HasConflicts         bool     `json:"hasConflicts"`
		ReviewDecision       string   `json:"reviewDecision"`
		HeadSHA              string   `json:"headSha"`
		ReviewRequests       []string `json:"reviewRequests"`
		CurrentUserRequested bool     `json:"currentUserRequested"`
		CurrentUserReviewed  bool     `json:"currentUserReviewed"`
	} `json:"github"`
	Local struct {
		Status               string `json:"status"`
		CleanPolicy          string `json:"cleanPolicy"`
		BlockingPolicy       string `json:"blockingPolicy"`
		LastPublishedHeadSHA string `json:"lastPublishedHeadSha"`
		LastReviewEvent      string `json:"lastReviewEvent"`
		LastFilterSkipKind   string `json:"lastFilterSkipKind"`
		LastFilterSkipReason string `json:"lastFilterSkipReason"`
		HasActiveRun         bool   `json:"hasActiveRun"`
		HasActiveQueue       bool   `json:"hasActiveQueue"`
		LatestQueueStatus    string `json:"latestQueueStatus"`
	} `json:"local"`
	Diagnoses []reviewRepairLine `json:"diagnoses"`
	Actions   []reviewRepairLine `json:"actions"`
}

type reviewRepairLine struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type pullRequestsListOutput struct {
	Items []pullRequestOutput `json:"items"`
}

type pullRequestOutput struct {
	Repo                  string  `json:"repo"`
	PRNumber              int64   `json:"prNumber"`
	Title                 *string `json:"title"`
	ChecksSummary         *string `json:"checksSummary"`
	UnresolvedThreadCount int64   `json:"unresolvedThreadCount"`
	ReviewState           *string `json:"reviewState"`
	Mergeability          *string `json:"mergeability"`
	BlockingReason        *string `json:"blockingReason"`
	Reviewer              *string `json:"reviewer"`
	Fixer                 *string `json:"fixer"`
	ProjectID             *string `json:"projectId"`
	Status                string  `json:"status"`
	Type                  string  `json:"type"`
	ID                    string  `json:"id"`
	IssueNumber           *int64  `json:"issueNumber"`
	LoopStatus            struct {
		LatestRunStatus *string `json:"latestRunStatus"`
	} `json:"loopStatus"`
	Stopped           bool    `json:"stopped"`
	Reused            bool    `json:"reused"`
	LoopID            string  `json:"loopId"`
	RunID             *string `json:"runId"`
	ExecutionID       *string `json:"executionId"`
	Vendor            *string `json:"vendor"`
	PID               *int64  `json:"pid"`
	Outcome           string  `json:"outcome"`
	ProcessSkipReason *string `json:"processSkipReason"`
}

type stopLoopOutput struct {
	Stopped           bool    `json:"stopped"`
	LoopID            string  `json:"loopId"`
	RunID             *string `json:"runId"`
	ExecutionID       *string `json:"executionId"`
	Vendor            *string `json:"vendor"`
	PID               *int64  `json:"pid"`
	Outcome           string  `json:"outcome"`
	ProcessSkipReason *string `json:"processSkipReason"`
}

type activeRunsOutput struct {
	Items []activeRunOutput `json:"items"`
}

type stopAllOutput struct {
	Summary struct {
		Total           int `json:"total"`
		Stopped         int `json:"stopped"`
		PausedOnly      int `json:"pausedOnly"`
		AlreadyFinished int `json:"alreadyFinished"`
		AlreadyStopping int `json:"alreadyStopping"`
		Failed          int `json:"failed"`
	} `json:"summary"`
	Items []struct {
		LoopID                  string `json:"loopId"`
		Seq                     int64  `json:"seq"`
		Type                    string `json:"type"`
		RunID                   string `json:"runId"`
		ExecutionID             string `json:"executionId"`
		PreviousLoopStatus      string `json:"previousLoopStatus"`
		PreviousRunStatus       string `json:"previousRunStatus"`
		PreviousExecutionStatus string `json:"previousExecutionStatus"`
		Result                  string `json:"result"`
		Outcome                 string `json:"outcome"`
		ProcessSkipReason       string `json:"processSkipReason"`
		Error                   string `json:"error"`
	} `json:"items"`
}

type activeRunOutput struct {
	Seq               int64   `json:"seq"`
	Type              string  `json:"type"`
	Status            string  `json:"status"`
	LoopStatus        string  `json:"loopStatus"`
	DisplayStatus     string  `json:"displayStatus"`
	LastFailureKind   *string `json:"lastFailureKind"`
	LastFailureReason *string `json:"lastFailureReason"`
	CurrentStep       *string `json:"currentStep"`
	StartedAt         *string `json:"startedAt"`
	AvailableAt       *string `json:"availableAt"`
	EndedAt           *string `json:"endedAt"`
	Target            struct {
		Label string `json:"label"`
	} `json:"target"`
	Agent *struct {
		Vendor string `json:"vendor"`
		PID    *int64 `json:"pid"`
	} `json:"agent"`
}

type loopLogsOutput struct {
	Seq        int64  `json:"seq"`
	LoopType   string `json:"loopType"`
	LoopStatus string `json:"loopStatus"`
	Run        *struct {
		RunID        string  `json:"runId"`
		Status       string  `json:"status"`
		CurrentStep  *string `json:"currentStep"`
		Summary      *string `json:"summary"`
		ErrorMessage *string `json:"errorMessage"`
	} `json:"run"`
	Agent *struct {
		ExecutionID  string  `json:"executionId"`
		Vendor       string  `json:"vendor"`
		PID          *int64  `json:"pid"`
		Status       string  `json:"status"`
		ErrorMessage *string `json:"errorMessage"`
		Stdout       string  `json:"stdout"`
		Stderr       string  `json:"stderr"`
	} `json:"agent"`
}

type runsListOutput struct {
	Items []runOutput `json:"items"`
}

type runReconcileStaleOutput struct {
	Mode                  string   `json:"mode"`
	CandidateRuns         int64    `json:"candidateRuns"`
	InterruptedRuns       int64    `json:"interruptedRuns"`
	LoopsRequeued         int64    `json:"loopsRequeued"`
	QueueItemsRequeued    int64    `json:"queueItemsRequeued"`
	QueueItemsCancelled   int64    `json:"queueItemsCancelled"`
	CleanedExecutions     int64    `json:"cleanedExecutions"`
	QuarantinedExecutions int64    `json:"quarantinedExecutions"`
	SkippedUncertainRuns  int64    `json:"skippedUncertainRuns"`
	RunIDs                []string `json:"runIds"`
	LoopIDs               []string `json:"loopIds"`
	ExecutionIDs          []string `json:"executionIds"`
}

type runOutput struct {
	ID          string  `json:"id"`
	LoopID      string  `json:"loopId"`
	Status      string  `json:"status"`
	CurrentStep *string `json:"currentStep"`
	StartedAt   string  `json:"startedAt"`
}

func writeHumanStatus(w io.Writer, payload json.RawMessage) error {
	var data statusOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode status response: %w", err)
	}

	serviceEntries := [][2]any{{"healthy", data.Service.Healthy}, {"version", data.Service.Version}, {"daemonMode", data.Service.DaemonMode}, {"startedAt", data.Service.StartedAt}}
	if strings.TrimSpace(data.Service.AdmissionState) != "" {
		serviceEntries = append(serviceEntries, [2]any{"admissionState", data.Service.AdmissionState})
	}
	if data.Service.Drain != nil && data.Service.Drain.Draining {
		serviceEntries = append(serviceEntries,
			[2]any{"draining", data.Service.Drain.Draining},
			[2]any{"drained", data.Service.Drain.Drained},
			[2]any{"activeTasks", data.Service.Drain.ActiveTasks},
		)
	}
	printSection(w, "Service", serviceEntries)
	fmt.Fprintln(w)
	printSection(w, "Storage", [][2]any{{"dbPath", data.Storage.DBPath}, {"schemaVersion", data.Storage.SchemaVersion}, {"healthy", data.Storage.Healthy}, {"pendingMigrations", joinOrNone(data.Storage.PendingMigrations)}})
	fmt.Fprintln(w)
	printSection(w, "Scheduler", [][2]any{{"healthy", data.Scheduler.Healthy}, {"queuedItems", data.Scheduler.QueuedItems}, {"runningItems", data.Scheduler.RunningItems}})
	if len(data.Providers) > 0 {
		fmt.Fprintln(w)
		providerRows := make([]tableRow, 0, len(data.Providers))
		for _, provider := range data.Providers {
			identity := "none"
			if provider.Identity != nil && strings.TrimSpace(provider.Identity.Login) != "" {
				identity = provider.Identity.Login
			}
			providerRows = append(providerRows, tableRow{"provider": provider.ProviderID, "kind": provider.Kind, "endpoint": provider.Reachability, "auth": provider.Authentication, "identity": identity, "version": firstNonEmptyStatus(provider.Version, provider.VersionState)})
		}
		printTable(w, []string{"provider", "kind", "endpoint", "auth", "identity", "version"}, providerRows)
		projectRows := make([]tableRow, 0)
		for _, provider := range data.Providers {
			for _, project := range provider.Projects {
				projectRows = append(projectRows, tableRow{"provider": provider.ProviderID, "project": project.ProjectID, "repository": project.Repository, "access": project.Access})
			}
		}
		if len(projectRows) > 0 {
			fmt.Fprintln(w)
			printTable(w, []string{"provider", "project", "repository", "access"}, projectRows)
		}
		capabilityRows := make([]tableRow, 0)
		for _, provider := range data.Providers {
			for name, capability := range provider.Capabilities {
				capabilityRows = append(capabilityRows, tableRow{"provider": provider.ProviderID, "capability": name, "configured": capability.Configured, "scope": firstNonEmptyStatus(capability.ConfiguredScope, "n/a"), "observed": capability.Observed, "effective": capability.Effective, "degraded": capability.Degraded})
			}
		}
		if len(capabilityRows) > 0 {
			sort.Slice(capabilityRows, func(i, j int) bool {
				return fmt.Sprint(capabilityRows[i]["provider"], capabilityRows[i]["capability"]) < fmt.Sprint(capabilityRows[j]["provider"], capabilityRows[j]["capability"])
			})
			fmt.Fprintln(w)
			printTable(w, []string{"provider", "capability", "configured", "scope", "observed", "effective", "degraded"}, capabilityRows)
		}
	}
	if data.Agent != nil {
		fmt.Fprintln(w)
		printSection(w, "Agent", [][2]any{{"vendor", data.Agent.Vendor}, {"model", data.Agent.Model}, {"nativeResumeEnabled", data.Agent.NativeResumeEnabled}, {"plannerIdleTimeoutSeconds", data.Agent.Timeouts.Planner.IdleTimeoutSeconds}, {"plannerMaxRuntimeSeconds", data.Agent.Timeouts.Planner.MaxRuntimeSeconds}, {"workerIdleTimeoutSeconds", data.Agent.Timeouts.Worker.IdleTimeoutSeconds}, {"workerMaxRuntimeSeconds", data.Agent.Timeouts.Worker.MaxRuntimeSeconds}, {"reviewerIdleTimeoutSeconds", data.Agent.Timeouts.Reviewer.IdleTimeoutSeconds}, {"reviewerMaxRuntimeSeconds", data.Agent.Timeouts.Reviewer.MaxRuntimeSeconds}, {"fixerIdleTimeoutSeconds", data.Agent.Timeouts.Fixer.IdleTimeoutSeconds}, {"fixerMaxRuntimeSeconds", data.Agent.Timeouts.Fixer.MaxRuntimeSeconds}})
	}
	fmt.Fprintln(w)
	printSection(w, "Webhook", [][2]any{{"enabled", data.Webhook.Enabled}, {"endpointUrl", data.Webhook.EndpointURL}, {"fallbackPollIntervalSeconds", data.Webhook.FallbackPollIntervalSeconds}, {"degraded", data.Webhook.Degraded}, {"configuredForwarders", data.Webhook.ConfiguredForwarders}, {"runningForwarders", data.Webhook.RunningForwarders}, {"degradedReasons", joinOrNone(data.Webhook.DegradedReasons)}})
	fmt.Fprintln(w)
	printTable(w, []string{"type", "queued", "running", "waiting", "paused", "failed", "terminated", "stopped"}, []tableRow{{"type": "planner", "queued": data.Loops.Planner.Queued, "running": data.Loops.Planner.Running, "waiting": data.Loops.Planner.Waiting, "paused": data.Loops.Planner.Paused, "failed": data.Loops.Planner.Failed, "terminated": data.Loops.Planner.Terminated, "stopped": data.Loops.Planner.Stopped}, {"type": "reviewer", "queued": data.Loops.Reviewer.Queued, "running": data.Loops.Reviewer.Running, "waiting": data.Loops.Reviewer.Waiting, "paused": data.Loops.Reviewer.Paused, "failed": data.Loops.Reviewer.Failed, "terminated": data.Loops.Reviewer.Terminated, "stopped": data.Loops.Reviewer.Stopped}, {"type": "worker", "queued": data.Loops.Worker.Queued, "running": data.Loops.Worker.Running, "waiting": data.Loops.Worker.Waiting, "paused": data.Loops.Worker.Paused, "failed": data.Loops.Worker.Failed, "terminated": data.Loops.Worker.Terminated, "stopped": data.Loops.Worker.Stopped}, {"type": "fixer", "queued": data.Loops.Fixer.Queued, "running": data.Loops.Fixer.Running, "waiting": data.Loops.Fixer.Waiting, "paused": data.Loops.Fixer.Paused, "failed": data.Loops.Fixer.Failed, "terminated": data.Loops.Fixer.Terminated, "stopped": data.Loops.Fixer.Stopped}})
	fmt.Fprintln(w)
	printSection(w, "Tools", [][2]any{{"git", data.Tools.Git}, {"gh", data.Tools.GH}, {"osascript", data.Tools.Osascript}})
	fmt.Fprintln(w)
	printSection(w, "Notifications", [][2]any{{"inAppEnabled", data.Notifications.InAppEnabled}, {"osascriptEnabled", data.Notifications.OsascriptEnabled}})
	return nil
}

func firstNonEmptyStatus(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return "unknown"
}

func writeHumanProjectList(w io.Writer, payload json.RawMessage) error {
	var data projectsListOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode projects response: %w", err)
	}

	rows := make([]tableRow, 0, len(data.Items))
	for _, project := range data.Items {
		provider := strings.TrimSpace(project.Provider)
		if provider == "" {
			provider = "github"
		}
		rows = append(rows, tableRow{
			"id":         project.ID,
			"name":       project.Name,
			"repoPath":   project.RepoPath,
			"baseBranch": project.BaseBranch,
			"provider":   provider,
			"repo":       project.Repo,
			"updatedAt":  project.UpdatedAt,
		})
	}
	printTable(w, []string{"id", "name", "repoPath", "baseBranch", "provider", "repo", "updatedAt"}, rows)
	return nil
}

func writeHumanProjectAdd(w io.Writer, payload json.RawMessage) error {
	var data projectOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode project response: %w", err)
	}

	provider := strings.TrimSpace(data.Provider)
	if provider == "" {
		provider = "github"
	}
	printSection(w, "Project added", [][2]any{{"id", data.ID}, {"name", data.Name}, {"repoPath", data.RepoPath}, {"baseBranch", data.BaseBranch}, {"provider", provider}, {"repo", data.Repo}, {"discoveredPullRequests", data.DiscoveredPullRequests}, {"discoveredWorktrees", data.DiscoveredWorktrees}, {"queuedSnapshots", data.PendingSnapshots}, {"capturedSnapshots", data.CapturedSnapshots}})
	if len(data.Warnings) > 0 {
		fmt.Fprintln(w)
		entries := make([][2]any, 0, len(data.Warnings))
		for index, warning := range data.Warnings {
			entries = append(entries, [2]any{fmt.Sprintf("%d", index+1), warning})
		}
		printSection(w, "Warnings", entries)
	}
	return nil
}

func writeHumanProjectRemove(w io.Writer, payload json.RawMessage) error {
	var data projectOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode project response: %w", err)
	}

	printSection(w, "Project archived", [][2]any{{"id", data.ID}, {"name", data.Name}, {"repoPath", data.RepoPath}, {"historyPreserved", true}})
	return nil
}

func writeHumanLoopList(w io.Writer, payload json.RawMessage) error {
	var data loopsListOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode loops response: %w", err)
	}

	rows := make([]tableRow, 0, len(data.Items))
	for _, loop := range data.Items {
		rows = append(rows, tableRow{"id": loop.ID, "type": loop.Type, "status": loop.Status, "target": formatLoopTarget(loop), "projectId": loop.ProjectID})
	}
	printTable(w, []string{"id", "type", "status", "target", "projectId"}, rows)
	return nil
}

func writeHumanLoopStarted(w io.Writer, payload json.RawMessage) error {
	return writeLoopSummarySection(w, payload, "Loop started")
}

func writeHumanLoopPaused(w io.Writer, payload json.RawMessage) error {
	var data loopOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode loop response: %w", err)
	}
	printSection(w, "Loop paused", [][2]any{{"id", data.ID}, {"status", data.Status}})
	return nil
}

func writeHumanLoopUnpaused(w io.Writer, payload json.RawMessage) error {
	var data loopOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode loop response: %w", err)
	}
	printSection(w, "Loop unpaused", [][2]any{{"id", data.ID}, {"status", data.Status}})
	return nil
}

func writeHumanLoopRetried(w io.Writer, payload json.RawMessage) error {
	var data loopRetryOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode loop retry response: %w", err)
	}
	fields := [][2]any{
		{"id", data.Loop.ID},
		{"seq", data.Loop.Seq},
		{"status", data.Loop.Status},
		{"mode", data.Mode},
		{"queueItem", formatScalar(data.QueueItemID)},
	}
	if data.DiscardWorktreeChanges {
		fields = append(fields, [2]any{"discardWorktreeChanges", true})
		if data.WorktreeDiscard != nil {
			fields = append(fields,
				[2]any{"worktreePath", formatScalar(data.WorktreeDiscard.WorktreePath)},
				[2]any{"worktreeDiscardNoOp", data.WorktreeDiscard.NoOp},
				[2]any{"worktreeDiscardReason", data.WorktreeDiscard.Reason},
			)
		}
	}
	if data.ClearUnusableWorktreePath != nil && *data.ClearUnusableWorktreePath {
		fields = append(fields, [2]any{"clearUnusableWorktreePath", true})
		if data.WorktreeClearUnusable != nil {
			fields = append(fields,
				[2]any{"worktreePath", formatScalar(data.WorktreeClearUnusable.WorktreePath)},
				[2]any{"worktreeClearNoOp", data.WorktreeClearUnusable.NoOp},
				[2]any{"worktreeClearReason", data.WorktreeClearUnusable.Reason},
			)
		}
	}
	printSection(w, "Loop retry queued", fields)
	return nil
}

func writeHumanPullRequestList(w io.Writer, payload json.RawMessage) error {
	var data pullRequestsListOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode pull request list response: %w", err)
	}

	rows := make([]tableRow, 0, len(data.Items))
	for _, item := range data.Items {
		rows = append(rows, tableRow{"project": item.ProjectID, "pr": fmt.Sprintf("%s#%d", item.Repo, item.PRNumber), "title": item.Title, "mergeability": item.Mergeability, "blocker": item.BlockingReason, "reviewState": item.ReviewState, "checks": item.ChecksSummary, "reviewer": item.Reviewer, "fixer": item.Fixer})
	}
	printTable(w, []string{"project", "pr", "title", "mergeability", "blocker", "reviewState", "checks", "reviewer", "fixer"}, rows)
	return nil
}

func writeHumanPullRequestShow(w io.Writer, payload json.RawMessage) error {
	var data pullRequestOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode pull request response: %w", err)
	}
	printSection(w, "Pull request", [][2]any{{"projectId", data.ProjectID}, {"repo", data.Repo}, {"prNumber", data.PRNumber}, {"title", data.Title}, {"reviewState", data.ReviewState}, {"checksSummary", data.ChecksSummary}})
	return nil
}

func writeHumanPullRequestStatus(w io.Writer, payload json.RawMessage) error {
	var data pullRequestOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode pull request status response: %w", err)
	}
	printSection(w, "Pull request status", [][2]any{{"projectId", data.ProjectID}, {"pr", fmt.Sprintf("%s#%d", data.Repo, data.PRNumber)}, {"reviewState", data.ReviewState}, {"checksSummary", data.ChecksSummary}, {"unresolvedThreads", data.UnresolvedThreadCount}, {"latestRunStatus", data.LoopStatus.LatestRunStatus}})
	return nil
}

func writeHumanReviewCreate(w io.Writer, payload json.RawMessage, loopSetting string) error {
	var data loopOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode reviewer response: %w", err)
	}
	printSection(w, "Reviewer started", [][2]any{{"id", data.ID}, {"projectId", data.ProjectID}, {"pr", formatPullRequestRef(data.Repo, data.PRNumber)}, {"status", data.Status}, {"loop", loopSetting}})
	return nil
}

func writeHumanReviewRepair(w io.Writer, payload json.RawMessage) error {
	var data reviewRepairOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode reviewer repair response: %w", err)
	}

	mode := "dry-run"
	if data.Apply {
		mode = "apply"
	}
	printSection(w, "Reviewer repair", [][2]any{{"pr", fmt.Sprintf("%s#%d", data.Repo, data.PRNumber)}, {"projectId", data.ProjectID}, {"loopId", data.LoopID}, {"loopSeq", data.LoopSeq}, {"mode", mode}, {"applied", data.Applied}, {"appliedChanges", data.AppliedChanges}})
	fmt.Fprintln(w)
	printSection(w, "GitHub", [][2]any{{"currentLogin", data.GitHub.CurrentLogin}, {"state", data.GitHub.State}, {"headSha", data.GitHub.HeadSHA}, {"reviewDecision", data.GitHub.ReviewDecision}, {"reviewRequests", joinOrNone(data.GitHub.ReviewRequests)}, {"currentUserRequested", data.GitHub.CurrentUserRequested}, {"currentUserReviewed", data.GitHub.CurrentUserReviewed}, {"draft", data.GitHub.IsDraft}, {"conflicts", data.GitHub.HasConflicts}})
	fmt.Fprintln(w)
	printSection(w, "Local", [][2]any{{"status", data.Local.Status}, {"cleanPolicy", data.Local.CleanPolicy}, {"blockingPolicy", data.Local.BlockingPolicy}, {"lastPublishedHeadSha", data.Local.LastPublishedHeadSHA}, {"lastReviewEvent", data.Local.LastReviewEvent}, {"lastFilterSkipKind", data.Local.LastFilterSkipKind}, {"lastFilterSkipReason", data.Local.LastFilterSkipReason}, {"activeRun", data.Local.HasActiveRun}, {"activeQueue", data.Local.HasActiveQueue}, {"latestQueueStatus", data.Local.LatestQueueStatus}})
	fmt.Fprintln(w)
	printReviewRepairLines(w, "Diagnoses", data.Diagnoses, "No reviewer state issues detected.")
	fmt.Fprintln(w)
	printReviewRepairLines(w, "Actions", data.Actions, "No repair actions needed.")
	return nil
}

func printReviewRepairLines(w io.Writer, title string, lines []reviewRepairLine, empty string) {
	_, _ = fmt.Fprintln(w, title)
	if len(lines) == 0 {
		_, _ = fmt.Fprintf(w, "  %s\n", empty)
		return
	}
	rows := make([]tableRow, 0, len(lines))
	for _, line := range lines {
		rows = append(rows, tableRow{"code": line.Code, "message": line.Message})
	}
	printTable(w, []string{"code", "message"}, rows)
}

func writeHumanFixCreate(w io.Writer, payload json.RawMessage) error {
	var data loopOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode fixer response: %w", err)
	}
	printSection(w, "Fixer started", [][2]any{{"id", data.ID}, {"projectId", data.ProjectID}, {"pr", formatPullRequestRef(data.Repo, data.PRNumber)}, {"status", data.Status}})
	return nil
}

func writeHumanActiveRuns(w io.Writer, payload json.RawMessage) error {
	var data activeRunsOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode active runs response: %w", err)
	}

	if len(data.Items) == 0 {
		_, err := fmt.Fprintln(w, "No running or queued loops.")
		return err
	}

	rows := make([]tableRow, 0, len(data.Items))
	for _, item := range data.Items {
		status := item.Status
		if strings.TrimSpace(item.DisplayStatus) != "" {
			status = item.DisplayStatus
		}
		reason := ""
		if item.LastFailureReason != nil {
			reason = truncateCLIText(*item.LastFailureReason, 48)
		}
		age := formatRelativeAge(firstNonEmptyCLIString(item.EndedAt, item.StartedAt))
		if item.Status == "queued" && (status == "queued" || status == "backing_off") {
			availableAt := item.AvailableAt
			// Older daemons expose the eligibility time as startedAt.
			// Its queue age is unknown; do not render it as a fresh enqueue.
			if availableAt == nil {
				age = "-"
				availableAt = item.StartedAt
			}
			if timing := formatQueueWait(availableAt, time.Now()); timing != "" {
				if reason != "" {
					timing += "; " + reason
				}
				reason = timing
			}
		}
		rows = append(rows, tableRow{"#": item.Seq, "type": item.Type, "target": item.Target.Label, "step": item.CurrentStep, "agent": agentVendor(item.Agent), "pid": agentPID(item.Agent), "status": status, "age": age, "reason": reason})
	}
	printTable(w, []string{"#", "type", "target", "step", "agent", "pid", "status", "age", "reason"}, rows)
	return nil
}

func formatQueueWait(availableAt *string, now time.Time) string {
	if availableAt == nil {
		return ""
	}
	eligible, err := time.Parse(time.RFC3339Nano, *availableAt)
	if err != nil {
		return ""
	}
	remaining := eligible.Sub(now)
	if remaining <= 0 {
		return "waiting for scheduler"
	}
	// Round up so a task still waiting never says eligible in 0s.
	if remaining%time.Second != 0 {
		remaining = remaining.Truncate(time.Second) + time.Second
	}
	return "eligible in " + remaining.String()
}

func truncateCLIText(value string, max int) string {
	value = strings.Join(strings.Fields(value), " ")
	if value == "" {
		return ""
	}
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, value)
	if max <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

func writeHumanRunReconcileStale(w io.Writer, payload json.RawMessage) error {
	var data runReconcileStaleOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode reconcile stale response: %w", err)
	}
	printSection(w, "Stale runs reconciled", [][2]any{{"mode", data.Mode}, {"candidates", data.CandidateRuns}, {"interruptedRuns", data.InterruptedRuns}, {"loopsRequeued", data.LoopsRequeued}, {"queueItemsRequeued", data.QueueItemsRequeued}, {"queueItemsCancelled", data.QueueItemsCancelled}, {"cleanedExecutions", data.CleanedExecutions}, {"quarantinedExecutions", data.QuarantinedExecutions}, {"skippedUncertainRuns", data.SkippedUncertainRuns}, {"runIds", joinOrNone(data.RunIDs)}, {"loopIds", joinOrNone(data.LoopIDs)}, {"executionIds", joinOrNone(data.ExecutionIDs)}})
	return nil
}

func writeHumanLoopLogs(w io.Writer, payload json.RawMessage, stderr bool, full bool, tail string) error {
	data, err := decodeLoopLogsOutput(payload)
	if err != nil {
		return err
	}
	return writeHumanLoopLogsSnapshot(w, data, stderr, full, tail, false)
}

func decodeLoopLogsOutput(payload json.RawMessage) (loopLogsOutput, error) {
	var data loopLogsOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return loopLogsOutput{}, fmt.Errorf("decode loop logs response: %w", err)
	}
	return data, nil
}

func writeHumanLoopLogsSnapshot(w io.Writer, data loopLogsOutput, stderr bool, full bool, tail string, follow bool) error {
	if err := writeHumanLoopLogsHeader(w, data); err != nil {
		return err
	}
	if data.Agent == nil {
		if failure := loopLogsRunFailureMessage(data); failure != "" {
			_, err := fmt.Fprintf(w, "Failure: %s\n", failure)
			return err
		}
		message := "No agent output for the current step."
		if follow && loopLogsCanContinue(data) {
			message = "Waiting for agent output..."
		}
		_, err := fmt.Fprintln(w, message)
		return err
	}
	if err := writeHumanLoopLogsRunAgent(w, data); err != nil {
		return err
	}

	content, err := loopLogsInitialContent(data, stderr, full, tail)
	if err != nil {
		return err
	}
	if content == "" {
		if failure := loopLogsRunFailureMessage(data); failure != "" {
			_, err := fmt.Fprintf(w, "Failure: %s\n", failure)
			return err
		}
		message := "No output captured."
		if follow && loopLogsCanContinue(data) {
			message = "Waiting for log output..."
		}
		_, err := fmt.Fprintln(w, message)
		return err
	}

	return writeLoopLogContent(w, content)
}

func loopLogsRunFailureMessage(data loopLogsOutput) string {
	if data.Run == nil {
		return ""
	}
	if data.Run.ErrorMessage != nil {
		if message := strings.TrimSpace(*data.Run.ErrorMessage); message != "" {
			return message
		}
	}
	if data.Run.Summary != nil {
		if message := strings.TrimSpace(*data.Run.Summary); message != "" && loopLogsRunFailed(data.Run.Status) {
			return message
		}
	}
	return ""
}

func loopLogsRunFailed(status string) bool {
	switch strings.TrimSpace(status) {
	case "failed", "parse_failed", "terminated", "stopped":
		return true
	default:
		return false
	}
}

func writeHumanLoopLogsHeader(w io.Writer, data loopLogsOutput) error {
	if _, err := fmt.Fprintf(w, "Loop #%d · %s · %s\n", data.Seq, data.LoopType, data.LoopStatus); err != nil {
		return err
	}
	if data.Run != nil {
		_, err := fmt.Fprintf(w, "Run %s · step: %s\n", data.Run.RunID, formatScalar(data.Run.CurrentStep))
		return err
	}
	_, err := fmt.Fprintln(w, "Run - · step: -")
	return err
}

func writeHumanLoopLogsRunAgent(w io.Writer, data loopLogsOutput) error {
	if data.Agent == nil {
		return nil
	}
	if _, err := fmt.Fprintf(w, "Agent: %s · pid %s · %s\n", data.Agent.Vendor, formatScalar(data.Agent.PID), data.Agent.Status); err != nil {
		return err
	}
	if data.Agent.ErrorMessage != nil && strings.TrimSpace(*data.Agent.ErrorMessage) != "" {
		if _, err := fmt.Fprintf(w, "Error: %s\n", strings.TrimSpace(*data.Agent.ErrorMessage)); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w)
	return err
}

func loopLogsSelectedContent(data loopLogsOutput, stderr bool) string {
	if data.Agent == nil {
		return ""
	}
	if stderr {
		return data.Agent.Stderr
	}
	if shouldDefaultLoopLogsToStderr(data) {
		return data.Agent.Stderr
	}
	return data.Agent.Stdout
}

func shouldDefaultLoopLogsToStderr(data loopLogsOutput) bool {
	if data.Agent == nil {
		return false
	}
	return strings.TrimSpace(data.Agent.Stdout) == "" && strings.TrimSpace(data.Agent.Stderr) != ""
}

func loopLogsInitialContent(data loopLogsOutput, stderr bool, full bool, tail string) (string, error) {
	content := loopLogsSelectedContent(data, stderr)
	if full {
		return content, nil
	}
	parsed, err := parseOptionalPositiveInt(tail, "--tail")
	if err != nil {
		return "", err
	}
	count := 100
	if parsed != nil {
		count = int(*parsed)
	}
	return tailText(content, count), nil
}

func loopLogsCanContinue(data loopLogsOutput) bool {
	if data.Run == nil {
		switch data.LoopStatus {
		case "idle", "queued", "running", "paused":
			return true
		default:
			return false
		}
	}
	switch data.Run.Status {
	case "queued", "running":
		return true
	default:
		return false
	}
}

func writeLoopLogContent(w io.Writer, content string) error {
	for _, line := range strings.Split(content, "\n") {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func writeHumanStopLoop(w io.Writer, payload json.RawMessage) error {
	var data stopLoopOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode stop response: %w", err)
	}
	title := stopOutcomeTitle(data.Outcome)
	printSection(w, title, [][2]any{{"loopId", data.LoopID}, {"runId", data.RunID}, {"executionId", data.ExecutionID}, {"vendor", data.Vendor}, {"pid", data.PID}, {"outcome", data.Outcome}, {"processSkipReason", data.ProcessSkipReason}, {"stopped", data.Stopped}})
	if !data.Stopped {
		return fmt.Errorf("Loop %s could not be stopped", data.LoopID)
	}
	return nil
}

func writeHumanCloseLoop(w io.Writer, payload json.RawMessage) error {
	var data pullRequestOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode close response: %w", err)
	}
	printSection(w, "Loop closed", [][2]any{{"loopId", data.LoopID}, {"runId", data.RunID}, {"executionId", data.ExecutionID}, {"vendor", data.Vendor}, {"pid", data.PID}, {"closed", data.Stopped}})
	if !data.Stopped {
		return fmt.Errorf("Loop %s could not be closed", data.LoopID)
	}
	return nil
}

func writeHumanStopAll(w io.Writer, payload json.RawMessage) error {
	var data stopAllOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode stop-all response: %w", err)
	}
	if data.Summary.Total == 0 {
		_, err := fmt.Fprintln(w, "No running tasks to stop.")
		return err
	}
	title := "Stop results"
	if data.Summary.Failed == 0 && data.Summary.PausedOnly == 0 && data.Summary.AlreadyFinished == 0 && data.Summary.AlreadyStopping == 0 {
		title = "Stopped running tasks"
	}
	printSection(w, title, [][2]any{
		{"total", data.Summary.Total},
		{"stopped", data.Summary.Stopped},
		{"pausedOnly", data.Summary.PausedOnly},
		{"alreadyFinished", data.Summary.AlreadyFinished},
		{"alreadyStopping", data.Summary.AlreadyStopping},
		{"failed", data.Summary.Failed},
	})
	rows := make([]tableRow, 0, len(data.Items))
	for _, item := range data.Items {
		rows = append(rows, tableRow{"seq": item.Seq, "type": item.Type, "loopId": item.LoopID, "runId": item.RunID, "executionId": item.ExecutionID, "result": item.Result, "outcome": item.Outcome, "processSkipReason": item.ProcessSkipReason, "error": item.Error})
	}
	printTable(w, []string{"seq", "type", "loopId", "runId", "executionId", "result", "outcome", "processSkipReason", "error"}, rows)
	if data.Summary.Failed > 0 {
		return fmt.Errorf("failed to stop %d running task(s)", data.Summary.Failed)
	}
	if data.Summary.PausedOnly > 0 {
		return fmt.Errorf("paused %d task(s) without signaling a verified process", data.Summary.PausedOnly)
	}
	return nil
}

func stopOutcomeTitle(outcome string) string {
	switch outcome {
	case "paused_only":
		return "Loop paused only"
	case "already_stopping":
		return "Loop already stopping"
	case "already_finished":
		return "Loop already finished"
	default:
		return "Loop stopped"
	}
}

func writeHumanRunList(w io.Writer, payload json.RawMessage) error {
	var data runsListOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode runs response: %w", err)
	}

	rows := make([]tableRow, 0, len(data.Items))
	for _, run := range data.Items {
		rows = append(rows, tableRow{"id": run.ID, "loopId": run.LoopID, "status": run.Status, "currentStep": run.CurrentStep, "startedAt": run.StartedAt})
	}
	printTable(w, []string{"id", "loopId", "status", "currentStep", "startedAt"}, rows)
	return nil
}

func writeHumanWorkerCreate(w io.Writer, payload json.RawMessage) error {
	var data pullRequestOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode worker response: %w", err)
	}
	title := ""
	if data.Title != nil {
		title = *data.Title
	}
	heading := "Worker started"
	if data.Reused {
		heading = "Existing worker reused"
	}
	printSection(w, heading, [][2]any{{"id", data.ID}, {"title", title}, {"status", data.Status}})
	return nil
}

func writeHumanPlannerCreate(w io.Writer, payload json.RawMessage) error {
	var data pullRequestOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode planner response: %w", err)
	}
	printSection(w, "Planner started", [][2]any{{"id", data.ID}, {"issueNumber", data.IssueNumber}, {"status", data.Status}})
	return nil
}

func writeLoopSummarySection(w io.Writer, payload json.RawMessage, title string) error {
	var data loopOutput
	if err := json.Unmarshal(payload, &data); err != nil {
		return fmt.Errorf("decode loop response: %w", err)
	}
	printSection(w, title, [][2]any{{"id", data.ID}, {"type", data.Type}, {"status", data.Status}})
	return nil
}

func printSection(w io.Writer, title string, entries [][2]any) {
	_, _ = fmt.Fprintln(w, title)
	width := 0
	for _, entry := range entries {
		if len(fmt.Sprint(entry[0])) > width {
			width = len(fmt.Sprint(entry[0]))
		}
	}
	for _, entry := range entries {
		_, _ = fmt.Fprintf(w, "  %-*s : %s\n", width, fmt.Sprint(entry[0]), formatScalar(entry[1]))
	}
}

func printTable(w io.Writer, headers []string, rows []tableRow) {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(w, "(none)")
		return
	}

	widths := make([]int, len(headers))
	for index, header := range headers {
		widths[index] = len(header)
		for _, row := range rows {
			if width := len(formatScalar(row[header])); width > widths[index] {
				widths[index] = width
			}
		}
	}

	writeTableLine := func(values []string) {
		parts := make([]string, len(values))
		for index, value := range values {
			parts[index] = fmt.Sprintf("%-*s", widths[index], value)
		}
		_, _ = fmt.Fprintln(w, strings.Join(parts, "  "))
	}

	writeTableLine(headers)
	dividers := make([]string, len(headers))
	for index, width := range widths {
		dividers[index] = strings.Repeat("-", width)
	}
	_, _ = fmt.Fprintln(w, strings.Join(dividers, "  "))
	for _, row := range rows {
		values := make([]string, len(headers))
		for index, header := range headers {
			values[index] = formatScalar(row[header])
		}
		writeTableLine(values)
	}
}

func formatScalar(value any) string {
	switch typed := value.(type) {
	case nil:
		return "-"
	case *string:
		if typed == nil || strings.TrimSpace(*typed) == "" {
			return "-"
		}
		return *typed
	case *int64:
		if typed == nil {
			return "-"
		}
		return fmt.Sprintf("%d", *typed)
	case *int:
		if typed == nil {
			return "-"
		}
		return fmt.Sprintf("%d", *typed)
	case bool:
		if typed {
			return "yes"
		}
		return "no"
	case string:
		if typed == "" {
			return "-"
		}
		return typed
	default:
		return fmt.Sprint(typed)
	}
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

func formatLoopTarget(loop loopOutput) string {
	switch loop.TargetType {
	case "project", "issue":
		return formatScalar(loop.TargetID)
	default:
		return formatPullRequestRef(loop.Repo, loop.PRNumber)
	}
}

func formatPullRequestRef(repo *string, prNumber *int64) string {
	if repo == nil || strings.TrimSpace(*repo) == "" || prNumber == nil {
		return "-"
	}
	return fmt.Sprintf("%s#%d", *repo, *prNumber)
}

func agentVendor(agent *struct {
	Vendor string `json:"vendor"`
	PID    *int64 `json:"pid"`
}) any {
	if agent == nil || strings.TrimSpace(agent.Vendor) == "" {
		return nil
	}
	return agent.Vendor
}

func agentPID(agent *struct {
	Vendor string `json:"vendor"`
	PID    *int64 `json:"pid"`
}) any {
	if agent == nil {
		return nil
	}
	return agent.PID
}

func formatRelativeAge(startedAt *string) string {
	if startedAt == nil || strings.TrimSpace(*startedAt) == "" {
		return "-"
	}
	started, err := time.Parse(time.RFC3339, *startedAt)
	if err != nil {
		return "-"
	}

	diff := time.Since(started)
	if diff < 0 {
		diff = 0
	}
	minutes := int(diff / time.Minute)
	if minutes < 1 {
		return "<1m"
	}
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	hours := minutes / 60
	if hours < 24 {
		remainingMinutes := minutes % 60
		if remainingMinutes == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh%dm", hours, remainingMinutes)
	}
	days := hours / 24
	remainingHours := hours % 24
	if remainingHours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd%dh", days, remainingHours)
}

func firstNonEmptyCLIString(values ...*string) *string {
	for _, value := range values {
		if value != nil && strings.TrimSpace(*value) != "" {
			trimmed := strings.TrimSpace(*value)
			return &trimmed
		}
	}
	return nil
}

func parseOptionalPositiveInt(value string, flag string) (*int64, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := parsePositiveInt(trimmed, flag)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

func tailText(content string, lineCount int) string {
	if lineCount <= 0 || content == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if len(lines) > lineCount {
		lines = lines[len(lines)-lineCount:]
	}
	return strings.Join(lines, "\n")
}
