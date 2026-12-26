package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// Comments and labels are the only writes ActIn allows.
var (
	addPath    = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/issues/[0-9]+/(comments|labels)$`)
	removePath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/issues/[0-9]+/labels/[^/]+$`)
)

// actGuardTransport lets comments and labels through for the listed repos and blocks every other write.
type actGuardTransport struct {
	repos []string // lowercase owner/repo
	next  http.RoundTripper
}

func (t *actGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var m []string
	switch req.Method {
	case http.MethodGet, http.MethodHead:
		return t.next.RoundTrip(req)
	case http.MethodPost:
		m = addPath.FindStringSubmatch(req.URL.EscapedPath())
	case http.MethodDelete:
		m = removePath.FindStringSubmatch(req.URL.EscapedPath())
	}
	if m == nil || !slices.Contains(t.repos, strings.ToLower(m[1])) {
		return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
	}
	return t.next.RoundTrip(req)
}

// CanAct reports whether Looper may comment and label in owner/repo.
func (c *Client) CanAct(slug string) bool {
	return slices.Contains(c.actIn, strings.ToLower(slug))
}

// Login is the account Looper's comments appear under, or "" without a GitHub App.
func (c *Client) Login() string {
	if c.appCreds == nil || c.appCreds.Slug == "" {
		return ""
	}
	return c.appCreds.Slug + "[bot]"
}

// CommentOnce posts body unless a recent comment already carries key, so a retry after a lost
// response does not post twice.
func (c *Client) CommentOnce(ctx context.Context, owner, repo string, number int, key, body string) (string, error) {
	if !c.CanAct(owner + "/" + repo) {
		return "", fmt.Errorf("%w: commenting in %s/%s", ErrWriteBlocked, owner, repo)
	}
	marker := "<!-- looper:" + key + " -->"
	recent, _, err := c.writeGH.Issues.ListComments(ctx, owner, repo, number, &gh.IssueListCommentsOptions{
		Since: gh.Ptr(time.Now().Add(-24 * time.Hour)), ListOptions: gh.ListOptions{PerPage: 100},
	})
	if err != nil {
		return "", fmt.Errorf("check for an earlier comment: %w", err)
	}
	for _, cm := range recent {
		if cm.GetUser().GetLogin() == c.Login() && strings.Contains(cm.GetBody(), marker) {
			return cm.GetHTMLURL(), nil
		}
	}
	posted, err := c.PostComment(ctx, owner, repo, number, strings.TrimSpace(body)+"\n\n"+marker)
	if err != nil {
		return "", err
	}
	return posted.HTMLURL, nil
}

// ChangeLabels adds each label, or removes it when it starts with "-". GitHub would silently
// create an unknown label, so those are refused.
func (c *Client) ChangeLabels(ctx context.Context, owner, repo string, number int, labels []string) error {
	if !c.CanAct(owner + "/" + repo) {
		return fmt.Errorf("%w: labels in %s/%s", ErrWriteBlocked, owner, repo)
	}
	known, err := c.labels(ctx, owner, repo)
	if err != nil {
		return err
	}
	var add, remove []string
	for _, l := range labels {
		name, removing := strings.CutPrefix(strings.TrimSpace(l), "-")
		if !slices.ContainsFunc(known, func(k Label) bool { return k.Name == name }) {
			return fmt.Errorf("no label named %q in this repository", name)
		}
		if removing {
			remove = append(remove, name)
		} else {
			add = append(add, name)
		}
	}
	if len(add) > 0 {
		if _, _, err := c.writeGH.Issues.AddLabelsToIssue(ctx, owner, repo, number, add); err != nil {
			return fmt.Errorf("add labels: %w", err)
		}
	}
	for _, name := range remove {
		resp, err := c.writeGH.Issues.RemoveLabelForIssue(ctx, owner, repo, number, url.PathEscape(name))
		if err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound) { // 404: already gone
			return fmt.Errorf("remove label %s: %w", name, err)
		}
	}
	return nil
}

// Label is a label that exists in the repository.
type Label struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// labels lists what Looper may use. Reserved labels, such as those that start other automation, are left out.
func (c *Client) labels(ctx context.Context, owner, repo string) ([]Label, error) {
	var out []Label
	opts := &gh.ListOptions{PerPage: 100}
	for {
		page, resp, err := c.gh.Issues.ListLabels(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("list labels: %w", err)
		}
		for _, l := range page {
			reserved := slices.ContainsFunc(c.reservedLabels, func(prefix string) bool { return strings.HasPrefix(l.GetName(), prefix) })
			if !reserved {
				out = append(out, Label{l.GetName(), l.GetDescription()})
			}
		}
		if resp.NextPage == 0 {
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}

// issueComments returns the repo's 100 newest issue and PR comments, oldest first, by number.
func (c *Client) issueComments(ctx context.Context, owner, repo string) (map[int][]CommentSummary, error) {
	page, _, err := c.gh.Issues.ListComments(ctx, owner, repo, 0, &gh.IssueListCommentsOptions{
		Sort: gh.Ptr("created"), Direction: gh.Ptr("desc"), ListOptions: gh.ListOptions{PerPage: 100},
	})
	if err != nil {
		return nil, fmt.Errorf("list recent comments: %w", err)
	}
	out := map[int][]CommentSummary{}
	for _, cm := range slices.Backward(page) {
		var n int
		if _, err := fmt.Sscanf(cm.GetIssueURL()[strings.LastIndex(cm.GetIssueURL(), "/")+1:], "%d", &n); err != nil {
			continue
		}
		out[n] = append(out[n], CommentSummary{ID: cm.GetID(), Author: cm.GetUser().GetLogin(), Body: clip(cm.GetBody(), snapshotBody), CreatedAt: cm.GetCreatedAt().Time})
	}
	return out, nil
}
