package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	gh "github.com/google/go-github/v68/github"
)

// Queues and auto-merge exist only in GraphQL. The transport lets through exactly these texts;
// which pull request they are about is checked by mergeable.
const (
	queryMerge = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$number){
id url state baseRefName headRefOid isMergeQueueEnabled autoMergeRequest{enabledAt} mergeQueueEntry{id}}}}`
	mutEnqueue   = `mutation($id:ID!,$head:GitObjectID!){enqueuePullRequest(input:{pullRequestId:$id,expectedHeadOid:$head}){clientMutationId}}`
	mutAutoMerge = `mutation($id:ID!,$head:GitObjectID!){enablePullRequestAutoMerge(input:{pullRequestId:$id,expectedHeadOid:$head,mergeMethod:SQUASH}){clientMutationId}}`
	mutDequeue   = `mutation($id:ID!){dequeuePullRequest(input:{id:$id}){clientMutationId}}`
	mutNoAuto    = `mutation($id:ID!){disablePullRequestAutoMerge(input:{pullRequestId:$id}){clientMutationId}}`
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

// peek reads the body of a request and puts it back.
func peek(req *http.Request) (in struct{ Query, Event string }) {
	if req.Body == nil {
		return in
	}
	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || json.Unmarshal(raw, &in) != nil {
		return struct{ Query, Event string }{}
	}
	return in
}

func allowedGraphQL(req *http.Request, act, merge bool) bool {
	query := peek(req).Query
	return act && requestQuery(query) || merge && slices.Contains([]string{queryMerge, mutEnqueue, mutAutoMerge, mutDequeue, mutNoAuto}, query)
}

// MayMerge reports whether Looper may approve and merge pull requests into this branch.
func (c *Client) MayMerge(slug, branch string) bool {
	return c.CanAct(slug) && slices.Contains(c.mergeInto, strings.ToLower(slug)+":"+branch)
}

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
	ID, URL, State, BaseRefName, HeadRefOid string
	IsMergeQueueEnabled                     bool
	AutoMergeRequest, MergeQueueEntry       *struct{}
}

// mergeable reads the pull request again right before a change and checks that Looper may make it.
func (c *Client) mergeable(ctx context.Context, owner, repo string, number int, head, base string) (*mergePR, error) {
	var out struct {
		Repository struct{ PullRequest *mergePR }
	}
	if err := c.graphQL(ctx, owner+"/"+repo, queryMerge, map[string]any{"owner": owner, "repo": repo, "number": number}, &out); err != nil {
		return nil, err
	}
	pr := out.Repository.PullRequest
	switch {
	case pr == nil:
		return nil, fmt.Errorf("%w: no pull request #%d", ErrRefused, number)
	case !c.MayMerge(owner+"/"+repo, pr.BaseRefName):
		return nil, fmt.Errorf("%w: merging into %s", ErrWriteBlocked, pr.BaseRefName)
	case pr.HeadRefOid != head || pr.BaseRefName != base:
		return nil, fmt.Errorf("%w: it is now %s into %s", ErrRefused, pr.HeadRefOid, pr.BaseRefName)
	}
	return pr, nil
}

// Approve approves one commit, once.
func (c *Client) Approve(ctx context.Context, owner, repo string, number int, head, base, body string) (string, error) {
	pr, err := c.mergeable(ctx, owner, repo, number, head, base)
	if err != nil {
		return "", err
	}
	if pr.State != "OPEN" {
		return "", fmt.Errorf("%w: it is no longer open", ErrRefused)
	}
	opts := &gh.ListOptions{PerPage: 100}
	for {
		page, resp, err := c.writeGH.PullRequests.ListReviews(ctx, owner, repo, number, opts)
		if err != nil {
			return "", fmt.Errorf("check for an earlier approval: %w", err)
		}
		for _, r := range page {
			if r.GetUser().GetLogin() == c.Login() && r.GetState() == "APPROVED" && r.GetCommitID() == head {
				return r.GetHTMLURL(), c.setCheck(ctx, owner, repo, base, head, true)
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	r, _, err := c.writeGH.PullRequests.CreateReview(ctx, owner, repo, number, &gh.PullRequestReviewRequest{
		CommitID: &head, Event: gh.Ptr("APPROVE"), Body: gh.Ptr(strings.TrimSpace(body)),
	})
	if err != nil {
		return "", fmt.Errorf("approve: %w", err)
	}
	return r.GetHTMLURL(), c.setCheck(ctx, owner, repo, base, head, true)
}

// Merge puts one commit into the merge queue. If there is none, or it is not ready for it, GitHub
// is told to merge it once everything the branch requires is there. It never merges directly, so
// a branch that requires nothing gets nothing.
func (c *Client) Merge(ctx context.Context, owner, repo string, number int, head, base string) (string, error) {
	pr, err := c.mergeable(ctx, owner, repo, number, head, base)
	switch {
	case err != nil:
		return "", err
	case pr.State == "MERGED":
		return "merged", nil
	case pr.MergeQueueEntry != nil:
		return "in the merge queue", nil
	case pr.AutoMergeRequest != nil:
		return "GitHub merges it once the branch's requirements are met", nil
	}
	vars := map[string]any{"id": pr.ID, "head": head}
	var notReady error
	if pr.IsMergeQueueEnabled {
		if notReady = c.graphQL(ctx, owner+"/"+repo, mutEnqueue, vars, nil); notReady == nil {
			return "in the merge queue", nil
		} else if !errors.Is(notReady, ErrRefused) {
			return "", notReady
		}
		// The queue may have refused because the pull request changed.
		if _, err := c.mergeable(ctx, owner, repo, number, head, base); err != nil {
			return "", err
		}
	}
	if err := c.graphQL(ctx, owner+"/"+repo, mutAutoMerge, vars, nil); err != nil {
		if notReady != nil {
			err = fmt.Errorf("%w (the queue said: %v)", err, notReady)
		}
		return "", err
	}
	return "GitHub merges it once the branch's requirements are met", nil
}

// CancelMerge undoes Merge as long as the pull request is not merged.
func (c *Client) CancelMerge(ctx context.Context, owner, repo string, number int, head, base string) (string, error) {
	pr, err := c.mergeable(ctx, owner, repo, number, head, base)
	if err != nil {
		return "", err
	}
	if pr.State != "OPEN" {
		return "", fmt.Errorf("%w: it is no longer open", ErrRefused)
	}
	// The check goes first and each part is tried whatever the others say: any of them can stop it.
	vars := map[string]any{"id": pr.ID}
	errs := []error{c.setCheck(ctx, owner, repo, base, head, false)}
	if pr.AutoMergeRequest != nil {
		errs = append(errs, c.graphQL(ctx, owner+"/"+repo, mutNoAuto, vars, nil))
	}
	if pr.MergeQueueEntry != nil {
		errs = append(errs, c.graphQL(ctx, owner+"/"+repo, mutDequeue, vars, nil))
	}
	if err := errors.Join(errs...); err != nil {
		return "", err
	}
	return "it will not be merged until it is approved again", nil
}
