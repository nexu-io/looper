package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// RequestBefore checks that a request is about this issue, pull request or repository, and
// describes what it will change.
func (c *Client) RequestBefore(ctx context.Context, slug string, number int, r *Request) (string, error) {
	p, err := c.plan(slug, number, r)
	if err != nil {
		return "", err
	}
	if err := p.look(ctx); err != nil {
		return "", err
	}
	raw, err := json.Marshal(map[string]any{"request": r, "before": slim(p.was)})
	return string(raw), err
}

// Request carries out what RequestBefore checked. head and base are the pull request's commit and
// target branch at that time.
func (c *Client) Request(ctx context.Context, slug string, number int, head, base string, r *Request) (string, error) {
	p, err := c.plan(slug, number, r)
	if err != nil {
		return "", err
	}
	p.head, p.base = head, base
	if p.pin != "" && p.pin != head {
		return "", fmt.Errorf("%w: it is about %s, but the commit is now %s", ErrRefused, p.pin, head)
	}
	if err := p.look(ctx); err != nil { // it can have changed since
		return "", err
	}
	did := strings.TrimSpace(strings.Join([]string{r.Method, r.Path, r.Fields, r.Text}, " "))
	switch {
	case p.instead != nil:
		how, err := p.instead(p, ctx)
		return strings.TrimSpace(did + "\n" + how), err
	case p.mutation != "":
		return did, p.mutate(ctx)
	}
	made, err := p.send(ctx)
	return strings.TrimSpace(did + "\n" + made), err
}

// look reads what the request will change and checks that it belongs here.
func (p *call) look(ctx context.Context) error {
	p.was = nil
	for _, path := range strings.Fields(p.before) {
		var was any
		var err error
		if list, _, _ := strings.Cut(path, "?"); list == "issues" {
			was, err = p.numbers(ctx, p.expand(path))
		} else {
			err = p.read(ctx, p.expand(path), &was)
		}
		if err != nil {
			return err
		}
		p.was = append(p.was, was)
	}
	if p.check == nil {
		return nil
	}
	return p.check(p, ctx)
}

// numbers lists the issues and pull requests that match, all pages.
func (p *call) numbers(ctx context.Context, path string) (out []int, err error) {
	out = []int{}
	for page := 1; ; page++ {
		var got []struct{ Number int }
		if err := p.read(ctx, fmt.Sprintf("%s&per_page=100&page=%d", path, page), &got); err != nil {
			return nil, err
		}
		for _, it := range got {
			out = append(out, it.Number)
		}
		if len(got) < 100 {
			return out, nil
		}
	}
}

func (p *call) send(ctx context.Context) (string, error) {
	if err := p.issueIDs(ctx); err != nil {
		return "", err
	}
	if p.path == "pulls/{n}/reviews" {
		p.body["commit_id"] = p.head
	}
	out, err := p.write(ctx, p.method, p.expand(p.path), p.body)
	if err != nil {
		return "", err
	}
	var made struct {
		ID     int64  `json:"id"`
		Number int    `json:"number"`
		Link   string `json:"html_url"`
	}
	if json.Unmarshal(out, &made) != nil || made.ID == 0 {
		return "", nil
	}
	return strings.TrimSpace(fmt.Sprintf("id %d %s", made.ID, made.Link)), nil // a reaction has no link
}

// write sends one request and returns the answer, whatever its shape.
func (p *call) write(ctx context.Context, method, path string, fields map[string]any) ([]byte, error) {
	var body any // a nil map would be sent as null
	if fields != nil {
		body = fields
	}
	req, err := p.writeGH.NewRequest(method, fmt.Sprintf("repos/%s/%s/%s", p.owner, p.repo, path), body)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if _, err := p.writeGH.Do(ctx, req, &out); err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	return out.Bytes(), nil
}

// ofThis refuses comments on something else.
func (p *call) ofThis(context.Context) error {
	it, _ := p.was[0].(map[string]any)
	issue, _ := it["issue_url"].(string)
	pull, _ := it["pull_request_url"].(string)
	if !strings.HasSuffix(issue, fmt.Sprintf("/issues/%d", p.number)) && !strings.HasSuffix(pull, fmt.Sprintf("/pulls/%d", p.number)) {
		return p.elsewhere()
	}
	return nil
}

func (p *call) elsewhere() error {
	return fmt.Errorf("%w: %s does not belong to #%d", ErrRefused, p.asked.Path, p.number)
}

// own refuses to change what others wrote.
func (p *call) own(ctx context.Context) error {
	it, _ := p.was[0].(map[string]any)
	if by, _ := it["user"].(map[string]any); by["login"] != p.Login() {
		return fmt.Errorf("%w: %s is not Looper's own", ErrRefused, p.vars["id"])
	}
	return p.ofThis(ctx)
}

// ownReview also keeps an objection standing where Looper can only approve.
func (p *call) ownReview(ctx context.Context) error {
	if it, _ := p.was[0].(map[string]any); p.OnlyComments(p.owner+"/"+p.repo) && it["state"] != "APPROVED" {
		return fmt.Errorf("%w: %s is not an approval", ErrRefused, p.vars["id"])
	}
	return p.own(ctx)
}

// ownRun wants a check of exactly this pull request. Other branches can have the same commit, and
// a push of it can deploy or release.
func (p *call) ownRun(ctx context.Context) error {
	pr, _, err := p.writeGH.PullRequests.Get(ctx, p.owner, p.repo, p.number)
	if err != nil {
		return fmt.Errorf("get #%d: %w", p.number, err)
	}
	run, _ := p.was[0].(map[string]any)
	from, _ := run["head_repository"].(map[string]any)
	if run["head_sha"] != pr.GetHead().GetSHA() || run["event"] != "pull_request" ||
		run["head_branch"] != pr.GetHead().GetRef() || from["full_name"] != pr.GetHead().GetRepo().GetFullName() {
		return p.elsewhere()
	}
	// A run from a fork does not say which pull request it belongs to, or into which branch.
	same, err := pages(math.MaxInt, func(at gh.ListOptions) ([]*gh.PullRequest, *gh.Response, error) {
		return p.writeGH.PullRequests.List(ctx, p.owner, p.repo, &gh.PullRequestListOptions{
			State: "all", Head: pr.GetHead().GetUser().GetLogin() + ":" + pr.GetHead().GetRef(), ListOptions: at,
		})
	})
	if err != nil {
		return fmt.Errorf("find who else has the commit of #%d: %w", p.number, err)
	}
	for _, other := range same {
		if other.GetNumber() != p.number && other.GetHead().GetSHA() == pr.GetHead().GetSHA() {
			return fmt.Errorf("%w: #%d has the same branch and commit, so the run may belong to that one; a person has to decide", ErrRefused, other.GetNumber())
		}
	}
	events, err := pages(math.MaxInt, func(at gh.ListOptions) ([]*gh.IssueEvent, *gh.Response, error) {
		return p.writeGH.Issues.ListIssueEvents(ctx, p.owner, p.repo, p.number, &at)
	})
	if err != nil {
		return fmt.Errorf("find out whether #%d changed its target: %w", p.number, err)
	}
	made, _ := run["created_at"].(string)
	for _, e := range events {
		if at := e.GetCreatedAt().Format(time.RFC3339); (e.GetEvent() == "base_ref_changed" || e.GetEvent() == "automatic_base_change_succeeded") && made <= at {
			return fmt.Errorf("%w: #%d changed its target branch at %s, after this run was made for the one before; a person has to decide", ErrRefused, p.number, at)
		}
	}
	return nil
}

// leftOver refuses to remove a branch unless it only served this merged pull request: here, not
// protected, not the default, used by no other pull request, and without commits this one does not show.
func (p *call) leftOver(ctx context.Context) error {
	pr, _, err := p.writeGH.PullRequests.Get(ctx, p.owner, p.repo, p.number)
	if err != nil {
		return fmt.Errorf("get #%d: %w", p.number, err)
	}
	if !pr.GetMerged() || pr.GetHead().GetRef() != p.vars["branch"] {
		return fmt.Errorf("%w: %s is not the branch of #%d, or that is not merged", ErrRefused, p.vars["branch"], p.number)
	}
	here, branch := pr.GetBase().GetRepo(), pr.GetHead().GetRef()
	if pr.GetHead().GetRepo().GetID() != here.GetID() || branch == here.GetDefaultBranch() {
		return fmt.Errorf("%w: %s is the default branch or in another repository", ErrRefused, branch)
	}
	var b gh.Branch
	if err := p.read(ctx, "branches/"+url.PathEscape(branch), &b); err != nil {
		return err
	}
	if b.GetProtected() || b.GetCommit().GetSHA() != pr.GetHead().GetSHA() {
		return fmt.Errorf("%w: %s is protected or has commits that are not in #%d", ErrRefused, branch, p.number)
	}
	for _, opts := range []*gh.PullRequestListOptions{{State: "open", Head: p.owner + ":" + branch}, {State: "open", Base: branch}} {
		using, _, err := p.writeGH.PullRequests.List(ctx, p.owner, p.repo, opts)
		if err != nil {
			return fmt.Errorf("find who uses %s: %w", branch, err)
		}
		for _, other := range using {
			if other.GetNumber() != p.number {
				return fmt.Errorf("%w: #%d still uses %s", ErrRefused, other.GetNumber(), branch)
			}
		}
	}
	return nil
}

// issueIDs replaces issue numbers with the ids GitHub wants in these few places.
func (p *call) issueIDs(ctx context.Context) error {
	id := func(number any) (int64, error) {
		var it struct {
			ID int64 `json:"id"`
		}
		err := p.read(ctx, "issues/"+url.PathEscape(fmt.Sprint(number)), &it)
		return it.ID, err
	}
	for _, field := range []string{"sub_issue_id", "issue_id"} {
		if n, ok := p.body[field]; ok {
			v, err := id(n)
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

func (p *call) mutate(ctx context.Context) error {
	raw, err := json.Marshal(p.was[0])
	if err != nil {
		return err
	}
	var it struct {
		NodeID  string `json:"node_id"`
		ID      int64  `json:"id"`
		ReplyTo int64  `json:"in_reply_to_id"`
	}
	if err := json.Unmarshal(raw, &it); err != nil {
		return err
	}
	vars := map[string]any{"id": it.NodeID}
	if strings.HasSuffix(p.path, "/resolved") {
		threads, err := p.threads(ctx, p.owner, p.repo, p.number)
		if err != nil {
			return err
		}
		root := it.ID
		if it.ReplyTo != 0 {
			root = it.ReplyTo
		}
		t, ok := threads[root]
		if !ok {
			return fmt.Errorf("%w: comment %d is in no thread of #%d", ErrRefused, it.ID, p.number)
		}
		vars["id"] = t.ID
	}
	if p.fields == "classifier" {
		if vars["classifier"] = p.body["classifier"]; vars["classifier"] == nil {
			vars["classifier"] = "OUTDATED"
		}
	}
	return p.graphQL(ctx, p.owner+"/"+p.repo, p.mutation, vars, nil)
}

// labelNames lists every label a request names.
func (p *call) labelNames() (out []string, err error) {
	if l := p.vars["label"]; l != "" {
		out = append(out, l)
	}
	for _, field := range []string{"name", "new_name", "into", "labels"} {
		v, given := p.body[field]
		list, isList := v.([]any)
		if isList && len(list) == 0 { // to GitHub this means: remove them all
			return nil, fmt.Errorf("%w: %s names nothing", ErrRefused, field)
		}
		if !isList {
			list = []any{v}
		}
		for _, x := range list {
			name, ok := x.(string)
			if given && !ok {
				return nil, fmt.Errorf("%w: %s must name labels", ErrRefused, field)
			}
			if given {
				out = append(out, name)
			}
		}
	}
	return out, nil
}

// freeLabels refuses labels that belong to other automation. GitHub ignores case.
func (p *call) freeLabels(context.Context) error {
	names, err := p.labelNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		if p.reserved(name) {
			return fmt.Errorf("%w: %q is reserved for other automation", ErrRefused, name)
		}
		if strings.Contains(name, ",") { // GitHub cannot list what has it
			return fmt.Errorf("%w: %q has a comma", ErrRefused, name)
		}
	}
	return nil
}

// knownLabels also refuses labels the repository does not have. GitHub would create them.
func (p *call) knownLabels(ctx context.Context) error {
	if err := p.freeLabels(ctx); err != nil {
		return err
	}
	known, err := p.labels(ctx, p.writeGH, p.owner, p.repo) // not from the cache: another step can just have removed one
	if err != nil {
		return err
	}
	names, _ := p.labelNames()
	for _, name := range names {
		if findLabel(known, name) == nil {
			return fmt.Errorf("%w: there is no label %q", ErrRefused, name)
		}
	}
	return nil
}

// mergeLabel gives everything that has a label another one instead.
func (p *call) mergeLabel(ctx context.Context) (string, error) {
	into := p.vars["into"]
	for range 2 { // moving many takes a while; look again for what got the label meanwhile
		on, err := p.numbers(ctx, p.expand("issues?state=all&labels={label}"))
		if err != nil {
			return "", err
		}
		for _, n := range on {
			if _, err := p.write(ctx, http.MethodPost, fmt.Sprintf("issues/%d/labels", n), map[string]any{"labels": []string{into}}); err != nil {
				return "", err
			}
		}
	}
	_, err := p.write(ctx, http.MethodDelete, p.expand("labels/{label}"), nil)
	return "", err
}

type thread struct {
	ID         string
	IsResolved bool
	Comments   struct {
		Nodes []struct {
			FullDatabaseID int64 `json:",string"`
		}
	}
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
				out[t.Comments.Nodes[0].FullDatabaseID] = t
			}
		}
		if !found.PageInfo.HasNextPage {
			return out, nil
		}
		vars["after"] = found.PageInfo.EndCursor
	}
}

// read gets something as it is right now.
func (p *call) read(ctx context.Context, path string, out any) error {
	req, err := p.writeGH.NewRequest(http.MethodGet, fmt.Sprintf("repos/%s/%s/%s", p.owner, p.repo, path), nil)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if _, err := p.writeGH.Do(ctx, req, &raw); err != nil {
		return fmt.Errorf("get %s: %w", path, err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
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
