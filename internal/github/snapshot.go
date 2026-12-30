package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// RepoSnapshot is a repository now. What people wrote is in the ledger, not here.
type RepoSnapshot struct {
	Description   string         `json:"description"`
	DefaultBranch string         `json:"defaultBranch"`
	OpenPRs       []PRState      `json:"openPullRequests"`
	OpenIssues    []IssueSummary `json:"openIssues"`
	Labels        []Label        `json:"labels"` // every label that exists here
	Milestones    []Milestone    `json:"milestones"`
	Truncated     bool           `json:"truncated"` // more open items exist than listed
	TakenAt       time.Time      `json:"takenAt"`
}

// PRState is a PR without its diff.
type PRState struct {
	Number         int               `json:"number"`
	Title          string            `json:"title"`
	Author         string            `json:"author"`
	Draft          bool              `json:"draft"`
	Base           string            `json:"base"`
	HeadBranch     string            `json:"headBranch"`
	HeadSHA        string            `json:"headSha"`
	MergeableState string            `json:"mergeableState"`
	Files          []string          `json:"files"`
	Checks         []CheckRunSummary `json:"checks"`
	Labels         []string          `json:"labels,omitempty"`
	Milestone      string            `json:"milestone,omitempty"`
	Comments       []CommentSummary  `json:"commentsOnCode"`
}

// PR is what is read about every pull request at least.
type PR struct {
	PRState  // Checks and Comments only after observe
	Body     string
	State    string // open, closed or merged
	HeadRepo string // full name; empty if it was deleted
	AllFiles []string
	Setup    Setup
	AskedFor string // of a fix by Looper: the issue, and what its writer reported last

	version version
}

// CheckRunSummary is one check on the current commit.
type CheckRunSummary struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	HTMLURL    string `json:"htmlUrl,omitempty"`
	DetailsURL string `json:"detailsUrl,omitempty"`

	// Of a job no machine has taken yet: since when, and the labels a machine must have to take it.
	QueuedSince time.Time `json:"queuedSince,omitzero"`
	RunsOn      []string  `json:"runsOn,omitempty"`
}

// CommentSummary is a comment on the code.
type CommentSummary struct {
	ID        int64     `json:"id"`
	Author    string    `json:"author"`
	Path      string    `json:"path,omitempty"`
	Line      int       `json:"line,omitempty"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
	ReplyTo   int64     `json:"replyTo,omitempty"`
	Resolved  bool      `json:"resolved,omitempty"`
}

// IssueSummary is an issue or pull request in a list.
type IssueSummary struct {
	Number        int       `json:"number"`
	Title         string    `json:"title"`
	State         string    `json:"state"`
	HTMLURL       string    `json:"htmlUrl"`
	Author        string    `json:"author"`
	Labels        []string  `json:"labels,omitempty"`
	Milestone     string    `json:"milestone,omitempty"`
	IsPullRequest bool      `json:"isPullRequest"`
	Comments      int       `json:"comments"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// IssueView is an issue now.
type IssueView struct {
	IssueSummary
	Setup
	Body       string      `json:"-"` // the model that looks after it has read it as a fact
	ClosedBy   []Closer    `json:"pullRequestsThatCloseThis,omitempty"`
	RepoLabels []Label     `json:"repositoryLabels"`
	Milestones []Milestone `json:"repositoryMilestones"`
}

// PRView is a pull request now.
type PRView struct {
	PRState
	Setup
	State      string          `json:"state"`                   // open, closed or merged
	Commits    []CommitSummary `json:"latestCommits,omitempty"` // oldest first; a later one may undo what was said about an earlier one
	RepoLabels []Label         `json:"repositoryLabels"`
	Milestones []Milestone     `json:"repositoryMilestones"`
	Neighbours []PRNeighbour   `json:"otherOpenPullRequests"`
}

// CommitSummary is a commit of a pull request, in the words of who made it.
type CommitSummary struct {
	SHA         string    `json:"sha"`
	CommittedAt time.Time `json:"committedAt"`
	Message     string    `json:"message"`
}

// Setup is what people arranged around an issue or pull request.
type Setup struct {
	Assignees          []string `json:"assignees,omitempty"`
	RequestedReviewers []string `json:"requestedReviewers,omitempty"`
	Type               string   `json:"type,omitempty"`
	Locked             bool     `json:"locked,omitempty"`
	SubIssues          []Ref    `json:"subIssues,omitempty"`
	BlockedBy          []Ref    `json:"blockedBy,omitempty"`
}

// Ref is another issue.
type Ref struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
}

// Closer is a pull request whose merge closes an issue.
type Closer struct {
	Ref
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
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
	allFiles        = 300
	snapshotComment = 10
	snapshotCommits = 10
	whyFailed       = 4000 // characters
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
	items, err := c.open(ctx, owner, repo)
	if err != nil {
		return nil, fmt.Errorf("list open issues: %w", err)
	}
	s.Truncated = len(items) == snapshotItems
	if s.Labels, err = c.labels(ctx, c.gh, owner, repo); err != nil {
		return nil, err
	}
	if s.Milestones, err = c.milestones(ctx, c.gh, owner, repo); err != nil {
		return nil, err
	}
	if c.CanAct(owner + "/" + repo) {
		if err := c.countUses(ctx, owner, repo, s.Labels); err != nil {
			return nil, err
		}
	}
	for _, it := range items {
		if !it.IsPullRequest() {
			s.OpenIssues = append(s.OpenIssues, issueSummary(it))
			continue
		}
		if len(s.OpenPRs) == snapshotPRs {
			s.Truncated = true
			continue
		}
		m, err := c.observe(ctx, owner, repo, it.GetNumber())
		if err != nil {
			return nil, err
		}
		s.OpenPRs = append(s.OpenPRs, m.PRState)
	}
	return s, nil
}

// open lists the open issues and pull requests, or only the pull requests into the one branch we look after.
func (c *Client) open(ctx context.Context, owner, repo string) (items []*gh.Issue, err error) {
	at := gh.ListOptions{PerPage: snapshotItems}
	base := c.bases[strings.ToLower(owner+"/"+repo)]
	if base == "" {
		items, _, err = c.gh.Issues.ListByRepo(ctx, owner, repo, &gh.IssueListByRepoOptions{State: "open", Sort: "updated", Direction: "desc", ListOptions: at})
		return items, err
	}
	pulls, _, err := c.gh.PullRequests.List(ctx, owner, repo, &gh.PullRequestListOptions{State: "open", Base: base, Sort: "updated", Direction: "desc", ListOptions: at})
	for _, pr := range pulls {
		items = append(items, &gh.Issue{Number: pr.Number, PullRequestLinks: &gh.PullRequestLinks{}})
	}
	return items, err
}

// Goals reads LOOPER.md on the default branch, or returns "" if there is none.
func (c *Client) Goals(ctx context.Context, owner, repo string) (string, error) {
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

func issueSummary(it *gh.Issue) IssueSummary {
	return IssueSummary{
		Number: it.GetNumber(), Title: it.GetTitle(), State: it.GetState(), HTMLURL: it.GetHTMLURL(), Author: it.GetUser().GetLogin(),
		Labels: names(it.Labels), Milestone: it.GetMilestone().GetTitle(), IsPullRequest: it.IsPullRequest(), Comments: it.GetComments(),
		CreatedAt: it.GetCreatedAt().Time, UpdatedAt: it.GetUpdatedAt().Time,
	}
}

func names(labels []*gh.Label) (out []string) {
	for _, l := range labels {
		out = append(out, l.GetName())
	}
	return out
}

// PullBase is the branch a pull request goes into now, without the cache.
func (c *Client) PullBase(ctx context.Context, slug string, number int) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	pr, _, err := c.writeGH.PullRequests.Get(ctx, owner, repo, number)
	return pr.GetBase().GetRef(), err
}

// FetchPR reads a pull request and which files it changes.
func (c *Client) FetchPR(ctx context.Context, owner, repo string, number int) (*PR, error) {
	pr, _, err := c.gh.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return nil, fmt.Errorf("get pull request #%d: %w", number, err)
	}
	p := &PR{Body: pr.GetBody(), State: pr.GetState(), HeadRepo: pr.GetHead().GetRepo().GetFullName(), version: versionOf(pr)}
	if pr.GetMerged() {
		p.State = "merged"
	}
	if p.AllFiles, err = c.filesOf(ctx, owner, repo, pr); err != nil {
		return nil, err
	}
	p.PRState = PRState{
		Number: pr.GetNumber(), Title: pr.GetTitle(), Author: pr.GetUser().GetLogin(), Draft: pr.GetDraft(),
		Base: pr.GetBase().GetRef(), HeadBranch: pr.GetHead().GetRef(), HeadSHA: pr.GetHead().GetSHA(), MergeableState: pr.GetMergeableState(),
		Files: p.AllFiles[:min(len(p.AllFiles), snapshotFiles)], Labels: names(pr.Labels), Milestone: pr.GetMilestone().GetTitle(),
	}
	p.Setup.Locked = pr.GetLocked()
	for _, u := range pr.Assignees {
		p.Setup.Assignees = append(p.Setup.Assignees, u.GetLogin())
	}
	for _, u := range pr.RequestedReviewers {
		p.Setup.RequestedReviewers = append(p.Setup.RequestedReviewers, u.GetLogin())
	}
	for _, t := range pr.RequestedTeams {
		p.Setup.RequestedReviewers = append(p.Setup.RequestedReviewers, owner+"/"+t.GetSlug())
	}
	return p, nil
}

func (c *Client) files(ctx context.Context, owner, repo string, number int) (out []string, err error) {
	files, err := pages(allFiles, func(at gh.ListOptions) ([]*gh.CommitFile, *gh.Response, error) {
		return c.gh.PullRequests.ListFiles(ctx, owner, repo, number, &at)
	})
	if err != nil {
		return nil, fmt.Errorf("list the files of #%d: %w", number, err)
	}
	for _, f := range files {
		out = append(out, f.GetFilename())
	}
	return out, nil
}

// version is what GitHub compares for a pull request. While it stays, so do its files and commits.
// The base commit is not the tip of the target branch, and moves much less often.
type version struct{ head, base, baseSHA string }

func versionOf(pr *gh.PullRequest) version {
	return version{pr.GetHead().GetSHA(), pr.GetBase().GetRef(), pr.GetBase().GetSHA()}
}

func filesKey(owner, repo string, number int) string {
	return strings.ToLower(fmt.Sprintf("files of %s/%s#%d", owner, repo, number))
}

func (c *Client) filesOf(ctx context.Context, owner, repo string, pr *gh.PullRequest) ([]string, error) {
	return once(c, filesKey(owner, repo, pr.GetNumber()), versionOf(pr), func() ([]string, error) {
		return c.files(ctx, owner, repo, pr.GetNumber())
	})
}

// observe also reads the checks and the latest comments on the current code.
func (c *Client) observe(ctx context.Context, owner, repo string, number int) (*PR, error) {
	p, err := c.FetchPR(ctx, owner, repo, number)
	if err != nil {
		return nil, err
	}
	runs, err := pages(math.MaxInt, func(at gh.ListOptions) ([]*gh.CheckRun, *gh.Response, error) {
		res, resp, err := c.gh.Checks.ListCheckRunsForRef(ctx, owner, repo, p.HeadSHA, &gh.ListCheckRunsOptions{ListOptions: at})
		if err != nil {
			return nil, resp, err
		}
		return res.CheckRuns, resp, nil
	})
	if err != nil && !Final(err) { // an App may lack the permission to see checks
		return nil, fmt.Errorf("list the checks of #%d: %w", number, err)
	}
	for _, r := range runs {
		s := CheckRunSummary{Name: r.GetName(), Status: r.GetStatus(), Conclusion: r.GetConclusion(), HTMLURL: r.GetHTMLURL(), DetailsURL: r.GetDetailsURL()}
		if s.Status == "queued" && r.GetApp().GetSlug() == "github-actions" { // its check has the ID of the job
			// Without an answer the check is still worth showing, unless GitHub wants to be left alone.
			job, resp, err := c.gh.Actions.GetWorkflowJobByID(ctx, owner, repo, r.GetID())
			if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
				return nil, fmt.Errorf("get the queued job %d: %w", r.GetID(), err)
			}
			if err == nil && job.GetStatus() == "queued" {
				s.QueuedSince, s.RunsOn = job.GetCreatedAt().Time, job.Labels
			}
		}
		p.Checks = append(p.Checks, s)
	}
	// GitHub makes no check for a run from a fork until somebody allows it.
	held, err := pages(math.MaxInt, func(at gh.ListOptions) ([]*gh.WorkflowRun, *gh.Response, error) {
		res, resp, err := c.gh.Actions.ListRepositoryWorkflowRuns(ctx, owner, repo, &gh.ListWorkflowRunsOptions{Event: "pull_request", Status: "action_required", HeadSHA: p.HeadSHA, ListOptions: at})
		if err != nil {
			return nil, resp, err
		}
		return res.WorkflowRuns, resp, nil
	})
	if err != nil && !Final(err) {
		return nil, fmt.Errorf("list the waiting runs of #%d: %w", number, err)
	}
	for _, r := range held {
		p.Checks = append(p.Checks, CheckRunSummary{Name: r.GetName(), Status: r.GetStatus(), Conclusion: r.GetConclusion(), HTMLURL: r.GetHTMLURL()})
	}
	comments, err := pages(math.MaxInt, func(at gh.ListOptions) ([]*gh.PullRequestComment, *gh.Response, error) {
		return c.gh.PullRequests.ListComments(ctx, owner, repo, number, &gh.PullRequestListCommentsOptions{ListOptions: at})
	})
	if err != nil {
		return nil, fmt.Errorf("list the comments on the code of #%d: %w", number, err)
	}
	// GitHub gives no position to a comment on code that has changed since.
	comments = slices.DeleteFunc(comments, func(cm *gh.PullRequestComment) bool { return cm.Position == nil && cm.OriginalPosition != nil })
	for _, cm := range comments[max(0, len(comments)-snapshotComment):] {
		p.Comments = append(p.Comments, CommentSummary{
			ID: cm.GetID(), Author: cm.GetUser().GetLogin(), Path: cm.GetPath(), Line: cmp.Or(cm.GetLine(), cm.GetOriginalLine()),
			Body: clip(cm.GetBody(), snapshotBody), CreatedAt: cm.GetCreatedAt().Time, ReplyTo: cm.GetInReplyTo(),
		})
	}
	return p, nil
}

var errOtherCommits = errors.New("the commits listed do not end with the current one")

// ViewPR reads one pull request and how the other open ones relate to it.
func (c *Client) ViewPR(ctx context.Context, owner, repo string, number int) (*PRView, error) {
	m, err := c.observe(ctx, owner, repo, number)
	if err != nil {
		return nil, err
	}
	v := &PRView{PRState: m.PRState, State: m.State, Setup: m.Setup, Neighbours: []PRNeighbour{}}
	commits, err := once(c, fmt.Sprintf("commits of %s/%s#%d", owner, repo, number), m.version, func() ([]*gh.RepositoryCommit, error) {
		all, err := pages(math.MaxInt, func(at gh.ListOptions) ([]*gh.RepositoryCommit, *gh.Response, error) {
			return c.gh.PullRequests.ListCommits(ctx, owner, repo, number, &at)
		})
		// GitHub lists the first 250 only, and somebody may just have pushed: better none than the wrong ones.
		if n := len(all); n > 0 && all[n-1].GetSHA() != v.HeadSHA {
			return nil, errOtherCommits
		}
		return all, err
	})
	if err != nil && !errors.Is(err, errOtherCommits) && !Final(err) {
		return nil, fmt.Errorf("list the commits of #%d: %w", number, err)
	}
	for _, cm := range commits[max(0, len(commits)-snapshotCommits):] {
		v.Commits = append(v.Commits, CommitSummary{SHA: cm.GetSHA(), CommittedAt: cm.GetCommit().GetCommitter().GetDate().Time, Message: clip(cm.GetCommit().GetMessage(), snapshotBody)})
	}
	if v.RepoLabels, err = c.labels(ctx, c.gh, owner, repo); err != nil {
		return nil, err
	}
	if v.Milestones, err = c.milestones(ctx, c.gh, owner, repo); err != nil {
		return nil, err
	}
	if c.CanAct(owner+"/"+repo) && len(v.Comments) > 0 {
		threads, err := c.threads(ctx, owner, repo, number)
		if err != nil {
			return nil, err
		}
		for i, cm := range v.Comments {
			v.Comments[i].Resolved = threads[cm.ID].IsResolved || threads[cm.ReplyTo].IsResolved
		}
	}
	// They only give hints, and the list changes with every comment anywhere: once a minute is enough.
	others, err := once(c, fmt.Sprintf("open in %s/%s", owner, repo), time.Now().Truncate(time.Minute), func() (out []*gh.PullRequest, err error) {
		out, _, err = c.gh.PullRequests.List(ctx, owner, repo, &gh.PullRequestListOptions{State: "open", Base: c.bases[strings.ToLower(owner+"/"+repo)], Sort: "updated", Direction: "desc", ListOptions: gh.ListOptions{PerPage: snapshotPRs + 1}})
		return out, err
	})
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
		n.OnTopOfThis = here && n.Base == m.HeadBranch
		n.BelowThis = o.GetHead().GetRepo().GetFullName() == o.GetBase().GetRepo().GetFullName() && m.Base == o.GetHead().GetRef()
		files, err := c.filesOf(ctx, owner, repo, o)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if slices.Contains(m.AllFiles, f) && len(n.SharedFiles) < snapshotFiles {
				n.SharedFiles = append(n.SharedFiles, f)
			}
		}
		v.Neighbours = append(v.Neighbours, n)
	}
	return v, nil
}

// Text is the title and the description of an issue or a pull request.
func (c *Client) Text(ctx context.Context, owner, repo string, number int) (title, body string, err error) {
	it, _, err := c.gh.Issues.Get(ctx, owner, repo, number)
	if err != nil {
		return "", "", fmt.Errorf("get #%d: %w", number, err)
	}
	return it.GetTitle(), it.GetBody(), nil
}

// ViewIssue reads one issue, which must not be a pull request.
func (c *Client) ViewIssue(ctx context.Context, owner, repo string, number int) (*IssueView, error) {
	it, _, err := c.gh.Issues.Get(ctx, owner, repo, number)
	if err != nil {
		return nil, fmt.Errorf("get issue: %w", err)
	}
	v := &IssueView{IssueSummary: issueSummary(it), Body: it.GetBody()}
	if v.RepoLabels, err = c.labels(ctx, c.gh, owner, repo); err != nil {
		return nil, err
	}
	if v.Milestones, err = c.milestones(ctx, c.gh, owner, repo); err != nil {
		return nil, err
	}
	if c.CanAct(owner + "/" + repo) {
		if v.ClosedBy, err = c.closers(ctx, owner, repo, number); err != nil {
			return nil, err
		}
	}
	v.Setup, err = c.setup(ctx, owner, repo, number)
	return v, err
}

// closers lists the pull requests that close an issue when they merge, in any state.
func (c *Client) closers(ctx context.Context, owner, repo string, number int) ([]Closer, error) {
	var got struct {
		Repository struct {
			Issue struct{ ClosedBy struct{ Nodes []Closer } }
		}
	}
	if err := c.graphQL(ctx, owner+"/"+repo, queryClosers, map[string]any{"owner": owner, "repo": repo, "number": number}, &got); err != nil {
		return nil, fmt.Errorf("list what closes #%d: %w", number, err)
	}
	return got.Repository.Issue.ClosedBy.Nodes, nil
}

func (c *Client) setup(ctx context.Context, owner, repo string, number int) (s Setup, err error) {
	get := func(path string, out any) error {
		req, err := c.gh.NewRequest(http.MethodGet, fmt.Sprintf("repos/%s/%s/%s", owner, repo, path), nil)
		if err != nil {
			return err
		}
		if _, err := c.gh.Do(ctx, req, out); err != nil {
			return fmt.Errorf("get %s: %w", path, err)
		}
		return nil
	}
	var it struct {
		Assignees []struct{ Login string }
		Locked    bool
		Type      struct{ Name string }
	}
	if err := get(fmt.Sprintf("issues/%d", number), &it); err != nil {
		return s, err
	}
	if err = get(fmt.Sprintf("issues/%d/sub_issues", number), &s.SubIssues); err == nil {
		err = get(fmt.Sprintf("issues/%d/dependencies/blocked_by", number), &s.BlockedBy)
	}
	s.Locked, s.Type = it.Locked, it.Type.Name
	for _, u := range it.Assignees {
		s.Assignees = append(s.Assignees, u.Login)
	}
	return s, err
}

// Status is where an issue or pull request stands. What follows Pull is only set for a pull request.
type Status struct {
	Open, Pull bool

	Draft      bool
	Head, Base string // the current commit and the target branch
	Author     string
	From       string // owner/repo:branch it comes from
	Conflict   bool   // it does not go together with Base
	Shared     bool   // others may push to it: its author lets maintainers, or it is an unprotected branch of the repository
}

func (c *Client) Status(ctx context.Context, owner, repo string, number int) (s Status, err error) {
	if _, pull := c.known.Load(filesKey(owner, repo, number)); !pull {
		it, _, err := c.gh.Issues.Get(ctx, owner, repo, number)
		if err != nil {
			return s, fmt.Errorf("get #%d: %w", number, err)
		}
		if !it.IsPullRequest() {
			return Status{Open: it.GetState() == "open"}, nil
		}
	}
	pr, _, err := c.gh.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return s, fmt.Errorf("get pull request #%d: %w", number, err)
	}
	s = Status{
		Open: pr.GetState() == "open", Pull: true, Draft: pr.GetDraft(),
		Head: pr.GetHead().GetSHA(), Base: pr.GetBase().GetRef(), Author: pr.GetUser().GetLogin(),
		From: pr.GetHead().GetRepo().GetFullName() + ":" + pr.GetHead().GetRef(), Conflict: pr.GetMergeableState() == "dirty", Shared: pr.GetMaintainerCanModify(),
	}
	// GitHub only asks the author that about a fork. In the repository itself it says which branches are not one person's.
	if s.Open && strings.EqualFold(pr.GetHead().GetRepo().GetFullName(), owner+"/"+repo) {
		b, _, err := c.gh.Repositories.GetBranch(ctx, owner, repo, pr.GetHead().GetRef(), 1)
		if err != nil {
			return s, fmt.Errorf("get branch %s: %w", pr.GetHead().GetRef(), err)
		}
		s.Shared = !b.GetProtected()
	}
	return s, nil
}

// Permission returns login's permission on the repo: admin, write, read or none.
// The webhook's author_association is not used because it hides private org members.
func (c *Client) Permission(ctx context.Context, owner, repo, login string) (string, error) {
	lvl, resp, err := c.gh.Repositories.GetPermissionLevel(ctx, owner, repo, login)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return "none", nil // Apps and deleted accounts
	}
	if err != nil {
		return "", fmt.Errorf("get permission of %s: %w", login, err)
	}
	return lvl.GetPermission(), nil
}
