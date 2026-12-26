package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gh "github.com/google/go-github/v68/github"
	"github.com/gregjones/httpcache"
)

// ErrWriteBlocked is returned if any code attempts a non-GET/HEAD GitHub API request.
var ErrWriteBlocked = errors.New("github client is strictly read-only: mutating HTTP methods are forbidden")

// BoolPtr returns a pointer to v (helper for ClientConfig.Shadow).
func BoolPtr(v bool) *bool { return &v }

// ClientConfig configures the GitHub client.
type ClientConfig struct {
	// Token is an optional GitHub token kept strictly in host RAM.
	// If empty and no AppCreds are provided, GITHUB_TOKEN, GH_TOKEN, and `gh auth token` are checked in order.
	Token string
	// AppCredsPath optionally points to a GitHub App credentials JSON file
	// (e.g. ~/.restate-looper/secrets/github-app.json).
	AppCredsPath string
	// AppCreds optionally provides already-loaded GitHub App credentials.
	// Takes precedence over AppCredsPath and Token.
	AppCreds *AppCredentials
	// Shadow enforces strict read-only shadow mode when nil or true (default: true).
	// Write methods (PostReview, PostComment) and non-GET/HEAD requests are
	// strictly gated behind Shadow == false.
	Shadow *bool
	// ActIn lists owner/repo where comments and labels are allowed even in shadow mode.
	ActIn []string
	// ReservedLabels are name prefixes of labels Looper may neither add nor remove.
	ReservedLabels []string
	// BaseURL optionally overrides the GitHub REST API base URL (e.g., for httptest servers).
	BaseURL string
	// BaseTransport optionally overrides the underlying http.RoundTripper.
	BaseTransport http.RoundTripper
	// Timeout is the per-request HTTP timeout (defaults to 30s).
	Timeout time.Duration
	// DisableGHCLI skips shelling out to `gh auth token` when Token/env are unset.
	DisableGHCLI bool
	// MaxFiles caps the number of changed files listed for a PR (defaults to 300).
	MaxFiles int
}

// ClientStats reports live HTTP and ETag 304 caching telemetry.
type ClientStats struct {
	Requests       int64 `json:"requests"`
	Upstream200    int64 `json:"upstream200"`
	NotModified304 int64 `json:"notModified304"`
	CacheHits      int64 `json:"cacheHits"`
}

// ChangedFile describes a file modified in a pull request.
type ChangedFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Changes   int    `json:"changes"`
	Patch     string `json:"patch,omitempty"`
}

// CheckRunSummary summarizes a GitHub Check Run on the PR head commit.
type CheckRunSummary struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	HTMLURL    string `json:"htmlUrl,omitempty"`
	DetailsURL string `json:"detailsUrl,omitempty"`
}

// CommentSummary summarizes an active PR review comment or issue comment.
type CommentSummary struct {
	ID              int64     `json:"id"`
	Author          string    `json:"author"`
	Path            string    `json:"path,omitempty"`
	Line            int       `json:"line,omitempty"`
	Body            string    `json:"body"`
	CreatedAt       time.Time `json:"createdAt"`
	IsReviewComment bool      `json:"isReviewComment"`
}

// PRMetadata holds read-only pull request metadata, checks, files, and active comments.
type PRMetadata struct {
	Owner              string            `json:"owner"`
	Repo               string            `json:"repo"`
	Number             int               `json:"number"`
	Title              string            `json:"title"`
	Body               string            `json:"body"`
	State              string            `json:"state"`
	Merged             bool              `json:"merged"`
	Labels             []string          `json:"labels,omitempty"`
	HTMLURL            string            `json:"htmlUrl"`
	HeadRefName        string            `json:"headRefName"`
	HeadRepo           string            `json:"headRepo,omitempty"` // full name; empty if deleted
	HeadRefOID         string            `json:"headRefOid"`
	BaseRefName        string            `json:"baseRefName"`
	Author             string            `json:"author"`
	IsDraft            bool              `json:"isDraft"`
	Mergeable          *bool             `json:"mergeable,omitempty"`
	MergeableState     string            `json:"mergeableState,omitempty"`
	ChangedFiles       int               `json:"changedFiles"`
	Additions          int               `json:"additions"`
	Deletions          int               `json:"deletions"`
	Files              []ChangedFile     `json:"files"`
	CheckRuns          []CheckRunSummary `json:"checkRuns"`
	UnresolvedComments []CommentSummary  `json:"unresolvedComments"`
	ETag               string            `json:"etag,omitempty"`
	FromCache          bool              `json:"fromCache"`
	FetchedAt          time.Time         `json:"fetchedAt"`
}

// PRSnapshot bundles metadata and unified diff for a pull request.
type PRSnapshot struct {
	Metadata PRMetadata `json:"metadata"`
	Diff     string     `json:"diff"`
}

// IssueSummary summarizes an open GitHub issue or pull request returned by ListOpenIssues.
type IssueSummary struct {
	Number        int              `json:"number"`
	Title         string           `json:"title"`
	Body          string           `json:"body"`
	State         string           `json:"state"`
	HTMLURL       string           `json:"htmlUrl"`
	Author        string           `json:"author"`
	Labels        []string         `json:"labels,omitempty"`
	IsPullRequest bool             `json:"isPullRequest"`
	Comments      int              `json:"comments"`
	Recent        []CommentSummary `json:"recentComments,omitempty"` // set in repo snapshots
	CreatedAt     time.Time        `json:"createdAt"`
	UpdatedAt     time.Time        `json:"updatedAt"`
}

// ReviewCommentDraft represents an inline line comment submitted with PostReview.
type ReviewCommentDraft struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

// ReviewPublishRequest specifies a PR review to publish when Shadow == false.
type ReviewPublishRequest struct {
	CommitID string               `json:"commitId,omitempty"`
	Body     string               `json:"body"`
	Event    string               `json:"event"` // COMMENT, APPROVE, REQUEST_CHANGES
	Comments []ReviewCommentDraft `json:"comments,omitempty"`
}

// PublishedReview represents the response from GitHub after creating a PR review.
type PublishedReview struct {
	ID          int64     `json:"id"`
	State       string    `json:"state"`
	HTMLURL     string    `json:"htmlUrl"`
	SubmittedAt time.Time `json:"submittedAt"`
}

// PublishedComment represents the response from GitHub after creating an issue/PR comment.
type PublishedComment struct {
	ID        int64     `json:"id"`
	HTMLURL   string    `json:"htmlUrl"`
	CreatedAt time.Time `json:"createdAt"`
}

// Client is a GitHub REST client backed by go-github/v68, ghinstallation/v2 (when configured),
// and gregjones/httpcache for automatic ETag / 304 Not Modified revalidation.
// By default Shadow is true (strictly read-only); write methods require Shadow == false.
type Client struct {
	permissions    sync.Map // owner/repo/login -> cachedPermission
	Shadow         bool
	gh             *gh.Client
	diffGH         *gh.Client
	writeGH        *gh.Client
	maxFiles       int
	stats          *clientMetrics
	appAuth        *AppAuthTransport
	appCreds       *AppCredentials
	token          string
	authMode       string
	actIn          []string
	reservedLabels []string
}

type clientMetrics struct {
	requests       atomic.Int64
	upstream200    atomic.Int64
	notModified304 atomic.Int64
	cacheHits      atomic.Int64
}

type readOnlyGuardTransport struct {
	next http.RoundTripper
}

func (t *readOnlyGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
	}
	return t.next.RoundTrip(req)
}

type authTransport struct {
	token string
	next  http.RoundTripper
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.token == "" || req.Header.Get("Authorization") != "" {
		return t.next.RoundTrip(req)
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set("Authorization", "Bearer "+t.token)
	return t.next.RoundTrip(cloned)
}

type upstreamMetricsTransport struct {
	metrics *clientMetrics
	next    http.RoundTripper
}

func (t *upstreamMetricsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusNotModified:
		t.metrics.notModified304.Add(1)
	case http.StatusOK:
		t.metrics.upstream200.Add(1)
	}
	return resp, nil
}

type outerMetricsTransport struct {
	metrics *clientMetrics
	next    http.RoundTripper
}

func (t *outerMetricsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.metrics.requests.Add(1)
	// GitHub marks responses fresh for 60s. Revalidate every read instead (a cheap ETag 304
	// when unchanged), otherwise new events and new head commits show up a minute late.
	req = req.Clone(req.Context())
	req.Header.Set("Cache-Control", "max-age=0")
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.Header.Get(httpcache.XFromCache) == "1" {
		t.metrics.cacheHits.Add(1)
	}
	return resp, nil
}

// ResolveToken resolves a GitHub token strictly in memory from explicit value,
// GITHUB_TOKEN, GH_TOKEN, or `gh auth token`.
func ResolveToken(ctx context.Context, explicit string, disableGHCLI bool) string {
	if t := strings.TrimSpace(explicit); t != "" {
		return t
	}
	if t := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); t != "" {
		return t
	}
	if t := strings.TrimSpace(os.Getenv("GH_TOKEN")); t != "" {
		return t
	}
	if disableGHCLI {
		return ""
	}
	cliCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cliCtx, "gh", "auth", "token")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// NewClient constructs a GitHub client with ETag 304 caching and optional GitHub App auth.
// Shadow mode defaults to true (strictly read-only) unless cfg.Shadow is explicitly false.
func NewClient(ctx context.Context, cfg ClientConfig) (*Client, error) {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	maxFiles := cfg.MaxFiles
	if maxFiles <= 0 {
		maxFiles = 300
	}
	shadow := true
	if cfg.Shadow != nil {
		shadow = *cfg.Shadow
	}
	baseRT := cfg.BaseTransport
	if baseRT == nil {
		baseRT = http.DefaultTransport
	}

	var (
		appCreds *AppCredentials
		appAuth  *AppAuthTransport
		token    string
		authMode string
		authRT   http.RoundTripper
	)

	if cfg.AppCreds != nil {
		appCreds = cfg.AppCreds
	} else if strings.TrimSpace(cfg.AppCredsPath) != "" {
		loaded, err := LoadAppCredentials(cfg.AppCredsPath)
		if err != nil {
			return nil, fmt.Errorf("load github app credentials: %w", err)
		}
		appCreds = loaded
	}

	if appCreds != nil {
		tr, err := NewAppAuthTransport(appCreds, cfg.BaseURL, baseRT)
		if err != nil {
			return nil, err
		}
		appAuth = tr
		authRT = tr
		authMode = fmt.Sprintf("github-app:%s(id=%d)", appCreds.Slug, appCreds.ID)
	} else {
		token = ResolveToken(ctx, cfg.Token, cfg.DisableGHCLI)
		authRT = &authTransport{
			token: token,
			next:  baseRT,
		}
		if token != "" {
			authMode = "token"
		} else {
			authMode = "unauthenticated"
		}
	}

	metrics := &clientMetrics{}
	var actIn []string
	for _, slug := range cfg.ActIn {
		if slug = strings.ToLower(strings.TrimSpace(slug)); slug != "" {
			actIn = append(actIn, slug)
		}
	}
	var reserved []string
	for _, prefix := range cfg.ReservedLabels {
		if prefix = strings.TrimSpace(prefix); prefix != "" {
			reserved = append(reserved, prefix)
		}
	}
	if len(actIn) > 0 && (appCreds == nil || appCreds.Slug == "") {
		// Any other token belongs to a person, and Looper must never speak as one.
		return nil, errors.New("ActIn needs GitHub App credentials with a slug")
	}

	configureBaseURL := func(client *gh.Client) error {
		if cfg.BaseURL == "" {
			return nil
		}
		normalized := strings.TrimRight(cfg.BaseURL, "/") + "/"
		parsed, err := url.Parse(normalized)
		if err != nil {
			return fmt.Errorf("invalid github BaseURL %q: %w", cfg.BaseURL, err)
		}
		client.BaseURL = parsed
		return nil
	}

	buildReadGH := func() (*gh.Client, error) {
		cacheRT := httpcache.NewMemoryCacheTransport()
		cacheRT.MarkCachedResponses = true
		// Place readOnlyGuardTransport ABOVE authRT so:
		// (1) all non-GET/HEAD API requests fail closed before touching auth or network;
		// (2) ghinstallation/v2 can still POST /app/installations/{id}/access_tokens on baseRT.
		cacheRT.Transport = &readOnlyGuardTransport{
			next: &upstreamMetricsTransport{
				metrics: metrics,
				next:    authRT,
			},
		}
		httpClient := &http.Client{
			Timeout: timeout,
			Transport: &outerMetricsTransport{
				metrics: metrics,
				next:    cacheRT,
			},
		}
		client := gh.NewClient(httpClient)
		if err := configureBaseURL(client); err != nil {
			return nil, err
		}
		return client, nil
	}

	buildWriteGH := func() (*gh.Client, error) {
		var rt http.RoundTripper = &upstreamMetricsTransport{
			metrics: metrics,
			next:    authRT,
		}
		if shadow {
			// The transport itself refuses everything except comments and labels in ActIn repos.
			rt = &actGuardTransport{repos: actIn, next: rt}
		}
		httpClient := &http.Client{
			Timeout: timeout,
			Transport: &outerMetricsTransport{
				metrics: metrics,
				next:    rt,
			},
		}
		client := gh.NewClient(httpClient)
		if err := configureBaseURL(client); err != nil {
			return nil, err
		}
		return client, nil
	}

	// Separate httpcache transports for JSON metadata vs raw diff avoid URL-key
	// eviction collisions when both hit /repos/{owner}/{repo}/pulls/{number}
	// with different Accept headers.
	metaClient, err := buildReadGH()
	if err != nil {
		return nil, err
	}
	diffClient, err := buildReadGH()
	if err != nil {
		return nil, err
	}
	writeClient, err := buildWriteGH()
	if err != nil {
		return nil, err
	}

	return &Client{
		Shadow:         shadow,
		actIn:          actIn,
		reservedLabels: reserved,
		gh:             metaClient,
		diffGH:         diffClient,
		writeGH:        writeClient,
		maxFiles:       maxFiles,
		stats:          metrics,
		appAuth:        appAuth,
		appCreds:       appCreds,
		token:          token,
		authMode:       authMode,
	}, nil
}

// AuthMode returns a non-secret description of the active authentication mode.
func (c *Client) AuthMode() string {
	if c == nil || c.authMode == "" {
		return "unknown"
	}
	return c.authMode
}

// AppCredentials returns the loaded GitHub App credentials metadata, if active.
func (c *Client) AppCredentials() *AppCredentials {
	if c == nil {
		return nil
	}
	return c.appCreds
}

// InstallationToken returns a repository-scoped GitHub App installation token when
// authenticated as a GitHub App, or falls back to the configured static token.
func (c *Client) InstallationToken(ctx context.Context, owner, repo string) (string, error) {
	if c.appAuth != nil {
		return c.appAuth.InstallationToken(ctx, owner, repo)
	}
	return c.token, nil
}

// Stats returns a snapshot of request and ETag 304 cache statistics.
func (c *Client) Stats() ClientStats {
	return ClientStats{
		Requests:       c.stats.requests.Load(),
		Upstream200:    c.stats.upstream200.Load(),
		NotModified304: c.stats.notModified304.Load(),
		CacheHits:      c.stats.cacheHits.Load(),
	}
}

// RawHTTPClient exposes the read-only HTTP client (useful for tests asserting the read-only guard).
func (c *Client) RawHTTPClient() *http.Client {
	return c.gh.Client()
}

// FetchPRMetadata fetches pull request metadata, changed files, check runs, and active review comments.
func (c *Client) FetchPRMetadata(ctx context.Context, owner, repo string, prNum int) (*PRMetadata, error) {
	if owner == "" || repo == "" || prNum <= 0 {
		return nil, fmt.Errorf("invalid PR coordinates: owner=%q repo=%q pr=%d", owner, repo, prNum)
	}

	pr, resp, err := c.gh.PullRequests.Get(ctx, owner, repo, prNum)
	if err != nil {
		return nil, fmt.Errorf("fetch PR %s/%s#%d: %w", owner, repo, prNum, err)
	}

	meta := &PRMetadata{
		Owner:          owner,
		Repo:           repo,
		Number:         pr.GetNumber(),
		Title:          pr.GetTitle(),
		Body:           pr.GetBody(),
		State:          pr.GetState(),
		Merged:         pr.GetMerged(),
		HeadRepo:       pr.GetHead().GetRepo().GetFullName(),
		HTMLURL:        pr.GetHTMLURL(),
		HeadRefName:    pr.GetHead().GetRef(),
		HeadRefOID:     pr.GetHead().GetSHA(),
		BaseRefName:    pr.GetBase().GetRef(),
		Author:         pr.GetUser().GetLogin(),
		IsDraft:        pr.GetDraft(),
		Mergeable:      pr.Mergeable,
		MergeableState: pr.GetMergeableState(),
		ChangedFiles:   pr.GetChangedFiles(),
		Additions:      pr.GetAdditions(),
		Deletions:      pr.GetDeletions(),
		FetchedAt:      time.Now().UTC(),
	}
	if resp != nil && resp.Response != nil {
		meta.ETag = resp.Header.Get("ETag")
		meta.FromCache = resp.Header.Get(httpcache.XFromCache) == "1"
	}

	for _, l := range pr.Labels {
		meta.Labels = append(meta.Labels, l.GetName())
	}

	files, err := c.listPRFiles(ctx, owner, repo, prNum)
	if err != nil {
		return nil, err
	}
	meta.Files = files
	if meta.ChangedFiles == 0 && len(files) > 0 {
		meta.ChangedFiles = len(files)
	}

	if meta.HeadRefOID != "" {
		checks, err := c.listCheckRuns(ctx, owner, repo, meta.HeadRefOID)
		if err != nil {
			return nil, err
		}
		meta.CheckRuns = checks
	}

	comments, err := c.listActiveReviewComments(ctx, owner, repo, prNum)
	if err != nil {
		return nil, err
	}
	meta.UnresolvedComments = comments

	return meta, nil
}

// FetchPRDiff fetches the unified diff for a pull request via go-github GetRaw(Diff).
func (c *Client) FetchPRDiff(ctx context.Context, owner, repo string, prNum int) (string, error) {
	if owner == "" || repo == "" || prNum <= 0 {
		return "", fmt.Errorf("invalid PR coordinates: owner=%q repo=%q pr=%d", owner, repo, prNum)
	}
	diff, _, err := c.diffGH.PullRequests.GetRaw(ctx, owner, repo, prNum, gh.RawOptions{Type: gh.Diff})
	if err != nil {
		return "", fmt.Errorf("fetch PR diff %s/%s#%d: %w", owner, repo, prNum, err)
	}
	return diff, nil
}

// FetchPRSnapshot fetches both PRMetadata and unified diff.
func (c *Client) FetchPRSnapshot(ctx context.Context, owner, repo string, prNum int) (*PRSnapshot, error) {
	meta, err := c.FetchPRMetadata(ctx, owner, repo, prNum)
	if err != nil {
		return nil, err
	}
	diff, err := c.FetchPRDiff(ctx, owner, repo, prNum)
	if err != nil {
		return nil, err
	}
	return &PRSnapshot{
		Metadata: *meta,
		Diff:     diff,
	}, nil
}

// ListOpenIssues lists open issues and pull requests for owner/repo sorted by most recently updated,
// capped at limit (defaults to 10 if limit <= 0). Items with IsPullRequest == true are PRs.
func (c *Client) ListOpenIssues(ctx context.Context, owner, repo string, limit int) ([]IssueSummary, error) {
	if owner == "" || repo == "" {
		return nil, fmt.Errorf("invalid repository coordinates: owner=%q repo=%q", owner, repo)
	}
	if limit <= 0 {
		limit = 10
	}
	perPage := 100
	if limit < perPage {
		perPage = limit
	}

	var out []IssueSummary
	opts := &gh.IssueListByRepoOptions{
		State:       "open",
		Sort:        "updated",
		Direction:   "desc",
		ListOptions: gh.ListOptions{PerPage: perPage, Page: 1},
	}
	for len(out) < limit {
		issues, resp, err := c.gh.Issues.ListByRepo(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("list open issues %s/%s: %w", owner, repo, err)
		}
		for _, iss := range issues {
			labels := make([]string, 0, len(iss.Labels))
			for _, l := range iss.Labels {
				if name := strings.TrimSpace(l.GetName()); name != "" {
					labels = append(labels, name)
				}
			}
			out = append(out, IssueSummary{
				Number:        iss.GetNumber(),
				Title:         iss.GetTitle(),
				Body:          iss.GetBody(),
				State:         iss.GetState(),
				HTMLURL:       iss.GetHTMLURL(),
				Author:        iss.GetUser().GetLogin(),
				Labels:        labels,
				IsPullRequest: iss.IsPullRequest(),
				Comments:      iss.GetComments(),
				CreatedAt:     iss.GetCreatedAt().Time,
				UpdatedAt:     iss.GetUpdatedAt().Time,
			})
			if len(out) >= limit {
				return out, nil
			}
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}

// PostReview publishes a pull request review on GitHub.
// Strictly gated behind Shadow == false; returns ErrWriteBlocked in shadow mode.
func (c *Client) PostReview(ctx context.Context, owner, repo string, prNum int, req ReviewPublishRequest) (*PublishedReview, error) {
	if c.Shadow {
		return nil, fmt.Errorf("%w: PostReview on %s/%s#%d requires Shadow == false", ErrWriteBlocked, owner, repo, prNum)
	}
	if owner == "" || repo == "" || prNum <= 0 {
		return nil, fmt.Errorf("invalid PR coordinates: owner=%q repo=%q pr=%d", owner, repo, prNum)
	}
	event := strings.ToUpper(strings.TrimSpace(req.Event))
	if event == "" {
		event = "COMMENT"
	}
	reviewReq := &gh.PullRequestReviewRequest{
		Body:  gh.Ptr(req.Body),
		Event: gh.Ptr(event),
	}
	if strings.TrimSpace(req.CommitID) != "" {
		reviewReq.CommitID = gh.Ptr(strings.TrimSpace(req.CommitID))
	}
	if len(req.Comments) > 0 {
		drafts := make([]*gh.DraftReviewComment, 0, len(req.Comments))
		for _, cm := range req.Comments {
			if cm.Path == "" || cm.Line <= 0 || strings.TrimSpace(cm.Body) == "" {
				continue
			}
			drafts = append(drafts, &gh.DraftReviewComment{
				Path: gh.Ptr(cm.Path),
				Line: gh.Ptr(cm.Line),
				Body: gh.Ptr(cm.Body),
			})
		}
		if len(drafts) > 0 {
			reviewReq.Comments = drafts
		}
	}

	created, _, err := c.writeGH.PullRequests.CreateReview(ctx, owner, repo, prNum, reviewReq)
	if err != nil {
		return nil, fmt.Errorf("post review %s/%s#%d: %w", owner, repo, prNum, err)
	}
	return &PublishedReview{
		ID:          created.GetID(),
		State:       created.GetState(),
		HTMLURL:     created.GetHTMLURL(),
		SubmittedAt: created.GetSubmittedAt().Time,
	}, nil
}

// PostComment publishes an issue or pull request comment on GitHub.
// Strictly gated behind Shadow == false; returns ErrWriteBlocked in shadow mode.
func (c *Client) PostComment(ctx context.Context, owner, repo string, issueNum int, body string) (*PublishedComment, error) {
	if c.Shadow && !c.CanAct(owner+"/"+repo) {
		return nil, fmt.Errorf("%w: PostComment on %s/%s#%d requires Shadow == false", ErrWriteBlocked, owner, repo, issueNum)
	}
	if owner == "" || repo == "" || issueNum <= 0 {
		return nil, fmt.Errorf("invalid issue coordinates: owner=%q repo=%q issue=%d", owner, repo, issueNum)
	}
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("comment body must not be empty")
	}

	created, _, err := c.writeGH.Issues.CreateComment(ctx, owner, repo, issueNum, &gh.IssueComment{
		Body: gh.Ptr(body),
	})
	if err != nil {
		return nil, fmt.Errorf("post comment %s/%s#%d: %w", owner, repo, issueNum, err)
	}
	return &PublishedComment{
		ID:        created.GetID(),
		HTMLURL:   created.GetHTMLURL(),
		CreatedAt: created.GetCreatedAt().Time,
	}, nil
}

func (c *Client) listPRFiles(ctx context.Context, owner, repo string, prNum int) ([]ChangedFile, error) {
	var out []ChangedFile
	opts := &gh.ListOptions{PerPage: 100, Page: 1}
	for {
		files, resp, err := c.gh.PullRequests.ListFiles(ctx, owner, repo, prNum, opts)
		if err != nil {
			return nil, fmt.Errorf("list PR files %s/%s#%d: %w", owner, repo, prNum, err)
		}
		for _, f := range files {
			out = append(out, ChangedFile{
				Filename:  f.GetFilename(),
				Status:    f.GetStatus(),
				Additions: f.GetAdditions(),
				Deletions: f.GetDeletions(),
				Changes:   f.GetChanges(),
				Patch:     f.GetPatch(),
			})
			if len(out) >= c.maxFiles {
				return out, nil
			}
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}

func (c *Client) listCheckRuns(ctx context.Context, owner, repo, ref string) ([]CheckRunSummary, error) {
	var out []CheckRunSummary
	opts := &gh.ListCheckRunsOptions{ListOptions: gh.ListOptions{PerPage: 100, Page: 1}}
	for {
		res, resp, err := c.gh.Checks.ListCheckRunsForRef(ctx, owner, repo, ref, opts)
		if err != nil {
			// Check runs may return 403/404 for tokens lacking checks:read on some repos;
			// degrade gracefully rather than failing read-only PR observation.
			var ghErr *gh.ErrorResponse
			if errors.As(err, &ghErr) && ghErr.Response != nil &&
				(ghErr.Response.StatusCode == http.StatusForbidden || ghErr.Response.StatusCode == http.StatusNotFound) {
				return out, nil
			}
			return nil, fmt.Errorf("list check runs %s/%s@%s: %w", owner, repo, ref, err)
		}
		if res != nil {
			for _, cr := range res.CheckRuns {
				out = append(out, CheckRunSummary{
					Name:       cr.GetName(),
					Status:     cr.GetStatus(),
					Conclusion: cr.GetConclusion(),
					HTMLURL:    cr.GetHTMLURL(),
					DetailsURL: cr.GetDetailsURL(),
				})
			}
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}

func (c *Client) listActiveReviewComments(ctx context.Context, owner, repo string, prNum int) ([]CommentSummary, error) {
	var out []CommentSummary
	opts := &gh.PullRequestListCommentsOptions{
		ListOptions: gh.ListOptions{PerPage: 100, Page: 1},
	}
	for {
		comments, resp, err := c.gh.PullRequests.ListComments(ctx, owner, repo, prNum, opts)
		if err != nil {
			return nil, fmt.Errorf("list PR review comments %s/%s#%d: %w", owner, repo, prNum, err)
		}
		for _, cm := range comments {
			// Filter out comments that are clearly outdated on the current diff
			// (GitHub REST sets position=nil while original_position!=nil for outdated review threads).
			if cm.Position == nil && cm.OriginalPosition != nil {
				continue
			}
			line := cm.GetLine()
			if line == 0 {
				line = cm.GetOriginalLine()
			}
			out = append(out, CommentSummary{
				ID:              cm.GetID(),
				Author:          cm.GetUser().GetLogin(),
				Path:            cm.GetPath(),
				Line:            line,
				Body:            cm.GetBody(),
				CreatedAt:       cm.GetCreatedAt().Time,
				IsReviewComment: true,
			})
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}
