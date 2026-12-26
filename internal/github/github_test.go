package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientETag304AndMetadataParsing(t *testing.T) {
	t.Parallel()

	const (
		prSHA         = "7a3cf7c58f623c0b7c260231f1ab3a26494b1045"
		expectedDiff  = "diff --git a/internal/reviewer/runner.go b/internal/reviewer/runner.go\n--- a/internal/reviewer/runner.go\n+++ b/internal/reviewer/runner.go\n@@ -1 +1 @@\n-old\n+new\n"
		expectedToken = "test-ram-token-only"
	)

	var (
		seenAuthCount atomic.Int64
		server304s    atomic.Int64
	)

	serveWithETag := func(w http.ResponseWriter, r *http.Request, etag, contentType string, body []byte) {
		if r.Header.Get("Authorization") == "Bearer "+expectedToken {
			seenAuthCount.Add(1)
		}
		w.Header().Set("ETag", etag)
		// Force conditional revalidation on every repeat request so httpcache exercises real HTTP 304.
		w.Header().Set("Cache-Control", "no-cache")
		if r.Header.Get("If-None-Match") == etag {
			server304s.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/repos/nexu-io/looper/pulls/719", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept"), ".diff") {
			serveWithETag(w, r, `"diff-v1"`, "application/vnd.github.v3.diff", []byte(expectedDiff))
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"number":          719,
			"title":           "fix: prevent reviewer discovery output truncation",
			"body":            "Ensures reviewer output is not truncated.",
			"state":           "open",
			"html_url":        "https://github.com/nexu-io/looper/pull/719",
			"draft":           false,
			"mergeable":       true,
			"mergeable_state": "clean",
			"changed_files":   2,
			"additions":       42,
			"deletions":       5,
			"user":            map[string]any{"login": "alice"},
			"head":            map[string]any{"ref": "fix/truncation", "sha": prSHA},
			"base":            map[string]any{"ref": "main"},
		})
		serveWithETag(w, r, `"pr-v1"`, "application/json", payload)
	})

	mux.HandleFunc("/repos/nexu-io/looper/pulls/719/files", func(w http.ResponseWriter, r *http.Request) {
		payload, _ := json.Marshal([]map[string]any{
			{
				"filename":  "internal/reviewer/runner.go",
				"status":    "modified",
				"additions": 30,
				"deletions": 5,
				"changes":   35,
				"patch":     "@@ -1 +1 @@\n-old\n+new",
			},
			{
				"filename":  "internal/reviewer/runner_test.go",
				"status":    "added",
				"additions": 12,
				"deletions": 0,
				"changes":   12,
			},
		})
		serveWithETag(w, r, `"files-v1"`, "application/json", payload)
	})

	mux.HandleFunc("/repos/nexu-io/looper/commits/"+prSHA+"/check-runs", func(w http.ResponseWriter, r *http.Request) {
		payload, _ := json.Marshal(map[string]any{
			"total_count": 2,
			"check_runs": []map[string]any{
				{"name": "go-test", "status": "completed", "conclusion": "success", "html_url": "https://example.test/check/1"},
				{"name": "golangci-lint", "status": "completed", "conclusion": "success", "html_url": "https://example.test/check/2"},
			},
		})
		serveWithETag(w, r, `"checks-v1"`, "application/json", payload)
	})

	mux.HandleFunc("/repos/nexu-io/looper/pulls/719/comments", func(w http.ResponseWriter, r *http.Request) {
		payload, _ := json.Marshal([]map[string]any{
			{
				"id":                101,
				"path":              "internal/reviewer/runner.go",
				"line":              42,
				"position":          10,
				"original_position": 10,
				"body":              "Please double-check buffer limit here.",
				"user":              map[string]any{"login": "bob"},
			},
			{
				"id":                102,
				"path":              "internal/reviewer/runner.go",
				"original_line":     12,
				"position":          nil,
				"original_position": 5,
				"body":              "Outdated comment from earlier force-push.",
				"user":              map[string]any{"login": "carol"},
			},
		})
		serveWithETag(w, r, `"comments-v1"`, "application/json", payload)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client, err := NewClient(context.Background(), ClientConfig{
		Token:        expectedToken,
		BaseURL:      srv.URL,
		DisableGHCLI: true,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// First pass: cold cache -> 5 upstream 200 OKs.
	meta1, err := client.FetchPRMetadata(context.Background(), "nexu-io", "looper", 719)
	if err != nil {
		t.Fatalf("FetchPRMetadata(1): %v", err)
	}
	diff1, err := client.FetchPRDiff(context.Background(), "nexu-io", "looper", 719)
	if err != nil {
		t.Fatalf("FetchPRDiff(1): %v", err)
	}

	if meta1.Number != 719 || meta1.HeadRefOID != prSHA || meta1.BaseRefName != "main" {
		t.Fatalf("unexpected PR metadata: %+v", meta1)
	}
	if meta1.Author != "alice" || meta1.IsDraft || meta1.Mergeable == nil || !*meta1.Mergeable {
		t.Fatalf("unexpected author/draft/mergeable: %+v", meta1)
	}
	if meta1.ChangedFiles != 2 || len(meta1.Files) != 2 {
		t.Fatalf("expected 2 changed files, got changedFiles=%d len=%d", meta1.ChangedFiles, len(meta1.Files))
	}
	if len(meta1.CheckRuns) != 2 || meta1.CheckRuns[0].Conclusion != "success" {
		t.Fatalf("unexpected check runs: %+v", meta1.CheckRuns)
	}
	if len(meta1.UnresolvedComments) != 1 || meta1.UnresolvedComments[0].ID != 101 {
		t.Fatalf("expected 1 active unresolved comment (filtering outdated #102), got: %+v", meta1.UnresolvedComments)
	}
	if meta1.ETag != `"pr-v1"` || meta1.FromCache {
		t.Fatalf("expected cold ETag \"pr-v1\" FromCache=false, got etag=%q fromCache=%v", meta1.ETag, meta1.FromCache)
	}
	if diff1 != expectedDiff {
		t.Fatalf("unexpected diff:\ngot:  %q\nwant: %q", diff1, expectedDiff)
	}

	stats1 := client.Stats()
	if stats1.Upstream200 != 5 || stats1.NotModified304 != 0 {
		t.Fatalf("unexpected cold stats: %+v", stats1)
	}

	// Second pass: warm cache -> every endpoint revalidates via If-None-Match and receives HTTP 304!
	meta2, err := client.FetchPRMetadata(context.Background(), "nexu-io", "looper", 719)
	if err != nil {
		t.Fatalf("FetchPRMetadata(2): %v", err)
	}
	diff2, err := client.FetchPRDiff(context.Background(), "nexu-io", "looper", 719)
	if err != nil {
		t.Fatalf("FetchPRDiff(2): %v", err)
	}

	if !meta2.FromCache {
		t.Fatalf("expected second FetchPRMetadata to be served from cache after HTTP 304")
	}
	if meta2.HeadRefOID != prSHA || diff2 != expectedDiff {
		t.Fatalf("cached metadata/diff mismatch after 304 revalidation")
	}

	stats2 := client.Stats()
	if stats2.NotModified304 != 5 {
		t.Fatalf("expected 5 real HTTP 304 responses, got %d (server saw %d)", stats2.NotModified304, server304s.Load())
	}
	if stats2.CacheHits != 5 {
		t.Fatalf("expected 5 httpcache hits, got %d", stats2.CacheHits)
	}
	if seenAuthCount.Load() != 10 {
		t.Fatalf("expected Authorization header on all 10 requests, saw %d", seenAuthCount.Load())
	}
}

func TestClientReadOnlyGuardBlocksMutations(t *testing.T) {
	t.Parallel()

	var serverHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := NewClient(context.Background(), ClientConfig{
		BaseURL:      srv.URL,
		DisableGHCLI: true,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req, err := http.NewRequest(method, srv.URL+"/repos/nexu-io/looper/issues/719/comments", strings.NewReader(`{"body":"nope"}`))
		if err != nil {
			t.Fatalf("NewRequest(%s): %v", method, err)
		}
		resp, err := client.RawHTTPClient().Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, ErrWriteBlocked) {
			t.Fatalf("method %s: expected ErrWriteBlocked, got err=%v", method, err)
		}
	}
	if serverHits.Load() != 0 {
		t.Fatalf("expected 0 server hits for blocked mutating methods, got %d", serverHits.Load())
	}
}

func TestMirrorManagerReadOnlyWorktreeAndReferenceRepoUntouched(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	originBare := filepath.Join(tmp, "origin.git")
	workRepo := filepath.Join(tmp, "work")
	refRepo := filepath.Join(tmp, "ref-seed")
	mirrorBase := filepath.Join(tmp, "mirror-store")

	gitRun := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	gitRun(tmp, "init", "--bare", "-b", "main", originBare)
	gitRun(tmp, "clone", originBare, workRepo)
	if err := os.WriteFile(filepath.Join(workRepo, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(workRepo, "add", "README.md")
	gitRun(workRepo, "commit", "-m", "init")
	gitRun(workRepo, "push", "origin", "HEAD:refs/heads/main")

	// Seed a local reference repository (standing in for /Users/heggria/code/.repro/looper-src-20261224).
	gitRun(tmp, "clone", originBare, refRepo)
	refHeadBefore := gitRun(refRepo, "rev-parse", "HEAD")

	// Create PR #719 commit containing a modified file AND a git symlink (to prove core.symlinks=false).
	gitRun(workRepo, "checkout", "-b", "pr-719")
	if err := os.WriteFile(filepath.Join(workRepo, "change.go"), []byte("package main\n// pr 719\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(workRepo, "evil_link.txt")); err != nil {
		t.Fatal(err)
	}
	gitRun(workRepo, "add", "change.go", "evil_link.txt")
	gitRun(workRepo, "commit", "-m", "pr 719 commit")
	prSHA := gitRun(workRepo, "rev-parse", "HEAD")
	gitRun(workRepo, "push", "origin", "HEAD:refs/pull/719/head")

	mgr, err := NewMirrorManager(MirrorConfig{
		BaseDir:       mirrorBase,
		ReferenceRepo: refRepo,
		RemoteURL:     originBare,
	})
	if err != nil {
		t.Fatalf("NewMirrorManager: %v", err)
	}

	wt, err := mgr.PreparePRWorktree(context.Background(), "nexu-io", "looper", 719, prSHA)
	if err != nil {
		t.Fatalf("PreparePRWorktree: %v", err)
	}

	if wt.HeadSHA != prSHA {
		t.Fatalf("expected HeadSHA %s, got %s", prSHA, wt.HeadSHA)
	}
	gotContent, err := os.ReadFile(filepath.Join(wt.WorktreePath, "change.go"))
	if err != nil || !strings.Contains(string(gotContent), "pr 719") {
		t.Fatalf("unexpected change.go in worktree: err=%v content=%q", err, string(gotContent))
	}

	// Verify core.symlinks=false prevented materializing a live symlink.
	info, err := os.Lstat(filepath.Join(wt.WorktreePath, "evil_link.txt"))
	if err != nil {
		t.Fatalf("Lstat evil_link.txt: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected core.symlinks=false to materialize plain file, got live symlink")
	}

	// Verify push is hard-disabled on the bare mirror.
	pushURL := gitRun(tmp, "--git-dir", wt.MirrorPath, "remote", "get-url", "--push", "origin")
	if pushURL != "no_push" {
		t.Fatalf("expected mirror push URL to be no_push, got %q", pushURL)
	}

	// Verify ReferenceRepo was never modified.
	if status := gitRun(refRepo, "status", "--porcelain"); status != "" {
		t.Fatalf("ReferenceRepo was modified! status=%q", status)
	}
	if refHeadAfter := gitRun(refRepo, "rev-parse", "HEAD"); refHeadAfter != refHeadBefore {
		t.Fatalf("ReferenceRepo HEAD changed: %s -> %s", refHeadBefore, refHeadAfter)
	}

	// Verify Cleanup removes the detached worktree cleanly.
	if err := wt.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if _, err := os.Stat(wt.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree %s to be deleted after Cleanup, stat err=%v", wt.WorktreePath, err)
	}
}

func TestReadsRevalidateDespiteGitHubMaxAge(t *testing.T) {
	t.Parallel()
	var hits, notModified atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("If-None-Match") == `"v1"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`{"id":7}`))
	}))
	defer srv.Close()
	client, err := NewClient(context.Background(), ClientConfig{BaseURL: srv.URL, DisableGHCLI: true})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if id, err := client.RepositoryID(context.Background(), "nexu-io", "looper"); err != nil || id != 7 {
			t.Fatalf("RepositoryID = %d, %v", id, err)
		}
	}
	if hits.Load() != 2 || notModified.Load() != 1 {
		t.Fatalf("expected the second read to revalidate with a 304: hits=%d 304=%d", hits.Load(), notModified.Load())
	}
}

func TestGitGivesUpOnASilentServer(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	m, err := NewMirrorManager(MirrorConfig{BaseDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	if _, err := m.runGit(ctx, "ls-remote", srv.URL+"/x.git"); err == nil {
		t.Fatal("expected an error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("git helpers kept running for %s after the deadline", d)
	}
}
