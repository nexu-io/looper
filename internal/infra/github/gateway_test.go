package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/diffanchor"
	"github.com/nexu-io/looper/internal/domain"
	"github.com/nexu-io/looper/internal/infra/shell"
)

func TestInvalidJSONErrorIncludesParserDetailsAndPayloadSample(t *testing.T) {
	t.Parallel()
	stdout := strings.Repeat("warning: ", 40) + "not json"
	_, err := decodeJSONObject(stdout)
	if err == nil {
		t.Fatal("decodeJSONObject() error = nil, want invalid JSON error")
	}
	var commandErr *shell.CommandExecutionError
	if !errors.As(err, &commandErr) {
		t.Fatalf("decodeJSONObject() error = %T, want CommandExecutionError", err)
	}
	if !strings.Contains(commandErr.Error(), "Invalid gh JSON payload:") {
		t.Fatalf("error = %q, want parser details", commandErr.Error())
	}
	if !strings.Contains(commandErr.Error(), "stdoutBytes=") {
		t.Fatalf("error = %q, want stdoutBytes", commandErr.Error())
	}
	if !strings.Contains(commandErr.Error(), "stdoutSample=") {
		t.Fatalf("error = %q, want stdout sample", commandErr.Error())
	}
	if !strings.Contains(commandErr.Error(), "…") {
		t.Fatalf("error = %q, want truncated sample marker", commandErr.Error())
	}
	if commandErr.Result.Stdout != stdout {
		t.Fatalf("Result.Stdout was not preserved")
	}
}

func TestGatewayListsSnapshotsAndReviewsThroughGH(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case args == "api repos/acme/looper/pulls/42/reviews --method POST --input - --include":
			runner.stdin = options.Stdin
			return shell.Result{Stdout: "{}"}, nil
		case strings.HasPrefix(args, "pr list"):
			return shell.Result{Stdout: `[{"number":42,"title":"Review me","url":"https://example.test/pull/42","state":"OPEN","updatedAt":"2026-05-01T12:00:00Z","isDraft":false,"reviewDecision":"REVIEW_REQUIRED","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"DIRTY","author":{"login":"octocat"},"reviewRequests":[{"__typename":"User","login":"OctoCat"},{"__typename":"Team","slug":"platform"}]}]`}, nil
		case strings.HasPrefix(args, "issue list"):
			return shell.Result{Stdout: `[{"number":8,"title":"Fix gateway","body":"Issue body","url":"https://example.test/issues/8","state":"OPEN","updatedAt":"2026-05-02T12:00:00Z","author":{"login":"octocat"},"assignees":[{"login":"reviewer"}],"labels":[{"name":"phase-1"},{"name":"gateway"}]}]`}, nil
		case args == "api repos/acme/looper/issues/8":
			return shell.Result{Stdout: `{"number":8,"title":"Fix gateway","body":"Issue body","html_url":"https://example.test/issues/8","state":"open","state_reason":"completed","updated_at":"2026-05-03T12:00:00Z","user":{"login":"octocat"},"author_association":"COLLABORATOR","assignees":[{"login":"reviewer"}],"labels":[{"name":"phase-1"},{"name":"gateway"}]}`}, nil
		case args == "api --paginate --slurp repos/acme/looper/issues/8/dependencies/blocked_by -H Accept: application/vnd.github+json":
			return shell.Result{Stdout: `[[{"id":12,"number":12,"title":"blocked by","url":"https://api.example.test/issues/12","html_url":"https://example.test/issues/12","repository_url":"https://api.example.test/repos/acme/looper","state":"open","state_reason":"","repository":{"name":"looper","full_name":"acme/looper","url":"https://api.example.test/repos/acme/looper","html_url":"https://example.test/acme/looper"}}]]`}, nil
		case args == "api --paginate --slurp repos/acme/looper/issues/8/dependencies/blocking -H Accept: application/vnd.github+json":
			return shell.Result{Stdout: `[[{"id":13,"number":13,"title":"blocking","url":"https://api.example.test/issues/13","html_url":"https://example.test/issues/13","repository_url":"https://api.example.test/repos/acme/looper","state":"closed","state_reason":"completed","repository":{"name":"looper","full_name":"acme/looper","url":"https://api.example.test/repos/acme/looper","html_url":"https://example.test/acme/looper"}}]]`}, nil
		case args == "api --paginate --slurp repos/acme/looper/issues/8/sub_issues -H Accept: application/vnd.github+json":
			return shell.Result{Stdout: `[[{"id":14,"number":14,"title":"sub issue","url":"https://api.example.test/issues/14","html_url":"https://example.test/issues/14","repository_url":"https://api.example.test/repos/acme/looper","state":"open","state_reason":"","repository":{"name":"looper","full_name":"acme/looper","url":"https://api.example.test/repos/acme/looper","html_url":"https://example.test/acme/looper"}}]]`}, nil
		case args == "api --paginate --slurp repos/acme/looper/issues/8/comments":
			return shell.Result{Stdout: `[[{"id":91,"body":"First human follow-up","html_url":"https://example.test/issues/8#issuecomment-91","created_at":"2026-05-03T13:00:00Z","updated_at":"2026-05-03T13:00:00Z","user":{"login":"reviewer"},"author_association":"MEMBER"}]]`}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq "):
			return shell.Result{Stdout: `{"id":92,"body":"<!-- looper:fixer-round head=abc -->","html_url":"https://example.test/issues/42#issuecomment-92","updated_at":"2026-05-04T13:00:00Z","user":{"login":"reviewer"}}`}, nil
		case args == "api repos/acme/looper/issues/8/comments --method POST -f body=Looper started":
			return shell.Result{Stdout: `{"id":91,"html_url":"https://example.test/issues/8#issuecomment-91"}`}, nil
		case args == "api repos/acme/looper/issues/comments/91 --method PATCH -f body=Looper finished":
			return shell.Result{Stdout: "{}"}, nil
		case args == "api repos/acme/looper/issues/8/assignees --method POST -f assignees[]=reviewer":
			return shell.Result{Stdout: "{}"}, nil
		case strings.HasPrefix(args, "pr view"):
			if !strings.Contains(args, "createdAt") || !strings.Contains(args, "closedAt") {
				t.Fatalf("pr view args = %q, want createdAt and closedAt fields requested", args)
			}
			return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","url":"https://example.test/pull/42","state":"OPEN","createdAt":"2026-05-03T12:00:00Z","updatedAt":"2026-05-04T12:00:00Z","closedAt":"2026-05-05T12:00:00Z","isDraft":false,"reviewDecision":"CHANGES_REQUESTED","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"DIRTY","author":{"login":"octocat"},"reviewRequests":[{"requestedReviewer":{"__typename":"User","login":"reviewer"}},{"requestedReviewer":{"__typename":"Team","slug":"platform"}}],"comments":[{"id":"issue-comment-1","body":"conversation notice"}],"reviews":[{"state":"COMMENTED"}],"statusCheckRollup":[{"conclusion":"SUCCESS"}]}`}, nil
		case strings.HasPrefix(args, "pr diff"):
			return shell.Result{Stdout: "diff --git a/a.ts b/a.ts\n"}, nil
		case strings.HasPrefix(args, "api user"):
			return shell.Result{Stdout: "reviewer\n"}, nil
		case strings.Contains(args, "resolveReviewThread"):
			return shell.Result{Stdout: `{"data":{"resolveReviewThread":{"thread":{"id":"thread-1","isResolved":true}}}}`}, nil
		case strings.Contains(args, "reviewThreads"):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread-1","isResolved":false,"comments":{"nodes":[{"id":"comment-1","body":"Fix this"}]}}]}}}}}`}, nil
		case strings.Contains(args, "threadId=thread-1"):
			return shell.Result{Stdout: `{"data":{"node":{"id":"thread-1","isResolved":false}}}`}, nil
		case strings.HasPrefix(args, "label create"):
			return shell.Result{Stdout: "{}"}, nil
		case args == "api repos/acme/looper/issues/42/labels --method POST -f labels[]=phase-1 -f labels[]=ready":
			return shell.Result{Stdout: "{}"}, nil
		case args == "api repos/acme/looper/issues/42/labels/needs-work --method DELETE":
			return shell.Result{Stdout: "{}"}, nil
		case args == "api repos/acme/looper/pulls/42/requested_reviewers --method POST -f reviewers[]=reviewer":
			return shell.Result{Stdout: "{}"}, nil
		case args == "pr review 42 --repo acme/looper --comment --body app.go: Looks good":
			return shell.Result{Stdout: "{}"}, nil
		case args == "pr comment 42 --repo acme/looper --body High-level follow-up":
			return shell.Result{Stdout: "{}"}, nil
		case args == "api repos/acme/looper/issues/42/reactions --method POST -H Accept: application/vnd.github+json -f content=eyes":
			return shell.Result{Stdout: "{}"}, nil
		case args == "api --paginate --slurp repos/acme/looper/issues/42/reactions -H Accept: application/vnd.github+json":
			return shell.Result{Stdout: `[{"id":7,"content":"eyes","user":{"login":"reviewer"}}]`}, nil
		case args == "api repos/acme/looper/issues/42/reactions/7 --method DELETE -H Accept: application/vnd.github+json":
			return shell.Result{Stdout: "{}"}, nil
		case args == "pr create --repo acme/looper --head feature --base main --title Add support --body Body":
			return shell.Result{Stdout: "https://example.test/pull/88\n"}, nil
		case args == "pr edit 42 --repo acme/looper --title Implement support":
			return shell.Result{Stdout: ""}, nil
		case args == "pr edit 42 --repo acme/looper --body Updated body":
			return shell.Result{Stdout: ""}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	prs, err := gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper", Label: "phase-1"})
	if err != nil {
		t.Fatalf("ListOpenPullRequests() error = %v", err)
	}
	issues, err := gateway.ListOpenIssues(context.Background(), ListOpenIssuesInput{Repo: "acme/looper", Assignee: "reviewer", Label: "phase-1"})
	if err != nil {
		t.Fatalf("ListOpenIssues() error = %v", err)
	}
	issueDetail, err := gateway.ViewIssue(context.Background(), ViewIssueInput{Repo: "acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ViewIssue() error = %v", err)
	}
	blockedBy, err := gateway.ListBlockedByIssues(context.Background(), ViewIssueInput{Repo: "acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ListBlockedByIssues() error = %v", err)
	}
	blocking, err := gateway.ListBlockingIssues(context.Background(), ViewIssueInput{Repo: "acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ListBlockingIssues() error = %v", err)
	}
	subIssues, err := gateway.ListSubIssues(context.Background(), ViewIssueInput{Repo: "acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ListSubIssues() error = %v", err)
	}
	comment, err := gateway.CreateIssueComment(context.Background(), IssueCommentInput{Repo: "acme/looper", IssueNumber: 8, Body: "Looper started"})
	if err != nil {
		t.Fatalf("CreateIssueComment() error = %v", err)
	}
	if err := gateway.UpdateIssueComment(context.Background(), UpdateIssueCommentInput{Repo: "acme/looper", CommentID: 91, Body: "Looper finished"}); err != nil {
		t.Fatalf("UpdateIssueComment() error = %v", err)
	}
	if err := gateway.AddIssueAssignees(context.Background(), IssueAssigneesInput{Repo: "acme/looper", IssueNumber: 8, Assignees: []string{"reviewer"}}); err != nil {
		t.Fatalf("AddIssueAssignees() error = %v", err)
	}
	snapshot, err := gateway.CapturePullRequestSnapshot(context.Background(), CapturePullRequestSnapshotInput{ProjectID: "project_1", Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("CapturePullRequestSnapshot() error = %v", err)
	}
	if err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "app.go: Looks good"}); err != nil {
		t.Fatalf("SubmitReview(comment only) error = %v", err)
	}
	if err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please handle the null case.", Path: "src/a.ts", Line: 12, Side: "RIGHT"}}}); err != nil {
		t.Fatalf("SubmitReview(inline) error = %v", err)
	}
	if err := gateway.AddPullRequestComment(context.Background(), PullRequestCommentInput{Repo: "acme/looper", PRNumber: 42, Body: "High-level follow-up"}); err != nil {
		t.Fatalf("AddPullRequestComment() error = %v", err)
	}
	if err := gateway.AddPullRequestReaction(context.Background(), PullRequestReactionInput{Repo: "acme/looper", PRNumber: 42, Content: "eyes"}); err != nil {
		t.Fatalf("AddPullRequestReaction() error = %v", err)
	}
	if err := gateway.RemovePullRequestReaction(context.Background(), PullRequestReactionInput{Repo: "acme/looper", PRNumber: 42, Content: "eyes"}); err != nil {
		t.Fatalf("RemovePullRequestReaction() error = %v", err)
	}
	if err := gateway.ResolveReviewThread(context.Background(), ResolveReviewThreadInput{Repo: "acme/looper", ThreadID: "thread-1"}); err != nil {
		t.Fatalf("ResolveReviewThread() error = %v", err)
	}
	if err := gateway.AddPullRequestLabels(context.Background(), PullRequestLabelsInput{Repo: "acme/looper", PRNumber: 42, Labels: []string{"phase-1", "ready"}}); err != nil {
		t.Fatalf("AddPullRequestLabels() error = %v", err)
	}
	if err := gateway.RemovePullRequestLabels(context.Background(), PullRequestLabelsInput{Repo: "acme/looper", PRNumber: 42, Labels: []string{"needs-work"}}); err != nil {
		t.Fatalf("RemovePullRequestLabels() error = %v", err)
	}
	if err := gateway.AddPullRequestReviewers(context.Background(), PullRequestReviewersInput{Repo: "acme/looper", PRNumber: 42, Reviewers: []string{"reviewer"}}); err != nil {
		t.Fatalf("AddPullRequestReviewers() error = %v", err)
	}
	created, err := gateway.CreatePullRequest(context.Background(), CreatePullRequestInput{Repo: "acme/looper", HeadBranch: "feature", BaseBranch: "main", Title: "Add support", Body: "Body"})
	if err != nil {
		t.Fatalf("CreatePullRequest() error = %v", err)
	}
	if err := gateway.UpdatePullRequestTitle(context.Background(), UpdatePullRequestTitleInput{Repo: "acme/looper", PRNumber: 42, Title: "Implement support"}); err != nil {
		t.Fatalf("UpdatePullRequestTitle() error = %v", err)
	}
	if err := gateway.UpdatePullRequestBody(context.Background(), UpdatePullRequestBodyInput{Repo: "acme/looper", PRNumber: 42, Body: "Updated body"}); err != nil {
		t.Fatalf("UpdatePullRequestBody() error = %v", err)
	}
	detail, err := gateway.ViewPullRequestForReviewer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("ViewPullRequest() error = %v", err)
	}
	login, err := gateway.GetCurrentUserLogin(context.Background(), "")
	if err != nil {
		t.Fatalf("GetCurrentUserLogin() error = %v", err)
	}

	if got := prs[0].Number; got != 42 {
		t.Fatalf("prs[0].Number = %d, want 42", got)
	}
	if got := prs[0].ReviewRequests; len(got) != 1 || got[0] != "OctoCat" {
		t.Fatalf("prs[0].ReviewRequests = %#v, want [OctoCat]", got)
	}
	if prs[0].AuthorAssociation != "" {
		t.Fatalf("prs[0].AuthorAssociation = %q, want empty unsupported field", prs[0].AuthorAssociation)
	}
	if prs[0].UpdatedAt != "2026-05-01T12:00:00Z" {
		t.Fatalf("prs[0].UpdatedAt = %q, want parsed updated timestamp", prs[0].UpdatedAt)
	}
	if prs[0].BaseSHA != "def456" || !prs[0].HasConflicts {
		t.Fatalf("prs[0] = %#v, want base sha and conflict state", prs[0])
	}
	if got := issues[0].Assignees; len(got) != 1 || got[0] != "reviewer" {
		t.Fatalf("issues[0].Assignees = %#v, want [reviewer]", got)
	}
	if got := issues[0].Labels; len(got) != 2 || got[0] != "phase-1" || got[1] != "gateway" {
		t.Fatalf("issues[0].Labels = %#v, want [phase-1 gateway]", got)
	}
	if issues[0].AuthorAssociation != "" {
		t.Fatalf("issues[0].AuthorAssociation = %q, want empty unsupported field", issues[0].AuthorAssociation)
	}
	if issues[0].UpdatedAt != "2026-05-02T12:00:00Z" {
		t.Fatalf("issues[0].UpdatedAt = %q, want parsed updated timestamp", issues[0].UpdatedAt)
	}
	if issueDetail.Number != 8 {
		t.Fatalf("issueDetail.Number = %d, want 8", issueDetail.Number)
	}
	if issueDetail.State != "open" || issueDetail.IsPullRequest {
		t.Fatalf("issueDetail = %#v, want open issue not pull request", issueDetail)
	}
	if issueDetail.StateReason != "completed" {
		t.Fatalf("issueDetail.StateReason = %q, want completed", issueDetail.StateReason)
	}
	if issueDetail.AuthorAssociation != "COLLABORATOR" {
		t.Fatalf("issueDetail.AuthorAssociation = %q, want COLLABORATOR", issueDetail.AuthorAssociation)
	}
	if issueDetail.UpdatedAt != "2026-05-03T12:00:00Z" {
		t.Fatalf("issueDetail.UpdatedAt = %q, want parsed updated timestamp", issueDetail.UpdatedAt)
	}
	if issueDetail.CommentCount != 1 || len(issueDetail.Comments) != 1 || issueDetail.Comments[0].Body != "First human follow-up" {
		t.Fatalf("issueDetail comments = %#v / %d, want one parsed issue comment", issueDetail.Comments, issueDetail.CommentCount)
	}
	if comment.ID != 91 || comment.URL != "https://example.test/issues/8#issuecomment-91" {
		t.Fatalf("comment = %#v, want parsed issue comment metadata", comment)
	}
	if len(blockedBy) != 1 || blockedBy[0].Number != 12 || blockedBy[0].Repository.FullName != "acme/looper" {
		t.Fatalf("blockedBy = %#v, want parsed blocked-by issue", blockedBy)
	}
	if len(blocking) != 1 || blocking[0].Number != 13 || blocking[0].StateReason != "completed" {
		t.Fatalf("blocking = %#v, want parsed blocking issue", blocking)
	}
	if len(subIssues) != 1 || subIssues[0].Number != 14 {
		t.Fatalf("subIssues = %#v, want parsed sub-issue", subIssues)
	}
	if snapshot.HeadSHA != "abc123" {
		t.Fatalf("snapshot.HeadSHA = %q, want abc123", snapshot.HeadSHA)
	}
	if snapshot.ReviewState == nil || *snapshot.ReviewState != "CHANGES_REQUESTED" {
		t.Fatalf("snapshot.ReviewState = %v, want CHANGES_REQUESTED", snapshot.ReviewState)
	}
	if got := detail.ReviewRequests; len(got) != 1 || got[0] != "reviewer" {
		t.Fatalf("detail.ReviewRequests = %#v, want [reviewer]", got)
	}
	if detail.AuthorAssociation != "" {
		t.Fatalf("detail.AuthorAssociation = %q, want empty unsupported field", detail.AuthorAssociation)
	}
	if detail.UpdatedAt != "2026-05-04T12:00:00Z" {
		t.Fatalf("detail.UpdatedAt = %q, want parsed updated timestamp", detail.UpdatedAt)
	}
	if detail.CreatedAt != "2026-05-03T12:00:00Z" || detail.ClosedAt != "2026-05-05T12:00:00Z" {
		t.Fatalf("detail timestamps = (%q, %q), want parsed created/closed timestamps", detail.CreatedAt, detail.ClosedAt)
	}
	if !detail.HasConflicts {
		t.Fatal("detail.HasConflicts = false, want true")
	}
	if len(detail.Comments) != 1 || detail.Comments[0]["id"] != "comment-1" || detail.Comments[0]["threadId"] != "thread-1" || detail.Comments[0]["state"] != "UNRESOLVED" || detail.Comments[0]["body"] != "Fix this" {
		t.Fatalf("detail.Comments = %#v, want normalized review thread", detail.Comments)
	}
	if len(detail.IssueComments) != 1 || !strings.Contains(detail.IssueComments[0].Body, "looper:fixer-round") {
		t.Fatalf("detail.IssueComments = %#v, want projected Looper automation comments", detail.IssueComments)
	}
	if login != "reviewer" {
		t.Fatalf("login = %q, want reviewer", login)
	}
	if created.URL != "https://example.test/pull/88" || created.Number != 88 {
		t.Fatalf("created = %#v, want parsed PR URL/number", created)
	}

	log := strings.Join(runner.calls, "\n")
	for _, needle := range []string{
		"pr review 42 --repo acme/looper --comment --body app.go: Looks good",
		"api repos/acme/looper/pulls/42/reviews --method POST --input - --include",
		"pr comment 42 --repo acme/looper --body High-level follow-up",
		"api repos/acme/looper/issues/42/reactions --method POST -H Accept: application/vnd.github+json -f content=eyes",
		"api --paginate --slurp repos/acme/looper/issues/42/reactions -H Accept: application/vnd.github+json",
		"api repos/acme/looper/issues/42/reactions/7 --method DELETE -H Accept: application/vnd.github+json",
		"pr list --repo acme/looper --state open --limit 30 --label phase-1",
		"issue list --repo acme/looper --state open --limit 30 --assignee reviewer --label phase-1",
		"api repos/acme/looper/issues/8",
		"api --paginate --slurp repos/acme/looper/issues/8/dependencies/blocked_by -H Accept: application/vnd.github+json",
		"api --paginate --slurp repos/acme/looper/issues/8/dependencies/blocking -H Accept: application/vnd.github+json",
		"api --paginate --slurp repos/acme/looper/issues/8/sub_issues -H Accept: application/vnd.github+json",
		"api --paginate --slurp repos/acme/looper/issues/8/comments",
		"api repos/acme/looper/issues/8/comments --method POST -f body=Looper started",
		"api repos/acme/looper/issues/comments/91 --method PATCH -f body=Looper finished",
		"api repos/acme/looper/issues/8/assignees --method POST -f assignees[]=reviewer",
		"label create phase-1 --repo acme/looper --color 5319e7 --description Managed by looper --force",
		"label create ready --repo acme/looper --color 5319e7 --description Managed by looper --force",
		"api repos/acme/looper/issues/42/labels --method POST -f labels[]=phase-1 -f labels[]=ready",
		"api repos/acme/looper/issues/42/labels/needs-work --method DELETE",
		"api repos/acme/looper/pulls/42/requested_reviewers --method POST -f reviewers[]=reviewer",
		"threadId=thread-1",
	} {
		if !strings.Contains(log, needle) {
			t.Fatalf("gh log missing %q\n%s", needle, log)
		}
	}
	for _, needle := range []string{"\"event\":\"COMMENT\"", "\"body\":\"Needs work\"", "\"commit_id\":\"abc123\"", "\"path\":\"src/a.ts\"", "\"line\":12", "\"side\":\"RIGHT\""} {
		if !strings.Contains(runner.stdin, needle) {
			t.Fatalf("review stdin missing %q\n%s", needle, runner.stdin)
		}
	}
}

func TestGatewayListOpenPullRequestsFallsBackWhenReviewRequestReviewerIsInaccessible(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if strings.HasPrefix(args, "pr list") && strings.Contains(args, "reviewRequests") {
			result := shell.Result{ExitCode: 1, Stderr: "GraphQL: Resource not accessible by personal access token (repository.pullRequests.nodes.3.reviewRequests.nodes.0.requestedReviewer)"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		}
		if strings.HasPrefix(args, "pr list") {
			if strings.Contains(args, "reviewRequests") {
				t.Fatalf("fallback gh args = %q, want reviewRequests omitted", args)
			}
			return shell.Result{Stdout: `[{"number":42,"title":"Review me","url":"https://example.test/pull/42","state":"OPEN","updatedAt":"2026-05-01T12:00:00Z","isDraft":false,"reviewDecision":"REVIEW_REQUIRED","labels":[{"name":"ready"}],"headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"CLEAN","author":{"login":"octocat"},"reviews":[{"state":"COMMENTED"}]}]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", args)
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	prs, err := gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper"})
	if err != nil {
		t.Fatalf("ListOpenPullRequests() error = %v", err)
	}
	if len(prs) != 1 || prs[0].Number != 42 || prs[0].Title != "Review me" {
		t.Fatalf("ListOpenPullRequests() = %#v, want fallback PR metadata", prs)
	}
	if prs[0].ReviewRequests != nil || prs[0].ReviewRequestUsers != nil {
		t.Fatalf("fallback review requests = %#v/%#v, want unknown metadata", prs[0].ReviewRequests, prs[0].ReviewRequestUsers)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("gh calls = %#v, want primary and fallback list calls", runner.calls)
	}
}

func TestGatewayViewPullRequestFallsBackWhenReviewRequestReviewerIsInaccessible(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if strings.HasPrefix(args, "pr view") && strings.Contains(args, "reviewRequests") {
			result := shell.Result{ExitCode: 1, Stderr: "GraphQL: Resource not accessible by personal access token (repository.pullRequest.reviewRequests.nodes.0.requestedReviewer)"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		}
		if strings.HasPrefix(args, "pr view") {
			if strings.Contains(args, "reviewRequests") {
				t.Fatalf("fallback gh args = %q, want reviewRequests omitted", args)
			}
			return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","url":"https://example.test/pull/42","state":"OPEN","createdAt":"2026-05-03T12:00:00Z","updatedAt":"2026-05-04T12:00:00Z","closedAt":"","isDraft":false,"reviewDecision":"REVIEW_REQUIRED","labels":[{"name":"ready"}],"headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"CLEAN","author":{"login":"octocat"},"comments":[{"id":"issue-comment-1","body":"conversation notice"}],"reviews":[{"state":"COMMENTED"}],"statusCheckRollup":[{"conclusion":"SUCCESS"}]}`}, nil
		}
		if strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq ") {
			return shell.Result{}, nil
		}
		if strings.Contains(args, "reviewThreads") {
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`}, nil
		}
		if strings.HasPrefix(args, "api user") {
			return shell.Result{Stdout: "reviewer\n"}, nil
		}
		t.Fatalf("unexpected gh args: %q", args)
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	detail, err := gateway.ViewPullRequestForReviewer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("ViewPullRequest() error = %v", err)
	}
	if detail.Number != 42 || detail.Title != "Review me" || detail.Author != "octocat" {
		t.Fatalf("ViewPullRequest() = %#v, want fallback PR metadata", detail)
	}
	if detail.ReviewRequests != nil || detail.ReviewRequestUsers != nil {
		t.Fatalf("fallback review requests = %#v/%#v, want unknown metadata", detail.ReviewRequests, detail.ReviewRequestUsers)
	}
	if len(runner.calls) != 5 {
		t.Fatalf("gh calls = %#v, want primary view, fallback view, login lookup, review thread fetch, and issue comments fetch", runner.calls)
	}
}

func TestGatewayPullRequestProfilesAvoidUnboundedHistoryFields(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.HasPrefix(args, "pr view 42 --repo acme/looper --json "):
			fields := strings.TrimPrefix(args, "pr view 42 --repo acme/looper --json ")
			if strings.Contains(fields, "comments") || strings.Contains(fields, "reviews") || strings.Contains(fields, "statusCheckRollup") {
				t.Fatalf("metadata profile fields = %q, want no comments, reviews, or checks", fields)
			}
			return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","url":"https://example.test/pull/42","state":"OPEN","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"CLEAN","author":{"login":"octocat"},"reviewRequests":[]}`}, nil
		case strings.HasPrefix(args, "pr view 43 --repo acme/looper --json "):
			fields := strings.TrimPrefix(args, "pr view 43 --repo acme/looper --json ")
			if strings.Contains(fields, "comments") || strings.Contains(fields, "reviews") {
				t.Fatalf("fixer profile fields = %q, want no comments or reviews", fields)
			}
			if !strings.Contains(fields, "statusCheckRollup") || !strings.Contains(fields, "reviewRequests") {
				t.Fatalf("fixer profile fields = %q, want checks and review requests", fields)
			}
			return shell.Result{Stdout: `{"number":43,"title":"Fix me","body":"Body","url":"https://example.test/pull/43","state":"OPEN","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"CLEAN","author":{"login":"octocat"},"reviewRequests":[{"requestedReviewer":{"login":"reviewer"}}],"statusCheckRollup":[]}`}, nil
		case strings.HasPrefix(args, "pr view 44 --repo acme/looper --json "):
			fields := strings.TrimPrefix(args, "pr view 44 --repo acme/looper --json ")
			if strings.Contains(fields, "comments") {
				t.Fatalf("reviewer profile fields = %q, want no comments", fields)
			}
			if !strings.Contains(fields, "reviews") || !strings.Contains(fields, "statusCheckRollup") || !strings.Contains(fields, "reviewRequests") {
				t.Fatalf("reviewer profile fields = %q, want reviews, checks, and review requests", fields)
			}
			return shell.Result{Stdout: `{"number":44,"title":"Review me","body":"Body","url":"https://example.test/pull/44","state":"OPEN","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"CLEAN","author":{"login":"octocat"},"reviewRequests":[{"requestedReviewer":{"login":"reviewer"}}],"reviews":[{"state":"COMMENTED"}],"statusCheckRollup":[]}`}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/43/comments --jq "):
			return shell.Result{}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/44/comments --jq "):
			return shell.Result{}, nil
		case strings.Contains(args, "reviewThreads"):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		case strings.HasPrefix(args, "api user"):
			return shell.Result{Stdout: "reviewer\n"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if _, err := gateway.ViewPullRequest(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ViewPullRequest() error = %v", err)
	}
	if _, err := gateway.ViewPullRequestForFixer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 43}); err != nil {
		t.Fatalf("ViewPullRequestForFixer() error = %v", err)
	}
	if _, err := gateway.ViewPullRequestForReviewer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 44}); err != nil {
		t.Fatalf("ViewPullRequestForReviewer() error = %v", err)
	}
}

func TestGatewayFixerDiscoveryProjectsPaginatedCommentsAboveShellCap(t *testing.T) {
	t.Parallel()

	rawHistory := strings.Repeat(`{"id":1,"body":"`+strings.Repeat("x", 1024)+`"}`, 300)
	if len(rawHistory) <= 256*1024 {
		t.Fatalf("fixture bytes = %d, want more than the generic shell cap", len(rawHistory))
	}
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.HasPrefix(args, "pr view 42 --repo acme/looper --json "):
			return shell.Result{Stdout: `{"number":42,"state":"OPEN","headRefOid":"head-42"}`}, nil
		case strings.Contains(args, "reviewThreads"):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		case strings.HasPrefix(args, "api user"):
			return shell.Result{Stdout: "looper-bot\n"}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq "):
			if strings.Contains(args, "--slurp") {
				t.Fatalf("comment command = %q, want page-wise projection without --slurp", args)
			}
			for _, required := range []string{"looper:forgejo-reviewer-summary", "looper:fixer-round", "looper:conflict-notice", "looper:reviewer:automerge-refused", "looper:forgejo-fixer-summary", "{id,body,html_url,updated_at,user:{login:.user.login}}"} {
				if !strings.Contains(args, required) {
					t.Fatalf("comment command = %q, want projection %q", args, required)
				}
			}
			if strings.Contains(args, `contains("looper:")`) || strings.Contains(args, "looper:stamp") {
				t.Fatalf("comment command = %q, want only consumed protocol markers", args)
			}
			if options.MaxCapturedBytes != 0 {
				t.Fatalf("MaxCapturedBytes = %d, want unchanged generic default", options.MaxCapturedBytes)
			}
			return shell.Result{Stdout: "{\"id\":101,\"body\":\"<!-- looper:forgejo-reviewer-summary payload -->\",\"user\":{\"login\":\"reviewer\"}}\n" +
				"{\"id\":202,\"body\":\"<!-- looper:fixer-round head=head-42 -->\",\"html_url\":\"https://example.test/pull/42#issuecomment-202\",\"user\":{\"login\":\"looper\"}}\n" +
				"{\"id\":303,\"body\":\"<!-- looper:conflict-notice id=notice-1 -->\",\"user\":{\"login\":\"looper\"}}\n" +
				"{\"id\":404,\"body\":\"<!-- looper:reviewer:automerge-refused -->\",\"user\":{\"login\":\"looper\"}}\n" +
				"{\"id\":505,\"body\":\"<!-- looper:forgejo-fixer-summary payload -->\",\"user\":{\"login\":\"looper\"}}\n"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", GHRun: runner.run})
	detail, err := gateway.ViewPullRequestForFixer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("ViewPullRequestForFixer() error = %v", err)
	}
	if len(detail.IssueComments) != 5 || detail.IssueComments[4].ID != 505 {
		t.Fatalf("IssueComments = %#v, want all projected Looper marker comments", detail.IssueComments)
	}
}

func TestGatewayReportsTruncatedOutputBeforeJSONParsing(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(shell.Options) (shell.Result, error) {
		return shell.Result{Stdout: `[[{"id":1}`, StdoutTruncated: true}, nil
	}
	gateway := New(Options{GHPath: "gh", GHRun: runner.run})
	_, err := gateway.ListIssueComments(context.Background(), ViewIssueInput{Repo: "acme/looper", IssueNumber: 42})
	if err == nil || !strings.Contains(err.Error(), "GitHub command output truncated: stdout after") {
		t.Fatalf("ListIssueComments() error = %v, want explicit truncation error", err)
	}
	if strings.Contains(err.Error(), "Invalid gh JSON payload") {
		t.Fatalf("ListIssueComments() error = %v, must report truncation before parsing", err)
	}
}

func TestGatewayListOpenPullRequestsDoesNotFallbackForUnrelatedAccessError(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if strings.HasPrefix(args, "pr list") {
			result := shell.Result{ExitCode: 1, Stderr: "GraphQL: Resource not accessible by personal access token (repository.pullRequests.nodes.0.author)"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		}
		t.Fatalf("unexpected gh args: %q", args)
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if _, err := gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper"}); err == nil {
		t.Fatal("ListOpenPullRequests() error = nil, want unrelated access error")
	}
	if len(runner.calls) != 1 {
		t.Fatalf("gh calls = %#v, want no fallback for unrelated access error", runner.calls)
	}
}

func TestGetPullRequestHeadSHA(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "pr view 42 --repo acme/looper --json headRefOid" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: `{"headRefOid":"abc123"}`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	headSHA, err := gateway.GetPullRequestHeadSHA(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("GetPullRequestHeadSHA() error = %v", err)
	}
	if headSHA != "abc123" {
		t.Fatalf("GetPullRequestHeadSHA() = %q, want abc123", headSHA)
	}
}

func TestGetRepositorySettings(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: `{"allow_squash_merge":true,"allow_merge_commit":false,"allow_rebase_merge":true,"allow_auto_merge":true}`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	settings, err := gateway.GetRepositorySettings(context.Background(), RepositorySettingsInput{Repo: "acme/looper"})
	if err != nil {
		t.Fatalf("GetRepositorySettings() error = %v", err)
	}
	if !settings.AllowSquashMerge || settings.AllowMergeCommit || !settings.AllowRebaseMerge || !settings.AllowAutoMerge {
		t.Fatalf("GetRepositorySettings() = %#v, want decoded repo settings", settings)
	}
}

func TestGetBranchProtection(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/branches/main/protection" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: `{"required_status_checks":{"checks":[{"context":"ci"}]}}`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	protection, err := gateway.GetBranchProtection(context.Background(), BranchProtectionInput{Repo: "acme/looper", Branch: "main"})
	if err != nil {
		t.Fatalf("GetBranchProtection() error = %v", err)
	}
	if !protection.Enabled || !protection.HasRequiredChecks {
		t.Fatalf("GetBranchProtection() = %#v, want enabled protection with required checks", protection)
	}
}

func TestGetBranchProtectionReturnsEmptyOnMissingProtection(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		return shell.Result{Stderr: "HTTP 404: Not Found"}, &shell.CommandExecutionError{Result: shell.Result{Stderr: "HTTP 404: Not Found"}}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	protection, err := gateway.GetBranchProtection(context.Background(), BranchProtectionInput{Repo: "acme/looper", Branch: "main"})
	if err != nil {
		t.Fatalf("GetBranchProtection() error = %v", err)
	}
	if protection.Enabled || protection.HasRequiredChecks {
		t.Fatalf("GetBranchProtection() = %#v, want no protection", protection)
	}
}

func TestGetBranchProtectionReturnsEmptyOnMissingProtectionFromStdout(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		result := shell.Result{Stdout: `{"message":"Branch not protected","documentation_url":"https://docs.github.com/rest/branches/branch-protection#get-branch-protection","status":"404"}`}
		return result, &shell.CommandExecutionError{Message: "Command exited with code 1: stdout: HTTP 404: Not Found", Result: result}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	protection, err := gateway.GetBranchProtection(context.Background(), BranchProtectionInput{Repo: "acme/looper", Branch: "main"})
	if err != nil {
		t.Fatalf("GetBranchProtection() error = %v", err)
	}
	if protection.Enabled || protection.HasRequiredChecks {
		t.Fatalf("GetBranchProtection() = %#v, want no protection", protection)
	}
}

func TestListPullRequestCheckRunsIncludesStatusContexts(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	call := 0
	runner.respond = func(options shell.Options) (shell.Result, error) {
		call++
		args := strings.Join(options.Args, " ")
		switch call {
		case 1:
			if args != "api repos/acme/looper/commits/abc123/check-runs -H Accept: application/vnd.github+json" {
				t.Fatalf("unexpected gh args: %q", args)
			}
			return shell.Result{Stdout: `{"total_count":1,"check_runs":[{"name":"unit","status":"completed","conclusion":"success"}]}`}, nil
		case 2:
			if args != "api repos/acme/looper/commits/abc123/status -H Accept: application/vnd.github+json" {
				t.Fatalf("unexpected gh args: %q", args)
			}
			return shell.Result{Stdout: `{"statuses":[{"context":"legacy-ci","state":"success"},{"context":"legacy-ci","state":"failure"},{"context":"lint","state":"pending"}]}`}, nil
		default:
			t.Fatalf("unexpected extra gh call: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	runs, err := gateway.ListPullRequestCheckRuns(context.Background(), PullRequestCheckRunsInput{Repo: "acme/looper", Ref: "abc123"})
	if err != nil {
		t.Fatalf("ListPullRequestCheckRuns() error = %v", err)
	}
	if len(runs.CheckRuns) != 1 || runs.CheckRuns[0].Name != "unit" {
		t.Fatalf("CheckRuns = %#v, want decoded check run", runs.CheckRuns)
	}
	if len(runs.Statuses) != 2 || runs.Statuses[0].Context != "legacy-ci" || runs.Statuses[1].Context != "lint" {
		t.Fatalf("Statuses = %#v, want deduped status contexts in API order", runs.Statuses)
	}
}

func TestGetPullRequestHeadAndAuthorUsesNarrowPRView(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "pr view 42 --repo acme/looper --json headRefOid,author" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: `{"headRefOid":"abc123","author":{"login":"octocat"}}`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	metadata, err := gateway.GetPullRequestHeadAndAuthor(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("GetPullRequestHeadAndAuthor() error = %v", err)
	}
	if metadata.HeadSHA != "abc123" || metadata.Author != "octocat" {
		t.Fatalf("GetPullRequestHeadAndAuthor() = %+v, want head abc123 author octocat", metadata)
	}
}

func TestExtractDependencyIssueFallsBackToRepositoryURL(t *testing.T) {
	t.Parallel()
	issue := extractDependencyIssue(map[string]any{
		"id":             int64(12),
		"number":         int64(34),
		"title":          "blocked by",
		"repository_url": "https://api.github.com/repos/other/repo",
	}, "acme/looper")
	if issue.Repository.Name != "repo" || issue.Repository.FullName != "other/repo" || issue.Repository.URL != "https://api.github.com/repos/other/repo" {
		t.Fatalf("issue.Repository = %#v, want repository identity parsed from repository_url", issue.Repository)
	}
}

func TestExtractDependencyIssueFallsBackToGHESRepositoryURL(t *testing.T) {
	t.Parallel()
	issue := extractDependencyIssue(map[string]any{
		"id":             int64(12),
		"number":         int64(34),
		"title":          "blocked by",
		"repository_url": "https://github.example.com/api/v3/repos/other/repo",
	}, "github.example.com/acme/looper")
	if issue.Repository.Name != "repo" || issue.Repository.FullName != "github.example.com/other/repo" || issue.Repository.URL != "https://github.example.com/api/v3/repos/other/repo" {
		t.Fatalf("issue.Repository = %#v, want repository identity parsed from GHES repository_url", issue.Repository)
	}
}

func TestExtractDependencyIssueFallsBackToRequestedRepo(t *testing.T) {
	t.Parallel()
	issue := extractDependencyIssue(map[string]any{
		"id":     int64(12),
		"number": int64(34),
		"title":  "blocked by",
	}, "github.example.com/acme/looper")
	if issue.Repository.Name != "looper" || issue.Repository.FullName != "github.example.com/acme/looper" {
		t.Fatalf("issue.Repository = %#v, want repository identity parsed from requested repo", issue.Repository)
	}
}

func TestIsTransientErrorTreatsShellCommandNetworkFailuresAsRetryable(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "gateway-wrapped tls handshake timeout", err: &TransientError{Err: &shell.CommandExecutionError{Message: "Command exited with code 1", Result: shell.Result{Stderr: "net/http: TLS handshake timeout"}}}},
		{name: "unexpected eof", err: &shell.CommandExecutionError{Message: "Command exited with code 1", Result: shell.Result{Stderr: "Post https://api.github.com/graphql: unexpected EOF"}}},
		{name: "graphql transient", err: &shell.CommandExecutionError{Message: "Command exited with code 1", Result: shell.Result{Stdout: `{"errors":[{"message":"GraphQL: Something went wrong while executing your query."}]}`}}},
		{name: "bare http 504", err: fmt.Errorf("HTTP 504")},
		{name: "generic rate limit", err: fmt.Errorf("rate limit exceeded")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !IsTransientError(tc.err) {
				t.Fatalf("IsTransientError(%v) = false, want true", tc.err)
			}
		})
	}
}

func TestIsTransientErrorIgnoresNonGitHubShellFailures(t *testing.T) {
	t.Parallel()

	err := &shell.CommandExecutionError{Message: "Command exited with code 1", Result: shell.Result{Stderr: "unexpected EOF while reading local file"}}
	if IsTransientError(err) {
		t.Fatal("IsTransientError(non-GitHub shell EOF) = true, want false")
	}
}

func TestIsPullRequestNotFoundErrorDetectsGraphQLResolveFailure(t *testing.T) {
	t.Parallel()

	err := &shell.CommandExecutionError{Message: "Command exited with code 1", Result: shell.Result{Stderr: "GraphQL: Could not resolve to a PullRequest with the number of 345. (repository.pullRequest)"}}
	if !IsPullRequestNotFoundError(err) {
		t.Fatal("IsPullRequestNotFoundError(GraphQL resolve failure) = false, want true")
	}
}

func TestSubmitReviewRejectsQualityFlagsBeforePublishing(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "This needs work."})
	if err == nil || !strings.Contains(err.Error(), "review quality gate failed") || !strings.Contains(err.Error(), "top-level-location-missing") {
		t.Fatalf("SubmitReview() error = %v, want quality gate failure", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("SubmitReview() made gh calls after quality failure: %#v", runner.calls)
	}
}

func TestSubmitReviewRejectsEnvironmentDumpBeforePublishing(t *testing.T) {
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", GHRun: runner.run})
	body := "Database transaction feedback.\nHOME=/Users/reviewer\nPATH=/usr/bin\nSHELL=/bin/zsh\nLANG=en_US.UTF-8\nTERM=xterm-256color"

	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: body, CommitID: "abc123"})
	if err == nil || !strings.Contains(err.Error(), "environment-dump-shaped block") {
		t.Fatalf("SubmitReview() error = %v, want environment dump rejection", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("SubmitReview() made gh calls after content safety failure: %#v", runner.calls)
	}
}

func TestSubmitReviewRejectsCredentialAssignmentInInlineCommentBeforePublishing(t *testing.T) {
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", GHRun: runner.run})

	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{
		Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Please address the inline finding.", CommitID: "abc123",
		Comments: []ReviewComment{{Body: "The command printed this:\nOPENAI_API_KEY=sk-sensitive", Path: "app.go", Line: 1, Side: "RIGHT"}},
	})
	if err == nil || !strings.Contains(err.Error(), "credential-shaped environment assignment") {
		t.Fatalf("SubmitReview() error = %v, want credential assignment rejection", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("SubmitReview() made gh calls after content safety failure: %#v", runner.calls)
	}
}

func TestSubmitReviewRejectsCredentialInCommentPathAfterNormalization(t *testing.T) {
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	var events []reviewSubmitDiagnosticEvent
	gateway := New(Options{
		GHPath: "gh", GHRun: runner.run,
		ReviewSubmitDiagnostic: func(event string, fields map[string]any) {
			events = append(events, reviewSubmitDiagnosticEvent{Name: event, Fields: fields})
		},
	})
	anchors := diffanchor.Index{Ranges: []diffanchor.Range{{Path: "app.go", Side: "RIGHT", Start: 1, End: 1}}}
	secretPath := "SERVICE_TOKEN=secret-value"

	// Secret lives only in Path; body is safe. Without post-normalize / path
	// guarding, FallbackBody would publish "Location: SERVICE_TOKEN=secret-value ...".
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{
		Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Please address the findings.", CommitID: "abc123",
		Comments: []ReviewComment{{Body: "Null check is missing here.", Path: secretPath, Line: 99, Side: "RIGHT"}},
		Anchors:  &anchors,
	})
	if err == nil || !strings.Contains(err.Error(), "credential-shaped environment assignment") {
		t.Fatalf("SubmitReview() error = %v, want credential assignment rejection for path", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("SubmitReview() made gh calls after content safety failure: %#v", runner.calls)
	}
	if len(events) != 1 || events[0].Name != "github_review_submit_validation_failed" {
		t.Fatalf("diagnostic events = %#v, want one validation failure", events)
	}
	// Diagnostics must not echo the rejected path (no-echo contract).
	if encoded := fmt.Sprintf("%#v", events[0].Fields); strings.Contains(encoded, secretPath) {
		t.Fatalf("diagnostic fields echoed rejected path: %s", encoded)
	}
	request, _ := events[0].Fields["request"].(map[string]any)
	payload, _ := request["payload"].(map[string]any)
	comments, _ := payload["comments"].([]map[string]any)
	if len(comments) != 1 {
		t.Fatalf("diagnostic comments = %#v, want one sanitized comment", comments)
	}
	if _, hasPath := comments[0]["path"]; hasPath {
		t.Fatalf("diagnostic comment still has raw path: %#v", comments[0])
	}
	if comments[0]["path_present"] != true {
		t.Fatalf("diagnostic comment = %#v, want path_present=true", comments[0])
	}
}

func TestOutboundPublicationMethodsRejectUnsafeContentBeforePublishing(t *testing.T) {
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", GHRun: runner.run})
	unsafe := "SERVICE_TOKEN=secret-value"
	tests := []struct {
		name string
		run  func() error
	}{
		{name: "create issue comment", run: func() error {
			_, err := gateway.CreateIssueComment(context.Background(), IssueCommentInput{Repo: "acme/looper", IssueNumber: 1, Body: unsafe})
			return err
		}},
		{name: "update issue comment", run: func() error {
			return gateway.UpdateIssueComment(context.Background(), UpdateIssueCommentInput{Repo: "acme/looper", CommentID: 1, Body: unsafe})
		}},
		{name: "review thread reply", run: func() error {
			return gateway.AddReviewThreadReply(context.Background(), AddReviewThreadReplyInput{ThreadID: "thread-1", Body: unsafe})
		}},
		{name: "pull request comment", run: func() error {
			return gateway.AddPullRequestComment(context.Background(), PullRequestCommentInput{Repo: "acme/looper", PRNumber: 1, Body: unsafe})
		}},
		{name: "create pull request", run: func() error {
			_, err := gateway.CreatePullRequest(context.Background(), CreatePullRequestInput{Repo: "acme/looper", HeadBranch: "feature", BaseBranch: "main", Title: "Feature", Body: unsafe})
			return err
		}},
		{name: "update pull request title", run: func() error {
			return gateway.UpdatePullRequestTitle(context.Background(), UpdatePullRequestTitleInput{Repo: "acme/looper", PRNumber: 1, Title: unsafe})
		}},
		{name: "update pull request body", run: func() error {
			return gateway.UpdatePullRequestBody(context.Background(), UpdatePullRequestBodyInput{Repo: "acme/looper", PRNumber: 1, Body: unsafe})
		}},
		{name: "dismiss review", run: func() error {
			return gateway.DismissReview(context.Background(), DismissReviewInput{Repo: "acme/looper", PRNumber: 1, ReviewID: 1, Message: unsafe})
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); err == nil || !strings.Contains(err.Error(), "outbound content safety gate") {
				t.Fatalf("publication error = %v, want content safety rejection", err)
			}
		})
	}
	if len(runner.calls) != 0 {
		t.Fatalf("publication methods made gh calls after content safety failures: %#v", runner.calls)
	}
}

func TestSubmitReviewAllowsCleanOutcomeWithoutLocation(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if args := strings.Join(options.Args, " "); args != "pr review 42 --repo acme/looper --comment --body LGTM\n<!-- looper:review id=reviewer:1 head=abc outcome=clean -->" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: "{}"}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	body := "LGTM\n<!-- looper:review id=reviewer:1 head=abc outcome=clean -->"
	if err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: body}); err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
}

func TestSubmitReviewUsesAPIForTopLevelReviewWithCommitID(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "app.go: Looks good", CommitID: "abc123"}); err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, `"commit_id":"abc123"`) || strings.Contains(runner.stdin, `"comments"`) {
		t.Fatalf("review stdin = %s, want commit_id without comments", runner.stdin)
	}
}

func TestSubmitReviewNormalizesAnchorsBeforePublishing(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1,2 +1,2 @@\n-old\n+new\n keep\n")
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Valid", Path: "app.go", Line: 1, Side: " right "}, {Body: "Invalid", Path: "missing.go", Line: 99, Side: "RIGHT"}}, Anchors: &anchors}); err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, `"path":"app.go"`) {
		t.Fatalf("review payload did not publish valid path:\n%s", runner.stdin)
	}
	if strings.Contains(runner.stdin, `"path":"missing.go"`) || !strings.Contains(runner.stdin, "Invalid") || !strings.Contains(runner.stdin, "Inline comment could not be anchored") {
		t.Fatalf("review payload did not downgrade invalid anchor into body:\n%s", runner.stdin)
	}
}

func TestSubmitReviewStripsDisclosureFromInlineCommentsWhenReviewDisclosureDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "<!-- looper:stamp v=1 -->\n<sub>Generated by Looper 0.0.0-dev · runner=reviewer · agent=opencode</sub>\nPlease fix `value`.", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Generated by Looper") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want inline disclosure stripped and markdown preserved", runner.stdin)
	}
}

func TestSubmitReviewDropsInlineCommentsEmptyAfterDisabledDisclosureStrip(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "<!-- looper:stamp v=1 -->", Path: "app.go", Line: 1, Side: "RIGHT"}, {Body: "Keep this", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, `"body":""`) || !strings.Contains(runner.stdin, "Keep this") {
		t.Fatalf("review payload = %s, want marker-only inline comment dropped", runner.stdin)
	}
}

func TestSubmitReviewPreservesInlineDisclosureWhenReviewDisclosureEnabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<!-- looper:stamp v=1 -->", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want inline disclosure marker preserved", runner.stdin)
	}
}

func TestSubmitReviewNormalizesVisibleInlineDisclosureWhenInlineVisibleDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	disclosureCfg.Channels.InlineCommentVisible = false
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<!-- looper:stamp v=1 -->\n<sub>Generated by Looper 0.0.0-dev · runner=reviewer · agent=opencode</sub>", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Generated by Looper") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want visible inline disclosure normalized to hidden marker", runner.stdin)
	}
}

func TestSubmitReviewNormalizesLinkedHTMLInlineDisclosureWhenInlineVisibleDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	disclosureCfg.Channels.InlineCommentVisible = false
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<!-- looper:stamp v=1 -->\n<sub>🔁 Powered by <a href=\"https://github.com/nexu-io/looper\">Looper</a> · runner=reviewer · An autonomous AI dev team for your GitHub repos.</sub>", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Powered by <a") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want linked HTML inline disclosure normalized to hidden marker", runner.stdin)
	}
}

func TestSubmitReviewNormalizesLegacyVisibleInlineDisclosureWhenInlineVisibleDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	disclosureCfg.Channels.InlineCommentVisible = false
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<!-- looper:stamp v=1 -->\n<sub>Generated by [Looper](https://github.com/nexu-io/looper) 0.0.0-dev · runner=reviewer · agent=opencode</sub>", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Generated by Looper") || strings.Contains(runner.stdin, "Generated by [Looper](https://github.com/nexu-io/looper)") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want legacy visible inline disclosure normalized to hidden marker", runner.stdin)
	}
}

func TestSubmitReviewNormalizesLegacyVisibleInlineDisclosureWithoutMarkerWhenInlineVisibleDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	disclosureCfg.Channels.InlineCommentVisible = false
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<sub>Generated by [Looper](https://github.com/nexu-io/looper) 0.0.0-dev · runner=reviewer · agent=opencode</sub>", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Generated by [Looper](https://github.com/nexu-io/looper)") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want legacy footer-only inline disclosure normalized to hidden marker", runner.stdin)
	}
}

func TestSubmitReviewNormalizesLegacyVisibleInlineDisclosureOldRepoURLWhenInlineVisibleDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	disclosureCfg.Channels.InlineCommentVisible = false
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<sub>Generated by [Looper](https://github.com/powerformer/looper) 0.0.0-dev · runner=reviewer · agent=opencode</sub>", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Generated by [Looper](https://github.com/powerformer/looper)") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want old-repo visible inline disclosure normalized to hidden marker", runner.stdin)
	}
}

func TestSubmitReviewNormalizesPoweredMarkdownInlineDisclosureWhenInlineVisibleDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	disclosureCfg.Channels.InlineCommentVisible = false
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<sub>Powered by [Looper](https://github.com/nexu-io/looper) · runner=reviewer · An autonomous AI dev team for your GitHub repos.</sub>", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Powered by [Looper](https://github.com/nexu-io/looper)") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want powered markdown inline disclosure normalized to hidden marker", runner.stdin)
	}
}

func TestSubmitReviewNormalizesPoweredMarkdownLegacyInlineDisclosureWhenInlineVisibleDisabled(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		runner.stdin = options.Stdin
		return shell.Result{Stdout: "{}"}, nil
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	disclosureCfg := config.DefaultDisclosureConfig()
	disclosureCfg.Channels.InlineCommentVisible = false
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "Needs work", CommitID: "abc123", Comments: []ReviewComment{{Body: "Please fix `value`.\n\n<sub>Powered by [Looper](https://github.com/powerformer/looper) · runner=reviewer · An autonomous AI dev team for your GitHub repos.</sub>", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors, Disclosure: disclosureCfg})
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if !strings.Contains(runner.stdin, "looper:stamp") || strings.Contains(runner.stdin, "Powered by [Looper](https://github.com/powerformer/looper)") || !strings.Contains(runner.stdin, "Please fix `value`.") {
		t.Fatalf("review payload = %s, want powered legacy markdown inline disclosure normalized to hidden marker", runner.stdin)
	}
}

func TestGatewayResolveReviewThreadReturnsNotFound(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if strings.Contains(args, "threadId=thread-missing") {
			return shell.Result{Stdout: `{"data":{"node":null}}`}, nil
		}
		return shell.Result{Stdout: "{}"}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.ResolveReviewThread(context.Background(), ResolveReviewThreadInput{Repo: "acme/looper", ThreadID: "thread-missing"})
	if _, ok := err.(*ReviewThreadNotFoundError); !ok {
		t.Fatalf("ResolveReviewThread() error = %v, want *ReviewThreadNotFoundError", err)
	}
}

func TestGatewayListReviewThreadsPaginatesThreadsAndComments(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.Contains(args, "reviewThreads(first: $limit, after: $after)") && strings.Contains(args, "-F after=thread-cursor-1"):
			if !strings.Contains(args, "limit=1") {
				t.Fatalf("second review thread page args = %q, want remaining limit=1", args)
			}
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread-101","isResolved":true,"path":"b.go","line":20,"comments":{"nodes":[{"id":"comment-101","body":"last","createdAt":"2024-01-03T00:00:00Z","updatedAt":"2024-01-03T00:00:00Z","path":"b.go","line":20,"url":"https://example.test/comment-101","author":{"login":"carol"},"originalCommit":{"oid":"orig-101"},"commit":{"oid":"head-101"}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		case strings.Contains(args, "reviewThreads(first: $limit, after: $after)") && !strings.Contains(args, "-F after="):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[` + reviewThreadNodesJSON(1, 100) + `],"pageInfo":{"hasNextPage":true,"endCursor":"thread-cursor-1"}}}}}}`}, nil
		case strings.Contains(args, "comments(first: 100, after: $after)") && strings.Contains(args, "threadId=thread-1") && strings.Contains(args, "-F after=comment-cursor-1"):
			return shell.Result{Stdout: `{"data":{"node":{"comments":{"nodes":[{"id":"comment-2","body":"second","createdAt":"2024-01-02T00:00:00Z","updatedAt":"2024-01-02T00:00:00Z","path":"a.go","line":11,"url":"https://example.test/comment-2","author":{"login":"bob"},"originalCommit":{"oid":"orig-2"},"commit":{"oid":"head-2"}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	threads, err := gateway.ListReviewThreads(context.Background(), ListReviewThreadsInput{Repo: "acme/looper", PRNumber: 42, Limit: 101})
	if err != nil {
		t.Fatalf("ListReviewThreads() error = %v", err)
	}
	if len(threads) != 101 {
		t.Fatalf("len(threads) = %d, want 101", len(threads))
	}
	if len(threads[0].Comments) != 2 {
		t.Fatalf("len(threads[0].Comments) = %d, want 2", len(threads[0].Comments))
	}
	if threads[0].Comments[1].ID != "comment-2" || threads[0].Comments[1].Author != "bob" || threads[0].Comments[1].OriginalCommitOID != "orig-2" || threads[0].Comments[1].CommitOID != "head-2" {
		t.Fatalf("threads[0].Comments[1] = %#v, want paginated comment metadata preserved", threads[0].Comments[1])
	}
	if threads[100].ID != "thread-101" || !threads[100].IsResolved {
		t.Fatalf("threads[100] = %#v, want second paginated thread", threads[100])
	}
	log := strings.Join(runner.calls, "\n")
	for _, needle := range []string{"limit=100", "after=thread-cursor-1", "threadId=thread-1", "after=comment-cursor-1"} {
		if !strings.Contains(log, needle) {
			t.Fatalf("gh log missing %q\n%s", needle, log)
		}
	}
}

func reviewThreadNodesJSON(start, count int) string {
	var b strings.Builder
	for i := start; i < start+count; i++ {
		if i > start {
			b.WriteString(",")
		}
		commentPageInfo := `"pageInfo":{"hasNextPage":false,"endCursor":""}`
		if i == 1 {
			commentPageInfo = `"pageInfo":{"hasNextPage":true,"endCursor":"comment-cursor-1"}`
		}
		b.WriteString(fmt.Sprintf(`{"id":"thread-%d","isResolved":false,"path":"a.go","line":%d,"comments":{"nodes":[{"id":"comment-%d","body":"first","createdAt":"2024-01-01T00:00:00Z","updatedAt":"2024-01-01T00:00:00Z","path":"a.go","line":%d,"url":"https://example.test/comment-%d","author":{"login":"alice"},"originalCommit":{"oid":"orig-%d"},"commit":{"oid":"head-%d"}}],%s}}`, i, i, i, i, i, i, i, commentPageInfo))
	}
	return b.String()
}

func TestGatewayViewPullRequestPaginatesReviewThreads(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.HasPrefix(args, "pr view 42 --repo acme/looper --json "):
			return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","url":"https://example.test/pull/42","state":"OPEN","isDraft":false,"reviewDecision":"COMMENTED","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"CLEAN","author":{"login":"octocat"},"reviewRequests":[],"comments":[],"reviews":[],"statusCheckRollup":[]}`}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq "):
			return shell.Result{}, nil
		case strings.HasPrefix(args, "api user"):
			return shell.Result{Stdout: "looper-bot\n"}, nil
		case strings.Contains(args, "reviewThreads(first: 100, after: $after)") && strings.Contains(args, "-F after=thread-cursor-1"):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread-2","isResolved":true,"comments":{"nodes":[{"id":"comment-2","body":"second page"}]}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		case strings.Contains(args, "reviewThreads(first: 100, after: $after)") && !strings.Contains(args, "-F after="):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread-1","isResolved":false,"comments":{"nodes":[{"id":"comment-1","body":"first page"}]}}],"pageInfo":{"hasNextPage":true,"endCursor":"thread-cursor-1"}}}}}}`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	detail, err := gateway.ViewPullRequestForReviewer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("ViewPullRequest() error = %v", err)
	}
	if len(detail.Comments) != 2 {
		t.Fatalf("len(detail.Comments) = %d, want 2", len(detail.Comments))
	}
	if detail.Comments[1]["threadId"] != "thread-2" || detail.Comments[1]["body"] != "second page" {
		t.Fatalf("detail.Comments[1] = %#v, want second paginated thread", detail.Comments[1])
	}
}

func TestGatewayHasReviewMarkerIgnoresIssueComments(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq " + findReviewMarkerReviewsJQ:
			return shell.Result{Stdout: `[{"body":"review without marker"}]`}, nil
		case "api --paginate --slurp repos/acme/looper/issues/42/comments":
			t.Fatalf("HasReviewMarker must not accept markers from issue comments")
		}
		t.Fatalf("unexpected gh args: %q", args)
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	found, err := gateway.HasReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc"})
	if err != nil {
		t.Fatalf("HasReviewMarker() error = %v", err)
	}
	if found {
		t.Fatal("HasReviewMarker() = true, want false without marker in PR reviews")
	}
}

func TestGatewayHasReviewMarkerRequiresAllowedReviewEvent(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[{"state":"APPROVED","body":"<!-- looper:review id=abc head=def outcome=clean -->"}]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	found, err := gateway.HasReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc", AllowedReviewEvents: []string{"COMMENT"}})
	if err != nil {
		t.Fatalf("HasReviewMarker() error = %v", err)
	}
	if found {
		t.Fatal("HasReviewMarker() = true, want false for disallowed approval marker")
	}
	found, err = gateway.HasReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc", AllowedReviewEvents: []string{"COMMENT", "APPROVE"}})
	if err != nil {
		t.Fatalf("HasReviewMarker() error = %v", err)
	}
	if !found {
		t.Fatal("HasReviewMarker() = false, want true when approval is allowed")
	}
}

func TestGatewayHasReviewMarkerAllowsChangesRequestedReviewEvent(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[{"state":"CHANGES_REQUESTED","body":"<!-- looper:review id=abc head=def outcome=blocking -->"}]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	found, err := gateway.HasReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc", AllowedReviewEvents: []string{"REQUEST_CHANGES"}})
	if err != nil {
		t.Fatalf("HasReviewMarker() error = %v", err)
	}
	if !found {
		t.Fatal("HasReviewMarker() = false, want true when request-changes review is allowed")
	}
}

func TestGatewayHasReviewMarkerRejectsEventOutcomePolicyMismatch(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[{"state":"COMMENTED","body":"<!-- looper:review id=clean head=def outcome=clean -->"},{"state":"COMMENTED","body":"<!-- looper:review id=blocking head=def outcome=blocking -->"},{"state":"CHANGES_REQUESTED","body":"<!-- looper:review id=nonblocking head=def outcome=non_blocking -->"}]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	for _, marker := range []string{"looper:review id=clean", "looper:review id=blocking", "looper:review id=nonblocking"} {
		found, err := gateway.HasReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: marker, AllowedReviewEvents: []string{"COMMENT", "APPROVE", "REQUEST_CHANGES"}})
		if err != nil {
			t.Fatalf("HasReviewMarker(%q) error = %v", marker, err)
		}
		if found {
			t.Fatalf("HasReviewMarker(%q) = true, want false for event/outcome policy mismatch", marker)
		}
	}
}

func TestGatewayHasReviewMarkerAllowsCleanCommentFallback(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[{"state":"COMMENTED","body":"<!-- looper:review id=clean head=def outcome=clean -->"}]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	found, err := gateway.HasReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=clean", AllowedReviewEvents: []string{"COMMENT", "APPROVE"}, AllowCleanComment: true})
	if err != nil {
		t.Fatalf("HasReviewMarker() error = %v", err)
	}
	if !found {
		t.Fatal("HasReviewMarker() = false, want true for allowed clean COMMENT fallback")
	}
}

func TestGatewayHasReviewMarkerReadsSlurpedPaginatedReviews(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[[{"state":"COMMENTED","body":"review without marker"}],[{"state":"APPROVED","body":"<!-- looper:review id=abc head=def outcome=clean -->"}]]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	found, err := gateway.HasReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc", AllowedReviewEvents: []string{"APPROVE"}})
	if err != nil {
		t.Fatalf("HasReviewMarker() error = %v", err)
	}
	if !found {
		t.Fatal("HasReviewMarker() = false, want true for marker in slurped paginated reviews")
	}
}

func TestGatewayFindReviewMarkerExtractsOutcomeFromMatchedMarker(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[{"state":"COMMENTED","body":"This prose mentions outcome=clean but is not the marker.\n<!-- looper:review id=abc head=def outcome=actionable -->"}]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc head=def", AllowedReviewEvents: []string{"COMMENT"}})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if !marker.Found || marker.Outcome != "actionable" || marker.Event != "COMMENT" {
		t.Fatalf("FindReviewMarker() = %#v, want actionable COMMENT marker from matched marker", marker)
	}
}

func TestGatewayFindReviewMarkerMatchesExpectedHeadWithLoopIDPrefix(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[
				{"state":"COMMENTED","body":"<!-- looper:review id=reviewer:other-loop:abc123 head=abc123 outcome=blocking -->"},
				{"state":"COMMENTED","body":"<!-- looper:review id=reviewer:loop-1:legacy-run head=abc123 outcome=actionable -->"},
				{"state":"COMMENTED","body":"<!-- looper:review id=reviewer:loop-1:def456 head=def456 outcome=clean -->"}
			]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id_prefix=reviewer:loop-1: head=abc123", AllowedReviewEvents: []string{"COMMENT"}})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if !marker.Found || marker.Outcome != "actionable" || marker.Event != "COMMENT" {
		t.Fatalf("FindReviewMarker() = %#v, want marker matching expected head and loop id prefix", marker)
	}
}

func TestGatewayFindReviewMarkerMatchesExactBareLoopID(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[
				{"state":"CHANGES_REQUESTED","body":"<!-- looper:review id=reviewer:loop-12 head=abc123 outcome=blocking -->"},
				{"state":"CHANGES_REQUESTED","body":"<!-- looper:review id=reviewer:loop-1 head=abc123 outcome=blocking -->"}
			]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=reviewer:loop-1 head=abc123", AllowedReviewEvents: []string{"REQUEST_CHANGES"}})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if !marker.Found || marker.Outcome != "blocking" || marker.Event != "REQUEST_CHANGES" {
		t.Fatalf("FindReviewMarker() = %#v, want exact bare loop id without matching loop-12", marker)
	}
}

func TestGatewayFindReviewMarkerRequiresWellFormedMarker(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[{"state":"COMMENTED","body":"This prose mentions looper:review id=abc head=def and outcome=clean but has no marker comment."},{"state":"COMMENTED","body":"<!-- looper:review id=abc head=def -->"}]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc head=def", AllowedReviewEvents: []string{"COMMENT"}})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if marker.Found {
		t.Fatalf("FindReviewMarker() = %#v, want no marker for prose or missing outcome", marker)
	}
}

func TestGatewayFindReviewMarkerReturnsNewestMatchingMarker(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[
				{"state":"COMMENTED","body":"<!-- looper:review id=abc head=def outcome=actionable -->"},
				{"state":"APPROVED","body":"<!-- looper:review id=abc head=def outcome=clean -->"},
				{"state":"COMMENTED","body":"<!-- looper:review id=abc head=def outcome=clean -->"}
			]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc head=def", AllowedReviewEvents: []string{"COMMENT"}})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if !marker.Found || marker.Outcome != "clean" || marker.Event != "COMMENT" {
		t.Fatalf("FindReviewMarker() = %#v, want newest matching COMMENT marker", marker)
	}
}

func TestGatewayFindReviewMarkerRequiresAuthorLogin(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq "+findReviewMarkerReviewsJQ {
			return shell.Result{Stdout: `[
				{"state":"COMMENTED","user":{"login":"other-bot"},"body":"<!-- looper:review id=abc head=def outcome=clean -->"},
				{"state":"COMMENTED","user":{"login":"reviewer-bot"},"body":"<!-- looper:review id=abc head=def outcome=actionable -->"}
			]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc head=def", AllowedReviewEvents: []string{"COMMENT"}, AuthorLogin: "Reviewer-Bot"})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if !marker.Found || marker.Outcome != "actionable" || marker.AuthorLogin != "reviewer-bot" {
		t.Fatalf("FindReviewMarker() = %#v, want marker authored by reviewer-bot", marker)
	}
}

func TestGatewayFindReviewMarkerFetchesMatchedReviewComments(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		switch strings.Join(options.Args, " ") {
		case "api --paginate --slurp repos/acme/looper/pulls/42/reviews --jq " + findReviewMarkerReviewsJQ:
			return shell.Result{Stdout: `[
				{"id":101,"state":"COMMENTED","body":"<!-- looper:review id=abc head=def outcome=clean -->"},
				{"id":202,"state":"COMMENTED","body":"<!-- looper:review id=abc head=def outcome=actionable -->"}
			]`}, nil
		case "api --paginate --slurp repos/acme/looper/pulls/42/reviews/202/comments --jq " + findReviewMarkerCommentsJQ:
			return shell.Result{Stdout: `[[{"body":"first inline finding"}],[{"body":"second inline finding"}]]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc head=def", AllowedReviewEvents: []string{"COMMENT"}})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if !marker.Found || marker.ReviewID != "202" || marker.Outcome != "actionable" {
		t.Fatalf("FindReviewMarker() = %#v, want newest matching review 202", marker)
	}
	if got, want := strings.Join(marker.InlineCommentBodies, "\n"), "first inline finding\nsecond inline finding"; got != want {
		t.Fatalf("InlineCommentBodies = %q, want %q", got, want)
	}
}

func TestGatewayRemovePullRequestReactionReadsSlurpedPaginatedReactions(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		switch strings.Join(options.Args, " ") {
		case "api user --jq .login":
			return shell.Result{Stdout: "reviewer\n"}, nil
		case "api --paginate --slurp repos/acme/looper/issues/42/reactions -H Accept: application/vnd.github+json":
			return shell.Result{Stdout: `[[{"id":6,"content":"+1","user":{"login":"someoneelse"}}],[{"id":7,"content":"+1","user":{"login":"reviewer"}}]]`}, nil
		case "api repos/acme/looper/issues/42/reactions/7 --method DELETE -H Accept: application/vnd.github+json":
			return shell.Result{Stdout: "{}"}, nil
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.RemovePullRequestReaction(context.Background(), PullRequestReactionInput{Repo: "acme/looper", PRNumber: 42, Content: "+1"}); err != nil {
		t.Fatalf("RemovePullRequestReaction() error = %v", err)
	}
	if !strings.Contains(strings.Join(runner.calls, "\n"), "reactions/7 --method DELETE") {
		t.Fatalf("gh calls = %#v, want deletion of paginated current-user reaction", runner.calls)
	}
}

func TestGatewayIsAuthenticatedTracksGHAuthStatus(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args == "auth status" {
			result := shell.Result{ExitCode: 1}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		}
		return shell.Result{Stdout: "{}"}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	authenticated, err := gateway.IsAuthenticated(context.Background(), "", "")
	if err != nil {
		t.Fatalf("IsAuthenticated() error = %v", err)
	}
	if authenticated {
		t.Fatal("IsAuthenticated() = true, want false for unauthenticated gh cli")
	}
}

func TestGatewayGetCurrentUserLoginReturnsEmptyForIntegrationTokens(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if strings.Join(options.Args, " ") == "api user --jq .login" {
			result := shell.Result{ExitCode: 1, Stderr: "HTTP 403: Resource not accessible by integration"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		}
		t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	login, err := gateway.GetCurrentUserLogin(context.Background(), "")
	if err != nil {
		t.Fatalf("GetCurrentUserLogin() error = %v", err)
	}
	if login != "" {
		t.Fatalf("GetCurrentUserLogin() = %q, want empty login for integration token", login)
	}
}

func TestGatewayGetCurrentUserLoginForRepoPropagatesViewerLookupFailure(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		switch strings.Join(options.Args, " ") {
		case "api user --jq .login":
			result := shell.Result{ExitCode: 1, Stderr: "HTTP 403: Resource not accessible by integration"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		case "api graphql -f query=query { viewer { login } }":
			result := shell.Result{ExitCode: 1, Stderr: "gh: GraphQL request failed"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		default:
			t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	login, err := gateway.GetCurrentUserLoginForRepo(context.Background(), "acme/looper", "")
	if err == nil {
		t.Fatal("GetCurrentUserLoginForRepo() error = nil, want propagated viewer lookup failure")
	}
	if login != "" {
		t.Fatalf("GetCurrentUserLoginForRepo() login = %q, want empty login on failure", login)
	}
}

func TestGatewayGetCurrentUserLoginForRepoPropagatesViewerLookupDecodeFailure(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		switch strings.Join(options.Args, " ") {
		case "api user --jq .login":
			result := shell.Result{ExitCode: 1, Stderr: "HTTP 403: Resource not accessible by integration"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		case "api graphql -f query=query { viewer { login } }":
			return shell.Result{Stdout: "{"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	login, err := gateway.GetCurrentUserLoginForRepo(context.Background(), "acme/looper", "")
	if err == nil {
		t.Fatal("GetCurrentUserLoginForRepo() error = nil, want propagated viewer decode failure")
	}
	if login != "" {
		t.Fatalf("GetCurrentUserLoginForRepo() login = %q, want empty login on failure", login)
	}
}

func TestGatewayIsAuthenticatedScopesStatusToHostname(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args == "auth status --hostname github.example.com" {
			return shell.Result{}, nil
		}
		result := shell.Result{ExitCode: 1}
		return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	authenticated, err := gateway.IsAuthenticated(context.Background(), "", "github.example.com")
	if err != nil {
		t.Fatalf("IsAuthenticated() error = %v", err)
	}
	if !authenticated {
		t.Fatal("IsAuthenticated() = false, want true for hostname-scoped auth")
	}
	if !strings.Contains(strings.Join(runner.calls, "\n"), "auth status --hostname github.example.com") {
		t.Fatalf("gh log = %q, want hostname-scoped auth status", strings.Join(runner.calls, "\n"))
	}
}

func TestGatewayViewIssueScopesAPIToHostname(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "api repos/acme/looper/issues/8 --hostname github.example.com":
			return shell.Result{Stdout: `{"number":8,"title":"Issue","body":"Body","state":"open","updated_at":"2026-05-01T00:00:00Z","user":{"login":"octo"},"author_association":"MEMBER","labels":[]}`}, nil
		case "api --paginate --slurp repos/acme/looper/issues/8/comments --hostname github.example.com":
			return shell.Result{Stdout: `[]`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	detail, err := gateway.ViewIssue(context.Background(), ViewIssueInput{Repo: "github.example.com/acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ViewIssue() error = %v", err)
	}
	if detail.Number != 8 || detail.AuthorAssociation != "MEMBER" {
		t.Fatalf("ViewIssue() = %#v, want parsed enterprise issue detail", detail)
	}
}

func TestListIssueBlockedByUsesRepositoryURLForCrossRepoBlockers(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if got := strings.Join(options.Args, " "); got != "api --paginate --slurp repos/acme/looper/issues/12/dependencies/blocked_by" {
			t.Fatalf("unexpected gh args: %q", got)
		}
		return shell.Result{Stdout: `[[{"number":34,"repository_url":"https://github.example.com/api/v3/repos/other/repo"}]]`}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	blockedBy, err := gateway.ListIssueBlockedBy(context.Background(), ListIssueBlockedByInput{Repo: "acme/looper", IssueNumber: 12})
	if err != nil {
		t.Fatalf("ListIssueBlockedBy() error = %v", err)
	}
	if len(blockedBy) != 1 || blockedBy[0].Number != 34 || blockedBy[0].Repo != "github.example.com/other/repo" {
		t.Fatalf("ListIssueBlockedBy() = %#v, want hosted cross-repo blocker", blockedBy)
	}
}

func TestListIssueBlockedByIgnoresPublicGitHubAPIHostname(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if got := strings.Join(options.Args, " "); got != "api --paginate --slurp repos/acme/looper/issues/12/dependencies/blocked_by" {
			t.Fatalf("unexpected gh args: %q", got)
		}
		return shell.Result{Stdout: `[[{"number":34,"repository":{"full_name":"other/repo","url":"https://api.github.com/repos/other/repo"}}]]`}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	blockedBy, err := gateway.ListIssueBlockedBy(context.Background(), ListIssueBlockedByInput{Repo: "acme/looper", IssueNumber: 12})
	if err != nil {
		t.Fatalf("ListIssueBlockedBy() error = %v", err)
	}
	if len(blockedBy) != 1 || blockedBy[0].Number != 34 || blockedBy[0].Repo != "other/repo" {
		t.Fatalf("ListIssueBlockedBy() = %#v, want unqualified public GitHub repo", blockedBy)
	}
}

func TestFindAnyIssueNumberSkipsPullRequests(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if got := strings.Join(options.Args, " "); got != "api repos/acme/looper/issues?state=all&per_page=100&page=1 --jq "+findAnyIssueNumberJQ {
			t.Fatalf("unexpected gh args: %q", got)
		}
		return shell.Result{Stdout: `[{"number":99,"pull_request":{"url":"https://example.test/pr/99"}},{"number":7}]`}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	issueNumber, err := gateway.FindAnyIssueNumber(context.Background(), "acme/looper", "")
	if err != nil {
		t.Fatalf("FindAnyIssueNumber() error = %v", err)
	}
	if issueNumber != 7 {
		t.Fatalf("FindAnyIssueNumber() = %d, want first non-PR issue", issueNumber)
	}
}

func TestFindAnyIssueNumberChecksLaterPages(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		switch got := strings.Join(options.Args, " "); got {
		case "api repos/acme/looper/issues?state=all&per_page=100&page=1 --jq " + findAnyIssueNumberJQ:
			return shell.Result{Stdout: `[{"number":99,"pull_request":{"url":"https://example.test/pr/99"}}]`}, nil
		case "api repos/acme/looper/issues?state=all&per_page=100&page=2 --jq " + findAnyIssueNumberJQ:
			return shell.Result{Stdout: `[{"number":7}]`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", got)
			return shell.Result{}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	issueNumber, err := gateway.FindAnyIssueNumber(context.Background(), "acme/looper", "")
	if err != nil {
		t.Fatalf("FindAnyIssueNumber() error = %v", err)
	}
	if issueNumber != 7 {
		t.Fatalf("FindAnyIssueNumber() = %d, want issue discovered on later page", issueNumber)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("FindAnyIssueNumber() calls = %d, want two paged requests", len(runner.calls))
	}
}

func TestFindAnyIssueNumberProjectsPayloadBeforeShellCapture(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if !strings.Contains(args, "--jq "+findAnyIssueNumberJQ) {
			t.Fatalf("FindAnyIssueNumber must project issue pages with --jq before shell capture; got %q", args)
		}
		// Projected rows stay tiny even when the underlying page would exceed the
		// 256 KiB shell capture cap used by runGh.
		return shell.Result{Stdout: `[{"number":7,"pull_request":null}]`}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	issueNumber, err := gateway.FindAnyIssueNumber(context.Background(), "acme/looper", "")
	if err != nil {
		t.Fatalf("FindAnyIssueNumber() error = %v", err)
	}
	if issueNumber != 7 {
		t.Fatalf("FindAnyIssueNumber() = %d, want 7", issueNumber)
	}
}

func TestGatewayListLinkedPullRequestsHandlesHostQualifiedRepo(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if !strings.Contains(args, "api graphql") || !strings.Contains(args, "-F owner=acme") || !strings.Contains(args, "-F repo=looper") || !strings.Contains(args, "--hostname github.example.com") || strings.Contains(args, "github.example.com/acme") {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: `{"data":{"repository":{"issue":{"closedByPullRequestsReferences":{"nodes":[{"number":42,"state":"MERGED","mergedAt":"2026-05-01T00:00:00Z","mergeCommit":{"oid":"abc123"}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	prs, err := gateway.ListLinkedPullRequests(context.Background(), LinkedPullRequestsInput{Repo: "github.example.com/acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ListLinkedPullRequests() error = %v", err)
	}
	if len(prs) != 1 || prs[0].Number != 42 || prs[0].MergeCommitSHA != "abc123" {
		t.Fatalf("ListLinkedPullRequests() = %#v, want parsed linked PRs", prs)
	}
}

func TestGatewayListLinkedPullRequestsPaginates(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.Contains(args, "closedByPullRequestsReferences(first: 20, after: $after)") && strings.Contains(args, "-F after=cursor-1"):
			return shell.Result{Stdout: `{"data":{"repository":{"issue":{"closedByPullRequestsReferences":{"nodes":[{"number":22,"state":"CLOSED","mergedAt":"","mergeCommit":{"oid":""}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		case strings.Contains(args, "closedByPullRequestsReferences(first: 20, after: $after)"):
			return shell.Result{Stdout: `{"data":{"repository":{"issue":{"closedByPullRequestsReferences":{"nodes":[{"number":21,"state":"MERGED","mergedAt":"2026-05-01T00:00:00Z","mergeCommit":{"oid":"abc123"}}],"pageInfo":{"hasNextPage":true,"endCursor":"cursor-1"}}}}}}`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	prs, err := gateway.ListLinkedPullRequests(context.Background(), LinkedPullRequestsInput{Repo: "acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ListLinkedPullRequests() error = %v", err)
	}
	if len(prs) != 2 {
		t.Fatalf("ListLinkedPullRequests() len = %d, want 2", len(prs))
	}
	if prs[0].Number != 21 || !prs[0].Merged || prs[0].MergeCommitSHA != "abc123" {
		t.Fatalf("ListLinkedPullRequests()[0] = %#v, want merged first page result", prs[0])
	}
	if prs[1].Number != 22 || prs[1].Merged || prs[1].MergeCommitSHA != "" {
		t.Fatalf("ListLinkedPullRequests()[1] = %#v, want unmerged second page result", prs[1])
	}
}

func TestGatewayListIssueTimelineScopesAPIToHostname(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api --paginate --slurp repos/acme/looper/issues/8/timeline -H Accept: application/vnd.github+json --hostname github.example.com" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: `[[{"id":1,"event":"closed"}]]`}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	rows, err := gateway.ListIssueTimeline(context.Background(), IssueTimelineInput{Repo: "github.example.com/acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ListIssueTimeline() error = %v", err)
	}
	if len(rows) != 1 || asInt64(rows[0]["id"]) != 1 || asString(rows[0]["event"]) != "closed" {
		t.Fatalf("ListIssueTimeline() = %#v, want parsed enterprise timeline", rows)
	}
}

func TestGatewayListIssueReactionsScopesAPIToHostname(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "api --paginate --slurp repos/acme/looper/issues/8/reactions -H Accept: application/vnd.github+json --hostname github.example.com":
			return shell.Result{Stdout: `[[{"id":7,"content":"eyes","user":{"login":"reviewer"}}]]`}, nil
		case "api --paginate --slurp repos/acme/looper/issues/comments/91/reactions -H Accept: application/vnd.github+json --hostname github.example.com":
			return shell.Result{Stdout: `[[{"id":8,"content":"rocket","user":{"login":"octo"}}]]`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	reactions, err := gateway.ListIssueReactions(context.Background(), IssueReactionInput{Repo: "github.example.com/acme/looper", IssueNumber: 8})
	if err != nil {
		t.Fatalf("ListIssueReactions(issue) error = %v", err)
	}
	if len(reactions) != 1 || reactions[0].ID != 7 || reactions[0].Content != "eyes" || reactions[0].UserLogin != "reviewer" {
		t.Fatalf("ListIssueReactions(issue) = %#v, want parsed enterprise issue reactions", reactions)
	}
	commentReactions, err := gateway.ListIssueReactions(context.Background(), IssueReactionInput{Repo: "github.example.com/acme/looper", CommentID: 91})
	if err != nil {
		t.Fatalf("ListIssueReactions(comment) error = %v", err)
	}
	if len(commentReactions) != 1 || commentReactions[0].ID != 8 || commentReactions[0].Content != "rocket" || commentReactions[0].UserLogin != "octo" {
		t.Fatalf("ListIssueReactions(comment) = %#v, want parsed enterprise comment reactions", commentReactions)
	}
}

func TestGatewayAddIssueReactionScopesAPIToHostname(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/issues/comments/91/reactions --method POST -H Accept: application/vnd.github+json -f content=+1 --hostname github.example.com" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{Stdout: `{}`}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.AddIssueReaction(context.Background(), CreateIssueReactionInput{Repo: "github.example.com/acme/looper", CommentID: 91, Content: "+1"}); err != nil {
		t.Fatalf("AddIssueReaction() error = %v", err)
	}
}

func TestGatewayIgnoresPlainPullRequestCommentsAsReviewThreads(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.Contains(args, "pr view"):
			return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","url":"https://example.test/pull/42","state":"OPEN","isDraft":false,"reviewDecision":"REVIEW_REQUIRED","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","author":{"login":"octocat"},"reviewRequests":[],"comments":[{"id":"IC_comment","body":"@codex review"}],"reviews":[],"statusCheckRollup":[]}`}, nil
		case strings.Contains(args, "reviewThreads"):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`}, nil
		default:
			return shell.Result{Stdout: "{}"}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	detail, err := gateway.ViewPullRequest(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("ViewPullRequest() error = %v", err)
	}
	if len(detail.Comments) != 0 {
		t.Fatalf("len(detail.Comments) = %d, want 0", len(detail.Comments))
	}
}

func TestGatewaySurfacesPermissionErrorsWhenResolvingReviewThread(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.Contains(args, "resolveReviewThread"):
			result := shell.Result{ExitCode: 1, Stderr: "permission denied"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		case strings.Contains(args, "threadId=thread-1"):
			return shell.Result{Stdout: `{"data":{"node":{"id":"thread-1","isResolved":false}}}`}, nil
		default:
			return shell.Result{Stdout: "{}"}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.ResolveReviewThread(context.Background(), ResolveReviewThreadInput{Repo: "acme/looper", ThreadID: "thread-1"})
	if err == nil || !strings.Contains(err.Error(), "Command exited with code 1") {
		t.Fatalf("ResolveReviewThread() error = %v, want command exit error", err)
	}
}

func TestGatewayIgnoresMissingLabelDeleteErrors(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if strings.Contains(args, "api repos/acme/looper/issues/42/labels/looper%3Aspec-ready --method DELETE") {
			result := shell.Result{ExitCode: 1, Stderr: "gh: HTTP 404: label does not exist (https://api.github.com/...)"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		}
		return shell.Result{Stdout: "{}"}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.RemovePullRequestLabels(context.Background(), PullRequestLabelsInput{Repo: "acme/looper", PRNumber: 42, Labels: []string{"looper:spec-ready"}}); err != nil {
		t.Fatalf("RemovePullRequestLabels() error = %v, want nil", err)
	}
}

func TestGatewayCapturePullRequestSnapshotPreservesFullDetails(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.HasPrefix(args, "pr view 42 --repo acme/looper --json "):
			fields := strings.TrimPrefix(args, "pr view 42 --repo acme/looper --json ")
			for _, field := range []string{"reviews", "statusCheckRollup"} {
				if !strings.Contains(fields, field) {
					t.Fatalf("snapshot pr view fields = %q, want %s", fields, field)
				}
			}
			return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","state":"OPEN","reviewDecision":"CHANGES_REQUESTED","headRefOid":"abc123","baseRefOid":"def456","author":{"login":"octocat"},"reviews":[{"state":"COMMENTED"}],"statusCheckRollup":[{"conclusion":"FAILURE"}]}`}, nil
		case strings.Contains(args, "reviewThreads"):
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread-1","isResolved":false,"comments":{"nodes":[{"id":"comment-1","body":"Fix this"}]}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq "):
			return shell.Result{}, nil
		case strings.HasPrefix(args, "pr diff"):
			return shell.Result{Stdout: "diff --git a/a.go b/a.go\n"}, nil
		case strings.HasPrefix(args, "api user"):
			return shell.Result{Stdout: "looper-bot\n"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", GHRun: runner.run})

	snapshot, err := gateway.CapturePullRequestSnapshot(context.Background(), CapturePullRequestSnapshotInput{ProjectID: "project_1", Repo: "acme/looper", PRNumber: 42})
	if err != nil {
		t.Fatalf("CapturePullRequestSnapshot() error = %v", err)
	}
	if snapshot.ChecksSummary == nil || *snapshot.ChecksSummary != "FAILURE" {
		t.Fatalf("ChecksSummary = %v, want FAILURE", snapshot.ChecksSummary)
	}
	if snapshot.UnresolvedThreadCount == nil || *snapshot.UnresolvedThreadCount != 1 {
		t.Fatalf("UnresolvedThreadCount = %v, want 1", snapshot.UnresolvedThreadCount)
	}
}

func TestGatewayCapturePullRequestSnapshotDoesNotRequireRemoteDiff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		diffResult     shell.Result
		diffErr        error
		wantReason     string
		wantGetDiffErr error
	}{
		{
			name:           "GitHub rejects oversized diff",
			diffResult:     shell.Result{ExitCode: 1, Stderr: "HTTP 406: diff exceeded maximum number of lines too_large"},
			diffErr:        &shell.CommandExecutionError{Message: "HTTP 406: diff exceeded maximum number of lines too_large"},
			wantReason:     DiffTruncationReasonGitHubTooLarge,
			wantGetDiffErr: ErrDiffTooLarge,
		},
		{
			name:           "shell capture truncates diff",
			diffResult:     shell.Result{Stdout: strings.Repeat("x", 256*1024), StdoutTruncated: true},
			wantReason:     DiffTruncationReasonLocalCapture,
			wantGetDiffErr: ErrLocalCaptureTruncated,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeGHRunner{t: t}
			snapshotting := false
			runner.respond = func(options shell.Options) (shell.Result, error) {
				args := strings.Join(options.Args, " ")
				switch {
				case strings.HasPrefix(args, "pr view"):
					return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","state":"OPEN","headRefOid":"abc123"}`}, nil
				case strings.Contains(args, "reviewThreads"):
					return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`}, nil
				case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq "):
					return shell.Result{}, nil
				case strings.HasPrefix(args, "pr diff"):
					if snapshotting {
						t.Fatal("snapshot requested remote diff")
					}
					return tc.diffResult, tc.diffErr
				case strings.HasPrefix(args, "api user"):
					return shell.Result{Stdout: "looper-bot\n"}, nil
				default:
					t.Fatalf("unexpected gh args: %q", args)
					return shell.Result{}, nil
				}
			}
			gateway := New(Options{GHPath: "gh", GHRun: runner.run})

			_, getErr := gateway.GetPullRequestDiff(context.Background(), GetPullRequestDiffInput{Repo: "acme/looper", PRNumber: 42})
			if !errors.Is(getErr, tc.wantGetDiffErr) {
				t.Fatalf("GetPullRequestDiff() error = %v, want %v", getErr, tc.wantGetDiffErr)
			}

			snapshotting = true
			snapshot, err := gateway.CapturePullRequestSnapshot(context.Background(), CapturePullRequestSnapshotInput{ProjectID: "project_1", Repo: "acme/looper", PRNumber: 42})
			if err != nil {
				t.Fatalf("CapturePullRequestSnapshot() error = %v", err)
			}
			if snapshot.PayloadJSON == nil || strings.Contains(*snapshot.PayloadJSON, `"diff`) || snapshot.DiffRef != nil {
				t.Fatalf("snapshot must contain metadata only: %+v", snapshot)
			}
		})
	}
}

func TestGatewayDiffGenericFailureStillFails(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		result := shell.Result{ExitCode: 1, Stderr: "network failed"}
		return result, &shell.CommandExecutionError{Message: result.Stderr, Result: result}
	}
	gateway := New(Options{GHPath: "gh", GHRun: runner.run})
	_, err := gateway.GetPullRequestDiff(context.Background(), GetPullRequestDiffInput{Repo: "acme/looper", PRNumber: 42})
	if err == nil || errors.Is(err, ErrDiffTooLarge) {
		t.Fatalf("GetPullRequestDiff() error = %v, want generic failure", err)
	}
}

func TestGatewayRunGhPassesTimeouts(t *testing.T) {
	t.Parallel()
	var timeouts []time.Duration
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		timeouts = append(timeouts, options.Timeout)
		return shell.Result{Stdout: "[]"}, nil
	}
	gateway := New(Options{GHPath: "gh", GHRun: runner.run})
	_, _ = gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper", Timeout: prListGhCommandTimeout})
	_, _ = gateway.GetPullRequestDiff(context.Background(), GetPullRequestDiffInput{Repo: "acme/looper", PRNumber: 42})
	if len(timeouts) != 2 || timeouts[0] != prListGhCommandTimeout || timeouts[1] != prDiffGhCommandTimeout {
		t.Fatalf("timeouts = %#v, want list/diff timeouts", timeouts)
	}
}

func TestGatewayInitializesLooperLabelsIdempotently(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "label list --repo acme/looper --limit 1000 --json name,color,description":
			return shell.Result{Stdout: `[{"name":"looper:plan","color":"5319e7","description":"Picked up automatically by planner"},{"name":"looper:spec-reviewing","color":"000000","description":"Old description"}]`}, nil
		case "label edit looper:spec-reviewing --repo acme/looper --color 1d76db --description Spec PR is under review":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:spec-ready --repo acme/looper --color 0e8a16 --description Spec PR is ready for implementation":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:needs-human --repo acme/looper --color d93f0b --description Looper requires manual intervention":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold --repo acme/looper --color b60205 --description Block all automatic Looper activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:worker --repo acme/looper --color b60205 --description Block automatic worker activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:fixer --repo acme/looper --color b60205 --description Block automatic fixer activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:reviewer --repo acme/looper --color b60205 --description Block automatic reviewer activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	result, err := gateway.InitializeLabels(context.Background(), InitializeLabelsInput{Repo: "acme/looper"})
	if err != nil {
		t.Fatalf("InitializeLabels() error = %v", err)
	}
	if result.Summary.Created != 6 || result.Summary.Updated != 1 || result.Summary.Skipped != 1 || result.Summary.Failed != 0 {
		t.Fatalf("InitializeLabels() summary = %#v, want created=6 updated=1 skipped=1 failed=0", result.Summary)
	}

	log := strings.Join(runner.calls, "\n")
	for _, needle := range []string{
		"label list --repo acme/looper --limit 1000 --json name,color,description",
		"label edit looper:spec-reviewing --repo acme/looper --color 1d76db --description Spec PR is under review",
		"label create looper:spec-ready --repo acme/looper --color 0e8a16 --description Spec PR is ready for implementation",
		"label create looper:needs-human --repo acme/looper --color d93f0b --description Looper requires manual intervention",
		"label create looper:hold --repo acme/looper --color b60205 --description Block all automatic Looper activity for this issue or PR",
		"label create looper:hold:worker --repo acme/looper --color b60205 --description Block automatic worker activity for this issue or PR",
		"label create looper:hold:fixer --repo acme/looper --color b60205 --description Block automatic fixer activity for this issue or PR",
		"label create looper:hold:reviewer --repo acme/looper --color b60205 --description Block automatic reviewer activity for this issue or PR",
	} {
		if !strings.Contains(log, needle) {
			t.Fatalf("gh log missing %q\n%s", needle, log)
		}
	}
}

func TestGatewayInitializesLooperLabelsForHostQualifiedRepo(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "label list --repo github.example.com/acme/looper --limit 1000 --json name,color,description":
			return shell.Result{Stdout: `[]`}, nil
		case "label create looper:plan --repo github.example.com/acme/looper --color 5319e7 --description Picked up automatically by planner":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:spec-reviewing --repo github.example.com/acme/looper --color 1d76db --description Spec PR is under review":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:spec-ready --repo github.example.com/acme/looper --color 0e8a16 --description Spec PR is ready for implementation":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:needs-human --repo github.example.com/acme/looper --color d93f0b --description Looper requires manual intervention":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold --repo github.example.com/acme/looper --color b60205 --description Block all automatic Looper activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:worker --repo github.example.com/acme/looper --color b60205 --description Block automatic worker activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:fixer --repo github.example.com/acme/looper --color b60205 --description Block automatic fixer activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:reviewer --repo github.example.com/acme/looper --color b60205 --description Block automatic reviewer activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	result, err := gateway.InitializeLabels(context.Background(), InitializeLabelsInput{Repo: "github.example.com/acme/looper"})
	if err != nil {
		t.Fatalf("InitializeLabels() error = %v", err)
	}
	if result.Repo != "github.example.com/acme/looper" || result.Summary.Created != 8 {
		t.Fatalf("InitializeLabels() result = %#v, want host-qualified repo and created=8", result)
	}
}

func TestGatewayDryRunInitializesLooperLabelsWithoutMutating(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args == "label list --repo acme/looper --limit 1000 --json name,color,description" {
			return shell.Result{Stdout: `[]`}, nil
		}
		t.Fatalf("unexpected gh args: %q", args)
		return shell.Result{}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	result, err := gateway.InitializeLabels(context.Background(), InitializeLabelsInput{Repo: "acme/looper", DryRun: true})
	if err != nil {
		t.Fatalf("InitializeLabels(dry run) error = %v", err)
	}
	if result.Summary.Created != 8 || len(runner.calls) != 1 {
		t.Fatalf("dry run result = %#v, calls = %#v; want eight planned creates and only label list", result.Summary, runner.calls)
	}
}

func TestGatewayInitializeLabelsReturnsErrorWhenMutationFails(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "label list --repo acme/looper --limit 1000 --json name,color,description":
			return shell.Result{Stdout: `[{"name":"looper:plan","color":"5319e7","description":"Picked up automatically by planner"}]`}, nil
		case "label create looper:spec-reviewing --repo acme/looper --color 1d76db --description Spec PR is under review":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:spec-ready --repo acme/looper --color 0e8a16 --description Spec PR is ready for implementation":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:needs-human --repo acme/looper --color d93f0b --description Looper requires manual intervention":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold --repo acme/looper --color b60205 --description Block all automatic Looper activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:worker --repo acme/looper --color b60205 --description Block automatic worker activity for this issue or PR":
			result := shell.Result{ExitCode: 1, Stderr: "permission denied"}
			return result, &shell.CommandExecutionError{Message: "gh exited with code 1: permission denied", Result: result}
		case "label create looper:hold:fixer --repo acme/looper --color b60205 --description Block automatic fixer activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		case "label create looper:hold:reviewer --repo acme/looper --color b60205 --description Block automatic reviewer activity for this issue or PR":
			return shell.Result{Stdout: "{}"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	result, err := gateway.InitializeLabels(context.Background(), InitializeLabelsInput{Repo: "acme/looper"})
	if err == nil {
		t.Fatalf("InitializeLabels() error = nil, want failure")
	}
	if result.Summary.Failed != 1 || result.Summary.Created != 6 || result.Summary.Skipped != 1 {
		t.Fatalf("InitializeLabels() summary = %#v, want created=6 skipped=1 failed=1", result.Summary)
	}
	got := ""
	for _, label := range result.Labels {
		if label.Name == domain.HoldLabelWorker {
			got = label.Error
		}
	}
	if !strings.Contains(got, "permission denied") {
		t.Fatalf("failed label error = %q, want stderr details", got)
	}
}

func TestGatewayDetectsCurrentRepository(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if args := strings.Join(options.Args, " "); args != "repo view --json nameWithOwner,url" {
			t.Fatalf("gh args = %q, want repo view", args)
		}
		return shell.Result{Stdout: `{"nameWithOwner":"acme/looper","url":"https://github.com/acme/looper"}`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	repo, err := gateway.DetectCurrentRepository(context.Background(), "")
	if err != nil {
		t.Fatalf("DetectCurrentRepository() error = %v", err)
	}
	if repo != "acme/looper" {
		t.Fatalf("DetectCurrentRepository() = %q, want acme/looper", repo)
	}
}

func TestGatewayDetectsCurrentEnterpriseRepository(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if args := strings.Join(options.Args, " "); args != "repo view --json nameWithOwner,url" {
			t.Fatalf("gh args = %q, want repo view", args)
		}
		return shell.Result{Stdout: `{"nameWithOwner":"acme/looper","url":"https://github.example.com/acme/looper"}`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	repo, err := gateway.DetectCurrentRepository(context.Background(), "")
	if err != nil {
		t.Fatalf("DetectCurrentRepository() error = %v", err)
	}
	if repo != "github.example.com/acme/looper" {
		t.Fatalf("DetectCurrentRepository() = %q, want github.example.com/acme/looper", repo)
	}
}

func TestGatewayCloseIssueUsesTypedReasonAndIsIdempotent(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "api repos/acme/looper/issues/8 --jq .state":
			return shell.Result{Stdout: "open\n"}, nil
		case "issue close 8 --repo acme/looper --reason completed":
			return shell.Result{Stdout: ""}, nil
		case "api repos/acme/looper/issues/9 --jq .state":
			return shell.Result{Stdout: "closed\n"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.CloseIssue(context.Background(), CloseIssueInput{Repo: "acme/looper", IssueNumber: 8, StateReason: " completed "}); err != nil {
		t.Fatalf("CloseIssue(open) error = %v", err)
	}
	if err := gateway.CloseIssue(context.Background(), CloseIssueInput{Repo: "acme/looper", IssueNumber: 9, StateReason: "not_planned"}); err != nil {
		t.Fatalf("CloseIssue(closed) error = %v", err)
	}
	log := strings.Join(runner.calls, "\n")
	if !strings.Contains(log, "issue close 8 --repo acme/looper --reason completed") {
		t.Fatalf("gh log missing close issue command\n%s", log)
	}
	if strings.Contains(log, "issue close 9 --repo acme/looper") {
		t.Fatalf("gh log unexpectedly closed an already-closed issue\n%s", log)
	}
}

func TestGatewayClosePullRequestIsIdempotent(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch args {
		case "pr view 42 --repo acme/looper --json state --jq .state":
			return shell.Result{Stdout: "OPEN\n"}, nil
		case "pr close 42 --repo acme/looper":
			return shell.Result{Stdout: ""}, nil
		case "pr view 43 --repo acme/looper --json state --jq .state":
			return shell.Result{Stdout: "CLOSED\n"}, nil
		case "pr view 44 --repo acme/looper --json state --jq .state":
			return shell.Result{Stdout: "MERGED\n"}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.ClosePullRequest(context.Background(), ClosePullRequestInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ClosePullRequest(open) error = %v", err)
	}
	if err := gateway.ClosePullRequest(context.Background(), ClosePullRequestInput{Repo: "acme/looper", PRNumber: 43}); err != nil {
		t.Fatalf("ClosePullRequest(closed) error = %v", err)
	}
	if err := gateway.ClosePullRequest(context.Background(), ClosePullRequestInput{Repo: "acme/looper", PRNumber: 44}); err != nil {
		t.Fatalf("ClosePullRequest(merged) error = %v", err)
	}
	log := strings.Join(runner.calls, "\n")
	if !strings.Contains(log, "pr close 42 --repo acme/looper") {
		t.Fatalf("gh log missing close pr command\n%s", log)
	}
	if strings.Contains(log, "pr close 43 --repo acme/looper") {
		t.Fatalf("gh log unexpectedly closed an already-closed pr\n%s", log)
	}
	if strings.Contains(log, "pr close 44 --repo acme/looper") {
		t.Fatalf("gh log unexpectedly closed an already-merged pr\n%s", log)
	}
	if strings.Contains(log, "--delete-branch") {
		t.Fatalf("gh log unexpectedly included destructive flags\n%s", log)
	}
}

func TestGatewayEnableAutoMerge(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "pr merge 42 --repo acme/looper --auto --squash --match-head-commit abc123" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if err := gateway.EnableAutoMerge(context.Background(), EnableAutoMergeInput{Repo: "acme/looper", PRNumber: 42, Strategy: config.ReviewerAutoMergeStrategySquash, HeadSHA: "abc123"}); err != nil {
		t.Fatalf("EnableAutoMerge() error = %v", err)
	}
}

func TestGatewayEnableAutoMergeRequiresHeadSHA(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh args: %v", options.Args)
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.EnableAutoMerge(context.Background(), EnableAutoMergeInput{Repo: "acme/looper", PRNumber: 42, Strategy: config.ReviewerAutoMergeStrategySquash})
	if err == nil || err.Error() != "auto-merge head SHA is required" {
		t.Fatalf("EnableAutoMerge() error = %v, want missing head SHA error", err)
	}
}

func TestGatewayCloseIssueRejectsUnknownStateReason(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.CloseIssue(context.Background(), CloseIssueInput{Repo: "acme/looper", IssueNumber: 8, StateReason: "bogus"})
	if err == nil || !strings.Contains(err.Error(), "invalid issue close reason") {
		t.Fatalf("CloseIssue() error = %v, want invalid reason error", err)
	}
}

func TestListOpenPullRequestsPassesAllLabelsToGH(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "pr list --repo acme/looper --state open --limit 30 --label bug --label priority --json number,title,url,state,updatedAt,isDraft,reviewDecision,labels,headRefName,baseRefName,headRefOid,baseRefOid,author,reviewRequests,reviews,mergeStateStatus --jq "+listPullRequestsReviewsJQ {
			t.Fatalf("gh args = %q, want repeated label filters", args)
		}
		return shell.Result{Stdout: `[]`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if _, err := gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper", Labels: []string{"bug", "priority"}}); err != nil {
		t.Fatalf("ListOpenPullRequests() error = %v", err)
	}
}

func TestListOpenPullRequestsPassesBaseRefToGH(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "pr list --repo acme/looper --state open --limit 30 --base main --json number,title,url,state,updatedAt,isDraft,reviewDecision,labels,headRefName,baseRefName,headRefOid,baseRefOid,author,reviewRequests,reviews,mergeStateStatus --jq "+listPullRequestsReviewsJQ {
			t.Fatalf("gh args = %q, want base filter", args)
		}
		return shell.Result{Stdout: `[]`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if _, err := gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper", BaseRefName: "main"}); err != nil {
		t.Fatalf("ListOpenPullRequests() error = %v", err)
	}
}

func TestListOpenIssuesPassesAllLabelsToGH(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "issue list --repo acme/looper --state open --limit 30 --assignee reviewer --label bug --label priority --json number,title,body,url,state,updatedAt,author,assignees,labels" {
			t.Fatalf("gh args = %q, want repeated label filters", args)
		}
		return shell.Result{Stdout: `[]`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	if _, err := gateway.ListOpenIssues(context.Background(), ListOpenIssuesInput{Repo: "acme/looper", Assignee: "reviewer", Labels: []string{"bug", "priority"}}); err != nil {
		t.Fatalf("ListOpenIssues() error = %v", err)
	}
}

func TestGatewayListsReviewRequestedPullRequestsThroughSearch(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if !strings.Contains(args, "api graphql") {
			t.Fatalf("gh args = %q, want graphql search", args)
		}
		if !strings.Contains(args, "repo:acme/looper is:pr is:open review-requested:reviewer") {
			t.Fatalf("gh args = %q, want review-requested search qualifier", args)
		}
		if !strings.Contains(args, "-F first=50") {
			t.Fatalf("gh args = %q, want caller limit", args)
		}
		query := strings.Join(options.Args, " ")
		if strings.Contains(query, "reviews(") || !strings.Contains(query, "mergeStateStatus") {
			t.Fatalf("gh args = %q, want lightweight discovery query", query)
		}
		return shell.Result{Stdout: `{"data":{"search":{"nodes":[{"number":77,"title":"Review me","url":"https://example.test/pull/77","state":"OPEN","updatedAt":"2026-06-04T10:00:00Z","isDraft":false,"reviewDecision":"REVIEW_REQUIRED","labels":{"nodes":[{"name":"ready"}]},"headRefName":"feature","baseRefName":"main","headRefOid":"head77","baseRefOid":"base77","mergeStateStatus":"DIRTY","author":{"login":"contributor"}}]}}}`}, nil
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	prs, err := gateway.ListReviewRequestedPullRequests(context.Background(), ListReviewRequestedPullRequestsInput{Repo: "acme/looper", Reviewer: "Reviewer", Limit: 50})
	if err != nil {
		t.Fatalf("ListReviewRequestedPullRequests() error = %v", err)
	}
	if len(prs) != 1 {
		t.Fatalf("PR count = %d, want 1", len(prs))
	}
	pr := prs[0]
	if pr.Number != 77 || pr.HeadSHA != "head77" || pr.Author != "contributor" || !pr.HasConflicts || !slices.Contains(pr.Labels, "ready") {
		t.Fatalf("PR = %#v, want parsed search result", pr)
	}
	if !slices.Contains(pr.ReviewRequests, "reviewer") || len(pr.Reviews) != 0 {
		t.Fatalf("PR review metadata = %#v / %#v, want synthetic reviewer and no reviews in discovery", pr.ReviewRequests, pr.Reviews)
	}
}

type fakeGHRunner struct {
	t       *testing.T
	calls   []string
	stdin   string
	respond func(options shell.Options) (shell.Result, error)
}

func (f *fakeGHRunner) run(_ context.Context, options shell.Options) (shell.Result, error) {
	f.t.Helper()
	args := strings.Join(options.Args, " ")
	f.calls = append(f.calls, args)
	if f.respond == nil {
		f.t.Fatalf("fakeGHRunner missing responder for args: %q", args)
	}
	return f.respond(options)
}

func TestSubmitReviewRejectsCleanMarkerWithComments(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "LGTM\n<!-- looper:review id=abc head=def outcome=clean -->", Comments: []ReviewComment{{Body: "But fix this", Path: "app.go", Line: 1, Side: "RIGHT"}}})
	if err == nil || !strings.Contains(err.Error(), "clean review marker cannot be submitted with review comments") {
		t.Fatalf("SubmitReview() error = %v, want clean-with-comments rejection", err)
	}
}

func TestSubmitReviewLogsValidationFailureDiagnostics(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		t.Fatalf("unexpected gh call: %q", strings.Join(options.Args, " "))
		return shell.Result{}, nil
	}
	var events []reviewSubmitDiagnosticEvent
	gateway := New(Options{
		GHPath: "gh",
		CWD:    t.TempDir(),
		GHRun:  runner.run,
		ReviewSubmitDiagnostic: func(event string, fields map[string]any) {
			events = append(events, reviewSubmitDiagnosticEvent{Name: event, Fields: fields})
		},
	})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "COMMENT", Body: "LGTM\n<!-- looper:review id=abc head=def outcome=clean -->", CommitID: "def", Comments: []ReviewComment{{Body: "But fix this", Path: "app.go", Line: 1, Side: "RIGHT"}}})
	if err == nil || !strings.Contains(err.Error(), "clean review marker cannot be submitted with review comments") {
		t.Fatalf("SubmitReview() error = %v, want clean-with-comments rejection", err)
	}
	if len(events) != 1 {
		t.Fatalf("diagnostic events = %#v, want one validation failure event", events)
	}
	if events[0].Name != "github_review_submit_validation_failed" {
		t.Fatalf("event name = %q, want github_review_submit_validation_failed", events[0].Name)
	}
	if got := events[0].Fields["error"]; got != "clean review marker cannot be submitted with review comments" {
		t.Fatalf("error = %#v, want clean marker rejection", got)
	}
	request, _ := events[0].Fields["request"].(map[string]any)
	if request["repo"] != "acme/looper" || request["pr_number"] != int64(42) || request["commit_id"] != "def" {
		t.Fatalf("request summary = %#v, want repo/pr/commit", request)
	}
	payload, _ := request["payload"].(map[string]any)
	marker, _ := payload["body_marker"].(map[string]any)
	if marker["id"] != "abc" || marker["head"] != "def" || marker["outcome"] != "clean" {
		t.Fatalf("body marker = %#v, want marker fields", marker)
	}
	comments, _ := payload["comments"].([]map[string]any)
	// validation_failed diagnostics always redact paths (path may be secret-shaped).
	if len(comments) != 1 || comments[0]["path_present"] != true || comments[0]["path"] != nil || comments[0]["line"] != int64(1) || comments[0]["side"] != "RIGHT" {
		t.Fatalf("payload comments = %#v, want redacted path_present + line/side", comments)
	}
}

func TestSubmitReviewLogsGhFailureDiagnostics(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		if args != "api repos/acme/looper/pulls/42/reviews --method POST --input - --include" {
			t.Fatalf("unexpected gh args: %q", args)
		}
		result := shell.Result{
			ExitCode: 1,
			Stdout: strings.Join([]string{
				"HTTP/2.0 422 Unprocessable Entity",
				"X-GitHub-Request-Id: req-123",
				"X-RateLimit-Remaining: 4999",
				"",
				`{"message":"Unprocessable Entity","errors":["An internal error occurred, please try again."]}`,
			}, "\n"),
			Stderr: "gh: Unprocessable Entity (HTTP 422)",
		}
		return result, &shell.CommandExecutionError{Message: "Command exited with code 1: gh: Unprocessable Entity (HTTP 422)", Result: result}
	}
	anchors := diffanchor.Parse("diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+new\n")
	var events []reviewSubmitDiagnosticEvent
	gateway := New(Options{
		GHPath: "gh",
		CWD:    t.TempDir(),
		GHRun:  runner.run,
		ReviewSubmitDiagnostic: func(event string, fields map[string]any) {
			events = append(events, reviewSubmitDiagnosticEvent{Name: event, Fields: fields})
		},
	})
	err := gateway.SubmitReview(context.Background(), SubmitReviewInput{Repo: "acme/looper", PRNumber: 42, Event: "REQUEST_CHANGES", Body: "Please fix this.\n<!-- looper:review id=abc head=def outcome=blocking -->", CommitID: "def", Comments: []ReviewComment{{Body: "Fix this anchor", Path: "app.go", Line: 1, Side: "RIGHT"}}, Anchors: &anchors})
	if err == nil || !strings.Contains(err.Error(), "HTTP 422") {
		t.Fatalf("SubmitReview() error = %v, want HTTP 422 failure", err)
	}
	if len(events) < 2 {
		t.Fatalf("diagnostic events = %#v, want prepare and failure events", events)
	}
	failure := events[len(events)-1]
	if failure.Name != "github_review_submit_failed" {
		t.Fatalf("failure event name = %q, want github_review_submit_failed", failure.Name)
	}
	if failure.Fields["http_status"] != 422 {
		t.Fatalf("http_status = %#v, want 422", failure.Fields["http_status"])
	}
	if failure.Fields["response_body"] != `{"message":"Unprocessable Entity","errors":["An internal error occurred, please try again."]}` {
		t.Fatalf("response_body = %#v, want raw response body", failure.Fields["response_body"])
	}
	if failure.Fields["gh_stderr"] != "gh: Unprocessable Entity (HTTP 422)" {
		t.Fatalf("gh_stderr = %#v, want gh stderr", failure.Fields["gh_stderr"])
	}
	headers, _ := failure.Fields["response_headers"].(map[string]any)
	if headers["x_github_request_id"] != "req-123" || headers["x_ratelimit_remaining"] != "4999" {
		t.Fatalf("response_headers = %#v, want selected headers", headers)
	}
	request, _ := failure.Fields["request"].(map[string]any)
	if request["event"] != "REQUEST_CHANGES" {
		t.Fatalf("request = %#v, want request event", request)
	}
	normalization, _ := request["comment_processing"].(map[string]any)
	if normalization["original_count"] != 1 || normalization["submitted_count"] != 1 {
		t.Fatalf("comment_processing = %#v, want counts", normalization)
	}
}

func TestReviewThreadFingerprintFromNodesExcludesDeclineReplies(t *testing.T) {
	t.Parallel()
	const looperLogin = "looper-bot"
	base := []any{
		map[string]any{"id": "c1", "updatedAt": "2026-01-01T00:00:00Z", "body": "Please fix <!-- looper:stamp v=1 -->"},
		map[string]any{"id": "c2", "updatedAt": "2026-01-01T00:01:00Z", "body": "<!-- looper-fixer-reply thread:t1 sha:abc -->"},
	}
	withDecline := append(append([]any{}, base...), map[string]any{
		"id": "c3", "updatedAt": "2026-01-01T00:02:00Z",
		"author": map[string]any{"login": "Looper-Bot"},
		"body":   "declined <!-- looper-fixer-reply-declined thread:t1 fingerprint:deadbeef -->",
	})
	without := reviewThreadFingerprintFromNodes("t1", base, looperLogin)
	with := reviewThreadFingerprintFromNodes("t1", withDecline, looperLogin)
	if without == "" || without != with {
		t.Fatalf("fingerprint without=%q with=%q, want authenticated same-thread decline replies excluded so retry markers stay stable", without, with)
	}
}

func TestReviewThreadFingerprintFromNodesKeepsUntrustedDeclineQuotes(t *testing.T) {
	t.Parallel()
	const looperLogin = "looper-bot"
	base := []any{
		map[string]any{"id": "c1", "updatedAt": "2026-01-01T00:00:00Z", "body": "Please fix"},
	}
	without := reviewThreadFingerprintFromNodes("t1", base, looperLogin)
	quotedNeedle := append(append([]any{}, base...), map[string]any{
		"id": "c2", "updatedAt": "2026-01-01T00:01:00Z",
		"body": "human quoting <!-- looper-fixer-reply-declined without a complete marker",
	})
	if got := reviewThreadFingerprintFromNodes("t1", quotedNeedle, looperLogin); got == without {
		t.Fatal("untrusted quote of the decline needle must stay in the fingerprint")
	}
	foreignThread := append(append([]any{}, base...), map[string]any{
		"id": "c3", "updatedAt": "2026-01-01T00:02:00Z",
		"body": "<!-- looper-fixer-reply-declined thread:other fingerprint:deadbeef -->",
	})
	if got := reviewThreadFingerprintFromNodes("t1", foreignThread, looperLogin); got == without {
		t.Fatal("foreign-thread decline marker must stay in the fingerprint")
	}
	if got := reviewThreadFingerprintFromNodes("", append(append([]any{}, base...), map[string]any{
		"id": "c4", "updatedAt": "2026-01-01T00:03:00Z",
		"body": "<!-- looper-fixer-reply-declined thread:t1 fingerprint:deadbeef -->",
	}), looperLogin); got == without {
		t.Fatal("decline marker without a containing thread id must stay in the fingerprint")
	}
	humanQuote := append(append([]any{}, base...), map[string]any{
		"id": "c5", "updatedAt": "2026-01-01T00:04:00Z",
		"author": map[string]any{"login": "alice"},
		"body":   "<!-- looper-fixer-reply-declined thread:t1 fingerprint:deadbeef -->",
	})
	if got := reviewThreadFingerprintFromNodes("t1", humanQuote, looperLogin); got == without {
		t.Fatal("complete same-thread decline marker from a non-looper author must stay in the fingerprint")
	}
	missingAuthor := append(append([]any{}, base...), map[string]any{
		"id": "c6", "updatedAt": "2026-01-01T00:05:00Z",
		"body": "<!-- looper-fixer-reply-declined thread:t1 fingerprint:deadbeef -->",
	})
	if got := reviewThreadFingerprintFromNodes("t1", missingAuthor, looperLogin); got == without {
		t.Fatal("complete same-thread decline marker with no author must stay in the fingerprint")
	}
	if got := reviewThreadFingerprintFromNodes("t1", append(append([]any{}, base...), map[string]any{
		"id": "c7", "updatedAt": "2026-01-01T00:06:00Z",
		"author": map[string]any{"login": "looper-bot"},
		"body":   "<!-- looper-fixer-reply-declined thread:t1 fingerprint:deadbeef -->",
	}), ""); got == without {
		t.Fatal("complete same-thread decline marker must stay in the fingerprint when looper login is empty")
	}
}

func TestGatewayViewPullRequestExcludesDeclineFingerprintForIntegrationTokens(t *testing.T) {
	t.Parallel()
	const baseComments = `[{"id":"c1","updatedAt":"2026-01-01T00:00:00Z","body":"Please fix <!-- looper:stamp v=1 -->"},{"id":"c2","updatedAt":"2026-01-01T00:01:00Z","body":"<!-- looper-fixer-reply thread:t1 sha:abc -->"}]`
	const declineComment = `{"id":"c3","updatedAt":"2026-01-01T00:02:00Z","author":{"login":"Looper-Bot"},"body":"declined <!-- looper-fixer-reply-declined thread:t1 fingerprint:deadbeef -->"}`
	includeDecline := false
	sawViewer := false
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.HasPrefix(args, "pr view 42 --repo acme/looper --json "):
			return shell.Result{Stdout: `{"number":42,"title":"Review me","body":"Body","url":"https://example.test/pull/42","state":"OPEN","isDraft":false,"reviewDecision":"COMMENTED","headRefName":"feature","baseRefName":"main","headRefOid":"abc123","baseRefOid":"def456","mergeStateStatus":"CLEAN","author":{"login":"octocat"},"reviewRequests":[],"comments":[],"reviews":[],"statusCheckRollup":[]}`}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq "):
			return shell.Result{}, nil
		case strings.HasPrefix(args, "api user"):
			result := shell.Result{ExitCode: 1, Stderr: "HTTP 403: Resource not accessible by integration"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		case args == "api graphql -f query=query { viewer { login } }":
			sawViewer = true
			return shell.Result{Stdout: `{"data":{"viewer":{"login":"looper-bot"}}}`}, nil
		case strings.Contains(args, "reviewThreads(first: 100, after: $after)"):
			nodes := baseComments
			if includeDecline {
				nodes = strings.TrimSuffix(baseComments, "]") + "," + declineComment + "]"
			}
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"t1","isResolved":false,"comments":{"nodes":` + nodes + `}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	viewFingerprint := func() string {
		t.Helper()
		detail, err := gateway.ViewPullRequestForReviewer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42})
		if err != nil {
			t.Fatalf("ViewPullRequest() error = %v", err)
		}
		if len(detail.Comments) != 1 {
			t.Fatalf("len(detail.Comments) = %d, want 1", len(detail.Comments))
		}
		return asString(detail.Comments[0]["threadFingerprint"])
	}
	without := viewFingerprint()
	includeDecline = true
	with := viewFingerprint()
	if !sawViewer {
		t.Fatal("want graphql viewer { login } fallback after integration api user failure")
	}
	if without == "" || without != with {
		t.Fatalf("fingerprint without=%q with=%q, want authenticated same-thread decline replies excluded via viewer login", without, with)
	}
}

func TestGatewayGetCurrentUserIdentityFallsBackToViewerForIntegrationTokens(t *testing.T) {
	t.Parallel()
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		switch strings.Join(options.Args, " ") {
		case "api user --jq {login: .login, id: .id}":
			result := shell.Result{ExitCode: 1, Stderr: "HTTP 403: Resource not accessible by integration"}
			return result, &shell.CommandExecutionError{Message: "Command exited with code 1", Result: result}
		case "api graphql -f query=query { viewer { login } }":
			return shell.Result{Stdout: `{"data":{"viewer":{"login":"looper-app[bot]"}}}`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", strings.Join(options.Args, " "))
			return shell.Result{}, nil
		}
	}
	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	ident, err := gateway.GetCurrentUserIdentity(context.Background(), "")
	if err != nil {
		t.Fatalf("GetCurrentUserIdentity() error = %v", err)
	}
	if ident.Login != "looper-app[bot]" {
		t.Fatalf("GetCurrentUserIdentity() login = %q, want looper-app[bot]", ident.Login)
	}
}

type reviewSubmitDiagnosticEvent struct {
	Name   string
	Fields map[string]any
}

func TestReviewEngagementDoesNotRecoverOldHeadWhenCurrentHeadAlreadyReviewed(t *testing.T) {
	t.Parallel()
	old := map[string]any{"user": map[string]any{"login": "bob"}, "state": "CHANGES_REQUESTED", "commit_id": "old", "body": "<!-- looper:review id=reviewer:loop head=old outcome=blocking -->"}
	current := map[string]any{"user": map[string]any{"login": "bob"}, "state": "CHANGES_REQUESTED", "commit_id": "new", "body": "<!-- looper:review id=reviewer:loop head=new outcome=blocking -->"}
	for _, reviews := range [][]map[string]any{{old, current}, {current, old}} {
		if got := ReviewEngagementHead(reviews, "loop", "new", "bob", []string{"COMMENT", "REQUEST_CHANGES"}, false, false); got != "" {
			t.Fatalf("current head granted full follow-up via %q", got)
		}
	}
}

func TestReviewEngagementSelfBlockingFallbackStillMatchesAuthorAndHead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, author, commit, markerHead string
		allow                            bool
		want                             string
	}{
		{name: "explicit Forgejo fallback", author: "bob", commit: "old", markerHead: "old", allow: true, want: "old"},
		{name: "GitHub policy unchanged", author: "bob", commit: "old", markerHead: "old"},
		{name: "wrong review author", author: "alice", commit: "old", markerHead: "old", allow: true},
		{name: "marker does not match reviewed commit", author: "bob", commit: "old", markerHead: "other", allow: true},
		{name: "current head already reviewed", author: "bob", commit: "new", markerHead: "new", allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviews := []map[string]any{{"user": map[string]any{"login": tc.author}, "state": "COMMENTED", "commit_id": tc.commit, "body": "<!-- looper:review id=reviewer:loop head=" + tc.markerHead + " outcome=blocking -->"}}
			if got := ReviewEngagementHead(reviews, "loop", "new", "bob", []string{"COMMENT", "REQUEST_CHANGES"}, true, tc.allow); got != tc.want {
				t.Fatalf("engagement = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGatewayReviewerAndFixerViewPassBoundedJQProjections(t *testing.T) {
	t.Parallel()

	var seenArgs []string
	runner := &fakeGHRunner{t: t}
	runner.respond = func(options shell.Options) (shell.Result, error) {
		if options.MaxCapturedBytes != 0 {
			t.Fatalf("MaxCapturedBytes = %d, want generic default", options.MaxCapturedBytes)
		}
		args := strings.Join(options.Args, " ")
		seenArgs = append(seenArgs, args)
		switch {
		case strings.HasPrefix(args, "pr view "):
			return shell.Result{Stdout: `{"number":42,"title":"Review me","state":"OPEN","headRefOid":"head-42","baseRefOid":"base-42","reviews":[],"statusCheckRollup":[],"reviewRequests":[]}`}, nil
		case strings.HasPrefix(args, "pr list "):
			return shell.Result{Stdout: `[]`}, nil
		case strings.HasPrefix(args, "api user"):
			return shell.Result{Stdout: "looper-bot\n"}, nil
		case strings.Contains(args, "PullRequestReviewThread") && !strings.Contains(args, "pullRequest(number:"):
			return shell.Result{Stdout: `{"data":{"node":{"comments":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`}, nil
		case strings.Contains(args, "thread(id:") || strings.Contains(args, "node(id:"):
			return shell.Result{Stdout: `{"data":{"node":{"id":"t1","isResolved":false,"comments":{"nodes":[{"id":"c1","body":"full body"}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`}, nil
		case strings.Contains(args, "reviewThreads"):
			if strings.Contains(args, "--jq") {
				return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"t1","isResolved":false,"comments":{"nodes":[{"id":"c1","body":"root"}],"pageInfo":{"hasNextPage":true,"endCursor":"cc-1"}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
			}
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"t1","isResolved":false,"comments":{"nodes":[{"id":"c1","body":"full"}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		case strings.HasPrefix(args, "api --paginate repos/acme/looper/issues/42/comments --jq "):
			return shell.Result{}, nil
		case strings.HasPrefix(args, "api --paginate --slurp repos/acme/looper/pulls/42/reviews "):
			return shell.Result{Stdout: `[{"id":7,"state":"COMMENTED","user":{"login":"looper"},"body":"<!-- looper:review id=abc head=def outcome=clean -->"}]`}, nil
		case strings.HasPrefix(args, "api --paginate --slurp repos/acme/looper/pulls/42/reviews/7/comments "):
			return shell.Result{Stdout: `[{"body":"inline"}]`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})

	if _, err := gateway.ViewPullRequest(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ViewPullRequest() error = %v", err)
	}
	if strings.Contains(seenArgs[0], "--jq") {
		t.Fatalf("metadata pr view args = %q, want no --jq flag", seenArgs[0])
	}

	seenArgs = nil
	if _, err := gateway.ViewPullRequestForFixer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ViewPullRequestForFixer() error = %v", err)
	}
	if !strings.Contains(seenArgs[0], "--jq . + "+pullRequestFixerChecksJQ) {
		t.Fatalf("fixer pr view args = %q, want failing-check projection", seenArgs[0])
	}
	if strings.Contains(seenArgs[0], "reviews") {
		t.Fatalf("fixer pr view args = %q, must not mention reviews", seenArgs[0])
	}

	seenArgs = nil
	if _, err := gateway.ViewPullRequestForReviewer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ViewPullRequestForReviewer() error = %v", err)
	}
	for _, want := range []string{pullRequestReviewsViewJQ, pullRequestReviewerChecksJQ} {
		if !strings.Contains(seenArgs[0], want) {
			t.Fatalf("reviewer pr view args = %q, want projection %q", seenArgs[0], want)
		}
	}
	if !strings.Contains(seenArgs[2], reviewThreadsSummaryJQ) {
		t.Fatalf("reviewThreads args = %q, want reply-body projection %q", seenArgs[2], reviewThreadsSummaryJQ)
	}
	if !strings.Contains(seenArgs[3], reviewThreadSummaryCommentsJQ) {
		t.Fatalf("follow-up summary comments args = %q, want projection %q", seenArgs[3], reviewThreadSummaryCommentsJQ)
	}

	seenArgs = nil
	if _, err := gateway.ListPullRequestReviewState(context.Background(), PullRequestReviewStateInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ListPullRequestReviewState() error = %v", err)
	}
	if !strings.Contains(seenArgs[0], listPullRequestReviewStateJQ) {
		t.Fatalf("ListPullRequestReviewState args = %q, want projection %q", seenArgs[0], listPullRequestReviewStateJQ)
	}

	seenArgs = nil
	if _, err := gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper"}); err != nil {
		t.Fatalf("ListOpenPullRequests() error = %v", err)
	}
	if !strings.Contains(seenArgs[0], listPullRequestsReviewsJQ) {
		t.Fatalf("ListOpenPullRequests args = %q, want projection %q", seenArgs[0], listPullRequestsReviewsJQ)
	}

	seenArgs = nil
	if _, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{Repo: "acme/looper", PRNumber: 42, Marker: "looper:review id=abc head=def", AllowedReviewEvents: []string{"COMMENT"}}); err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if len(seenArgs) != 2 || !strings.Contains(seenArgs[0], findReviewMarkerReviewsJQ) || !strings.Contains(seenArgs[1], findReviewMarkerCommentsJQ) {
		t.Fatalf("FindReviewMarker args = %#v, want review + comment projections", seenArgs)
	}

	seenArgs = nil
	if _, err := gateway.ListPullRequestReviews(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ListPullRequestReviews() error = %v", err)
	}
	if !strings.Contains(seenArgs[0], listPullRequestReviewsJQ) {
		t.Fatalf("ListPullRequestReviews args = %q, want projection %q", seenArgs[0], listPullRequestReviewsJQ)
	}

	// User-facing ViewReviewThread and ListReviewThreads must keep uncompacted full comments.
	seenArgs = nil
	if _, err := gateway.ViewReviewThread(context.Background(), ViewReviewThreadInput{ThreadID: "t1"}); err != nil {
		t.Fatalf("ViewReviewThread() error = %v", err)
	}
	if _, err := gateway.ListReviewThreads(context.Background(), ListReviewThreadsInput{Repo: "acme/looper", PRNumber: 42}); err != nil {
		t.Fatalf("ListReviewThreads() error = %v", err)
	}
	for _, arg := range seenArgs {
		if strings.Contains(arg, "--jq") {
			t.Fatalf("full thread inspection unexpectedly used --jq: %q", arg)
		}
	}
}

func TestGatewayViewPullRequestForReviewerProjectsOversizedReviewsAboveShellCap(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	dir := t.TempDir()
	reviews := make([]map[string]any, 0, 46)
	for i := 0; i < 45; i++ {
		reviews = append(reviews, map[string]any{
			"id":                fmt.Sprintf("PRR_%d", i),
			"author":            map[string]any{"login": "coderabbitai[bot]"},
			"authorAssociation": "NONE",
			"state":             "CHANGES_REQUESTED",
			"commit":            map[string]any{"oid": "old-head"},
			"body":              "Summary of automated findings with stream error detail: " + strings.Repeat("x", 7500),
		})
	}
	reviews = append(reviews, map[string]any{
		"id":     "PRR_looper",
		"author": map[string]any{"login": "looper-bot"},
		"state":  "CHANGES_REQUESTED",
		"commit": map[string]any{"oid": "old-head"},
		"body":   "<!-- looper:review id=reviewer:loop-685 head=old-head outcome=blocking -->\n" + strings.Repeat("y", 2048),
	})
	checks := make([]map[string]any, 0, 50)
	for i := 0; i < 50; i++ {
		checks = append(checks, map[string]any{
			"__typename":   "CheckRun",
			"name":         fmt.Sprintf("ci-matrix-job-%d", i),
			"status":       "COMPLETED",
			"conclusion":   "SUCCESS",
			"workflowName": "Continuous Integration",
			"detailsUrl":   fmt.Sprintf("https://github.com/openwisp/openwisp-wifi-login-pages/actions/runs/12345/job/%d", i),
		})
	}
	rawPR, err := json.Marshal(map[string]any{
		"number":            1146,
		"title":             "Enhance captive portal",
		"body":              "PR body",
		"url":               "https://github.com/openwisp/openwisp-wifi-login-pages/pull/1146",
		"state":             "OPEN",
		"isDraft":           false,
		"reviewDecision":    "CHANGES_REQUESTED",
		"labels":            []map[string]any{{"name": "enhancement"}},
		"headRefName":       "feature",
		"baseRefName":       "main",
		"headRefOid":        "new-head",
		"baseRefOid":        "base-sha",
		"author":            map[string]any{"login": "pandafy"},
		"reviewRequests":    []any{},
		"mergeStateStatus":  "CLEAN",
		"reviews":           reviews,
		"statusCheckRollup": checks,
	})
	if err != nil {
		t.Fatalf("marshal raw PR: %v", err)
	}
	if len(rawPR) <= 256*1024 {
		t.Fatalf("rawPR bytes = %d, want > 262144 to reproduce #685 overflow", len(rawPR))
	}
	rawPath := filepath.Join(dir, "pr1146.json")
	if err := os.WriteFile(rawPath, rawPR, 0o600); err != nil {
		t.Fatalf("write raw PR fixture: %v", err)
	}

	// Prove unprojected output actually overflows shell.Run's 256 KiB cap.
	ghScript := filepath.Join(dir, "gh")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
cmd="$1 $2"
if [ "$cmd" = "pr view" ]; then
  jq_expr=""
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "--jq" ]; then
      jq_expr="$2"
      break
    fi
    shift
  done
  if [ -n "$jq_expr" ]; then
    exec %q -c "$jq_expr" %q
  fi
  exec cat %q
fi
if [ "$cmd" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
if [ "$cmd" = "api graphql" ]; then
  printf '{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}\n'
  exit 0
fi
exit 0
`, jqPath, rawPath, rawPath)
	if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake gh script: %v", err)
	}

	unprojectedRes, unprojectedErr := shell.Run(context.Background(), shell.Options{
		Command: ghScript,
		Args:    []string{"pr", "view", "1146", "--repo", "openwisp/openwisp-wifi-login-pages", "--json", "reviews"},
	})
	if unprojectedErr != nil {
		t.Fatalf("unprojected shell.Run unexpected err = %v", unprojectedErr)
	}
	if !unprojectedRes.StdoutTruncated {
		t.Fatal("unprojected shell.Run StdoutTruncated = false, want true")
	}

	gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})
	detail, err := gateway.ViewPullRequestForReviewer(context.Background(), ViewPullRequestInput{
		Repo:     "openwisp/openwisp-wifi-login-pages",
		PRNumber: 1146,
		CWD:      dir,
	})
	if err != nil {
		t.Fatalf("ViewPullRequestForReviewer() error = %v", err)
	}
	if detail.Number != 1146 || detail.HeadSHA != "new-head" || len(detail.Reviews) != 46 || len(detail.Checks) != 50 {
		t.Fatalf("detail = %#v, want full projected metadata, 46 reviews, 50 checks", detail)
	}
	if got := asString(detail.Reviews[0]["body"]); got != "" {
		t.Fatalf("third-party review body length = %d, want stripped", len(got))
	}
	if got := ReviewEngagementHead(detail.Reviews, "loop-685", "new-head", "looper-bot", []string{"REQUEST_CHANGES"}, false, false); got != "old-head" {
		t.Fatalf("ReviewEngagementHead() = %q, want old-head preserved across projection", got)
	}
	if got := summarizeChecks(detail.Checks); !strings.Contains(got, "SUCCESS") {
		t.Fatalf("summarizeChecks() = %q, want SUCCESS preserved", got)
	}

	// Verify ListPullRequestReviewState also projects >256 KiB reviews cleanly.
	state, err := gateway.ListPullRequestReviewState(context.Background(), PullRequestReviewStateInput{
		Repo:     "openwisp/openwisp-wifi-login-pages",
		PRNumber: 1146,
		CWD:      dir,
	})
	if err != nil {
		t.Fatalf("ListPullRequestReviewState() error = %v", err)
	}
	if state.LatestReviewPerUser["looper-bot"] != "CHANGES_REQUESTED" || state.LatestReviewPerUser["coderabbitai[bot]"] != "CHANGES_REQUESTED" {
		t.Fatalf("LatestReviewPerUser = %#v, want reviewer states preserved", state.LatestReviewPerUser)
	}
}

func TestGatewayViewPullRequestForFixerProjectsOversizedChecksAboveShellCap(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	dir := t.TempDir()
	checks := make([]map[string]any, 0, 1201)
	for i := 0; i < 1200; i++ {
		checks = append(checks, map[string]any{
			"__typename":   "CheckRun",
			"name":         fmt.Sprintf("matrix-pass-%d", i),
			"status":       "COMPLETED",
			"conclusion":   "SUCCESS",
			"workflowName": "CI Matrix With Very Long Workflow Output And Padding " + strings.Repeat("p", 120),
			"detailsUrl":   fmt.Sprintf("https://github.com/acme/looper/actions/runs/999/job/%d", i),
		})
	}
	checks = append(checks, map[string]any{
		"__typename":  "CheckRun",
		"name":        "unit-tests",
		"conclusion":  "FAILURE",
		"state":       "",
		"description": "expected 200 got 500",
		"url":         "https://ci.example.test/run/77",
		"detailsUrl":  "https://github.com/acme/looper/runs/77",
		"actionRunId": int64(77),
		"extraBlob":   strings.Repeat("z", 2048),
	})
	rawPR, err := json.Marshal(map[string]any{
		"number":            43,
		"title":             "Fix failing check",
		"body":              "Body",
		"url":               "https://github.com/acme/looper/pull/43",
		"state":             "OPEN",
		"headRefName":       "feature",
		"baseRefName":       "main",
		"headRefOid":        "head-43",
		"baseRefOid":        "base-43",
		"author":            map[string]any{"login": "octocat"},
		"reviewRequests":    []any{},
		"mergeStateStatus":  "CLEAN",
		"statusCheckRollup": checks,
	})
	if err != nil {
		t.Fatalf("marshal raw PR: %v", err)
	}
	if len(rawPR) <= 256*1024 {
		t.Fatalf("rawPR bytes = %d, want > 262144", len(rawPR))
	}
	rawPath := filepath.Join(dir, "pr43.json")
	if err := os.WriteFile(rawPath, rawPR, 0o600); err != nil {
		t.Fatalf("write raw PR: %v", err)
	}
	ghScript := filepath.Join(dir, "gh")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
cmd="$1 $2"
if [ "$cmd" = "pr view" ]; then
  jq_expr=""
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "--jq" ]; then
      jq_expr="$2"
      break
    fi
    shift
  done
  if [ -n "$jq_expr" ]; then
    exec %q -c "$jq_expr" %q
  fi
  exec cat %q
fi
if [ "$cmd" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
if [ "$cmd" = "api graphql" ]; then
  printf '{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}\n'
  exit 0
fi
exit 0
`, jqPath, rawPath, rawPath)
	if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake gh script: %v", err)
	}

	gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})
	detail, err := gateway.ViewPullRequestForFixer(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 43, CWD: dir})
	if err != nil {
		t.Fatalf("ViewPullRequestForFixer() error = %v", err)
	}
	if len(detail.Checks) != 1 || asString(detail.Checks[0]["name"]) != "unit-tests" || asString(detail.Checks[0]["conclusion"]) != "FAILURE" || asString(detail.Checks[0]["description"]) != "expected 200 got 500" || asString(detail.Checks[0]["detailsUrl"]) != "https://github.com/acme/looper/runs/77" || asInt64(detail.Checks[0]["actionRunId"]) != 77 {
		t.Fatalf("detail.Checks = %#v, want only failing check with full diagnostic fields", detail.Checks)
	}
}

func TestGatewayAuditedReviewListAndMarkerPathsProjectOversizedPayloadsAboveShellCap(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	dir := t.TempDir()
	reviews := make([]map[string]any, 0, 46)
	for i := 0; i < 45; i++ {
		reviews = append(reviews, map[string]any{
			"id":    int64(1000 + i),
			"state": "CHANGES_REQUESTED",
			"user":  map[string]any{"login": "coderabbitai[bot]"},
			"author": map[string]any{
				"login": "coderabbitai[bot]",
			},
			"commit": map[string]any{"oid": "old-head"},
			"body":   "Automated findings: " + strings.Repeat("x", 7500),
		})
	}
	cleanBody := "@author Great work on this change and clear tests across every requested edge case and module!\n\n<!-- looper:review id=reviewer:loop-1:abc head=head-1 outcome=clean -->"
	reviews = append(reviews, map[string]any{
		"id":     int64(9001),
		"state":  "APPROVED",
		"user":   map[string]any{"login": "looper-bot"},
		"author": map[string]any{"login": "looper-bot"},
		"commit": map[string]any{"oid": "head-1"},
		"body":   cleanBody,
	})
	slurpedReviews, err := json.Marshal([][]map[string]any{reviews})
	if err != nil {
		t.Fatalf("marshal slurped reviews: %v", err)
	}
	if len(slurpedReviews) <= 256*1024 {
		t.Fatalf("slurpedReviews bytes = %d, want > 262144", len(slurpedReviews))
	}
	slurpedComments, err := json.Marshal([][]map[string]any{{{
		"id":        int64(1),
		"body":      "Keep nil guard",
		"diff_hunk": strings.Repeat("+line\n", 50000),
	}}})
	if err != nil {
		t.Fatalf("marshal slurped comments: %v", err)
	}
	if len(slurpedComments) <= 256*1024 {
		t.Fatalf("slurpedComments bytes = %d, want > 262144", len(slurpedComments))
	}
	rawPRList, err := json.Marshal([]map[string]any{{
		"number":           42,
		"title":            "Large PR",
		"url":              "https://github.com/acme/looper/pull/42",
		"state":            "OPEN",
		"headRefName":      "feature",
		"baseRefName":      "main",
		"headRefOid":       "head-1",
		"baseRefOid":       "base-1",
		"author":           map[string]any{"login": "author"},
		"reviewRequests":   []any{},
		"mergeStateStatus": "CLEAN",
		"reviews":          reviews,
	}})
	if err != nil {
		t.Fatalf("marshal pr list: %v", err)
	}

	reviewsPath := filepath.Join(dir, "reviews.json")
	commentsPath := filepath.Join(dir, "comments.json")
	prListPath := filepath.Join(dir, "prlist.json")
	for path, data := range map[string][]byte{reviewsPath: slurpedReviews, commentsPath: slurpedComments, prListPath: rawPRList} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	ghScript := filepath.Join(dir, "gh")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
jq_expr=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--jq" ]; then
    jq_expr="$arg"
    break
  fi
  prev="$arg"
done
target=""
for arg in "$@"; do
  case "$arg" in
    repos/*/reviews/9001/comments) target=%q ;;
    repos/*/reviews) target=%q ;;
  esac
done
if [ "$1 $2" = "pr list" ]; then
  target=%q
fi
if [ -n "$jq_expr" ]; then
  exec %q -c "$jq_expr" "$target"
fi
exec cat "$target"
`, commentsPath, reviewsPath, prListPath, jqPath)
	if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake gh script: %v", err)
	}

	gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})

	marker, err := gateway.FindReviewMarker(context.Background(), VerifyReviewMarkerInput{
		Repo:                "acme/looper",
		PRNumber:            42,
		Marker:              "looper:review id_prefix=reviewer:loop-1: head=head-1",
		AllowedReviewEvents: []string{"APPROVE"},
		AuthorLogin:         "looper-bot",
		CWD:                 dir,
	})
	if err != nil {
		t.Fatalf("FindReviewMarker() error = %v", err)
	}
	if !marker.Found || marker.Body != cleanBody || len(marker.InlineCommentBodies) != 1 || marker.InlineCommentBodies[0] != "Keep nil guard" {
		t.Fatalf("FindReviewMarker() = %#v, want full cleanBody prose and inline body preserved", marker)
	}

	summaries, err := gateway.ListPullRequestReviews(context.Background(), ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: dir})
	if err != nil {
		t.Fatalf("ListPullRequestReviews() error = %v", err)
	}
	if len(summaries) != 46 || summaries[45].ID != 9001 || summaries[45].State != "APPROVED" || summaries[45].Author != "looper-bot" {
		t.Fatalf("ListPullRequestReviews() = %d entries, last=%#v, want 46 projected summaries", len(summaries), summaries[len(summaries)-1])
	}

	prs, err := gateway.ListOpenPullRequests(context.Background(), ListOpenPullRequestsInput{Repo: "acme/looper", CWD: dir})
	if err != nil {
		t.Fatalf("ListOpenPullRequests() error = %v", err)
	}
	if len(prs) != 1 || len(prs[0].Reviews) != 46 || asString(prs[0].Reviews[0]["body"]) != "" {
		t.Fatalf("ListOpenPullRequests() = %#v, want projected reviews without oversized bodies", prs)
	}
	if got := ReviewEngagementHead(prs[0].Reviews, "loop-1", "new-head", "looper-bot", []string{"APPROVE"}, false, false); got != "head-1" {
		t.Fatalf("ReviewEngagementHead(pr list) = %q, want head-1 preserved", got)
	}
}

func TestGatewayFetchReviewThreadsHalvesPageSizeOnTruncation(t *testing.T) {
	t.Parallel()

	runner := &fakeGHRunner{t: t}
	var seenLimits []string
	var seenCommentLimits []string
	runner.respond = func(options shell.Options) (shell.Result, error) {
		args := strings.Join(options.Args, " ")
		switch {
		case strings.HasPrefix(args, "api user"):
			return shell.Result{Stdout: "looper-bot\n"}, nil
		case strings.Contains(args, "reviewThreads(first: 100, after: $after)") && !strings.Contains(args, "-F after="):
			seenLimits = append(seenLimits, "100")
			return shell.Result{Stdout: `{"data":{"repository":`, StdoutTruncated: true}, nil
		case strings.Contains(args, "reviewThreads(first: $limit, after: $after)") && strings.Contains(args, "-F limit=25") && !strings.Contains(args, "-F after="):
			seenLimits = append(seenLimits, "25-p1")
			return shell.Result{Stdout: `{"data":{"repository":`, StdoutTruncated: true}, nil
		case strings.Contains(args, "reviewThreads(first: $limit, after: $after)") && strings.Contains(args, "-F limit=10") && !strings.Contains(args, "-F after="):
			seenLimits = append(seenLimits, "10-p1")
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread-1","isResolved":false,"comments":{"nodes":[{"id":"c1","body":"first","updatedAt":"2026-11-27T10:00:00Z"}],"pageInfo":{"hasNextPage":true,"endCursor":"cc-1"}}}],"pageInfo":{"hasNextPage":true,"endCursor":"cur-1"}}}}}}`}, nil
		case strings.Contains(args, "node(id: $threadId)") && strings.Contains(args, "comments(first: 100, after: $after)") && strings.Contains(args, "-F after=cc-1"):
			seenCommentLimits = append(seenCommentLimits, "100")
			return shell.Result{Stdout: `{"data":{"node":`, StdoutTruncated: true}, nil
		case strings.Contains(args, "node(id: $threadId)") && strings.Contains(args, "comments(first: $limit, after: $after)") && strings.Contains(args, "-F limit=25"):
			seenCommentLimits = append(seenCommentLimits, "25")
			return shell.Result{Stdout: `{"data":{"node":{"comments":{"nodes":[{"id":"c2","body":"","updatedAt":"2026-11-27T10:01:00Z"}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`}, nil
		case strings.Contains(args, "reviewThreads(first: 100, after: $after)") && strings.Contains(args, "-F after=cur-1"):
			seenLimits = append(seenLimits, "100-p2")
			return shell.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread-2","isResolved":true,"comments":{"nodes":[{"id":"c3","body":"second","updatedAt":"2026-11-27T10:02:00Z"}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`}, nil
		default:
			t.Fatalf("unexpected gh args: %q", args)
			return shell.Result{}, nil
		}
	}

	gateway := New(Options{GHPath: "gh", CWD: t.TempDir(), GHRun: runner.run})
	threads, err := gateway.fetchReviewThreads(context.Background(), "acme/looper", 42, "")
	if err != nil {
		t.Fatalf("fetchReviewThreads() error = %v", err)
	}
	if len(threads) != 2 || threads[0]["threadId"] != "thread-1" || threads[1]["threadId"] != "thread-2" {
		t.Fatalf("threads = %#v, want both threads across fallback pagination", threads)
	}
	if threads[0]["threadFingerprint"] != "c1@2026-11-27T10:00:00Z|c2@2026-11-27T10:01:00Z" {
		t.Fatalf("threadFingerprint = %v, want follow-up comment page folded in", threads[0]["threadFingerprint"])
	}
	if !slices.Equal(seenLimits, []string{"100", "25-p1", "10-p1", "100-p2"}) {
		t.Fatalf("seenLimits = %v, want [100 25-p1 10-p1 100-p2]", seenLimits)
	}
	if !slices.Equal(seenCommentLimits, []string{"100", "25"}) {
		t.Fatalf("seenCommentLimits = %v, want [100 25]", seenCommentLimits)
	}
}

func TestIsTransientErrorIgnoresTruncatedCommandOutputEvenWithTransientPayloadText(t *testing.T) {
	t.Parallel()

	truncStdout := &shell.CommandExecutionError{
		Message: "GitHub command output truncated: stdout after 262144 bytes",
		Result: shell.Result{
			Stdout:          `{"reviews":[{"body":"discussing stream error and HTTP 504 in net/http"}]}`,
			StdoutTruncated: true,
		},
	}
	truncStderr := &shell.CommandExecutionError{
		Message: "Command exited with code 1",
		Result: shell.Result{
			ExitCode:        1,
			Stderr:          "Post \"https://api.github.com/graphql\": unexpected EOF",
			StderrTruncated: true,
		},
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "stdout truncated", err: truncStdout},
		{name: "stderr truncated", err: truncStderr},
		{name: "wrapped in TransientError", err: &TransientError{Err: truncStdout}},
		{name: "wrapped stderr in TransientError", err: &TransientError{Err: truncStderr}},
		{name: "fmt wrapped", err: fmt.Errorf("fetch failed: %w", truncStdout)},
		{name: "joined", err: errors.Join(errors.New("outer"), truncStdout)},
		{name: "explicit truncation message in TransientError", err: &TransientError{Err: errors.New("GitHub command output truncated: stdout after 262144 bytes")}},
	} {
		if !IsCommandOutputTruncated(tc.err) {
			t.Fatalf("%s: IsCommandOutputTruncated(err) = false, want true", tc.name)
		}
		if IsTransientError(tc.err) {
			t.Fatalf("%s: IsTransientError(err) = true, want false", tc.name)
		}
	}

	genuineTransient := &TransientError{Err: &shell.CommandExecutionError{
		Message: "Command exited with code 1",
		Result:  shell.Result{ExitCode: 1, Stderr: "HTTP 504"},
	}}
	if IsCommandOutputTruncated(genuineTransient) {
		t.Fatal("IsCommandOutputTruncated(genuine transient) = true, want false")
	}
	if !IsTransientError(genuineTransient) {
		t.Fatal("IsTransientError(genuine transient) = false, want true")
	}
}

func TestReviewThreadsSummaryJQPreservesFixerRepliesAndBlanksHumanReplies(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	const (
		rootBody    = "Please fix nil check <!-- looper:stamp v=1 -->"
		humanBody   = "Agreed, let me take another look at that branch."
		declineBody = "Declined <!-- looper-fixer-reply-declined thread:t1 fingerprint:deadbeef -->"
	)

	rawPayload, err := json.Marshal(map[string]any{
		"data": map[string]any{
			"repository": map[string]any{
				"pullRequest": map[string]any{
					"reviewThreads": map[string]any{
						"pageInfo": map[string]any{
							"hasNextPage": true,
							"endCursor":   "thread-cursor-1",
						},
						"nodes": []map[string]any{
							{
								"id":         "t1",
								"isResolved": false,
								"path":       "internal/app.go",
								"line":       42,
								"comments": map[string]any{
									"pageInfo": map[string]any{
										"hasNextPage": true,
										"endCursor":   "comment-cursor-1",
									},
									"nodes": []map[string]any{
										{
											"id":        "c1",
											"body":      rootBody,
											"updatedAt": "2026-11-27T10:00:00Z",
											"author":    map[string]any{"login": "reviewer-bot"},
											"url":       "https://github.com/acme/looper/pull/42#discussion_r1",
											"path":      "internal/app.go",
											"line":      42,
										},
										{
											"id":        "c2",
											"body":      humanBody,
											"updatedAt": "2026-11-27T10:01:00Z",
											"author":    map[string]any{"login": "alice"},
										},
										{
											"id":        "c3",
											"body":      declineBody,
											"updatedAt": "2026-11-27T10:02:00Z",
											"author":    map[string]any{"login": "looper-bot"},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal GraphQL reviewThreads payload: %v", err)
	}

	cmd := exec.Command(jqPath, "-c", reviewThreadsSummaryJQ)
	cmd.Stdin = strings.NewReader(string(rawPayload))
	projected, err := cmd.Output()
	if err != nil {
		t.Fatalf("jq execution failed: %v", err)
	}

	threadNodes, cursor, hasNextPage, err := decodeReviewThreadsResponse(string(projected))
	if err != nil {
		t.Fatalf("decodeReviewThreadsResponse() error = %v", err)
	}
	if !hasNextPage || cursor != "thread-cursor-1" {
		t.Fatalf("decodeReviewThreadsResponse() pageInfo = (%q, %v), want (thread-cursor-1, true)", cursor, hasNextPage)
	}
	if len(threadNodes) != 1 {
		t.Fatalf("len(threadNodes) = %d, want 1", len(threadNodes))
	}

	thread, _ := threadNodes[0].(map[string]any)
	if asString(thread["id"]) != "t1" || asBool(thread["isResolved"]) || asString(thread["path"]) != "internal/app.go" || asInt64(thread["line"]) != 42 {
		t.Fatalf("projected thread metadata = %#v, want t1 unresolved internal/app.go:42", thread)
	}

	comments, _ := thread["comments"].(map[string]any)
	commentsPageInfo, _ := comments["pageInfo"].(map[string]any)
	if !asBool(commentsPageInfo["hasNextPage"]) || asString(commentsPageInfo["endCursor"]) != "comment-cursor-1" {
		t.Fatalf("comments pageInfo = %#v, want hasNextPage=true endCursor=comment-cursor-1", commentsPageInfo)
	}

	commentNodes, _ := comments["nodes"].([]any)
	if len(commentNodes) != 3 {
		t.Fatalf("len(comments.nodes) = %d, want 3", len(commentNodes))
	}

	root, _ := commentNodes[0].(map[string]any)
	if asString(root["id"]) != "c1" || asString(root["body"]) != rootBody || asString(root["updatedAt"]) != "2026-11-27T10:00:00Z" || extractAuthor(root["author"]) != "reviewer-bot" || asString(root["url"]) != "https://github.com/acme/looper/pull/42#discussion_r1" || asString(root["path"]) != "internal/app.go" || asInt64(root["line"]) != 42 {
		t.Fatalf("projected root comment = %#v, want full metadata and body preserved", root)
	}

	human, _ := commentNodes[1].(map[string]any)
	humanProjectedBody, hasHumanBody := human["body"].(string)
	if !hasHumanBody || humanProjectedBody != "" || asString(human["id"]) != "c2" || asString(human["updatedAt"]) != "2026-11-27T10:01:00Z" || extractAuthor(human["author"]) != "alice" {
		t.Fatalf("projected human reply = %#v, want blank body with id/updatedAt/author preserved", human)
	}

	decline, _ := commentNodes[2].(map[string]any)
	if asString(decline["id"]) != "c3" || asString(decline["body"]) != declineBody || asString(decline["updatedAt"]) != "2026-11-27T10:02:00Z" || extractAuthor(decline["author"]) != "looper-bot" {
		t.Fatalf("projected looper decline reply = %#v, want decline body and metadata preserved", decline)
	}

	wantFingerprint := "c1@2026-11-27T10:00:00Z|c2@2026-11-27T10:01:00Z"
	gotFingerprint := reviewThreadFingerprintFromNodes("t1", commentNodes, "looper-bot")
	if gotFingerprint != wantFingerprint {
		t.Fatalf("reviewThreadFingerprintFromNodes() = %q, want %q", gotFingerprint, wantFingerprint)
	}
	if withoutDecline := reviewThreadFingerprintFromNodes("t1", commentNodes[:2], "looper-bot"); gotFingerprint != withoutDecline {
		t.Fatalf("reviewThreadFingerprintFromNodes(with decline) = %q, without decline = %q, want decline reply excluded", gotFingerprint, withoutDecline)
	}
}

func TestReviewThreadSummaryCommentsJQCompactsFollowUpPagesAboveShellCap(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	dir := t.TempDir()
	const (
		replyMarker   = "Fixed! <!-- looper-fixer-reply commit:abc123 -->"
		declineMarker = "Won't fix <!-- looper-fixer-reply-declined thread:t1 fingerprint:fp1 -->"
	)
	page1Payload, err := json.Marshal(map[string]any{
		"data": map[string]any{
			"repository": map[string]any{
				"pullRequest": map[string]any{
					"reviewThreads": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
						"nodes": []map[string]any{{
							"id":         "t1",
							"isResolved": false,
							"path":       "app.go",
							"line":       10,
							"comments": map[string]any{
								"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "cc-1"},
								"nodes": []map[string]any{{
									"id":        "c1",
									"body":      "Root review finding",
									"updatedAt": "2026-11-27T10:00:00Z",
									"author":    map[string]any{"login": "reviewer"},
								}},
							},
						}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal page1: %v", err)
	}
	// Follow-up comment page exceeds 256 KiB before jq compaction due to verbose human replies.
	followupNodes := make([]map[string]any, 0, 52)
	for i := 0; i < 50; i++ {
		followupNodes = append(followupNodes, map[string]any{
			"id":        fmt.Sprintf("ch-%d", i),
			"body":      fmt.Sprintf("Human reply %d: %s", i, strings.Repeat("h", 6000)),
			"updatedAt": fmt.Sprintf("2026-11-27T10:%02d:00Z", i+1),
			"author":    map[string]any{"login": "alice"},
		})
	}
	followupNodes = append(followupNodes,
		map[string]any{"id": "cf-1", "body": replyMarker, "updatedAt": "2026-11-27T11:00:00Z", "author": map[string]any{"login": "looper-bot"}},
		map[string]any{"id": "cd-1", "body": declineMarker, "updatedAt": "2026-11-27T11:01:00Z", "author": map[string]any{"login": "looper-bot"}},
	)
	page2Payload, err := json.Marshal(map[string]any{
		"data": map[string]any{
			"node": map[string]any{
				"comments": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
					"nodes":    followupNodes,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal page2: %v", err)
	}
	if len(page2Payload) <= 256*1024 {
		t.Fatalf("page2Payload bytes = %d, want > 262144", len(page2Payload))
	}

	fullThreadPayload, err := json.Marshal(map[string]any{
		"data": map[string]any{
			"node": map[string]any{
				"id":         "t1",
				"isResolved": false,
				"comments": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
					"nodes": []map[string]any{{
						"id":        "c2",
						"body":      "Full human reply for ViewReviewThread",
						"updatedAt": "2026-11-27T10:05:00Z",
						"author":    map[string]any{"login": "alice"},
					}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal full thread: %v", err)
	}

	p1Path := filepath.Join(dir, "threads.json")
	p2Path := filepath.Join(dir, "comments.json")
	fullPath := filepath.Join(dir, "fullthread.json")
	for path, data := range map[string][]byte{p1Path: page1Payload, p2Path: page2Payload, fullPath: fullThreadPayload} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	ghScript := filepath.Join(dir, "gh")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
if [ "$1 $2" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
jq_expr=""
query=""
is_after=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--jq" ]; then
    jq_expr="$arg"
  fi
  case "$arg" in
    query=*) query="$arg" ;;
    after=*) is_after="yes" ;;
  esac
  prev="$arg"
done
target=%q
case "$query" in
  *"PullRequestReviewThread"*)
    if [ -n "$is_after" ]; then
      target=%q
    else
      target=%q
    fi
    ;;
esac
if [ -n "$jq_expr" ]; then
  exec %q -c "$jq_expr" "$target"
fi
exec cat "$target"
`, p1Path, p2Path, fullPath, jqPath)
	if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
		t.Fatalf("write gh script: %v", err)
	}

	gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})
	threads, err := gateway.fetchReviewThreads(context.Background(), "acme/looper", 42, dir)
	if err != nil {
		t.Fatalf("fetchReviewThreads() with oversized follow-up comments error = %v", err)
	}
	if len(threads) != 1 || threads[0]["body"] != "Root review finding" {
		t.Fatalf("threads = %#v, want 1 thread with root body intact", threads)
	}
	// Fingerprint includes c1 + all 50 human replies, while excluding cf-1 (looper-fixer-reply) and cd-1 (authenticated declined).
	fp := asString(threads[0]["threadFingerprint"])
	if !strings.HasPrefix(fp, "c1@2026-11-27T10:00:00Z|ch-0@") || strings.Contains(fp, "cf-1") || strings.Contains(fp, "cd-1") {
		t.Fatalf("threadFingerprint = %q, want root+human ids and excluded fixer/decline replies", fp)
	}

	// Verify ViewReviewThread keeps complete human reply bodies uncompacted.
	fullThread, err := gateway.ViewReviewThread(context.Background(), ViewReviewThreadInput{ThreadID: "t1", CWD: dir})
	if err != nil {
		t.Fatalf("ViewReviewThread() error = %v", err)
	}
	if len(fullThread.Comments) != 1 || fullThread.Comments[0].Body != "Full human reply for ViewReviewThread" {
		t.Fatalf("ViewReviewThread() Comments = %#v, want full uncompacted reply body", fullThread.Comments)
	}
}

func TestGatewayFetchReviewThreadsFailsExplicitlyOnOversizedIndividualPreservedBody(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	// Approach A boundary: even with --jq compaction and page-size fallback down
	// to limit=1, a single preserved body (root comment or looper marker reply)
	// larger than shell.Run's 256 KiB buffer must NOT be silently capped in jq;
	// it must fail loudly with a non-transient CommandOutputTruncated error.
	cases := []struct {
		name           string
		oversizedRoot  bool
		followupMarker bool
	}{
		{name: "oversized root comment body", oversizedRoot: true},
		{name: "oversized looper marker reply on initial page", oversizedRoot: false, followupMarker: false},
		{name: "oversized looper decline reply on follow-up comment page", oversizedRoot: false, followupMarker: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			giantText := strings.Repeat("G", 270*1024)
			rootBody := "short root"
			var replies []map[string]any
			page1HasMore := false
			if tc.oversizedRoot {
				rootBody = giantText
			} else if !tc.followupMarker {
				replies = []map[string]any{{
					"id":        "c-marker",
					"body":      "<!-- looper-fixer-reply commit:abc -->\n" + giantText,
					"updatedAt": "2026-11-27T10:01:00Z",
					"author":    map[string]any{"login": "looper-bot"},
				}}
			} else {
				page1HasMore = true
			}
			nodes := append([]map[string]any{{
				"id":        "c1",
				"body":      rootBody,
				"updatedAt": "2026-11-27T10:00:00Z",
				"author":    map[string]any{"login": "reviewer"},
			}}, replies...)

			threadsJSON, err := json.Marshal(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"reviewThreads": map[string]any{
								"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
								"nodes": []map[string]any{{
									"id":         "t1",
									"isResolved": false,
									"comments": map[string]any{
										"pageInfo": map[string]any{"hasNextPage": page1HasMore, "endCursor": "cc-1"},
										"nodes":    nodes,
									},
								}},
							},
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("marshal threadsJSON: %v", err)
			}
			followupJSON, err := json.Marshal(map[string]any{
				"data": map[string]any{
					"node": map[string]any{
						"comments": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
							"nodes": []map[string]any{{
								"id":        "c-decline",
								"body":      "<!-- looper-fixer-reply-declined thread:t1 fingerprint:fp1 -->\n" + giantText,
								"updatedAt": "2026-11-27T10:02:00Z",
								"author":    map[string]any{"login": "looper-bot"},
							}},
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("marshal followupJSON: %v", err)
			}

			threadsPath := filepath.Join(dir, "threads.json")
			followupPath := filepath.Join(dir, "followup.json")
			limitsPath := filepath.Join(dir, "limits.log")
			if err := os.WriteFile(threadsPath, threadsJSON, 0o600); err != nil {
				t.Fatalf("write threadsJSON: %v", err)
			}
			if err := os.WriteFile(followupPath, followupJSON, 0o600); err != nil {
				t.Fatalf("write followupJSON: %v", err)
			}

			ghScript := filepath.Join(dir, "gh")
			script := fmt.Sprintf(`#!/bin/sh
set -eu
if [ "$1 $2" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
jq_expr=""
limit="default"
is_after=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--jq" ]; then
    jq_expr="$arg"
  fi
  case "$arg" in
    limit=*) limit="${arg#limit=}" ;;
    after=*) is_after="yes" ;;
  esac
  prev="$arg"
done
printf '%%s:%%s\n' "${is_after:-p1}" "$limit" >> %q
target=%q
if [ -n "$is_after" ]; then
  target=%q
fi
exec %q -c "$jq_expr" "$target"
`, limitsPath, threadsPath, followupPath, jqPath)
			if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
				t.Fatalf("write gh script: %v", err)
			}

			gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})
			_, fetchErr := gateway.fetchReviewThreads(context.Background(), "acme/looper", 42, dir)
			if !IsCommandOutputTruncated(fetchErr) {
				t.Fatalf("fetchReviewThreads() err = %v, want IsCommandOutputTruncated=true", fetchErr)
			}
			if IsTransientError(fetchErr) {
				t.Fatalf("IsTransientError(%v) = true, want false for oversized preserved body", fetchErr)
			}
			// Verify jq itself did not silently cap or drop the oversized preserved body.
			wantExpr := reviewThreadsSummaryJQ
			wantInputPath := filepath.Join(dir, "threads.json")
			if tc.followupMarker {
				wantExpr = reviewThreadSummaryCommentsJQ
				wantInputPath = filepath.Join(dir, "followup.json")
			}
			jqOut, jqErr := exec.Command(jqPath, "-c", wantExpr, wantInputPath).Output()
			if jqErr != nil || len(jqOut) <= len(giantText) {
				t.Fatalf("direct jq output len=%d err=%v, want complete un-capped >%d byte body preserved", len(jqOut), jqErr, len(giantText))
			}
			limitsLog, err := os.ReadFile(limitsPath)
			if err != nil {
				t.Fatalf("read limits log: %v", err)
			}
			for _, wantLimit := range []string{"default", "25", "10", "5", "1"} {
				if !strings.Contains(string(limitsLog), wantLimit) {
					t.Fatalf("limits log = %q, want adaptive backoff step %q before failing", string(limitsLog), wantLimit)
				}
			}
		})
	}
}

func TestGatewayFetchReviewThreadsAdaptiveInnerCommentBackoff(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	dir := t.TempDir()
	// Build one thread where the root comment + 28 preserved fixer-reply markers
	// exceed 256 KiB at comments(first: 100) and comments(first: 25), but fit once
	// adaptive inner backoff steps down to (threadLimit=1, commentLimit=10) at
	// the exact same outer cursor before continuing from endCursor.
	rootComment := map[string]any{
		"id":        "c0",
		"body":      "Root finding:\n" + strings.Repeat("r", 120*1024),
		"updatedAt": "2026-11-27T10:00:00Z",
		"url":       "https://github.com/acme/looper/pull/42#discussion_r0",
		"path":      "main.go",
		"line":      7,
		"author":    map[string]any{"login": "looper-bot"},
	}
	replies := make([]map[string]any, 0, 29)
	for i := 1; i <= 29; i++ {
		if i == 2 || i == 15 || i == 25 {
			replies = append(replies, map[string]any{
				"id":        fmt.Sprintf("ch-%d", i),
				"body":      fmt.Sprintf("Human note %d\n%s", i, strings.Repeat("h", 4096)),
				"updatedAt": fmt.Sprintf("2026-11-27T10:%02d:00Z", i),
				"author":    map[string]any{"login": "alice"},
			})
			continue
		}
		replies = append(replies, map[string]any{
			"id":        fmt.Sprintf("cm-%d", i),
			"body":      fmt.Sprintf("<!-- LOOPER-FIXER-REPLY-DECLINED thread:t1 fingerprint:fp1 -->\n%s", strings.Repeat("m", 12*1024)),
			"updatedAt": fmt.Sprintf("2026-11-27T10:%02d:00Z", i),
			"author":    map[string]any{"login": "looper-bot"},
		})
	}
	allComments := append([]map[string]any{rootComment}, replies...)

	writePage := func(name string, comments []map[string]any, commentHasMore bool, commentCursor string) string {
		payload, marshalErr := json.Marshal(map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"reviewThreads": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
							"nodes": []map[string]any{{
								"id":         "t1",
								"isResolved": false,
								"path":       "main.go",
								"line":       7,
								"comments": map[string]any{
									"pageInfo": map[string]any{"hasNextPage": commentHasMore, "endCursor": commentCursor},
									"nodes":    comments,
								},
							}},
						},
					},
				},
			},
		})
		if marshalErr != nil {
			t.Fatalf("marshal %s: %v", name, marshalErr)
		}
		p := filepath.Join(dir, name)
		if writeErr := os.WriteFile(p, payload, 0o600); writeErr != nil {
			t.Fatalf("write %s: %v", name, writeErr)
		}
		return p
	}
	writeFollowup := func(name string, comments []map[string]any, hasMore bool, endCursor string) string {
		payload, marshalErr := json.Marshal(map[string]any{
			"data": map[string]any{
				"node": map[string]any{
					"comments": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": hasMore, "endCursor": endCursor},
						"nodes":    comments,
					},
				},
			},
		})
		if marshalErr != nil {
			t.Fatalf("marshal %s: %v", name, marshalErr)
		}
		p := filepath.Join(dir, name)
		if writeErr := os.WriteFile(p, payload, 0o600); writeErr != nil {
			t.Fatalf("write %s: %v", name, writeErr)
		}
		return p
	}

	pDefault := writePage("threads_all.json", allComments, false, "")
	pC25 := writePage("threads_c25.json", allComments[:25], true, "cc-24")
	pC10 := writePage("threads_c10.json", allComments[:10], true, "cc-9")
	f1 := writeFollowup("follow_1.json", allComments[10:20], true, "cc-19")
	f2 := writeFollowup("follow_2.json", allComments[20:], false, "")
	callsLogPath := filepath.Join(dir, "calls.log")

	ghScript := filepath.Join(dir, "gh")
	script := fmt.Sprintf(`#!/bin/sh
set -eu
if [ "$1 $2" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
jq_expr=""
query=""
tlimit="default"
climit="default"
after=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--jq" ]; then
    jq_expr="$arg"
  fi
  case "$arg" in
    query=*) query="$arg" ;;
    limit=*) tlimit="${arg#limit=}" ;;
    commentLimit=*) climit="${arg#commentLimit=}" ;;
    after=*) after="${arg#after=}" ;;
  esac
  prev="$arg"
done
case "$query" in
  *"reviewThreads("*)
    printf 'threads:t=%%s:c=%%s:after=%%s\n' "$tlimit" "$climit" "$after" >> %q
    target=%q
    if [ "$climit" = "25" ]; then
      target=%q
    elif [ "$climit" = "10" ]; then
      target=%q
    fi
    ;;
  *"node(id:"*)
    printf 'comments:c=%%s:after=%%s\n' "$climit" "$after" >> %q
    target=%q
    if [ "$after" = "cc-19" ]; then
      target=%q
    fi
    ;;
  *)
    printf 'unexpected query: %%s\n' "$query" >&2
    exit 2
    ;;
esac
exec %q -c "$jq_expr" "$target"
`, callsLogPath, pDefault, pC25, pC10, callsLogPath, f1, f2, jqPath)
	if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
		t.Fatalf("write gh script: %v", err)
	}

	gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})
	threads, err := gateway.fetchReviewThreads(context.Background(), "acme/looper", 42, dir)
	if err != nil {
		t.Fatalf("fetchReviewThreads() with inner comment backoff error = %v", err)
	}
	if len(threads) != 1 || asString(threads[0]["threadId"]) != "t1" {
		t.Fatalf("threads = %#v, want 1 thread t1", threads)
	}
	if !strings.HasPrefix(asString(threads[0]["body"]), "Root finding:\n") {
		t.Fatalf("root body lost after inner comment backoff")
	}
	wantFP := "c0@2026-11-27T10:00:00Z|ch-2@2026-11-27T10:02:00Z|ch-15@2026-11-27T10:15:00Z|ch-25@2026-11-27T10:25:00Z"
	if gotFP := asString(threads[0]["threadFingerprint"]); gotFP != wantFP {
		t.Fatalf("threadFingerprint = %q, want %q (all human replies across all pages without skips/duplicates, declined markers excluded)", gotFP, wantFP)
	}

	callsBytes, err := os.ReadFile(callsLogPath)
	if err != nil {
		t.Fatalf("read calls log: %v", err)
	}
	gotCalls := strings.TrimSpace(string(callsBytes))
	wantCalls := strings.Join([]string{
		"threads:t=default:c=default:after=",
		"threads:t=25:c=default:after=",
		"threads:t=10:c=default:after=",
		"threads:t=5:c=default:after=",
		"threads:t=1:c=default:after=",
		"threads:t=1:c=25:after=",
		"threads:t=1:c=10:after=",
		"comments:c=default:after=cc-9",
		"comments:c=default:after=cc-19",
	}, "\n")
	if gotCalls != wantCalls {
		t.Fatalf("call sequence =\n%s\nwant:\n%s", gotCalls, wantCalls)
	}
}

func TestGatewayFetchReviewThreadsStopsWhenHasNextCommentPageHasEmptyCursor(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	writeJSON := func(t *testing.T, dir, name string, payload any) string {
		t.Helper()
		raw, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			t.Fatalf("marshal %s: %v", name, marshalErr)
		}
		p := filepath.Join(dir, name)
		if writeErr := os.WriteFile(p, raw, 0o600); writeErr != nil {
			t.Fatalf("write %s: %v", name, writeErr)
		}
		return p
	}

	t.Run("initial comment page", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		payloadPath := writeJSON(t, dir, "threads.json", map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"reviewThreads": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
							"nodes": []map[string]any{{
								"id":         "t1",
								"isResolved": false,
								"path":       "main.go",
								"line":       12,
								"comments": map[string]any{
									"pageInfo": map[string]any{"hasNextPage": true, "endCursor": ""},
									"nodes": []map[string]any{{
										"id":        "c1",
										"body":      "Root finding",
										"updatedAt": "2026-11-27T10:00:00Z",
										"author":    map[string]any{"login": "looper-bot"},
									}},
								},
							}},
						},
					},
				},
			},
		})
		callsPath := filepath.Join(dir, "calls.log")
		ghScript := filepath.Join(dir, "gh")
		script := fmt.Sprintf(`#!/bin/sh
set -eu
if [ "$1 $2" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
printf 'graphql\n' >> %q
jq_expr=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--jq" ]; then
    jq_expr="$arg"
  fi
  prev="$arg"
done
case "$*" in
  *"node(id:"*)
    printf 'unexpected follow-up comment query with empty cursor\n' >&2
    exit 2
    ;;
esac
exec %q -c "$jq_expr" %q
`, callsPath, jqPath, payloadPath)
		if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
			t.Fatalf("write gh script: %v", err)
		}

		gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})
		threads, fetchErr := gateway.fetchReviewThreads(context.Background(), "acme/looper", 42, dir)
		if fetchErr == nil || !strings.Contains(fetchErr.Error(), "hasNextPage=true with empty endCursor") {
			t.Fatalf("fetchReviewThreads() error = %v, want explicit empty endCursor pagination error", fetchErr)
		}
		if threads != nil {
			t.Fatalf("fetchReviewThreads() threads = %#v, want nil on incomplete pagination error", threads)
		}
		calls, readErr := os.ReadFile(callsPath)
		if readErr != nil {
			t.Fatalf("read calls: %v", readErr)
		}
		if strings.Count(string(calls), "graphql\n") != 1 {
			t.Fatalf("graphql calls = %q, want exactly 1 (no follow-up comment request)", string(calls))
		}
	})

	t.Run("follow-up comment page", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		threadsPath := writeJSON(t, dir, "threads.json", map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"reviewThreads": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
							"nodes": []map[string]any{{
								"id":         "t1",
								"isResolved": false,
								"path":       "main.go",
								"line":       12,
								"comments": map[string]any{
									"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "cc-1"},
									"nodes": []map[string]any{{
										"id":        "c1",
										"body":      "Root finding",
										"updatedAt": "2026-11-27T10:00:00Z",
										"author":    map[string]any{"login": "looper-bot"},
									}},
								},
							}},
						},
					},
				},
			},
		})
		followupPath := writeJSON(t, dir, "followup.json", map[string]any{
			"data": map[string]any{
				"node": map[string]any{
					"comments": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": true, "endCursor": ""},
						"nodes": []map[string]any{{
							"id":        "c2",
							"body":      "Human reply",
							"updatedAt": "2026-11-27T10:01:00Z",
							"author":    map[string]any{"login": "alice"},
						}},
					},
				},
			},
		})
		callsPath := filepath.Join(dir, "calls.log")
		ghScript := filepath.Join(dir, "gh")
		script := fmt.Sprintf(`#!/bin/sh
set -eu
if [ "$1 $2" = "api user" ]; then
  printf 'looper-bot\n'
  exit 0
fi
jq_expr=""
after=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--jq" ]; then
    jq_expr="$arg"
  fi
  case "$arg" in
    after=*) after="${arg#after=}" ;;
  esac
  prev="$arg"
done
target=%q
case "$*" in
  *"node(id:"*)
    printf 'comments:after=%%s\n' "$after" >> %q
    if [ -z "$after" ]; then
      printf 'unexpected empty after cursor\n' >&2
      exit 2
    fi
    target=%q
    ;;
  *)
    printf 'threads\n' >> %q
    ;;
esac
exec %q -c "$jq_expr" "$target"
`, threadsPath, callsPath, followupPath, callsPath, jqPath)
		if err := os.WriteFile(ghScript, []byte(script), 0o700); err != nil {
			t.Fatalf("write gh script: %v", err)
		}

		gateway := New(Options{GHPath: ghScript, CWD: dir, GHRun: shell.Run})
		threads, fetchErr := gateway.fetchReviewThreads(context.Background(), "acme/looper", 42, dir)
		if fetchErr == nil || !strings.Contains(fetchErr.Error(), "hasNextPage=true with empty endCursor") {
			t.Fatalf("fetchReviewThreads() error = %v, want explicit empty endCursor pagination error", fetchErr)
		}
		if threads != nil {
			t.Fatalf("fetchReviewThreads() threads = %#v, want nil on incomplete pagination error", threads)
		}
		calls, readErr := os.ReadFile(callsPath)
		if readErr != nil {
			t.Fatalf("read calls: %v", readErr)
		}
		wantCalls := "threads\ncomments:after=cc-1"
		if strings.TrimSpace(string(calls)) != wantCalls {
			t.Fatalf("calls = %q, want %q (stop before second follow-up request with empty cursor)", strings.TrimSpace(string(calls)), wantCalls)
		}
	})
}

func TestJQReviewThreadsSummaryAndCommentsPreserveCaseInsensitiveFixerMarkers(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	runJQ := func(expr string, fixture any) map[string]any {
		t.Helper()
		raw, marshalErr := json.Marshal(fixture)
		if marshalErr != nil {
			t.Fatalf("marshal fixture: %v", marshalErr)
		}
		cmd := exec.Command(jqPath, "-c", expr)
		cmd.Stdin = strings.NewReader(string(raw))
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("jq failed: %v\noutput: %s", runErr, string(out))
		}
		var decoded map[string]any
		if unmarshalErr := json.Unmarshal(out, &decoded); unmarshalErr != nil {
			t.Fatalf("unmarshal jq output: %v\noutput: %s", unmarshalErr, string(out))
		}
		return decoded
	}

	declinedUpper := "<!-- LOOPER-FIXER-REPLY-DECLINED thread:t1 fingerprint:deadbeef -->\nCannot safely apply"
	fixerMixed := "<!-- Looper-Fixer-Reply thread:t1 fingerprint:deadbeef -->\nApplied fix"

	summaryOut := runJQ(reviewThreadsSummaryJQ, map[string]any{
		"data": map[string]any{
			"repository": map[string]any{
				"pullRequest": map[string]any{
					"reviewThreads": map[string]any{
						"nodes": []map[string]any{{
							"id": "t1",
							"comments": map[string]any{
								"nodes": []map[string]any{
									{"id": "c0", "body": "Root finding", "updatedAt": "2026-11-27T10:00:00Z"},
									{"id": "c1", "body": "Ordinary human reply", "updatedAt": "2026-11-27T10:01:00Z"},
									{"id": "c2", "body": declinedUpper, "updatedAt": "2026-11-27T10:02:00Z"},
									{"id": "c3", "body": fixerMixed, "updatedAt": "2026-11-27T10:03:00Z"},
								},
							},
						}},
					},
				},
			},
		},
	})
	summaryNodes := summaryOut["data"].(map[string]any)["repository"].(map[string]any)["pullRequest"].(map[string]any)["reviewThreads"].(map[string]any)["nodes"].([]any)
	cNodes := summaryNodes[0].(map[string]any)["comments"].(map[string]any)["nodes"].([]any)
	if got := cNodes[0].(map[string]any)["body"]; got != "Root finding" {
		t.Fatalf("summary root body = %#v, want Root finding", got)
	}
	if got := cNodes[1].(map[string]any)["body"]; got != "" {
		t.Fatalf("summary human body = %#v, want blanked", got)
	}
	if got := cNodes[2].(map[string]any)["body"]; got != declinedUpper {
		t.Fatalf("summary uppercase decline marker body = %#v, want %q", got, declinedUpper)
	}
	if got := cNodes[3].(map[string]any)["body"]; got != fixerMixed {
		t.Fatalf("summary mixed-case fixer marker body = %#v, want %q", got, fixerMixed)
	}

	followupOut := runJQ(reviewThreadSummaryCommentsJQ, map[string]any{
		"data": map[string]any{
			"node": map[string]any{
				"comments": map[string]any{
					"nodes": []map[string]any{
						{"id": "c4", "body": "Another human reply", "updatedAt": "2026-11-27T10:04:00Z"},
						{"id": "c5", "body": declinedUpper, "updatedAt": "2026-11-27T10:05:00Z"},
					},
				},
			},
		},
	})
	followupNodes := followupOut["data"].(map[string]any)["node"].(map[string]any)["comments"].(map[string]any)["nodes"].([]any)
	if got := followupNodes[0].(map[string]any)["body"]; got != "" {
		t.Fatalf("followup human body = %#v, want blanked", got)
	}
	if got := followupNodes[1].(map[string]any)["body"]; got != declinedUpper {
		t.Fatalf("followup uppercase decline marker body = %#v, want %q", got, declinedUpper)
	}
}

func TestJQEdgeCasesNullMissingFieldsAndSlurpArrays(t *testing.T) {
	t.Parallel()
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Skipf("jq not installed: %v", err)
	}

	runJQBytes := func(expr string, inputJSON string) []byte {
		t.Helper()
		cmd := exec.Command(jqPath, "-c", expr)
		cmd.Stdin = strings.NewReader(inputJSON)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("jq %q on %s failed: %v\noutput: %s", expr, inputJSON, runErr, string(out))
		}
		return out
	}

	// Verify pullRequestViewJQFilter tolerates null/missing nested fields and
	// preserves every unrelated PR field intact.
	viewExpr := pullRequestViewJQFilter([]string{"id", "title", "reviews", "statusCheckRollup", "author"})
	viewOut := runJQBytes(viewExpr, `{"id":"PR_1","title":"Null safe","author":null,"reviews":null,"statusCheckRollup":null}`)
	var viewDecoded map[string]any
	if err := json.Unmarshal(viewOut, &viewDecoded); err != nil {
		t.Fatalf("unmarshal viewOut: %v\nraw: %s", err, string(viewOut))
	}
	if viewDecoded["id"] != "PR_1" || viewDecoded["title"] != "Null safe" {
		t.Fatalf("viewDecoded = %#v, want preserved id/title", viewDecoded)
	}
	if reviews, ok := viewDecoded["reviews"].([]any); !ok || len(reviews) != 0 {
		t.Fatalf("viewDecoded[reviews] = %#v, want empty slice", viewDecoded["reviews"])
	}
	if checks, ok := viewDecoded["statusCheckRollup"].([]any); !ok || len(checks) != 0 {
		t.Fatalf("viewDecoded[statusCheckRollup] = %#v, want empty slice", viewDecoded["statusCheckRollup"])
	}

	// Verify null/empty/flat/nested --slurp outputs against marker and review projections.
	for _, tc := range []struct {
		name      string
		input     string
		wantCount int
	}{
		{name: "literal null", input: `null`, wantCount: 0},
		{name: "empty array", input: `[]`, wantCount: 0},
		{name: "nested empty page", input: `[[]]`, wantCount: 0},
		{name: "nested empty and null page", input: `[[], null]`, wantCount: 0},
		{name: "flat single page", input: `[{"id":1,"state":"COMMENTED","body":"<!-- looper:review id:1 -->\nhi","user":{"login":"bot"}},{"id":2,"state":"COMMENTED","body":"human","user":null}]`, wantCount: 1},
		{name: "nested slurp pages", input: `[[],[{"id":1,"state":"COMMENTED","body":"<!-- looper:review id:1 -->\nhi","user":{"login":"bot"}}],[{"id":2,"state":"APPROVED","body":"plain"}]]`, wantCount: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			markerOut := runJQBytes(findReviewMarkerReviewsJQ, tc.input)
			var markers []map[string]any
			if err := json.Unmarshal(markerOut, &markers); err != nil {
				t.Fatalf("unmarshal markers: %v\nraw: %s", err, string(markerOut))
			}
			if len(markers) != tc.wantCount {
				t.Fatalf("findReviewMarkerReviewsJQ len = %d, want %d (raw: %s)", len(markers), tc.wantCount, string(markerOut))
			}

			reviewsOut := runJQBytes(listPullRequestReviewsJQ, tc.input)
			var reviews []map[string]any
			if err := json.Unmarshal(reviewsOut, &reviews); err != nil {
				t.Fatalf("unmarshal reviews: %v\nraw: %s", err, string(reviewsOut))
			}
			if tc.wantCount > 0 && len(reviews) != 2 {
				t.Fatalf("listPullRequestReviewsJQ len = %d, want 2 (raw: %s)", len(reviews), string(reviewsOut))
			}
			if tc.wantCount == 0 && len(reviews) != 0 {
				t.Fatalf("listPullRequestReviewsJQ len = %d, want 0 (raw: %s)", len(reviews), string(reviewsOut))
			}
		})
	}
}
