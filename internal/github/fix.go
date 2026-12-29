package github

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	gh "github.com/google/go-github/v68/github"
)

// Change is what a folder has that its commit does not.
type Change struct {
	Diff  string
	files []*gh.TreeEntry
}

func underGitHub(path string) bool {
	top, _, _ := strings.Cut(path, "/")
	return strings.EqualFold(top, ".github")
}

// Changed reads it from git, never from the files, which could be links to somewhere else.
func Changed(ctx context.Context, dir string) (ch Change, err error) {
	if _, err = git(ctx, "-C", dir, "add", "--all"); err != nil {
		return ch, err
	}
	diff := []string{"-C", dir, "diff", "--cached", "--no-renames", "--no-ext-diff", "--no-textconv"}
	if ch.Diff, err = git(ctx, append(diff, "--binary")...); err != nil {
		return ch, err
	}
	raw, err := git(ctx, append(diff, "--raw", "--no-abbrev", "-z")...)
	if err != nil {
		return ch, err
	}
	list := strings.Split(raw, "\x00") // ":<mode> <mode> <blob> <blob> <letter>", then the path
	for i := 0; i+1 < len(list); i += 2 {
		about, path := strings.Fields(list[i]), list[i+1]
		if len(about) != 5 {
			return ch, fmt.Errorf("unexpected answer from git: %q", list[i])
		}
		// A changed workflow could hand the repository's secrets to whatever it runs.
		if underGitHub(path) {
			return ch, fmt.Errorf("%w: a fix may not change %s", ErrRefused, path)
		}
		f := &gh.TreeEntry{Path: gh.Ptr(path), Mode: gh.Ptr(about[1]), Type: gh.Ptr("blob")}
		switch about[1] {
		case "000000": // removed, which GitHub wants as an entry without content
			f.Mode = gh.Ptr(strings.TrimPrefix(about[0], ":"))
		case "100644", "100755":
			text, err := git(ctx, "-C", dir, "cat-file", "blob", about[3])
			if err != nil {
				return ch, err
			}
			if !utf8.ValidString(text) || strings.Contains(text, "\x00") {
				return ch, fmt.Errorf("%w: %s is not text", ErrRefused, path)
			}
			f.Content = &text
		default:
			return ch, fmt.Errorf("%w: %s is not a plain file", ErrRefused, path)
		}
		ch.files = append(ch.files, f)
	}
	return ch, nil
}

// Fixer opens pull requests with fixes. It is another App than Looper, which could not approve its own.
type Fixer struct {
	gh    *gh.Client
	app   *appLogin
	login string
	into  map[string]string // lowercase owner/repo -> branch
}

// The branch is named after the issue, so two of them never start at the same time.
const (
	fixBranch = "looper/fix-" // and the number of the issue
	fixAgain  = "-again"      // follows it on the second try, which is the last
)

// NewFixer signs in as app, which can do nothing here but add branches looper/… and commits on them, open
// pull requests, and Push.
func NewFixer(app *App, baseURL string, into map[string]string) (*Fixer, error) {
	base, err := url.Parse(strings.TrimRight(cmp.Or(baseURL, "https://api.github.com"), "/") + "/")
	if err != nil {
		return nil, err
	}
	login, err := newAppLogin(app, base)
	if err != nil {
		return nil, err
	}
	c := gh.NewClient(&http.Client{Timeout: 30 * time.Second, Transport: fixGuard(into, login)})
	c.BaseURL = base
	return &Fixer{gh: c, app: login, login: app.Slug + "[bot]", into: into}, nil
}

func fixGuard(into map[string]string, next http.RoundTripper) http.RoundTripper {
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		m := requestPath.FindStringSubmatch(req.URL.EscapedPath())
		if m == nil || into[strings.ToLower(m[1])] == "" || req.GetBody == nil {
			return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
		}
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		var in struct {
			Ref   string
			Force bool
		}
		raw, err := io.ReadAll(body)
		if err = errors.Join(err, json.Unmarshal(raw, &in)); err != nil {
			return nil, err
		}
		switch what := req.Method + " " + m[2]; {
		case what == "POST git/trees", what == "POST git/commits", what == "POST pulls":
		case what == "POST git/refs" && strings.HasPrefix(in.Ref, "refs/heads/"+fixBranch):
		case strings.HasPrefix(what, "PATCH git/refs/heads/"+fixBranch) && !in.Force: // only adds commits
		default:
			return nil, fmt.Errorf("%w: %s %s %s", ErrWriteBlocked, req.Method, req.URL.Path, in.Ref)
		}
		return next.RoundTrip(req)
	})
}

// Open offers a change of commit as a pull request that closes the issue, and returns its address.
// The branch keeps the title and body too, so that Offer can go on from there.
func (f *Fixer) Open(ctx context.Context, slug, branch string, issue int, commit, title, body string, ch Change) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	message := fmt.Sprintf("%s\n\nFixes #%d\n\n%s", title, issue, body)
	made, err := f.commit(ctx, owner, repo, commit, message, ch)
	if err != nil {
		return "", err
	}
	if _, _, err = f.gh.Git.CreateRef(ctx, owner, repo, &gh.Reference{Ref: gh.Ptr("refs/heads/" + branch), Object: made}); err != nil {
		return "", fmt.Errorf("make the branch %s: %w", branch, err)
	}
	return f.Offer(ctx, slug, branch, message)
}

// Offer opens the pull request for the branch of an issue, given the message of its commit.
func (f *Fixer) Offer(ctx context.Context, slug, branch, message string) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	base := f.into[strings.ToLower(slug)]
	title, body, _ := strings.Cut(message, "\n\n")
	if r := []rune(body); len(r) > 65_536 { // GitHub takes no more; the commit keeps them all
		body = string(r[:65_000])
		body = body[:strings.LastIndexFunc(body, unicode.IsSpace)+1] + "…[truncated]" // never half the number of an issue
	}
	pr, _, err := f.gh.PullRequests.Create(ctx, owner, repo, &gh.NewPullRequest{Title: &title, Head: &branch, Base: &base, Body: &body})
	if err != nil {
		return "", fmt.Errorf("the branch %s is there, but not its pull request; asking for the fix again only opens it: %w", branch, err)
	}
	return pr.GetHTMLURL(), nil
}

// Earlier finds what became of earlier fixes of the issue: the address of the latest pull request, or
// the message of the commit that still waits for one. The branch is where the fix goes, and empty if
// there can be none any more: one is open or merged, or two were closed without being merged.
func (c *Client) Earlier(ctx context.Context, f *Fixer, slug string, issue int) (branch, link, message string, err error) {
	owner, repo, _ := strings.Cut(slug, "/")
	first := fixBranch + strconv.Itoa(issue)
	for _, branch := range []string{first, first + fixAgain} {
		prs, _, err := c.gh.PullRequests.List(ctx, owner, repo, &gh.PullRequestListOptions{State: "all", Head: owner + ":" + branch})
		if err != nil {
			return "", "", "", fmt.Errorf("look for the pull request of %s: %w", branch, err)
		}
		for _, pr := range prs {
			if pr.GetState() == "open" || pr.MergedAt != nil {
				return "", pr.GetHTMLURL(), "", nil
			}
		}
		if len(prs) > 0 {
			link = prs[0].GetHTMLURL()
			continue
		}
		commit, resp, err := c.gh.Repositories.GetCommit(ctx, owner, repo, "heads/"+branch, nil)
		if resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity) {
			return branch, link, "", nil // no such branch
		}
		if err != nil {
			return "", "", "", fmt.Errorf("look for the branch %s: %w", branch, err)
		}
		if commit.GetAuthor().GetLogin() != f.login {
			return "", "", "", fmt.Errorf("%w: somebody else made the branch %s", ErrRefused, branch)
		}
		return branch, link, commit.GetCommit().GetMessage(), nil
	}
	return "", link, "", nil
}

// Issue is the issue that a pull request of this Fixer's fixes, or 0 if the pull request is not its own.
func (f *Fixer) Issue(slug string, now Status) int {
	if f == nil || !now.Pull || now.Author != f.login {
		return 0
	}
	from, branch, _ := strings.Cut(now.From, ":")
	number, ours := strings.CutPrefix(branch, fixBranch)
	if !ours || !strings.EqualFold(from, slug) || now.Base != f.into[strings.ToLower(slug)] {
		return 0
	}
	issue, _ := strconv.Atoi(strings.TrimSuffix(number, fixAgain))
	return issue
}

// AskedFor is what a review of a fix goes by, whatever its description leaves out: the issue, and
// what the writer said about the latest commit. It is empty for other pull requests.
func (c *Client) AskedFor(ctx context.Context, f *Fixer, slug string, pr *PR) (string, error) {
	number := f.Issue(slug, Status{Pull: true, Base: pr.Base, Author: pr.Author, From: pr.HeadRepo + ":" + pr.HeadBranch})
	if number == 0 {
		return "", nil
	}
	owner, repo, _ := strings.Cut(slug, "/")
	issue, _, err := c.gh.Issues.Get(ctx, owner, repo, number)
	if err != nil {
		return "", fmt.Errorf("get issue #%d: %w", number, err)
	}
	commit, _, err := c.gh.Repositories.GetCommit(ctx, owner, repo, pr.HeadSHA, nil)
	if err != nil {
		return "", fmt.Errorf("get commit %s: %w", pr.HeadSHA, err)
	}
	return fmt.Sprintf("Issue #%d: %s\n\n%s\n\nWhat its writer reported with the latest commit:\n%s", number, issue.GetTitle(), issue.GetBody(), commit.GetCommit().GetMessage()), nil
}

// Add puts a change of head, the latest commit of a fix, on top of it in the branch it comes from
// (owner/repo:branch). GitHub refuses if something else was added meanwhile.
func (f *Fixer) Add(ctx context.Context, slug, from, head, title, body string, ch Change) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	made, err := f.commit(ctx, owner, repo, head, title+"\n\n"+body, ch)
	if err != nil {
		return "", err
	}
	_, branch, _ := strings.Cut(from, ":")
	if _, _, err = f.gh.Git.UpdateRef(ctx, owner, repo, &gh.Reference{Ref: gh.Ptr("refs/heads/" + branch), Object: made}, false); err != nil {
		return "", fmt.Errorf("add to the branch %s: %w", branch, err)
	}
	return made.GetSHA(), nil
}

// Push adds what was changed in dir to the branch the pull request comes from (owner/repo:branch), as a merge
// if it was one.
// GitHub refuses if the branch is not where it was. ErrRefused says what somebody has to do first.
func (f *Fixer) Push(ctx context.Context, slug, from, dir, message string, m *Merge) (string, error) {
	tree, err := git(ctx, "-C", dir, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	if err := m.settled(ctx, tree); err != nil {
		return "", err
	}
	made, err := m.commit(ctx, tree, f.login, message)
	if err != nil {
		return "", err
	}
	login, err := f.app.token(ctx, strings.ToLower(slug))
	if err != nil {
		return "", err
	}
	token, err := login.Token(ctx)
	if err != nil {
		return "", err
	}
	fork, branch, _ := strings.Cut(from, ":")
	// In the environment, where it shows in no list of processes and no error.
	_, err = gitWith(ctx, []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))},
		"--git-dir", m.bare, "push", "--force-with-lease=refs/heads/"+branch+":"+m.Head, cmp.Or(m.remote, "https://github.com/"+fork+".git"), made+":refs/heads/"+branch)
	if err != nil && strings.Contains(err.Error(), "`workflows` permission") {
		return "", errWorkflow
	}
	return made, err
}

func (f *Fixer) commit(ctx context.Context, owner, repo, parent, message string, ch Change) (*gh.GitObject, error) {
	if len(ch.files) == 0 {
		return nil, errors.New("nothing was changed")
	}
	tree, _, err := f.gh.Git.CreateTree(ctx, owner, repo, parent, ch.files)
	if err != nil {
		return nil, fmt.Errorf("save the files: %w", err)
	}
	made, _, err := f.gh.Git.CreateCommit(ctx, owner, repo, &gh.Commit{Message: &message, Tree: tree, Parents: []*gh.Commit{{SHA: &parent}}}, nil)
	if err != nil {
		return nil, fmt.Errorf("save the commit: %w", err)
	}
	return &gh.GitObject{SHA: made.SHA}, nil
}
