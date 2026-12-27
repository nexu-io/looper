package github

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixFolder(t *testing.T) (c *Checkouts, dir, sha string) {
	t.Helper()
	tmp := t.TempDir()
	work := filepath.Join(tmp, "work")
	for _, args := range [][]string{{"init", "-q", "-b", "main", work}, {"-C", work, "add", "."}, {"-C", work, "commit", "-qm", "first"}} {
		if args[0] == "-C" && args[2] == "add" {
			for name, text := range map[string]string{"a.txt": "one\n", "b.txt": "two\n", "run.sh": "#!/bin/sh\n", ".github/workflows/ci.yml": "on: push\n"} {
				_ = os.MkdirAll(filepath.Dir(filepath.Join(work, name)), 0o755)
				if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
		if out, err := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	c = &Checkouts{Dir: filepath.Join(tmp, "own"), Remote: work}
	dir, sha, remove, err := c.Branch(t.Context(), "o/r", "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	return c, dir, sha
}

func TestAFixBecomesAPullRequest(t *testing.T) {
	_, dir, sha := fixFolder(t)
	if ch, err := Changed(t.Context(), dir); err != nil || ch.Diff != "" {
		t.Fatalf("nothing was changed: %q %v", ch.Diff, err)
	}
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("ä\n"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "new file.txt"), []byte("new\n"), 0o644)
	_ = os.Remove(filepath.Join(dir, "b.txt"))
	ch, err := Changed(t.Context(), dir)
	if err != nil || !strings.Contains(ch.Diff, "+ä") || !strings.Contains(ch.Diff, "-two") {
		t.Fatalf("%s %v", ch.Diff, err)
	}

	sent := map[string]string{}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch path := strings.TrimPrefix(r.URL.Path, "/repos/O/r/"); path {
		case "installation":
			_, _ = io.WriteString(w, `{"id":3}`)
		case "/app/installations/3/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		default:
			if path == "pulls" && sent[path] == "" { // the branch is there already, so this must not be the end
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			sent[path] = string(raw)
			_, _ = io.WriteString(w, `{"sha":"made","html_url":"https://github.com/O/r/pull/9"}`)
		}
	}))
	defer hub.Close()
	f, err := NewFixer(&App{ID: 1, Slug: "fixer", PEM: generateTestRSAKeyPEM(t)}, hub.URL, map[string]string{"o/r": "main"})
	if err != nil {
		t.Fatal(err)
	}
	link, err := f.Open(t.Context(), "O/r", 7, sha, "Fix it", "Because.", ch)
	if err != nil || link != "https://github.com/O/r/pull/9" {
		t.Fatal(link, err)
	}
	for path, want := range map[string]string{
		"git/trees":   `"base_tree":"` + sha + `"`,
		"git/commits": `"parents":["` + sha + `"]`,
		"git/refs":    `"ref":"refs/heads/looper/fix-7"`,
		"pulls":       `"body":"Fixes #7\n\nBecause."`,
	} {
		if !strings.Contains(sent[path], want) {
			t.Errorf("%s got %s", path, sent[path])
		}
	}
	var tree struct{ Tree []map[string]any }
	_ = json.Unmarshal([]byte(sent["git/trees"]), &tree)
	got := map[string]any{}
	for _, e := range tree.Tree {
		got[e["path"].(string)] = e["content"]
		if gone, listed := e["sha"]; e["path"] == "b.txt" && (!listed || gone != nil) {
			t.Error("b.txt is not removed")
		}
	}
	if len(got) != 3 || got["a.txt"] != "ä\n" || got["new file.txt"] != "new\n" {
		t.Errorf("%v", got)
	}

	// The next round goes on top of the first.
	if made, err := f.Add(t.Context(), "O/r", 7, "head", "Go on", "Because.", ch); err != nil || made != "made" {
		t.Fatal(made, err)
	}
	for path, want := range map[string]string{
		"git/trees": `"base_tree":"head"`, "git/commits": `"message":"Go on\n\nBecause.","tree":"made","parents":["head"]`, "git/refs/heads/looper/fix-7": `{"sha":"made","force":false}`,
	} {
		if !strings.Contains(sent[path], want) {
			t.Errorf("%s got %s", path, sent[path])
		}
	}
	for now, want := range map[Status]int{
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "O/r:looper/fix-7"}:    7,
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "o/R:looper/fix-7"}:    7, // GitHub keeps the case, the ledger does not
		{Pull: true, Base: "release", Author: "fixer[bot]", From: "O/r:looper/fix-7"}: 0,
		{Pull: true, Base: "main", Author: "somebody", From: "O/r:looper/fix-7"}:      0,
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "else/r:looper/fix-7"}: 0,
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "O/r:Looper/fix-7"}:    0,
		{Base: "main", Author: "fixer[bot]", From: "O/r:looper/fix-7"}:                0,
	} {
		if got := f.Issue("O/r", now); got != want {
			t.Errorf("%+v: %d", now, got)
		}
	}

	// Whatever else is asked for does not leave this machine.
	for _, x := range []struct{ method, path, body string }{
		{"POST", "repos/o/r/git/refs", `{"ref":"refs/heads/main"}`}, {"PATCH", "repos/o/r/git/refs/heads/looper/fix-7", `{"force":true}`}, {"PATCH", "repos/o/r/git/refs/heads/main", `{}`},
		{"POST", "repos/o/other/pulls", `{}`}, {"PUT", "repos/o/r/pulls/9/merge", `{}`}, {"POST", "repos/o/r/pulls/9/reviews", `{}`}, {"GET", "repos/o/r/pulls", `{}`},
	} {
		req, _ := f.gh.NewRequest(x.method, x.path, json.RawMessage(x.body))
		if _, err := f.gh.Do(t.Context(), req, nil); !errors.Is(err, ErrWriteBlocked) {
			t.Errorf("%s %s: %v", x.method, x.path, err)
		}
	}
}

func TestWhatAFixMayNotContain(t *testing.T) {
	for name, make := range map[string]func(dir string) error{
		"a workflow": func(d string) error { return os.WriteFile(filepath.Join(d, ".github/workflows/ci.yml"), nil, 0o644) },
		"a new action": func(d string) error {
			return errors.Join(os.Mkdir(filepath.Join(d, ".github/x"), 0o755), os.WriteFile(filepath.Join(d, ".github/x/y"), nil, 0o644))
		},
		"a link":   func(d string) error { return os.Symlink("/etc/hosts", filepath.Join(d, "link")) },
		"not text": func(d string) error { return os.WriteFile(filepath.Join(d, "x"), []byte{0xff, 0}, 0o644) },
	} {
		_, dir, _ := fixFolder(t)
		if err := make(dir); err != nil {
			t.Fatal(err)
		}
		if ch, err := Changed(t.Context(), dir); !errors.Is(err, ErrRefused) || strings.Contains(ch.Diff, "localhost") {
			t.Errorf("%s: %v\n%s", name, err, ch.Diff)
		}
	}
}
