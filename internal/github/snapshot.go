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
	HeadBranch     string            `json:"headBranch"`
	HeadSHA        string            `json:"headSha"`
	MergeableState string            `json:"mergeableState"`
	Files          []string          `json:"files"`
	Checks         []CheckRunSummary `json:"checks"`
	Labels         []string          `json:"labels,omitempty"`
	Comments       []CommentSummary  `json:"comments"` // on lines of code
	Conversation   []CommentSummary  `json:"conversation,omitempty"`
}

// PRView is what a pull request's own matter sees.
type PRView struct {
	PRState
	State      string        `json:"state"` // open, closed or merged
	Goals      string        `json:"-"`     // the repository's; shown in its brief
	RepoLabels []Label       `json:"repositoryLabels"`
	Neighbours []PRNeighbour `json:"otherOpenPullRequests"`
}

// PRNeighbour states facts about another open pull request. Whether they conflict is a judgment.
type PRNeighbour struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	Base        string   `json:"base"`
	SharedFiles []string `json:"sharedFiles,omitempty"`
	OnTopOfThis bool     `json:"builtOnThisBranch,omitempty"`
	BelowThis   bool     `json:"thisIsBuiltOnItsBranch,omitempty"`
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
	if s.Goals, err = c.goals(ctx, owner, repo); err != nil {
		return nil, err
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
			it.Recent = lastComments(comments[it.Number])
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
		s.OpenPRs = append(s.OpenPRs, prState(m, comments[it.Number]))
	}
	return s, nil
}

// goals reads LOOPER.md on the default branch, or returns "" if there is none.
func (c *Client) goals(ctx context.Context, owner, repo string) (string, error) {
	file, _, resp, err := c.gh.Repositories.GetContents(ctx, owner, repo, "LOOPER.md", &gh.RepositoryContentGetOptions{})
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get LOOPER.md: %w", err)
	}
	if file == nil {
		return "", nil
	}
	text, err := file.GetContent()
	if err != nil {
		return "", fmt.Errorf("decode LOOPER.md: %w", err)
	}
	return text, nil
}

func prState(m *PRMetadata, conversation []CommentSummary) PRState {
	p := PRState{
		Number: m.Number, Title: m.Title, Body: clip(m.Body, snapshotBody), Author: m.Author, Draft: m.IsDraft,
		Base: m.BaseRefName, HeadBranch: m.HeadRefName, HeadSHA: m.HeadRefOID, MergeableState: m.MergeableState,
		Checks: m.CheckRuns, Labels: m.Labels, Conversation: lastComments(conversation),
	}
	for _, f := range m.Files[:min(len(m.Files), snapshotFiles)] {
		p.Files = append(p.Files, f.Filename)
	}
	for _, cm := range lastComments(m.UnresolvedComments) {
		cm.Body = clip(cm.Body, snapshotBody)
		p.Comments = append(p.Comments, cm)
	}
	return p
}

// ViewPR reads one pull request and how the other open ones relate to it.
func (c *Client) ViewPR(ctx context.Context, owner, repo string, number int) (*PRView, error) {
	m, err := c.FetchPRMetadata(ctx, owner, repo, number)
	if err != nil {
		return nil, err
	}
	comments, err := c.issueComments(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	v := &PRView{PRState: prState(m, comments[number]), State: m.State, Neighbours: []PRNeighbour{}}
	if m.Merged {
		v.State = "merged"
	}
	if v.Goals, err = c.goals(ctx, owner, repo); err != nil {
		return nil, err
	}
	if v.RepoLabels, err = c.labels(ctx, owner, repo); err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, f := range m.Files {
		mine[f.Filename] = true
	}
	others, _, err := c.gh.PullRequests.List(ctx, owner, repo, &gh.PullRequestListOptions{State: "open", Sort: "updated", Direction: "desc", ListOptions: gh.ListOptions{PerPage: snapshotPRs + 1}})
	if err != nil {
		return nil, fmt.Errorf("list open pull requests: %w", err)
	}
	for _, o := range others {
		if o.GetNumber() == number {
			continue
		}
		n := PRNeighbour{Number: o.GetNumber(), Title: o.GetTitle(), Base: o.GetBase().GetRef()}
		// Branch names repeat across forks, so a stack only counts within this repository.
		here := m.HeadRepo == o.GetBase().GetRepo().GetFullName()
		n.OnTopOfThis = here && n.Base == m.HeadRefName
		n.BelowThis = o.GetHead().GetRepo().GetFullName() == o.GetBase().GetRepo().GetFullName() && m.BaseRefName == o.GetHead().GetRef()
		files, err := c.listPRFiles(ctx, owner, repo, n.Number)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if mine[f.Filename] && len(n.SharedFiles) < snapshotFiles {
				n.SharedFiles = append(n.SharedFiles, f.Filename)
			}
		}
		v.Neighbours = append(v.Neighbours, n)
	}
	return v, nil
}

func lastComments(cs []CommentSummary) []CommentSummary {
	return cs[max(0, len(cs)-snapshotComment):]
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
