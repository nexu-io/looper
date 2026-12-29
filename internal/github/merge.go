package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// Queues and auto-merge exist only in GraphQL. The transport lets through exactly these texts;
// which pull request they are about is checked by mergeable. Looper takes auto-merge back but never
// asks for it: GitHub keeps it on when a new commit arrives, and could merge that one unreviewed.
const (
	queryMerge = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$number){
id state baseRefName headRefOid isMergeQueueEnabled autoMergeRequest{enabledAt} mergeQueueEntry{id}}}}`
	queryAgreed = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$number){
author{login} comments(last:100){nodes{author{login} createdAt}} latestOpinionatedReviews(first:100,writersOnly:true){nodes{state author{__typename} commit{oid}}}}}}`
	mutEnqueue = `mutation($id:ID!,$head:GitObjectID!){enqueuePullRequest(input:{pullRequestId:$id,expectedHeadOid:$head}){clientMutationId}}`
	mutDequeue = `mutation($id:ID!){dequeuePullRequest(input:{id:$id}){clientMutationId}}`
	mutNoAuto  = `mutation($id:ID!){disablePullRequestAutoMerge(input:{pullRequestId:$id}){clientMutationId}}`
)

const graphQLPath = "/graphql"

type graphQLRepoKey struct{}

// graphQLRepo is the owner/repo a GraphQL request is about. Its URL does not say, and both the
// App's identity and the write guard depend on it.
func graphQLRepo(ctx context.Context) string {
	slug, _ := ctx.Value(graphQLRepoKey{}).(string)
	return slug
}

// ErrRefused is an answer that asking again will not change.
var ErrRefused = errors.New("refused")

func (c *Client) graphQL(ctx context.Context, slug, query string, vars map[string]any, out any) error {
	req, err := c.writeGH.NewRequest(http.MethodPost, "graphql", map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	var res struct {
		Data   json.RawMessage
		Errors []struct{ Type, Message string }
	}
	if _, err := c.writeGH.Do(context.WithValue(ctx, graphQLRepoKey{}, slug), req, &res); err != nil {
		return err
	}
	if len(res.Errors) > 0 {
		e := res.Errors[0]
		if slices.Contains([]string{"UNPROCESSABLE", "FORBIDDEN", "NOT_FOUND"}, e.Type) {
			return fmt.Errorf("%w: %s", ErrRefused, e.Message)
		}
		return fmt.Errorf("graphql %s: %s", e.Type, e.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(res.Data, out)
}

type mergePR struct {
	ID, State, BaseRefName, HeadRefOid string
	IsMergeQueueEnabled                bool
	AutoMergeRequest, MergeQueueEntry  *struct{}
}

// pending reads what GitHub knows about merging this pull request, right now.
func (p *call) pending(ctx context.Context) (*mergePR, error) {
	var out struct {
		Repository struct{ PullRequest *mergePR }
	}
	if err := p.graphQL(ctx, p.owner+"/"+p.repo, queryMerge, map[string]any{"owner": p.owner, "repo": p.repo, "number": p.number}, &out); err != nil {
		return nil, fmt.Errorf("find out whether a merge is pending: %w", err)
	}
	if out.Repository.PullRequest == nil {
		return nil, fmt.Errorf("%w: no pull request #%d", ErrRefused, p.number)
	}
	return out.Repository.PullRequest, nil
}

// Agreed says whether a person with write access approves merging this commit. Nobody can approve
// their own pull request, so if its author is such a person, it is enough that they wrote a comment
// since then; what it says is for the model to judge.
func (c *Client) Agreed(ctx context.Context, owner, repo string, number int, head string, since time.Time) (bool, error) {
	type said struct {
		State     string
		CreatedAt time.Time
		Author    struct {
			Login string
			Type  string `json:"__typename"`
		}
		Commit struct{ Oid string }
	}
	var out struct {
		Repository struct {
			PullRequest struct {
				Author                             struct{ Login string }
				Comments, LatestOpinionatedReviews struct{ Nodes []said }
			}
		}
	}
	if err := c.graphQL(ctx, owner+"/"+repo, queryAgreed, map[string]any{"owner": owner, "repo": repo, "number": number}, &out); err != nil {
		return false, fmt.Errorf("find out who approves #%d: %w", number, err)
	}
	pr := out.Repository.PullRequest
	for _, r := range pr.LatestOpinionatedReviews.Nodes {
		if r.State == "APPROVED" && r.Commit.Oid == head && r.Author.Type == "User" { // not Looper itself
			return true, nil
		}
	}
	for _, x := range pr.Comments.Nodes {
		if x.Author.Login == pr.Author.Login && x.CreatedAt.After(since) {
			level, err := c.Permission(ctx, owner, repo, x.Author.Login)
			return level == "admin" || level == "write", err
		}
	}
	return false, nil
}

// notPending refuses to change what a pull request merges while GitHub may merge it by itself.
func (p *call) notPending(ctx context.Context) error {
	pr, err := p.pending(ctx)
	if err == nil && (pr.AutoMergeRequest != nil || pr.MergeQueueEntry != nil) {
		return fmt.Errorf("%w: #%d is waiting to be merged; cancel that first", ErrRefused, p.number)
	}
	return err
}

// mergeable checks right before a change that Looper may make it and that nothing has moved.
func (p *call) mergeable(ctx context.Context) (*mergePR, error) {
	pr, err := p.pending(ctx)
	switch {
	case err != nil:
		return nil, err
	case !p.MayApprove(p.owner+"/"+p.repo, pr.BaseRefName):
		return nil, fmt.Errorf("%w: approving or merging into %s", ErrWriteBlocked, pr.BaseRefName)
	case pr.HeadRefOid != p.head || pr.BaseRefName != p.base:
		return nil, fmt.Errorf("%w: it is now %s into %s", ErrRefused, pr.HeadRefOid, pr.BaseRefName)
	}
	return pr, nil
}

func (p *call) isOpen(ctx context.Context) (*mergePR, error) {
	pr, err := p.mergeable(ctx)
	if err == nil && pr.State != "OPEN" {
		return nil, fmt.Errorf("%w: it is no longer open", ErrRefused)
	}
	return pr, err
}

// merge approves one commit, sets the check that a protected branch wants to see, and puts it into
// the merge queue, which refuses it until everything else the branch requires is there. Where Looper may
// only approve, it leaves the rest to people, and does not approve what GitHub would then merge by itself.
func (p *call) merge(ctx context.Context) (string, error) {
	pr, err := p.isOpen(ctx)
	if err != nil {
		return "", err
	}
	approveOnly := !p.MayMerge(p.owner+"/"+p.repo, p.base)
	if approveOnly && (pr.AutoMergeRequest != nil || pr.MergeQueueEntry != nil) {
		return "", fmt.Errorf("%w: somebody asked GitHub to merge it once it is approved, so a person has to approve it", ErrRefused)
	}
	if !approveOnly && !pr.IsMergeQueueEnabled {
		return "", fmt.Errorf("%w: %s has no merge queue", ErrRefused, p.base)
	}
	approval := map[string]any{"event": "APPROVE", "commit_id": p.head}
	if words := p.body["body"]; words != nil {
		approval["body"] = words
	}
	if _, err := p.write(ctx, http.MethodPost, p.expand("pulls/{n}/reviews"), approval); err != nil {
		return "", err
	}
	if approveOnly {
		return "approved; a person has to merge it", nil
	}
	if err := p.setCheck(ctx, p.owner, p.repo, p.base, p.head, true); err != nil {
		return "", err
	}
	// Meanwhile somebody may have objected or changed the target branch.
	if err = p.asked.Still(); err == nil {
		pr, err = p.isOpen(ctx)
	}
	if err != nil {
		if undo := p.setCheck(ctx, p.owner, p.repo, p.base, p.head, false); undo != nil {
			return "", undo
		}
		return "", err
	}
	const queued = "in the merge queue"
	switch {
	case pr.MergeQueueEntry != nil:
		return queued, nil
	case pr.AutoMergeRequest != nil: // a person asked for it and waited for the approval
		return "GitHub merges it once the branch's requirements are met", nil
	}
	return queued, p.graphQL(ctx, p.owner+"/"+p.repo, mutEnqueue, map[string]any{"id": pr.ID, "head": p.head}, nil)
}

// cancelMerge undoes merge as long as the pull request is not merged.
func (p *call) cancelMerge(ctx context.Context) (string, error) {
	pr, err := p.isOpen(ctx)
	if err != nil {
		return "", err
	}
	// The check goes first and each part is tried whatever the others say: any of them can stop it.
	slug, vars := p.owner+"/"+p.repo, map[string]any{"id": pr.ID}
	errs := []error{p.setCheck(ctx, p.owner, p.repo, p.base, p.head, false)}
	if pr.AutoMergeRequest != nil {
		errs = append(errs, p.graphQL(ctx, slug, mutNoAuto, vars, nil))
	}
	if pr.MergeQueueEntry != nil {
		errs = append(errs, p.graphQL(ctx, slug, mutDequeue, vars, nil))
	}
	for _, err := range errs {
		if err != nil && !Final(err) { // a part that was refused must not end the tries for this one
			return "", err
		}
	}
	return "it will not be merged until that is asked for again", errors.Join(errs...)
}

// Final reports whether asking again cannot help. Rate limits have their own error types.
func Final(err error) bool {
	var refused *gh.ErrorResponse
	return errors.Is(err, ErrWriteBlocked) || errors.Is(err, ErrRefused) || errors.As(err, &refused) && slices.Contains([]int{
		http.StatusForbidden, http.StatusNotFound, http.StatusNotAcceptable, http.StatusGone, http.StatusUnprocessableEntity,
	}, refused.Response.StatusCode)
}

// Outdated takes back what Looper approved before the current commit, where it only approves: GitHub
// may count that for the new commit too, and nothing else holds the merge.
func (c *Client) Outdated(ctx context.Context, slug string, number int) error {
	if !anyIn(c.approveInto, strings.ToLower(slug)) {
		return nil
	}
	owner, repo, _ := strings.Cut(slug, "/")
	pr, _, err := c.writeGH.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return err
	}
	return c.each(ctx, slug, fmt.Sprintf("pulls/%d/reviews?", number), func(raw json.RawMessage) error {
		var r gh.PullRequestReview
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if r.GetState() != "APPROVED" || r.GetUser().GetLogin() != c.Login() || r.GetCommitID() == pr.GetHead().GetSHA() {
			return nil
		}
		_, _, err := c.writeGH.PullRequests.DismissReview(ctx, owner, repo, number, r.GetID(), &gh.PullRequestReviewDismissalRequest{Message: gh.Ptr("New commits arrived after this approval.")})
		return err
	})
}
