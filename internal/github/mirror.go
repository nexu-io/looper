package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var validSlugRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// MirrorConfig configures the read-only bare mirror and detached worktree materializer.
type MirrorConfig struct {
	// BaseDir holds local bare mirrors and temporary detached worktrees.
	BaseDir string
	// ReferenceRepo is an optional local read-only seed repo passed via `--reference-if-able`.
	// This repository is NEVER modified.
	ReferenceRepo string
	// RemoteURL optionally overrides the git remote URL (primarily for local git tests).
	// Defaults to https://github.com/<owner>/<repo>.git.
	RemoteURL string
	// Token is an optional GitHub token used only in-memory for private HTTPS clones/fetches.
	Token string
}

// MaterializedWorktree represents an isolated read-only detached git worktree.
type MaterializedWorktree struct {
	MirrorPath   string
	WorktreePath string
	HeadSHA      string
	Cleanup      func() error
}

// MirrorManager manages read-only bare git mirrors and detached PR worktrees.
// It never pushes, never runs git hooks, never materializes symlinks, and never
// mutates the configured ReferenceRepo.
type MirrorManager struct {
	cfg    MirrorConfig
	mu     sync.Mutex
	repoMu map[string]*sync.Mutex
	wtSeq  atomic.Uint64
}

// NewMirrorManager creates a MirrorManager with safe defaults.
func NewMirrorManager(cfg MirrorConfig) (*MirrorManager, error) {
	if strings.TrimSpace(cfg.BaseDir) == "" {
		return nil, fmt.Errorf("MirrorConfig.BaseDir is required")
	}
	absBase, err := filepath.Abs(cfg.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve mirror BaseDir: %w", err)
	}
	cfg.BaseDir = absBase
	if cfg.ReferenceRepo != "" {
		absRef, err := filepath.Abs(cfg.ReferenceRepo)
		if err != nil {
			return nil, fmt.Errorf("resolve ReferenceRepo: %w", err)
		}
		cfg.ReferenceRepo = absRef
	}
	return &MirrorManager{
		cfg:    cfg,
		repoMu: make(map[string]*sync.Mutex),
	}, nil
}

func (m *MirrorManager) lockRepo(key string) func() {
	m.mu.Lock()
	rm, ok := m.repoMu[key]
	if !ok {
		rm = &sync.Mutex{}
		m.repoMu[key] = rm
	}
	m.mu.Unlock()
	rm.Lock()
	return rm.Unlock
}

func validateSlug(label, val string) error {
	if val == "" || val == "." || val == ".." || !validSlugRe.MatchString(val) {
		return fmt.Errorf("invalid %s %q", label, val)
	}
	return nil
}

func (m *MirrorManager) remoteURL(owner, repo string) string {
	if m.cfg.RemoteURL != "" {
		return m.cfg.RemoteURL
	}
	return fmt.Sprintf("https://github.com/%s/%s.git", owner, repo)
}

func (m *MirrorManager) mirrorPath(owner, repo string) string {
	return filepath.Join(m.cfg.BaseDir, "mirrors", owner, repo+".git")
}

// EnsureMirror ensures a read-only bare mirror exists for owner/repo.
// Uses `--reference-if-able <ReferenceRepo>` when configured so objects are shared
// without ever modifying ReferenceRepo.
func (m *MirrorManager) EnsureMirror(ctx context.Context, owner, repo string) (string, error) {
	if err := validateSlug("owner", owner); err != nil {
		return "", err
	}
	if err := validateSlug("repo", repo); err != nil {
		return "", err
	}
	unlock := m.lockRepo(owner + "/" + repo)
	defer unlock()

	return m.ensureMirrorLocked(ctx, owner, repo)
}

func (m *MirrorManager) ensureMirrorLocked(ctx context.Context, owner, repo string) (string, error) {
	mp := m.mirrorPath(owner, repo)
	if _, err := os.Stat(filepath.Join(mp, "HEAD")); err == nil {
		return mp, nil
	}

	if err := os.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
		return "", fmt.Errorf("create mirror parent dir: %w", err)
	}

	remote := m.remoteURL(owner, repo)
	args := m.safeGitPrefix(remote)
	args = append(args, "clone", "--bare")
	if m.cfg.ReferenceRepo != "" {
		if info, err := os.Stat(m.cfg.ReferenceRepo); err == nil && info.IsDir() {
			args = append(args, "--reference-if-able", m.cfg.ReferenceRepo)
		}
	}
	args = append(args, remote, mp)

	if _, err := m.runGit(ctx, args...); err != nil {
		_ = os.RemoveAll(mp)
		return "", fmt.Errorf("bare clone %s/%s: %w", owner, repo, err)
	}

	// Hard-disable pushing at the git remote level as defense-in-depth.
	disablePush := []string{"--git-dir", mp, "remote", "set-url", "--push", "origin", "no_push"}
	if _, err := m.runGit(ctx, disablePush...); err != nil {
		return "", fmt.Errorf("disable push on bare mirror: %w", err)
	}
	return mp, nil
}

// PreparePRWorktree fetches `refs/pull/<prNum>/head` into the bare mirror and creates
// a detached read-only worktree (`-c core.symlinks=false -c core.hooksPath=/dev/null`).
// Untrusted PR code is never executed.
func (m *MirrorManager) PreparePRWorktree(ctx context.Context, owner, repo string, prNum int, expectedSHA string) (*MaterializedWorktree, error) {
	if err := validateSlug("owner", owner); err != nil {
		return nil, err
	}
	if err := validateSlug("repo", repo); err != nil {
		return nil, err
	}
	if prNum <= 0 {
		return nil, fmt.Errorf("invalid PR number: %d", prNum)
	}

	unlock := m.lockRepo(owner + "/" + repo)
	defer unlock()

	mp, err := m.ensureMirrorLocked(ctx, owner, repo)
	if err != nil {
		return nil, err
	}

	remote := m.remoteURL(owner, repo)
	refspec := fmt.Sprintf("+refs/pull/%d/head:refs/looper/pr/%d", prNum, prNum)
	fetchArgs := m.safeGitPrefix(remote)
	fetchArgs = append(fetchArgs, "--git-dir", mp, "fetch", "--no-tags", "origin", refspec)
	for try := 1; ; try++ {
		_, err := m.runGit(ctx, fetchArgs...)
		if err == nil {
			break
		}
		if try == 3 || ctx.Err() != nil {
			return nil, fmt.Errorf("fetch PR #%d ref: %w", prNum, err)
		}
	}

	targetRef := fmt.Sprintf("refs/looper/pr/%d", prNum)
	headSHA, err := m.runGit(ctx, "--git-dir", mp, "rev-parse", targetRef)
	if err != nil {
		return nil, fmt.Errorf("resolve PR #%d head SHA: %w", prNum, err)
	}
	headSHA = strings.TrimSpace(headSHA)

	// If caller pinned an expectedSHA and that object is present in the mirror,
	// materialize that exact commit for deterministic review.
	checkoutSHA := headSHA
	if expectedSHA != "" && expectedSHA != headSHA {
		if _, err := m.runGit(ctx, "--git-dir", mp, "cat-file", "-e", expectedSHA+"^{commit}"); err == nil {
			checkoutSHA = expectedSHA
		}
	}

	shortSHA := checkoutSHA
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}
	seq := m.wtSeq.Add(1)
	wtRoot := filepath.Join(m.cfg.BaseDir, "worktrees", owner, repo)
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create worktree parent dir: %w", err)
	}
	wtPath := filepath.Join(wtRoot, fmt.Sprintf("pr-%d-%s-%d", prNum, shortSHA, seq))
	_ = os.RemoveAll(wtPath)

	wtArgs := []string{
		"-c", "core.symlinks=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"--git-dir", mp,
		"worktree", "add", "--detach", "--force", wtPath, checkoutSHA,
	}
	if _, err := m.runGit(ctx, wtArgs...); err != nil {
		_ = os.RemoveAll(wtPath)
		return nil, fmt.Errorf("create detached worktree for PR #%d: %w", prNum, err)
	}

	cleanup := func() error {
		cUnlock := m.lockRepo(owner + "/" + repo)
		defer cUnlock()
		_, rmErr := m.runGit(context.Background(),
			"-c", "core.hooksPath=/dev/null",
			"--git-dir", mp,
			"worktree", "remove", "--force", wtPath,
		)
		osErr := os.RemoveAll(wtPath)
		_, _ = m.runGit(context.Background(), "--git-dir", mp, "worktree", "prune")
		if osErr != nil {
			return osErr
		}
		// If directory is already gone, treat worktree remove noise as non-fatal.
		if _, statErr := os.Stat(wtPath); os.IsNotExist(statErr) {
			return nil
		}
		return rmErr
	}

	return &MaterializedWorktree{
		MirrorPath:   mp,
		WorktreePath: wtPath,
		HeadSHA:      checkoutSHA,
		Cleanup:      cleanup,
	}, nil
}

func (m *MirrorManager) safeGitPrefix(remote string) []string {
	args := []string{
		"-c", "core.symlinks=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}
	if m.cfg.Token != "" && strings.HasPrefix(remote, "https://github.com/") {
		basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + m.cfg.Token))
		args = append(args, "-c", "http.https://github.com/.extraHeader=AUTHORIZATION: basic "+basic)
	}
	return args
}

// gitTimeout bounds one git command. A dropped connection can otherwise hang it forever.
const gitTimeout = 10 * time.Minute

func (m *MirrorManager) runGit(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	// Give up on a transfer that has been nearly silent for 20s, long before the hard limit.
	args = append([]string{"-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=20"}, args...)
	cmd := exec.CommandContext(ctx, "git", args...)
	// git runs helpers that hold our pipes open, so stop the whole group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if m.cfg.Token != "" {
			errText = strings.ReplaceAll(errText, m.cfg.Token, "[REDACTED]")
		}
		return "", fmt.Errorf("git %s failed: %w (%s)", safeArgSummary(args), err, errText)
	}
	return stdout.String(), nil
}

func safeArgSummary(args []string) string {
	cleaned := make([]string, 0, len(args))
	for _, a := range args {
		if strings.Contains(a, "extraHeader=") {
			cleaned = append(cleaned, "http.extraHeader=[REDACTED]")
			continue
		}
		cleaned = append(cleaned, a)
	}
	return strings.Join(cleaned, " ")
}
