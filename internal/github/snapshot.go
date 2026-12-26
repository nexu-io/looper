package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// RepoSnapshot is what the steward sees when it decides what to do next.
type RepoSnapshot struct {
	Description   string         `json:"description"`
	DefaultBranch string         `json:"defaultBranch"`
	Goals         string         `json:"goals,omitempty"` // LOOPER.md on the default branch
	OpenPRs       []PRState      `json:"openPullRequests"`
	OpenIssues    []IssueSummary `json:"openIssues"`
	Labels        []Label        `json:"labels"`    // every label that exists here
	Truncated     bool           `json:"truncated"` // more open items exist than listed
	TakenAt       time.Time      `json:"takenAt"`
}

// PRState is a PR without its diff.
type PRState struct {
	Number         int               `json:"number"`
	Title          string            `json:"title"`
	Body           string            `json:"body"`
	Author         string            `json:"author"`
	Draft          bool              `json:"draft"`
	Base           string            `json:"base"`
	HeadSHA        string            `json:"headSha"`
	MergeableState string            `json:"mergeableState"`
	Files          []string          `json:"files"`
	Checks         []CheckRunSummary `json:"checks"`
	Comments       []CommentSummary  `json:"comments"`
}

const (
	snapshotItems   = 100
	snapshotPRs     = 20
	snapshotBody    = 1200
	snapshotFiles   = 40
	snapshotComment = 10
)

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " …[truncated]"
}

// SnapshotRepo reads the repo's open work and goals.
func (c *Client) SnapshotRepo(ctx context.Context, owner, repo string) (*RepoSnapshot, error) {
	r, _, err := c.gh.Repositories.Get(ctx, owner, repo)
	if err != nil {
		return nil, fmt.Errorf("get repository: %w", err)
	}
	s := &RepoSnapshot{
		Description: r.GetDescription(), DefaultBranch: r.GetDefaultBranch(), TakenAt: time.Now().UTC(),
		OpenPRs: []PRState{}, OpenIssues: []IssueSummary{},
	}
	file, _, resp, err := c.gh.Repositories.GetContents(ctx, owner, repo, "LOOPER.md", &gh.RepositoryContentGetOptions{})
	switch {
	case err == nil && file != nil:
		if s.Goals, err = file.GetContent(); err != nil {
			return nil, fmt.Errorf("decode LOOPER.md: %w", err)
		}
	case err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound):
		return nil, fmt.Errorf("get LOOPER.md: %w", err)
	}

	items, err := c.ListOpenIssues(ctx, owner, repo, snapshotItems)
	if err != nil {
		return nil, err
	}
	s.Truncated = len(items) == snapshotItems
	if s.Labels, err = c.labels(ctx, owner, repo); err != nil {
		return nil, err
	}
	comments, err := c.issueComments(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if !it.IsPullRequest {
			it.Body = clip(it.Body, snapshotBody)
			it.Recent = comments[it.Number]
			if n := len(it.Recent); n > snapshotComment {
				it.Recent = it.Recent[n-snapshotComment:]
			}
			s.OpenIssues = append(s.OpenIssues, it)
			continue
		}
		if len(s.OpenPRs) == snapshotPRs {
			s.Truncated = true
			continue
		}
		m, err := c.FetchPRMetadata(ctx, owner, repo, it.Number)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("snapshot PR #%d", it.Number), err)
		}
		p := PRState{
			Number: m.Number, Title: m.Title, Body: clip(m.Body, snapshotBody), Author: m.Author, Draft: m.IsDraft,
			Base: m.BaseRefName, HeadSHA: m.HeadRefOID, MergeableState: m.MergeableState, Checks: m.CheckRuns,
		}
		for i, f := range m.Files {
			if i == snapshotFiles {
				break
			}
			p.Files = append(p.Files, f.Filename)
		}
		cs := m.UnresolvedComments
		if len(cs) > snapshotComment {
			cs = cs[len(cs)-snapshotComment:]
		}
		for _, cm := range cs {
			cm.Body = clip(cm.Body, snapshotBody)
			p.Comments = append(p.Comments, cm)
		}
		s.OpenPRs = append(s.OpenPRs, p)
	}
	return s, nil
}

const permissionTTL = time.Hour

type cachedPermission struct {
	value string
	at    time.Time
}

// Permission returns login's permission on the repo: admin, write, read or none.
// The webhook's author_association is not used because it hides private org members.
func (c *Client) Permission(ctx context.Context, owner, repo, login string) (string, error) {
	key := owner + "/" + repo + "/" + login
	if v, ok := c.permissions.Load(key); ok {
		if p := v.(cachedPermission); time.Since(p.at) < permissionTTL {
			return p.value, nil
		}
	}
	lvl, resp, err := c.gh.Repositories.GetPermissionLevel(ctx, owner, repo, login)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return "none", nil // Apps and deleted accounts
	}
	if err != nil {
		return "", fmt.Errorf("get permission of %s: %w", login, err)
	}
	c.permissions.Store(key, cachedPermission{lvl.GetPermission(), time.Now()})
	return lvl.GetPermission(), nil
}
