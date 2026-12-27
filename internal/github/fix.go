package github

import (
	"cmp"
	"context"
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
		if top, _, _ := strings.Cut(path, "/"); strings.EqualFold(top, ".github") {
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
			if !utf8.ValidString(text) {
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
	login string
	into  map[string]string // lowercase owner/repo -> branch
}

// The branch is named after the issue, so there is never a second one while it exists.
const fixBranch = "looper/fix-"

// NewFixer signs in as app, which can do nothing here but add branches looper/… and commits on them, and open
// pull requests.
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
	return &Fixer{gh: c, login: app.Slug + "[bot]", into: into}, nil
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
func (f *Fixer) Open(ctx context.Context, slug string, issue int, commit, title, body string, ch Change) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	base := f.into[strings.ToLower(slug)]
	made, err := f.commit(ctx, owner, repo, commit, title, ch)
	if err != nil {
		return "", err
	}
	branch := fixBranch + strconv.Itoa(issue)
	if _, _, err = f.gh.Git.CreateRef(ctx, owner, repo, &gh.Reference{Ref: gh.Ptr("refs/heads/" + branch), Object: made}); err != nil {
		return "", fmt.Errorf("make the branch %s: %w", branch, err)
	}
	body = fmt.Sprintf("Fixes #%d\n\n%s", issue, body)
	for wait := time.Second; ; wait *= 4 { // or the branch would be left without one
		pr, resp, err := f.gh.PullRequests.Create(ctx, owner, repo, &gh.NewPullRequest{Title: &title, Head: &branch, Base: &base, Body: &body})
		if err == nil {
			return pr.GetHTMLURL(), nil
		}
		if wait > 16*time.Second || resp != nil && resp.StatusCode < 500 {
			return "", fmt.Errorf("the branch %s is there, but not its pull request: %w", branch, err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}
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
