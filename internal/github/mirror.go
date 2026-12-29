package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Checkouts puts pull requests into folders, to be read or changed and never run.
type Checkouts struct {
	Dir    string // absolute; keeps a copy of each repository, and the folders
	Remote string // instead of GitHub, for tests
	// People lists owner/repo:path of files and folders that only a person may agree to change.
	People []string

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
	if err := fetch(ctx, bare, fmt.Sprintf("+refs/pull/%d/head:refs/looper/pr/%d", number, number), fmt.Sprintf("+refs/heads/%s:refs/looper/base/%d", base, number)); err != nil {
		return "", nil, err
	}
	dir, gone, err := c.folder(ctx, bare, slug, fmt.Sprintf("pr-%d-", number), sha)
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

// OwnDiffFile is where Own puts what a commit adds to another pull request below it.
const OwnDiffFile = ".looper.own.diff"

// Own finds what a checked-out commit adds to an earlier one that it contains, and puts that into dir as
// OwnDiffFile. What came from the target branch in between is left out. It is false if the earlier commit is
// not below this one, is in the target branch already, or nothing can be told apart: they conflict, or have several points in common.
func (c *Checkouts) Own(ctx context.Context, slug, dir string, number int, sha, below string) (bool, error) {
	defer c.lock(slug)()
	bare, err := c.bare(ctx, slug)
	if err != nil {
		return false, err
	}
	target := fmt.Sprintf("refs/looper/base/%d", number)
	for _, in := range []struct {
		commit string
		want   bool
	}{{sha, true}, {target, false}} {
		_, err := git(ctx, "--git-dir", bare, "merge-base", "--is-ancestor", below, in.commit)
		if failed(err) {
			return false, err
		}
		if (err == nil) != in.want {
			return false, nil
		}
	}
	fork, err := git(ctx, "--git-dir", bare, "merge-base", "--all", target, sha)
	if err != nil || len(strings.Fields(fork)) != 1 {
		return false, err
	}
	tree, err := git(ctx, "--git-dir", bare, "merge-tree", "--write-tree", "--no-messages", below, strings.TrimSpace(fork))
	if err != nil { // 1 is a conflict
		if failed(err) {
			return false, err
		}
		return false, nil
	}
	_, err = git(ctx, "--git-dir", bare, "diff", "--numstat", "--patch", "--output="+filepath.Join(dir, OwnDiffFile), strings.TrimSpace(tree), sha)
	return err == nil, err
}

// ForPeople lists the paths of People in which a checked-out commit changes, moves or removes something.
// Like the diff, it comes from the commit itself, so it cannot be about another one.
func (c *Checkouts) ForPeople(ctx context.Context, slug string, number int, sha string) (touched []string, err error) {
	defer c.lock(slug)()
	for _, p := range c.People {
		repo, path, _ := strings.Cut(strings.TrimSpace(p), ":")
		if !strings.EqualFold(repo, slug) {
			continue
		}
		bare, err := c.bare(ctx, slug)
		if err != nil {
			return nil, err
		}
		out, err := git(ctx, "--literal-pathspecs", "--git-dir", bare, "diff", "--name-only", "--no-renames",
			fmt.Sprintf("refs/looper/base/%d...%s", number, sha), "--", path)
		if err != nil {
			return nil, err
		}
		if out != "" {
			touched = append(touched, path)
		}
	}
	return touched, nil
}

// Branch puts the latest commit of a branch into a new folder, to be changed there.
func (c *Checkouts) Branch(ctx context.Context, slug, branch string) (dir, sha string, remove func(), err error) {
	if !plainSlug.MatchString(slug) {
		return "", "", nil, fmt.Errorf("no repository %s", slug)
	}
	defer c.lock(slug)()
	bare, err := c.bare(ctx, slug)
	if err != nil {
		return "", "", nil, err
	}
	ref := "refs/looper/branch/" + branch
	if err := fetch(ctx, bare, "+refs/heads/"+branch+":"+ref); err != nil {
		return "", "", nil, err
	}
	if sha, err = git(ctx, "--git-dir", bare, "rev-parse", "--verify", ref); err != nil {
		return "", "", nil, err
	}
	sha = strings.TrimSpace(sha)
	dir, gone, err := c.folder(ctx, bare, slug, "fix-", sha)
	if err != nil {
		gone()
		return "", "", nil, err
	}
	return dir, sha, func() { defer c.lock(slug)(); gone() }, nil
}

// Merge is a pull request put together with its target branch, for someone to settle what does not fit.
// Without a target it is the pull request alone, for one more commit on top.
type Merge struct {
	Head, Target string   // the two commits
	Conflicts    []string // files that git could not settle

	unsettled    string // the commit with git's markers
	bare, remote string
}

// OnTopOf is for a commit on top of head, in the branch that a pull request comes from.
func (c *Checkouts) OnTopOf(ctx context.Context, slug, head string) (*Merge, error) {
	defer c.lock(slug)()
	bare, err := c.bare(ctx, slug)
	return &Merge{Head: head, bare: bare, remote: c.Remote}, err
}

// Merge changes a folder made by Checkout into one, with git's markers in the files that do not fit.
// from (owner/repo:branch) is where it is to be pushed. It says at once if GitHub would refuse that.
func (c *Checkouts) Merge(ctx context.Context, slug, from, dir string, number int, head string) (*Merge, error) {
	defer c.lock(slug)()
	bare, err := c.bare(ctx, slug)
	if err != nil {
		return nil, err
	}
	target, err := git(ctx, "--git-dir", bare, "rev-parse", "--verify", fmt.Sprintf("refs/looper/base/%d", number))
	if err != nil {
		return nil, err
	}
	m := &Merge{Head: head, Target: strings.TrimSpace(target), bare: bare, remote: c.Remote}
	out, err := git(ctx, "--git-dir", bare, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", m.Head, m.Target)
	list := strings.Split(strings.TrimRight(out, "\x00"), "\x00") // the tree, then the files
	if failed(err) {
		return nil, err
	}
	m.Conflicts = list[1:]
	if i := slices.IndexFunc(m.Conflicts, underGitHub); i >= 0 {
		return nil, fmt.Errorf("%w: the conflict in %s is for a person", ErrRefused, m.Conflicts[i])
	}
	if fork, _, _ := strings.Cut(from, ":"); !strings.EqualFold(fork, slug) {
		if err := m.bringsWorkflow(ctx, list[0], cmp.Or(c.Remote, "https://github.com/"+fork+".git")); err != nil {
			return nil, err
		}
	}
	if m.unsettled, err = m.commit(ctx, list[0], "looper", "Not settled"); err == nil {
		_, err = git(ctx, "-C", dir, "checkout", "--quiet", "--force", "--detach", m.unsettled)
	}
	return m, err
}

var errWorkflow = fmt.Errorf("%w: GitHub lets no App bring a workflow file into a fork that has it on no branch. Once its author has pressed \"Sync fork\" on the page of the fork, this can be asked for again", ErrRefused)

// bringsWorkflow is errWorkflow if the tree has a workflow file that is on no branch of the fork.
func (m *Merge) bringsWorkflow(ctx context.Context, tree, fork string) error {
	if _, err := git(ctx, "--git-dir", m.bare, "fetch", "--no-tags", "--prune", fork, "+refs/heads/*:refs/looper/fork/*"); err != nil {
		return err
	}
	refs, err := git(ctx, "--git-dir", m.bare, "for-each-ref", "--format=%(objectname)", "refs/looper/fork/")
	if err != nil {
		return err
	}
	has := map[string]bool{"": true}
	for _, at := range append(strings.Fields(refs), tree) { // the tree comes last
		out, err := git(ctx, "--git-dir", m.bare, "ls-tree", "-r", "-z", at, "--", ".github/workflows/")
		if err != nil {
			return err
		}
		for _, file := range strings.Split(out, "\x00") {
			if at == tree && !has[file] {
				return errWorkflow
			}
			has[file] = true
		}
	}
	return nil
}

// markers are lines as git writes them: a name comes after a space.
var markers = regexp.MustCompile(`^(<{7,}|={7,}|>{7,})([[:space:]]|$)`)

// settled looks for lines like git's markers that neither side had. A heading in Markdown can look like one.
func (m *Merge) settled(ctx context.Context, tree string) error {
	if m.Target == "" {
		return nil
	}
	changed, err := git(ctx, "--git-dir", m.bare, "diff-tree", "-r", "--name-status", "--no-renames", "-z", m.unsettled, tree)
	if err != nil {
		return err
	}
	files, added := slices.Clone(m.Conflicts), map[string]bool{} // and where the writer may have moved something
	for status := strings.Split(changed, "\x00"); len(status) > 1; status = status[2:] {
		files, added[status[1]] = append(files, status[1]), status[0] == "A"
	}
	type marker struct{ file, above, line string }
	const anything = "\n"      // above
	var seen [3]map[marker]int // in each file, and in all of them: a heading can move to a new file, with the line above
	moved := map[marker]bool{}
	for i, from := range []string{tree, m.Head, m.Target} {
		seen[i] = map[marker]int{}
		out, err := git(ctx, append([]string{"--git-dir", m.bare, "--literal-pathspecs", "grep", "--null", "-B1", "-E", "-e", markers.String(), from, "--"}, files...)...)
		if failed(err) {
			return err
		}
		above := ""
		for _, line := range strings.Split(out, "\n") {
			file, line, _ := strings.Cut(strings.TrimPrefix(line, from+":"), "\x00") // or -- between two places
			if text := strings.TrimSpace(line); markers.MatchString(line) {
				heading := marker{"", above, text}
				seen[i][heading]++
				seen[i][marker{"", anything, text}]++
				if added[file] {
					moved[heading] = true
				} else {
					seen[i][marker{file, "", text}]++
				}
			}
			above = strings.TrimSpace(line)
		}
	}
	for at, n := range seen[0] {
		if (at.file != "" || at.above == anything || moved[at]) && n > max(seen[1][at], seen[2][at]) {
			return fmt.Errorf("%w: a conflict is not settled in %s: %s", ErrRefused, cmp.Or(at.file, strings.Join(files, ", ")), at.line)
		}
	}
	return nil
}

// failed leaves out the 1 that git exits with to say that there are conflicts, or that it found nothing.
func failed(err error) bool {
	var exit *exec.ExitError
	return err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1)
}

func (m *Merge) commit(ctx context.Context, tree, author, message string) (string, error) {
	args := []string{"--git-dir", m.bare, "-c", "user.name=" + author, "-c", "user.email=" + author + "@users.noreply.github.com", "commit-tree", tree, "-p", m.Head, "-m", message}
	if m.Target != "" {
		args = append(args, "-p", m.Target)
	}
	sha, err := git(ctx, args...)
	return strings.TrimSpace(sha), err
}

func fetch(ctx context.Context, bare string, refs ...string) (err error) {
	for try := 1; ; try++ {
		if _, err = git(ctx, append([]string{"--git-dir", bare, "fetch", "--no-tags", "origin"}, refs...)...); err == nil || try == 3 || ctx.Err() != nil {
			return err
		}
	}
}

// folder makes a new folder with one commit. gone removes it, also after an error.
func (c *Checkouts) folder(ctx context.Context, bare, slug, name, sha string) (dir string, gone func(), err error) {
	gone = func() {
		if dir != "" {
			_ = os.RemoveAll(dir)
			_, _ = git(context.Background(), "--git-dir", bare, "worktree", "prune")
		}
	}
	parent := filepath.Join(c.Dir, "worktrees", filepath.FromSlash(slug))
	if err = os.MkdirAll(parent, 0o755); err == nil {
		dir, err = os.MkdirTemp(parent, name)
	}
	if err == nil {
		_, err = git(ctx, "--git-dir", bare, "worktree", "add", "--detach", "--force", dir, sha)
	}
	return dir, gone, err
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
func git(ctx context.Context, args ...string) (string, error) { return gitWith(ctx, nil, args...) }

func gitWith(ctx context.Context, env []string, args ...string) (string, error) {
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
	cmd.Env = append(cmd.Env, env...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
