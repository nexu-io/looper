package reviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nexu-io/looper/internal/config"
)

const sandboxGitHubFetchContract = "The daemon reads GitHub for this sandboxed review. Read the supplied PR context file and inspect the local Git diff at the seeded base and head. Publish findings only through the trusted review-submit command."

const sandboxForgejoFetchContract = "The daemon reads Forgejo for this sandboxed review. Read the supplied PR context file and inspect the local Git diff at the seeded base and head; Forgejo-only runs do not require `gh`. Publish findings only through the trusted Looper review-submit wrapper."

func usesSandboxGitHubContext(cfg config.Config, projectID string, identity config.HostingIdentityKind) bool {
	return cfg.Roles.Reviewer.Nono != nil && identity == "" && reviewerProjectProviderKind(cfg, projectID) == config.ProviderKindGitHub
}

func usesSandboxForgejoContext(cfg config.Config, projectID string, identity config.HostingIdentityKind) bool {
	return cfg.Roles.Reviewer.Nono != nil && identity == "" && reviewerProjectProviderKind(cfg, projectID) == config.ProviderKindForgejo
}

func usesSandboxPRContext(cfg config.Config, projectID string, identity config.HostingIdentityKind) bool {
	return usesSandboxGitHubContext(cfg, projectID, identity) || usesSandboxForgejoContext(cfg, projectID, identity)
}

type sandboxPullRequestContext struct {
	PR           PullRequestDetail `json:"pr"`
	Conversation []IssueComment    `json:"conversation"`
	Threads      []ReviewThread    `json:"threads"`
}

// writeSandboxPRContext keeps PR-sized data outside the agent command line.
// Network requests are scoped by the daemon's existing project and PR binding;
// Forgejo reuses checkpoint.Detail already loaded during discovery (zero extra API calls).
func (r *Runner) writeSandboxPRContext(ctx context.Context, input stepInput, checkpoint reviewerCheckpoint) (string, error) {
	if usesSandboxForgejoContext(r.customInstructions, input.Project.ID, hostingKindForContext(ctx)) {
		return r.writeSandboxForgejoContext(ctx, input, checkpoint)
	}
	return r.writeSandboxGitHubContext(ctx, input, checkpoint)
}

func (r *Runner) writeSandboxForgejoContext(ctx context.Context, input stepInput, checkpoint reviewerCheckpoint) (string, error) {
	var detail PullRequestDetail
	if checkpoint.Detail != nil {
		detail = sandboxForgejoPullRequestDetail(input, checkpoint)
	} else {
		var err error
		detail, err = r.github.ViewPullRequest(ctx, ViewPullRequestInput{Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.Project.RepoPath})
		if err != nil {
			return "", fmt.Errorf("read sandbox Forgejo PR metadata: %w", err)
		}
	}
	if checkpoint.Snapshot != nil && detail.HeadSHA != "" && detail.HeadSHA != checkpoint.Snapshot.HeadSHA {
		return "", &loopError{message: "PR head changed while loading sandbox review context", kind: FailureRetryableAfterResume, interrupted: true, headChangeInterrupt: true}
	}
	if reason := r.reviewerPublishDriftReason(ctx, input, checkpoint, detail); reason != "" {
		return "", &loopError{message: reason, kind: FailureRetryableAfterResume, interrupted: true}
	}
	data, err := json.Marshal(sandboxPullRequestContext{
		PR:           detail,
		Conversation: sandboxForgejoIssueComments(detail.IssueComments),
		Threads:      []ReviewThread{},
	})
	if err != nil {
		return "", err
	}
	path := filepath.Join(input.sandboxDir, "pull-request.json")
	return path, os.WriteFile(path, data, 0600)
}

func sandboxForgejoPullRequestDetail(input stepInput, checkpoint reviewerCheckpoint) PullRequestDetail {
	detail := PullRequestDetail{Number: input.PRNumber}
	if checkpoint.Detail != nil {
		detail.URL = checkpoint.Detail.URL
		detail.Title = checkpoint.Detail.Title
		detail.State = checkpoint.Detail.State
		detail.IsDraft = checkpoint.Detail.IsDraft
		detail.ReviewDecision = checkpoint.Detail.ReviewDecision
		detail.Labels = cloneStrings(checkpoint.Detail.Labels)
		detail.HeadSHA = checkpoint.Detail.HeadSHA
		detail.BaseSHA = checkpoint.Detail.BaseSHA
		detail.HeadRefName = checkpoint.Detail.HeadRefName
		detail.BaseRefName = checkpoint.Detail.BaseRefName
		detail.Author = checkpoint.Detail.Author
		detail.ReviewRequests = cloneStrings(checkpoint.Detail.ReviewRequests)
		detail.ReviewRequestUsers = cloneGitHubUsers(checkpoint.Detail.ReviewRequestUsers)
		detail.HasConflicts = checkpoint.Detail.HasConflicts
		detail.ChecksSummary = checkpoint.Detail.ChecksSummary
		detail.Comments = cloneObjectSlice(checkpoint.Detail.Comments)
		detail.IssueComments = cloneObjectSlice(checkpoint.Detail.IssueComments)
		detail.Reviews = cloneObjectSlice(checkpoint.Detail.Reviews)
	}
	if checkpoint.Snapshot != nil {
		if detail.Title == "" {
			detail.Title = checkpoint.Snapshot.Title
		}
		if detail.Body == "" {
			detail.Body = checkpoint.Snapshot.Body
		}
		if detail.HeadSHA == "" {
			detail.HeadSHA = checkpoint.Snapshot.HeadSHA
		}
		if detail.BaseSHA == "" {
			detail.BaseSHA = checkpoint.Snapshot.BaseSHA
		}
		if detail.Author == "" {
			detail.Author = checkpoint.Snapshot.Author
		}
		if detail.ChecksSummary == "" {
			detail.ChecksSummary = checkpoint.Snapshot.ChecksSummary
		}
	}
	return detail
}

func sandboxForgejoIssueComments(items []map[string]any) []IssueComment {
	out := make([]IssueComment, 0, len(items))
	for _, item := range items {
		body, _ := item["body"].(string)
		out = append(out, IssueComment{
			ID:   int64FromAny(item["id"]),
			Body: body,
		})
	}
	return out
}

func int64FromAny(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		parsed, _ := typed.Int64()
		return parsed
	default:
		return 0
	}
}

// writeSandboxGitHubContext keeps PR-sized data outside the agent command line.
// Network requests are scoped by the daemon's existing project and PR binding.
func (r *Runner) writeSandboxGitHubContext(ctx context.Context, input stepInput, checkpoint reviewerCheckpoint) (string, error) {
	query := ViewPullRequestInput{Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.Project.RepoPath}
	detail, err := r.github.ViewPullRequest(ctx, query)
	if err != nil {
		return "", fmt.Errorf("read sandbox PR metadata: %w", err)
	}
	if detail.HeadSHA != checkpoint.Snapshot.HeadSHA {
		return "", &loopError{message: "PR head changed while loading sandbox review context", kind: FailureRetryableAfterResume, interrupted: true, headChangeInterrupt: true}
	}
	if reason := r.reviewerPublishDriftReason(ctx, input, checkpoint, detail); reason != "" {
		return "", &loopError{message: reason, kind: FailureRetryableAfterResume, interrupted: true}
	}
	comments, err := r.github.ListIssueComments(ctx, query)
	if err != nil {
		return "", fmt.Errorf("read sandbox PR comments: %w", err)
	}
	threads, err := r.github.ListReviewThreads(ctx, ListReviewThreadsInput{Repo: input.Repo, PRNumber: input.PRNumber, CWD: input.Project.RepoPath, AllPages: true})
	if err != nil {
		return "", fmt.Errorf("read sandbox PR threads: %w", err)
	}
	data, err := json.Marshal(sandboxPullRequestContext{
		PR:           detail,
		Conversation: comments,
		Threads:      threads,
	})
	if err != nil {
		return "", err
	}
	path := filepath.Join(input.sandboxDir, "pull-request.json")
	return path, os.WriteFile(path, data, 0600)
}
