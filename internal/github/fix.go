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

// The branch is named after the issue, so there is never a second one while it exists.
const fixBranch = "looper/fix-"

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
func (f *Fixer) Open(ctx context.Context, slug string, issue int, commit, title, body string, ch Change) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	message := fmt.Sprintf("%s\n\nFixes #%d\n\n%s", title, issue, body)
	made, err := f.commit(ctx, owner, repo, commit, message, ch)
	if err != nil {
		return "", err
	}
	branch := fixBranch + strconv.Itoa(issue)
	if _, _, err = f.gh.Git.CreateRef(ctx, owner, repo, &gh.Reference{Ref: gh.Ptr("refs/heads/" + branch), Object: made}); err != nil {
		return "", fmt.Errorf("make the branch %s: %w", branch, err)
	}
	return f.Offer(ctx, slug, issue, message)
}

// Offer opens the pull request for the branch of an issue, given the message of its commit.
func (f *Fixer) Offer(ctx context.Context, slug string, issue int, message string) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	branch, base := fixBranch+strconv.Itoa(issue), f.into[strings.ToLower(slug)]
	title, body, _ := strings.Cut(message, "\n\n")
	pr, _, err := f.gh.PullRequests.Create(ctx, owner, repo, &gh.NewPullRequest{Title: &title, Head: &branch, Base: &base, Body: &body})
	if err != nil {
		return "", fmt.Errorf("the branch %s is there, but not its pull request; asking for the fix again only opens it: %w", branch, err)
	}
	return pr.GetHTMLURL(), nil
}

// Earlier finds what became of an earlier fix of the issue: the address of its pull request, also a
// closed one, or the message of the commit that still waits for one. Both are empty if there was none.
func (c *Client) Earlier(ctx context.Context, f *Fixer, slug string, issue int) (link, message string, err error) {
	owner, repo, _ := strings.Cut(slug, "/")
	branch := fixBranch + strconv.Itoa(issue)
	prs, _, err := c.gh.PullRequests.List(ctx, owner, repo, &gh.PullRequestListOptions{State: "all", Head: owner + ":" + branch})
	if err != nil {
		return "", "", fmt.Errorf("look for the pull request of %s: %w", branch, err)
	}
	if len(prs) > 0 {
		return prs[0].GetHTMLURL(), "", nil
	}
	commit, resp, err := c.gh.Repositories.GetCommit(ctx, owner, repo, "heads/"+branch, nil)
	if resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity) {
		return "", "", nil // no such branch
	}
	if err != nil {
		return "", "", fmt.Errorf("look for the branch %s: %w", branch, err)
	}
	if commit.GetAuthor().GetLogin() != f.login {
		return "", "", fmt.Errorf("%w: somebody else made the branch %s", ErrRefused, branch)
	}
	return "", commit.GetCommit().GetMessage(), nil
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
	issue, _ := strconv.Atoi(number)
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

// Add puts a change of head, the latest commit of the fix of an issue, on top of it. GitHub refuses
// if something else was added meanwhile.
func (f *Fixer) Add(ctx context.Context, slug string, issue int, head, title, body string, ch Change) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	made, err := f.commit(ctx, owner, repo, head, title+"\n\n"+body, ch)
	if err != nil {
		return "", err
	}
	branch := fixBranch + strconv.Itoa(issue)
	if _, _, err = f.gh.Git.UpdateRef(ctx, owner, repo, &gh.Reference{Ref: gh.Ptr("refs/heads/" + branch), Object: made}, false); err != nil {
		return "", fmt.Errorf("add to the branch %s: %w", branch, err)
	}
	return made.GetSHA(), nil
}

// Push adds what was settled in dir to the branch the pull request comes from (owner/repo:branch), as a merge.
// GitHub refuses if the branch is not where it was. ErrRefused says what somebody has to do first.
func (f *Fixer) Push(ctx context.Context, slug, from, dir, message string, m *Merge) (string, error) {
	tree, err := git(ctx, "-C", dir, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	left, err := git(ctx, append([]string{"--git-dir", m.bare, "--literal-pathspecs", "grep", "-lE", "-e", "^(<<<<<<< |=======$|>>>>>>> )", tree, "--"}, m.Conflicts...)...)
	if err != nil && exitCode(err) != 1 { // 1 says that there are none
		return "", err
	}
	if left != "" {
		return "", fmt.Errorf("%w: not settled in %s", ErrRefused, strings.ReplaceAll(strings.TrimSpace(left), tree+":", ""))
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
		return "", fmt.Errorf("%w: GitHub lets no App bring a workflow file into a fork that has it on no branch. Once its author has pressed \"Sync fork\" on the page of the fork, this can be asked for again", ErrRefused)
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
