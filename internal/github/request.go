package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// Request is a GitHub API request the model wrote itself, relative to the repository.
type Request struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   string `json:"body"` // JSON, or empty
}

// rule allows one kind of request. {n} is the issue or pull request Looper is looking after and
// nothing else; {id} is GitHub's number for a comment, review, reaction or run; {issue} is
// another issue's number.
type rule struct {
	method, path string
	before       string   // what to read for the record; it also shows whether {id} belongs to {n}
	fields       []string // the body may have only these; empty for any
	mutation     string   // sent instead, where GitHub has no such path

	regexp *regexp.Regexp
}

var rules = func() []rule {
	all := []rule{
		{method: "PATCH", path: "issues/{n}", before: "issues/{n}", fields: []string{"type"}},
		{method: "POST", path: "issues/{n}/assignees", before: "issues/{n}"},
		{method: "DELETE", path: "issues/{n}/assignees", before: "issues/{n}"},
		{method: "PUT", path: "issues/{n}/lock", before: "issues/{n}"},
		{method: "DELETE", path: "issues/{n}/lock", before: "issues/{n}"},
		{method: "PUT", path: "issues/{n}/pin", before: "issues/{n}", mutation: `mutation($id:ID!){pinIssue(input:{issueId:$id}){clientMutationId}}`},
		{method: "DELETE", path: "issues/{n}/pin", before: "issues/{n}", mutation: `mutation($id:ID!){unpinIssue(input:{issueId:$id}){clientMutationId}}`},
		{method: "POST", path: "issues/{n}/sub_issues", before: "issues/{n}/sub_issues", fields: []string{"sub_issue_id"}},
		{method: "DELETE", path: "issues/{n}/sub_issue", before: "issues/{n}/sub_issues"},
		{method: "POST", path: "issues/{n}/dependencies/blocked_by", before: "issues/{n}/dependencies/blocked_by"},
		{method: "DELETE", path: "issues/{n}/dependencies/blocked_by/{issue}", before: "issues/{n}/dependencies/blocked_by"},
		{method: "POST", path: "issues/{n}/reactions", before: "issues/{n}/reactions"},
		{method: "DELETE", path: "issues/{n}/reactions/{id}", before: "issues/{n}/reactions"},

		{method: "PATCH", path: "pulls/{n}", before: "pulls/{n}", fields: []string{"base"}},
		{method: "PUT", path: "pulls/{n}/draft", before: "pulls/{n}", mutation: `mutation($id:ID!){convertPullRequestToDraft(input:{pullRequestId:$id}){clientMutationId}}`},
		{method: "DELETE", path: "pulls/{n}/draft", before: "pulls/{n}", mutation: `mutation($id:ID!){markPullRequestReadyForReview(input:{pullRequestId:$id}){clientMutationId}}`},
		{method: "PUT", path: "pulls/{n}/update-branch", before: "pulls/{n}"},
		{method: "POST", path: "pulls/{n}/requested_reviewers", before: "pulls/{n}"},
		{method: "DELETE", path: "pulls/{n}/requested_reviewers", before: "pulls/{n}"},
		{method: "POST", path: "pulls/{n}/reviews", before: "pulls/{n}"},
		{method: "PUT", path: "pulls/{n}/reviews/{id}/dismissals", before: "pulls/{n}/reviews/{id}"},
		{method: "POST", path: "pulls/{n}/comments/{id}/replies", before: "pulls/comments/{id}"},
		{method: "POST", path: "actions/runs/{id}/rerun", before: "actions/runs/{id}"},
		{method: "POST", path: "actions/runs/{id}/rerun-failed-jobs", before: "actions/runs/{id}"},
		{method: "DELETE", path: "git/refs/heads/{branch}", before: "git/ref/heads/{branch}"},

		{method: "PUT", path: "pulls/comments/{id}/resolved", before: "pulls/comments/{id}", mutation: `mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){clientMutationId}}`},
		{method: "DELETE", path: "pulls/comments/{id}/resolved", before: "pulls/comments/{id}", mutation: `mutation($id:ID!){unresolveReviewThread(input:{threadId:$id}){clientMutationId}}`},
	}
	for _, kind := range []string{"issues", "pulls"} {
		one := kind + "/comments/{id}"
		all = append(all,
			rule{method: "PATCH", path: one, before: one, fields: []string{"body"}},
			rule{method: "DELETE", path: one, before: one},
			rule{method: "POST", path: one + "/reactions", before: one},
			rule{method: "PUT", path: one + "/hidden", before: one, mutation: `mutation($id:ID!,$classifier:ReportedContentClassifiers!){minimizeComment(input:{subjectId:$id,classifier:$classifier}){clientMutationId}}`},
			rule{method: "DELETE", path: one + "/hidden", before: one, mutation: `mutation($id:ID!){unminimizeComment(input:{subjectId:$id}){clientMutationId}}`},
		)
	}
	for i := range all {
		pattern := strings.ReplaceAll(regexp.QuoteMeta(all[i].path), `\{branch\}`, `(?P<branch>.+)`)
		all[i].regexp = regexp.MustCompile("^" + regexp.MustCompile(`\\\{(\w+)\\\}`).ReplaceAllString(pattern, `(?P<$1>[1-9][0-9]*)`) + "$")
	}
	return all
}()

const queryThreads = `query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){
reviewThreads(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id isResolved comments(first:1){nodes{databaseId}}}}}}}`

// reviewEvents are the reviews that approve nothing.
var reviewEvents = []string{"REQUEST_CHANGES", "COMMENT"}

var requestPath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/(.+)$`)

// requestAllowed is the write guard's view of the rules. It cannot know which issue is meant.
func requestAllowed(repos []string, req *http.Request) bool {
	m := requestPath.FindStringSubmatch(req.URL.EscapedPath())
	if m != nil && reviewPath.MatchString(req.URL.EscapedPath()) && !slices.Contains(reviewEvents, peek(req).Event) {
		return false // approving needs MergeInto
	}
	return m != nil && slices.Contains(repos, strings.ToLower(m[1])) && slices.ContainsFunc(rules, func(r rule) bool {
		return r.mutation == "" && r.method == req.Method && r.regexp.MatchString(m[2])
	})
}

func requestQuery(query string) bool {
	return query == queryThreads || query == queryMerge || slices.ContainsFunc(rules, func(r rule) bool { return r.mutation != "" && r.mutation == query })
}

// planned is a request that a rule allows.
type planned struct {
	rule
	path string // as the model wrote it
	vars map[string]string
	body map[string]any
}

func (p *planned) expand(template string) string {
	for name, value := range p.vars {
		if name == "branch" { // may have slashes
			value = strings.ReplaceAll(url.PathEscape(value), "%2F", "/")
		}
		template = strings.ReplaceAll(template, "{"+name+"}", value)
	}
	return template
}

func (c *Client) plan(owner, repo string, number int, r *Request) (*planned, error) {
	if !c.CanAct(owner + "/" + repo) {
		return nil, fmt.Errorf("%w: %s/%s", ErrWriteBlocked, owner, repo)
	}
	p := &planned{path: strings.Trim(r.Path, "/"), vars: map[string]string{}}
	for _, p.rule = range rules {
		if m := p.regexp.FindStringSubmatch(p.path); m != nil && p.method == r.Method {
			for i, name := range p.regexp.SubexpNames()[1:] {
				p.vars[name] = m[i+1]
			}
			break
		}
	}
	if len(p.vars) == 0 {
		return nil, fmt.Errorf("%w: %s %s is not among the requests Looper may make", ErrRefused, r.Method, r.Path)
	}
	if n, ok := p.vars["n"]; ok && n != fmt.Sprint(number) {
		return nil, fmt.Errorf("%w: this is #%d, leave #%s a note", ErrRefused, number, n)
	}
	if strings.TrimSpace(r.Body) != "" {
		d := json.NewDecoder(strings.NewReader(r.Body))
		d.UseNumber()
		if err := d.Decode(&p.body); err != nil {
			return nil, fmt.Errorf("%w: body is not a JSON object: %v", ErrRefused, err)
		}
	}
	for field := range p.body {
		if len(p.fields) > 0 && !slices.Contains(p.fields, field) {
			return nil, fmt.Errorf("%w: %s cannot be changed with %s %s", ErrRefused, field, p.method, p.rule.path)
		}
	}
	if event, _ := p.body["event"].(string); p.rule.path == "pulls/{n}/reviews" && !slices.Contains(reviewEvents, event) {
		return nil, fmt.Errorf("%w: event must be REQUEST_CHANGES or COMMENT; approving is a step of its own", ErrRefused)
	}
	return p, nil
}

// RequestBefore checks that the request is allowed and about this issue or pull request, and
// describes what it will change.
func (c *Client) RequestBefore(ctx context.Context, owner, repo string, number int, r *Request) (string, error) {
	p, err := c.plan(owner, repo, number, r)
	if err != nil {
		return "", err
	}
	var before any
	if err := c.read(ctx, owner, repo, p.expand(p.before), &before); err != nil {
		return "", err
	}
	if err := c.belongs(ctx, owner, repo, number, p, before); err != nil {
		return "", err
	}
	if err := c.nothingPending(ctx, owner, repo, number, p); err != nil {
		return "", err
	}
	raw, err := json.Marshal(map[string]any{"request": r, "before": slim(before)})
	return string(raw), err
}

// nothingPending refuses to change what a pull request merges while GitHub may merge it by itself.
func (c *Client) nothingPending(ctx context.Context, owner, repo string, number int, p *planned) error {
	if p.rule.path != "pulls/{n}/update-branch" && p.rule.path != "pulls/{n}" {
		return nil
	}
	var out struct {
		Repository struct{ PullRequest mergePR }
	}
	if err := c.graphQL(ctx, owner+"/"+repo, queryMerge, map[string]any{"owner": owner, "repo": repo, "number": number}, &out); err != nil {
		return fmt.Errorf("find out whether a merge is pending: %w", err)
	}
	if pr := out.Repository.PullRequest; pr.AutoMergeRequest != nil || pr.MergeQueueEntry != nil {
		return fmt.Errorf("%w: #%d is waiting to be merged; cancel that first", ErrRefused, number)
	}
	return nil
}

// updated waits until the pull request has the commit GitHub is making. Until then the old one
// still looks current, and its review could be used to merge the new one.
func (c *Client) updated(ctx context.Context, owner, repo string, number int, old string) (string, error) {
	ctx, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	for {
		pr, _, err := c.writeGH.PullRequests.Get(ctx, owner, repo, number)
		if err == nil && pr.GetHead().GetSHA() != old {
			return pr.GetHead().GetSHA(), nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("#%d was told to update, but has no new commit yet: %w", number, errors.Join(ctx.Err(), err))
		case <-time.After(time.Second):
		}
	}
}

// belongs refuses comments, runs and branches of something else, and reviews by others.
func (c *Client) belongs(ctx context.Context, owner, repo string, number int, p *planned, before any) error {
	it, _ := before.(map[string]any)
	elsewhere := fmt.Errorf("%w: %s does not belong to #%d", ErrRefused, p.path, number)
	switch {
	case strings.HasPrefix(p.before, "issues/comments/"):
		if at, _ := it["issue_url"].(string); !strings.HasSuffix(at, fmt.Sprintf("/issues/%d", number)) {
			return elsewhere
		}
	case strings.HasPrefix(p.before, "pulls/comments/"):
		if at, _ := it["pull_request_url"].(string); !strings.HasSuffix(at, fmt.Sprintf("/pulls/%d", number)) {
			return elsewhere
		}
	case p.before == "pulls/{n}/reviews/{id}":
		if by, _ := it["user"].(map[string]any); by["login"] != c.Login() {
			return fmt.Errorf("%w: review %s is not Looper's own", ErrRefused, p.vars["id"])
		}
	case p.vars["id"] != "" && strings.HasPrefix(p.before, "actions/"):
		pr, _, err := c.writeGH.PullRequests.Get(ctx, owner, repo, number)
		if err != nil {
			return fmt.Errorf("get #%d: %w", number, err)
		}
		// Other branches can have the same commit, and a push of it can deploy or release.
		from, _ := it["head_repository"].(map[string]any)
		if it["head_sha"] != pr.GetHead().GetSHA() || it["event"] != "pull_request" ||
			it["head_branch"] != pr.GetHead().GetRef() || from["full_name"] != pr.GetHead().GetRepo().GetFullName() {
			return fmt.Errorf("%w: run %s does not check the current commit of #%d", ErrRefused, p.vars["id"], number)
		}
	case p.vars["branch"] != "":
		return c.leftOver(ctx, owner, repo, number, p.vars["branch"])
	}
	return nil
}

// leftOver refuses to remove a branch unless it only served this merged pull request.
func (c *Client) leftOver(ctx context.Context, owner, repo string, number int, branch string) error {
	pr, _, err := c.writeGH.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return fmt.Errorf("get #%d: %w", number, err)
	}
	here := pr.GetBase().GetRepo()
	if !pr.GetMerged() || pr.GetHead().GetRef() != branch || pr.GetHead().GetRepo().GetID() != here.GetID() || branch == here.GetDefaultBranch() {
		return fmt.Errorf("%w: %s is not the branch of #%d, or that is not merged", ErrRefused, branch, number)
	}
	var b gh.Branch
	if err := c.read(ctx, owner, repo, "branches/"+url.PathEscape(branch), &b); err != nil {
		return err
	}
	if b.GetProtected() || b.GetCommit().GetSHA() != pr.GetHead().GetSHA() {
		return fmt.Errorf("%w: %s is protected or has commits that were not merged", ErrRefused, branch)
	}
	for _, opts := range []*gh.PullRequestListOptions{{State: "open", Head: owner + ":" + branch}, {State: "open", Base: branch}} {
		using, _, err := c.writeGH.PullRequests.List(ctx, owner, repo, opts)
		if err != nil {
			return fmt.Errorf("find who uses %s: %w", branch, err)
		}
		if len(using) > 0 {
			return fmt.Errorf("%w: #%d still uses %s", ErrRefused, using[0].GetNumber(), branch)
		}
	}
	return nil
}

// Request carries out what RequestBefore checked.
func (c *Client) Request(ctx context.Context, owner, repo string, number int, head string, r *Request) (string, error) {
	p, err := c.plan(owner, repo, number, r)
	if err != nil {
		return "", err
	}
	did := strings.TrimSpace(fmt.Sprintf("%s %s %s", r.Method, r.Path, r.Body))
	if err := c.nothingPending(ctx, owner, repo, number, p); err != nil {
		return "", err
	}
	if p.mutation != "" {
		return did, c.mutate(ctx, owner, repo, number, p)
	}
	if err := c.issueIDs(ctx, owner, repo, p); err != nil {
		return "", err
	}
	switch p.rule.path {
	case "pulls/{n}/reviews":
		p.body["commit_id"] = head
	case "pulls/{n}/update-branch":
		p.body = map[string]any{"expected_head_sha": head}
	}
	var body any // a nil map would be sent as null
	if p.body != nil {
		body = p.body
	}
	req, err := c.writeGH.NewRequest(p.method, fmt.Sprintf("repos/%s/%s/%s", owner, repo, p.expand(p.rule.path)), body)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer // whatever its shape; the change has happened by then
	_, err = c.writeGH.Do(ctx, req, &out)
	var accepted *gh.AcceptedError // GitHub finishes it later
	if err != nil && !errors.As(err, &accepted) {
		return "", fmt.Errorf("%s %s: %w", p.method, p.path, err)
	}
	if p.rule.path == "pulls/{n}/update-branch" {
		now, err := c.updated(ctx, owner, repo, number, head)
		return did + "\nit is now " + now, err
	}
	var made struct {
		ID   int64  `json:"id"`
		Link string `json:"html_url"`
	}
	if json.Unmarshal(out.Bytes(), &made) == nil && made.ID != 0 {
		did += fmt.Sprintf("\nid %d %s", made.ID, made.Link)
	}
	return did, nil
}

// issueIDs replaces issue numbers with the ids GitHub wants in these few places.
func (c *Client) issueIDs(ctx context.Context, owner, repo string, p *planned) error {
	id := func(number string) (int64, error) {
		var it struct {
			ID int64 `json:"id"`
		}
		err := c.read(ctx, owner, repo, "issues/"+url.PathEscape(number), &it)
		return it.ID, err
	}
	for _, field := range []string{"sub_issue_id", "issue_id"} {
		if n, ok := p.body[field]; ok {
			v, err := id(fmt.Sprint(n))
			if err != nil {
				return err
			}
			p.body[field] = v
		}
	}
	if n := p.vars["issue"]; n != "" {
		v, err := id(n)
		if err != nil {
			return err
		}
		p.vars["issue"] = fmt.Sprint(v)
	}
	return nil
}

func (c *Client) mutate(ctx context.Context, owner, repo string, number int, p *planned) error {
	var it struct {
		NodeID  string `json:"node_id"`
		ID      int64  `json:"id"`
		ReplyTo int64  `json:"in_reply_to_id"`
	}
	if err := c.read(ctx, owner, repo, p.expand(p.before), &it); err != nil {
		return err
	}
	vars := map[string]any{"id": it.NodeID}
	if strings.HasSuffix(p.rule.path, "/resolved") {
		threads, err := c.threads(ctx, owner, repo, number)
		if err != nil {
			return err
		}
		root := it.ID
		if it.ReplyTo != 0 {
			root = it.ReplyTo
		}
		t, ok := threads[root]
		if !ok {
			return fmt.Errorf("%w: comment %d is in no thread of #%d", ErrRefused, it.ID, number)
		}
		vars["id"] = t.ID
	}
	if strings.Contains(p.mutation, "$classifier") {
		if vars["classifier"] = p.body["classifier"]; vars["classifier"] == nil {
			vars["classifier"] = "OUTDATED"
		}
	}
	return c.graphQL(ctx, owner+"/"+repo, p.mutation, vars, nil)
}

type thread struct {
	ID         string
	IsResolved bool
	Comments   struct{ Nodes []struct{ DatabaseID int64 } }
}

// threads lists the discussions on a pull request's code by the id of their first comment.
func (c *Client) threads(ctx context.Context, owner, repo string, number int) (map[int64]thread, error) {
	out := map[int64]thread{}
	for vars := map[string]any{"owner": owner, "repo": repo, "number": number}; ; {
		var got struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						PageInfo struct {
							HasNextPage bool
							EndCursor   string
						}
						Nodes []thread
					}
				}
			}
		}
		if err := c.graphQL(ctx, owner+"/"+repo, queryThreads, vars, &got); err != nil {
			return nil, fmt.Errorf("list discussions of #%d: %w", number, err)
		}
		found := got.Repository.PullRequest.ReviewThreads
		for _, t := range found.Nodes {
			if len(t.Comments.Nodes) > 0 {
				out[t.Comments.Nodes[0].DatabaseID] = t
			}
		}
		if !found.PageInfo.HasNextPage {
			return out, nil
		}
		vars["after"] = found.PageInfo.EndCursor
	}
}

// read gets something as it is right now.
func (c *Client) read(ctx context.Context, owner, repo, path string, out any) error {
	req, err := c.writeGH.NewRequest(http.MethodGet, fmt.Sprintf("repos/%s/%s/%s", owner, repo, path), nil)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if _, err := c.writeGH.Do(ctx, req, &raw); err != nil {
		return fmt.Errorf("get %s: %w", path, err)
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	return d.Decode(out)
}

// slim leaves out what an undo does not need: links, whole repositories, and people except their names.
func slim(v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = slim(v[i])
		}
		return out
	case map[string]any:
		if login, ok := v["login"]; ok {
			return login
		}
		out := map[string]any{}
		for k, x := range v {
			if x != nil && !strings.HasSuffix(k, "url") && !slices.Contains([]string{"_links", "repo", "repository", "head_repository", "performed_via_github_app", "reactions"}, k) {
				out[k] = slim(x)
			}
		}
		return out
	}
	return v
}
