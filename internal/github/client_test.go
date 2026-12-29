package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gh "github.com/google/go-github/v68/github"
)

func generateTestRSAKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

// Every read asks GitHub, although its answers claim to be fresh for a minute, and an answer that
// did not change comes from the cache. A diff and its pull request share a URL but not a cache.
func TestReadsAskEveryTimeAndUseTheCache(t *testing.T) {
	t.Parallel()
	var full, unchanged atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]string{
			"/repos/o/r/pulls/7":                `{"number":7,"title":"T","state":"open","head":{"sha":"abc"}}`,
			"/repos/o/r/commits/abc/check-runs": `{"check_runs":[{"name":"ci","status":"completed","conclusion":"failure"}]}`,
			"/repos/o/r/actions/runs":           `{"workflow_runs":[]}`,
			"/repos/o/r/pulls/7/comments":       `[{"id":1,"body":"old","original_position":3},{"id":2,"body":"now","position":4,"original_position":3,"original_line":9},{"id":3,"body":"on the file"}]`,
		}[r.URL.Path]
		if strings.HasSuffix(r.URL.Path, "/files") {
			body = `[{"filename":"a.go"}]`
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", `<http://x/?page=2>; rel="next"`)
				body = `[{"filename":"b.go"}]`
			}
		}
		tag := fmt.Sprintf("%q", fmt.Sprint(len(body)))
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			unchanged.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		full.Add(1)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := NewClient(ClientConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		p, err := c.observe(t.Context(), "o", "r", 7)
		if err != nil {
			t.Fatal(err)
		}
		if p.Title != "T" || fmt.Sprint(p.Files) != "[b.go a.go]" || len(p.Checks) != 1 || p.Checks[0].Conclusion != "failure" {
			t.Fatalf("%+v", p)
		}
		if len(p.Comments) != 2 || p.Comments[0].ID != 2 || p.Comments[0].Line != 9 || p.Comments[1].ID != 3 {
			t.Fatalf("comments on code that is gone do not count: %+v", p.Comments)
		}
	}
	if full.Load() != 6 || unchanged.Load() != 6 {
		t.Fatalf("%d full answers, %d unchanged", full.Load(), unchanged.Load())
	}
}

func TestSignsInAsTheAppAndChangesNothingUnasked(t *testing.T) {
	t.Parallel()
	var found, minted, changes atomic.Int32
	missing := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		asApp := strings.HasPrefix(auth, "Bearer ") && strings.Count(auth, ".") == 2
		switch {
		case strings.HasSuffix(r.URL.Path, "/installation") && asApp && !missing:
			found.Add(1)
			_, _ = w.Write([]byte(`{"id":5}`))
		case r.URL.Path == "/app/installations/5/access_tokens" && asApp:
			minted.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"token":"of-the-repo","expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339))
		case r.URL.Path == "/app/hook/deliveries" && asApp:
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/repos/o/r" && auth == "token of-the-repo":
			_, _ = w.Write([]byte(`{"id":7}`))
		default:
			if r.Method != http.MethodGet {
				changes.Add(1)
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	open := func() *Client {
		c, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := open()
	for range 2 {
		if id, err := c.RepositoryID(t.Context(), "O", "r"); id == 7 {
			t.Fatal("the server knows only o/r", err)
		}
		if id, err := c.RepositoryID(t.Context(), "o", "r"); err != nil || id != 7 {
			t.Fatal(id, err)
		}
	}
	if _, err := c.ListDeliveriesSince(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if found.Load() != 1 || minted.Load() != 1 {
		t.Errorf("signed in %d times with %d tokens", found.Load(), minted.Load())
	}
	for name, client := range map[string]*gh.Client{"reads": c.gh, "acts": c.writeGH} {
		for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			req, _ := client.NewRequest(method, "repos/o/r/issues/7/comments", map[string]string{"body": "no"})
			if _, err := client.Do(t.Context(), req, nil); !errors.Is(err, ErrWriteBlocked) {
				t.Errorf("%s: %s got %v", name, method, err)
			}
		}
	}
	if changes.Load() != 0 {
		t.Errorf("%d changes were sent", changes.Load())
	}
	missing = true
	_, err := open().RepositoryID(t.Context(), "o", "r")
	if err == nil || Final(err) || !strings.Contains(err.Error(), "https://github.com/apps/bot/installations/new") {
		t.Errorf("without an installation: %v", err)
	}
}

func TestAppCredentialsStayPrivate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "secrets", "app.json")
	if err := SaveApp(path, &gh.AppConfig{ID: gh.Ptr(int64(1)), Slug: gh.Ptr("bot")}); err == nil {
		t.Error("saved an App without a key")
	}
	if err := SaveApp(path, &gh.AppConfig{ID: gh.Ptr(int64(1)), Slug: gh.Ptr("bot"), PEM: gh.Ptr("KEY"), WebhookSecret: gh.Ptr("HOOK")}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, info.Mode(), err)
		}
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
	if err := SaveApp(path, &gh.AppConfig{ID: gh.Ptr(int64(2)), Slug: gh.Ptr("other"), PEM: gh.Ptr("OTHER")}); err == nil {
		t.Error("replaced the only copy of a key")
	}
	a, err := LoadApp(path)
	if err != nil || a.ID != 1 || a.Slug != "bot" || a.PEM != "KEY" {
		t.Fatal(err)
	}
	if said := fmt.Sprintf("%v %+v %s", a, *a, a); strings.Contains(said, "KEY") {
		t.Error(said)
	}
	for _, broken := range []string{`{"id":1,"slug":"bot"}`, `{"pem":"KEY"}`, `KEY`} {
		if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadApp(path); err == nil || strings.Contains(err.Error(), "KEY") {
			t.Errorf("%s: %v", broken, err)
		}
	}
	if _, err := LoadApp(path + "x"); err == nil {
		t.Error("a missing file must be an error")
	}
}

func TestCheckout(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	origin, work := filepath.Join(tmp, "origin.git"), filepath.Join(tmp, "work")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(text string) string {
		if err := os.WriteFile(filepath.Join(work, "a.go"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run(work, "add", ".")
		run(work, "commit", "-m", text)
		run(work, "push", "-f", "origin", "HEAD:refs/pull/7/head")
		return run(work, "rev-parse", "HEAD")
	}
	run(tmp, "init", "--bare", origin)
	run(tmp, "clone", origin, work)
	if err := os.Symlink("/etc/hosts", filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".gitattributes"), []byte("*.go -diff\n*.txt working-tree-encoding=UTF-16\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := commit("one")
	run(work, "push", "origin", "HEAD:refs/heads/v2/x")
	c := &Checkouts{Dir: filepath.Join(tmp, "own"), Remote: origin}
	see := func(sha, want, change string) {
		t.Helper()
		dir, remove, err := c.Checkout(t.Context(), "o/r", 7, sha, "v2/x")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, DiffFile))
		diff := string(raw)
		if err != nil || (change == "") != (diff == "") || !strings.Contains(diff, change) {
			t.Errorf("%s changes %.500q", want, diff)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "a.go")); string(got) != want {
			t.Errorf("%q instead of %q", got, want)
		}
		if info, err := os.Lstat(filepath.Join(dir, "link")); err != nil || info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("the link came out as a link: %v", err)
		}
		remove()
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("still there: %v", err)
		}
	}
	see(first, "one", "")
	second := commit("two")
	see(second, "two", "-one\n\\ No newline at end of file\n+two")
	see(first, "one", "") // the commit asked for, not the latest
	third := commit("three")
	see(second, "two", "+two") // and its own diff, whatever the pull request shows meanwhile
	for i := range 301 {       // GitHub shows 300
		if err := os.WriteFile(filepath.Join(work, fmt.Sprint("f", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	see(commit("many"), "many", "0\t0\tf300\n")
	see(third, "three", "+three")

	// What a pull request adds to another one that it contains, without what came from the target branch in between.
	write := func(name, text string) string {
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run(work, "add", ".")
		run(work, "commit", "-m", name)
		return run(work, "rev-parse", "HEAD")
	}
	run(work, "checkout", "-q", "-b", "below", first)
	below := write("below.md", "below")
	run(work, "checkout", "-q", "-b", "target", first)
	target := write("target.md", "target")
	run(work, "push", "origin", "HEAD:refs/heads/v2/x")
	run(work, "checkout", "-q", "-b", "side", first)
	side := write("below.md", "another")
	run(work, "checkout", "-q", "below")
	run(work, "merge", "-q", "-m", "up to date", "target")
	above := write("above.md", "above")
	run(work, "push", "-f", "origin", "HEAD:refs/pull/7/head", "side:refs/heads/side")
	dir, remove, err := c.Checkout(t.Context(), "o/r", 7, above, "v2/x")
	if err != nil {
		t.Fatal(err)
	}
	if err := fetch(t.Context(), filepath.Join(c.Dir, "mirrors", "o", "r.git"), "+refs/heads/side:refs/heads/side"); err != nil {
		t.Fatal(err)
	}
	for sha, want := range map[string]bool{side: false, target: false, below: true} {
		if ok, err := c.Own(t.Context(), "o/r", dir, 7, above, sha); err != nil || ok != want {
			t.Errorf("%v %v instead of %v", ok, err, want)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, OwnDiffFile))
	if own := string(raw); err != nil || !strings.Contains(own, "above.md") || strings.Contains(own, "below.md") || strings.Contains(own, "target.md") {
		t.Errorf("%v %s", err, own)
	}
	remove()
	run(work, "push", "-f", "origin", first+":refs/heads/v2/x")
	run(work, "checkout", "-q", "-B", "last", third)

	// What only a person may agree to is found however it is changed.
	c.People = []string{"O/R:a.go", "o/r:exams", "o/other:f0"}
	touched := func(want string) {
		t.Helper()
		sha := run(work, "rev-parse", "HEAD")
		if _, remove, err := c.Checkout(t.Context(), "o/r", 7, sha, "v2/x"); err != nil {
			t.Fatal(err)
		} else {
			remove()
		}
		if got, err := c.ForPeople(t.Context(), "o/r", 7, sha); err != nil || strings.Join(got, " ") != want {
			t.Errorf("%q %v instead of %q", got, err, want)
		}
	}
	run(work, "reset", "--hard", first)
	run(work, "commit", "--allow-empty", "-m", "nothing")
	run(work, "push", "-f", "origin", "HEAD:refs/pull/7/head")
	touched("")
	for _, name := range []string{"exams/one", "exams/two words", "exams-not"} {
		_ = os.MkdirAll(filepath.Join(work, "exams"), 0o755)
		if err := os.WriteFile(filepath.Join(work, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit("one")
	touched("exams")
	run(work, "push", "origin", "HEAD:refs/heads/v2/x")
	run(work, "mv", "exams/one", "elsewhere")
	run(work, "mv", "a.go", "b.go")
	run(work, "commit", "-m", "moved away")
	run(work, "push", "-f", "origin", "HEAD:refs/pull/7/head")
	touched("a.go exams")
	bare := filepath.Join(c.Dir, "mirrors", "o", "r.git")
	if to := run(tmp, "--git-dir", bare, "remote", "get-url", "--push", "origin"); to != "no_push" {
		t.Errorf("would push to %s", to)
	}
	if list := run(tmp, "--git-dir", bare, "worktree", "list"); strings.Contains(list, "\n") {
		t.Errorf("git still knows of folders that are gone:\n%s", list)
	}
	for slug, sha := range map[string]string{"o/r": strings.Repeat("0", 40), "../r": first, "o/..": first, "o/r/x": first} {
		if _, _, err := c.Checkout(t.Context(), slug, 7, sha, "v2/x"); err == nil {
			t.Errorf("%s at %s must fail", slug, sha)
		}
	}
	for sha, base := range map[string]string{"--output=x": "v2/x", second: "gone"} {
		if _, _, err := c.Checkout(t.Context(), "o/r", 7, sha, base); err == nil {
			t.Errorf("%s into %s must fail", sha, base)
		}
	}
}

func TestGitGivesUpOnASilentServer(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	if _, err := git(ctx, "ls-remote", srv.URL+"/x.git"); err == nil {
		t.Fatal("expected an error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("git helpers kept running for %s after the deadline", d)
	}
}

func TestGitNeverUsesAPersonsLogin(t *testing.T) {
	var asked, signedIn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Authorization") != "" {
			signedIn.Add(1)
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	for name, file := range map[string][2]string{
		"helper":  {".gitconfig", "[credential]\n\thelper = \"!f() { echo username=me; echo password=mine; }; f\"\n"},
		"netrc":   {".netrc", "machine 127.0.0.1 login me password mine\n"},
		"count":   {"none", ""},
		"params":  {"none", ""},
		"askpass": {"ask", "#!/bin/sh\necho mine\n"},
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, file[0]), []byte(file[1]), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		t.Setenv("GIT_ASKPASS", "")
		header := "Authorization: Basic bWU6bWluZQ=="
		switch name {
		case "askpass":
			t.Setenv("GIT_ASKPASS", filepath.Join(home, file[0]))
		case "count":
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "http.extraHeader")
			t.Setenv("GIT_CONFIG_VALUE_0", header)
		case "params":
			t.Setenv("GIT_CONFIG_PARAMETERS", "'http.extraHeader'='"+header+"'")
		}
		if _, err := git(t.Context(), "ls-remote", srv.URL+"/x.git"); err == nil {
			t.Errorf("%s: expected a refusal", name)
		}
	}
	if asked.Load() == 0 || signedIn.Load() != 0 {
		t.Errorf("signed in %d of %d times", signedIn.Load(), asked.Load())
	}
}
