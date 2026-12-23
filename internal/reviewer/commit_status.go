package reviewer

import (
	"context"
	"fmt"
	"strings"

	"github.com/nexu-io/looper/internal/config"
	githubinfra "github.com/nexu-io/looper/internal/infra/github"
	"github.com/nexu-io/looper/internal/storage"
)

// Commit status states accepted by both GitHub and Forgejo.
const (
	commitStatusPending = "pending"
	commitStatusSuccess = "success"
	commitStatusFailure = "failure"
	commitStatusError   = "error"
)

// CommitStatusInput is one reviewer commit status write.
type CommitStatusInput struct {
	Repo        string
	SHA         string
	State       string
	Context     string
	Description string
	CWD         string
}

// CommitStatusWriter is implemented by gateways that can write commit
// statuses. It is optional so existing GitHubGateway implementations keep
// working; the reviewer skips status writes when the gateway lacks it.
type CommitStatusWriter interface {
	SetCommitStatus(context.Context, CommitStatusInput) error
}

func (r *Runner) commitStatusConfigForProject(projectID string) config.ReviewerCommitStatusConfig {
	if r == nil || r.projectRoleConfig == nil {
		return config.ReviewerCommitStatusConfig{}
	}
	cfg := config.ProjectRoleConfigs(*r.projectRoleConfig, projectID).Reviewer.Behavior.CommitStatus
	if strings.TrimSpace(cfg.Context) == "" {
		cfg.Context = config.DefaultReviewerCommitStatusContext
	}
	return cfg
}

// trySetCommitStatus writes a commit status when the project enables it. Like
// the review reactions it is best-effort: failures are logged and never fail
// the review. It reports whether a status was written.
func (r *Runner) trySetCommitStatus(ctx context.Context, project projectRef, loopID, runID, repo string, prNumber int64, sha, state, description string) bool {
	cfg := r.commitStatusConfigForProject(project.ID)
	sha = strings.TrimSpace(sha)
	if !cfg.Enabled || sha == "" || repo == "" {
		return false
	}
	writer, ok := r.github.(CommitStatusWriter)
	if !ok || writer == nil {
		return false
	}
	input := CommitStatusInput{Repo: repo, SHA: sha, State: state, Context: cfg.Context, Description: githubinfra.TruncateCommitStatusDescription(description), CWD: project.RepoPath}
	if err := writer.SetCommitStatus(ctx, input); err != nil {
		r.logWarn("reviewer commit status write failed", map[string]any{"projectId": project.ID, "loopId": loopID, "runId": runID, "repo": repo, "prNumber": prNumber, "sha": sha, "state": state, "error": err.Error()})
		return false
	}
	return true
}

type projectRef struct {
	ID       string
	RepoPath string
}

// commitStatusForCompletedRun maps a finished reviewer run to its final
// commit status. A published review reports its outcome; a run that ended
// without publishing (a skip) is not a failure of the PR.
func commitStatusForCompletedRun(checkpoint reviewerCheckpoint) (string, string) {
	if pending := checkpoint.PendingReview; pending != nil {
		if pending.CleanNoop {
			return commitStatusSuccess, "Looper review: clean"
		}
		switch strings.ToLower(strings.TrimSpace(pending.Outcome)) {
		case "clean":
			return commitStatusSuccess, "Looper review: clean"
		case "non_blocking":
			return commitStatusSuccess, "Looper review: non-blocking findings"
		case "actionable":
			return commitStatusFailure, "Looper review: actionable findings"
		case "blocking":
			return commitStatusFailure, "Looper review: blocking findings"
		}
		return commitStatusSuccess, "Looper review published"
	}
	if reason := strings.TrimSpace(checkpoint.SkipReason); reason != "" {
		return commitStatusSuccess, "Looper: " + reason
	}
	return commitStatusSuccess, "Looper review finished"
}

func commitStatusFailureDescription(message string) string {
	message = strings.TrimSpace(message)
	if message == "" {
		return "Looper review stopped before publishing"
	}
	return fmt.Sprintf("Looper review stopped: %s", message)
}

// commitStatusSHAForClaimAttempt finds the pending commit status SHA for a
// queue item that failed outside ProcessClaimedItem's own failure handling
// (for example, a publish checkpoint that could not be persisted). Only a run
// started by this claim counts: an older run already reported its own result.
func (r *Runner) commitStatusSHAForClaimAttempt(ctx context.Context, loop storage.LoopRecord, queueItem storage.QueueItemRecord) (string, string) {
	if r.repos.Runs == nil || !r.commitStatusConfigForProject(loop.ProjectID).Enabled {
		return "", ""
	}
	claimedAt := derefString(queueItem.StartedAt)
	if claimedAt == "" {
		claimedAt = derefString(queueItem.ClaimedAt)
	}
	if claimedAt == "" {
		return "", ""
	}
	run, err := r.repos.Runs.GetLatestByLoopID(ctx, loop.ID)
	if err != nil || run == nil || run.StartedAt < claimedAt {
		return "", ""
	}
	return run.ID, parseCheckpoint(run.CheckpointJSON).CommitStatusSHA
}
