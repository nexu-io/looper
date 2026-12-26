package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Checkouts puts pull requests into folders, to be read and never run or pushed.
type Checkouts struct {
	Dir    string // absolute; keeps a copy of each repository, and the folders
	Remote string // instead of GitHub, for tests

	mu    sync.Mutex
	repos map[string]*sync.Mutex
}

var plainSlug = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*/[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// DiffFile is where Checkout says what the commit changes in the target branch: a list of files and the diff.
const DiffFile = ".looper.diff"

// Checkout puts one commit of a pull request into a new folder, with a DiffFile.
func (c *Checkouts) Checkout(ctx context.Context, slug string, number int, sha, base string) (dir string, remove func(), err error) {
	if !plainSlug.MatchString(slug) || number <= 0 {
		return "", nil, fmt.Errorf("no pull request %s#%d", slug, number)
	}
	defer c.lock(slug)()
	bare, err := c.bare(ctx, slug)
	if err != nil {
		return "", nil, err
	}
	fetch := []string{"--git-dir", bare, "fetch", "--no-tags", "origin", fmt.Sprintf("+refs/pull/%d/head:refs/looper/pr/%d", number, number), fmt.Sprintf("+refs/heads/%s:refs/looper/base/%d", base, number)}
	for try := 1; ; try++ {
		if _, err = git(ctx, fetch...); err == nil {
			break
		} else if try == 3 || ctx.Err() != nil {
			return "", nil, err
		}
	}
	parent := filepath.Join(c.Dir, "worktrees", filepath.FromSlash(slug))
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", nil, err
	}
	if dir, err = os.MkdirTemp(parent, fmt.Sprintf("pr-%d-", number)); err != nil {
		return "", nil, err
	}
	gone := func() {
		_ = os.RemoveAll(dir)
		_, _ = git(context.Background(), "--git-dir", bare, "worktree", "prune")
	}
	_, err = git(ctx, "--git-dir", bare, "worktree", "add", "--detach", "--force", dir, sha)
	if err == nil {
		// Asked of the bare copy, git takes no advice from the pull request on what to show.
		_, err = git(ctx, "--git-dir", bare, "diff", "--numstat", "--patch", "--output="+filepath.Join(dir, DiffFile), fmt.Sprintf("refs/looper/base/%d...%s", number, sha))
	}
	if err != nil {
		gone()
		return "", nil, err
	}
	return dir, func() { defer c.lock(slug)(); gone() }, nil
}

func (c *Checkouts) lock(slug string) (unlock func()) {
	c.mu.Lock()
	if c.repos == nil {
		c.repos = map[string]*sync.Mutex{}
	}
	if c.repos[slug] == nil {
		c.repos[slug] = &sync.Mutex{}
	}
	one := c.repos[slug]
	c.mu.Unlock()
	one.Lock()
	return one.Unlock
}

// bare is the local copy of a repository, made the first time.
func (c *Checkouts) bare(ctx context.Context, slug string) (string, error) {
	path := filepath.Join(c.Dir, "mirrors", filepath.FromSlash(slug)+".git")
	if _, err := os.Stat(filepath.Join(path, "HEAD")); err == nil {
		return path, nil
	}
	remote := c.Remote
	if remote == "" {
		remote = "https://github.com/" + slug + ".git"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	_, err := git(ctx, "clone", "--bare", remote, path)
	if err == nil {
		_, err = git(ctx, "--git-dir", path, "remote", "set-url", "--push", "origin", "no_push")
	}
	if err != nil {
		return "", errors.Join(err, os.RemoveAll(path)) // half a copy would look like a whole one
	}
	return path, nil
}

// git runs one command, without what a repository could use to run something or reach outside:
// no hooks, no fsmonitor, no symlinks. It also gets nothing of the person whose machine this is: no
// settings, and with them no saved logins.
func git(ctx context.Context, args ...string) (string, error) {
	// A dropped connection can hang git forever. Give up on a transfer that is silent for 20s.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-c", "core.symlinks=false", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=20",
	}, args...)...)
	// git runs helpers that hold our pipes open, so stop the whole group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1",
		"HOME="+os.DevNull, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT=0", "GIT_CONFIG_PARAMETERS=")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
