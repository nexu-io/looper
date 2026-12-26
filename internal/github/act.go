package github

import (
	"context"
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

// Comments, labels and new issues are the only writes ActIn allows. MergeInto adds reviews and the
// queries in merge.go.
var (
	addPath    = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/issues(/[0-9]+/(comments|labels))?$`)
	removePath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/issues/[0-9]+/labels/[^/]+$`)
	reviewPath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/pulls/[0-9]+/reviews$`)
)

// actGuardTransport lets those through for the listed repos and blocks every other write.
type actGuardTransport struct {
	repos []string // lowercase owner/repo
	merge []string // lowercase owner/repo:branch
	next  http.RoundTripper
}

func (t *actGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var m []string
	switch req.Method {
	case http.MethodGet, http.MethodHead:
		return t.next.RoundTrip(req)
	case http.MethodPost:
		path := req.URL.EscapedPath()
		if path == graphQLPath && t.mayMergeIn(graphQLRepo(req.Context())) && allowedGraphQL(req) {
			return t.next.RoundTrip(req)
		}
		if m = addPath.FindStringSubmatch(path); m == nil {
			m = reviewPath.FindStringSubmatch(path)
			if m != nil && !t.mayMergeIn(m[1]) {
				m = nil
			}
		}
	case http.MethodDelete:
		m = removePath.FindStringSubmatch(req.URL.EscapedPath())
	}
	if m == nil || !slices.Contains(t.repos, strings.ToLower(m[1])) {
		return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
	}
	return t.next.RoundTrip(req)
}

func (t *actGuardTransport) mayMergeIn(slug string) bool {
	return slices.ContainsFunc(t.merge, func(b string) bool { return strings.HasPrefix(b, strings.ToLower(slug)+":") })
}

// CanAct reports whether Looper may comment, label and open issues in owner/repo.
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

// CommentOnce posts body unless a comment made after since already carries key, so a retry after
// a lost response does not post twice.
func (c *Client) CommentOnce(ctx context.Context, owner, repo string, number int, key string, since time.Time, body string) (string, error) {
	if !c.CanAct(owner + "/" + repo) {
		return "", fmt.Errorf("%w: commenting in %s/%s", ErrWriteBlocked, owner, repo)
	}
	marker := "<!-- looper:" + key + " -->"
	opts := &gh.IssueListCommentsOptions{
		Since:       gh.Ptr(since.Add(-time.Minute)), // clocks differ a little
		ListOptions: gh.ListOptions{PerPage: 100},
	}
	for page := 1; page > 0; {
		opts.Page = page
		recent, resp, err := c.writeGH.Issues.ListComments(ctx, owner, repo, number, opts)
		if err != nil {
			return "", fmt.Errorf("check for an earlier comment: %w", err)
		}
		for _, cm := range recent {
			if cm.GetUser().GetLogin() == c.Login() && strings.Contains(cm.GetBody(), marker) {
				return cm.GetHTMLURL(), nil
			}
		}
		page = resp.NextPage
	}
	posted, err := c.PostComment(ctx, owner, repo, number, strings.TrimSpace(body)+"\n\n"+marker)
	if err != nil {
		return "", err
	}
	return posted.HTMLURL, nil
}

// OpenIssueOnce opens an issue unless one opened after since already carries key.
func (c *Client) OpenIssueOnce(ctx context.Context, owner, repo, key string, since time.Time, title, body string) (string, error) {
	if !c.CanAct(owner + "/" + repo) {
		return "", fmt.Errorf("%w: opening an issue in %s/%s", ErrWriteBlocked, owner, repo)
	}
	marker := "<!-- looper:" + key + " -->"
	opts := &gh.IssueListByRepoOptions{State: "all", Since: since.Add(-time.Minute), ListOptions: gh.ListOptions{PerPage: 100}}
	for page := 1; page > 0; {
		opts.Page = page
		recent, resp, err := c.writeGH.Issues.ListByRepo(ctx, owner, repo, opts)
		if err != nil {
			return "", fmt.Errorf("check for an earlier issue: %w", err)
		}
		for _, is := range recent {
			if is.GetUser().GetLogin() == c.Login() && strings.Contains(is.GetBody(), marker) {
				return is.GetHTMLURL(), nil
			}
		}
		page = resp.NextPage
	}
	is, _, err := c.writeGH.Issues.Create(ctx, owner, repo, &gh.IssueRequest{Title: &title, Body: gh.Ptr(strings.TrimSpace(body) + "\n\n" + marker)})
	if err != nil {
		return "", fmt.Errorf("open issue: %w", err)
	}
	return is.GetHTMLURL(), nil
}

// ErrUnknownLabel is returned for labels the repository does not have or Looper may not touch.
var ErrUnknownLabel = errors.New("no such label in this repository")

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
			return fmt.Errorf("%w: %q", ErrUnknownLabel, name)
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
