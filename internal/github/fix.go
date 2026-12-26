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
	gh   *gh.Client
	into map[string]string // lowercase owner/repo -> branch
}

// NewFixer signs in as app, which can do nothing here but add a branch looper/… and open a pull request.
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
	return &Fixer{gh: c, into: into}, nil
}

func fixGuard(into map[string]string, next http.RoundTripper) http.RoundTripper {
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		m := requestPath.FindStringSubmatch(req.URL.EscapedPath())
		if m == nil || into[strings.ToLower(m[1])] == "" || req.Method != http.MethodPost {
			return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
		}
		switch m[2] {
		case "git/trees", "git/commits", "pulls":
		case "git/refs":
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			var in struct{ Ref string }
			if raw, err := io.ReadAll(body); err != nil || json.Unmarshal(raw, &in) != nil || !strings.HasPrefix(in.Ref, "refs/heads/looper/") {
				return nil, fmt.Errorf("%w: a branch named %q", ErrWriteBlocked, in.Ref)
			}
		default:
			return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
		}
		return next.RoundTrip(req)
	})
}

// Open offers a change of commit as a pull request that closes the issue, and returns its address.
// The branch is named after the issue, so there is never a second one while it exists.
func (f *Fixer) Open(ctx context.Context, slug string, issue int, commit, title, body string, ch Change) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	base := f.into[strings.ToLower(slug)]
	if base == "" || len(ch.files) == 0 {
		return "", errors.New("nothing to open a pull request with")
	}
	tree, _, err := f.gh.Git.CreateTree(ctx, owner, repo, commit, ch.files)
	if err != nil {
		return "", fmt.Errorf("save the files: %w", err)
	}
	made, _, err := f.gh.Git.CreateCommit(ctx, owner, repo, &gh.Commit{Message: &title, Tree: tree, Parents: []*gh.Commit{{SHA: &commit}}}, nil)
	if err != nil {
		return "", fmt.Errorf("save the commit: %w", err)
	}
	branch := fmt.Sprintf("looper/fix-%d", issue)
	if _, _, err = f.gh.Git.CreateRef(ctx, owner, repo, &gh.Reference{Ref: gh.Ptr("refs/heads/" + branch), Object: &gh.GitObject{SHA: made.SHA}}); err != nil {
		return "", fmt.Errorf("make the branch %s: %w", branch, err)
	}
	body = fmt.Sprintf("Fixes #%d\n\n%s", issue, body)
	pr, _, err := f.gh.PullRequests.Create(ctx, owner, repo, &gh.NewPullRequest{Title: &title, Head: &branch, Base: &base, Body: &body})
	if err != nil {
		return "", fmt.Errorf("open a pull request for %s: %w", branch, err)
	}
	return pr.GetHTMLURL(), nil
}
