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
	"unicode/utf8"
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
			if path == "pulls" && sent[path] == "" { // the branch is there already
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			var pr struct{ Body string }
			if _ = json.Unmarshal(raw, &pr); utf8.RuneCountInString(pr.Body) > 65_536 {
				w.WriteHeader(http.StatusUnprocessableEntity)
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
	if link, err := f.Open(t.Context(), "O/r", "looper/fix-7", 7, sha, "Fix it", "Because.", ch); err == nil {
		t.Fatal("GitHub failed, but not this: ", link)
	}
	link, err := f.Offer(t.Context(), "O/r", "looper/fix-7", "Fix it\n\nFixes #7\n\nBecause.")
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

	// GitHub refuses a longer description, on every try. The commit keeps all of it.
	const most = 65_536
	fill := func(n int, end string) string {
		return strings.Repeat("ä", n-len("Fixes #7\n\n")-utf8.RuneCountInString(end)) + end
	}
	for _, tc := range []struct {
		body, end string // and how the description ends
	}{
		{fill(most, " Fixes #1234"), " Fixes #1234"},
		{fill(65_002, " Fixes #1234") + strings.Repeat("ä", most), "ä Fixes # …[truncated]"},
		{fill(65_002, " https://github.com/o/r/issues/1234") + strings.Repeat("ä", most), "ä https://github.com/o/r/issues/ …[truncated]"},
		{fill(64_990, "\u3000") + strings.Repeat("字", most), "字 …[truncated]"},
		{fill(65_000, "\u00a0") + strings.Repeat("字", most), "\u00a0 …[truncated]"},
	} {
		delete(sent, "pulls") // so it fails once more
		if link, err := f.Open(t.Context(), "O/r", "looper/fix-7", 7, sha, "Fix it", tc.body, ch); err == nil {
			t.Fatal("GitHub failed, but not this: ", link)
		}
		var saved struct{ Message string }
		if err := json.Unmarshal([]byte(sent["git/commits"]), &saved); err != nil || !strings.HasSuffix(saved.Message, tc.body) {
			t.Fatal("the commit lost a part", err)
		}
		if _, err := f.Offer(t.Context(), "O/r", "looper/fix-7", saved.Message); err != nil {
			t.Fatal(err)
		}
		var pr struct{ Body string }
		if err := json.Unmarshal([]byte(sent["pulls"]), &pr); err != nil || !strings.HasPrefix(pr.Body, "Fixes #7\n\nä") || !strings.HasSuffix(pr.Body, tc.end) || utf8.RuneCountInString(pr.Body) < 64_990 {
			t.Fatal(pr.Body[max(0, len(pr.Body)-60):], err)
		}
	}

	// The next round goes on top of the first.
	if made, err := f.Add(t.Context(), "O/r", "O/r:looper/fix-7", "head", "Go on", "Because.", ch); err != nil || made != "made" {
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
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "O/r:looper/fix-7"}:       7,
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "o/R:looper/fix-7"}:       7, // GitHub keeps the case, the ledger does not
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "O/r:looper/fix-7-again"}: 7,
		{Pull: true, Base: "release", Author: "fixer[bot]", From: "O/r:looper/fix-7"}:    0,
		{Pull: true, Base: "main", Author: "somebody", From: "O/r:looper/fix-7"}:         0,
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "else/r:looper/fix-7"}:    0,
		{Pull: true, Base: "main", Author: "fixer[bot]", From: "O/r:Looper/fix-7"}:       0,
		{Base: "main", Author: "fixer[bot]", From: "O/r:looper/fix-7"}:                   0,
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
		"not text": func(d string) error { return os.WriteFile(filepath.Join(d, "x"), []byte{0xff}, 0o644) },
		"binary":   func(d string) error { return os.WriteFile(filepath.Join(d, "x"), []byte("BM\x00"), 0o644) },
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

// Only a fix that was closed without being merged can be tried again, and only once. One that waits for
// its pull request is not lost.
func TestWhatBecameOfAnEarlierFix(t *testing.T) {
	const (
		first, again = "looper/fix-7", "looper/fix-7-again"
		closed9      = `{"state":"closed","html_url":"https://github.com/o/r/pull/9"}`
		closed12     = `{"state":"closed","html_url":"https://github.com/o/r/pull/12"}`
		open12       = `{"state":"open","html_url":"https://github.com/o/r/pull/12"}`
		merged12     = `{"state":"closed","merged_at":"2026-12-28T00:00:00Z","html_url":"https://github.com/o/r/pull/12"}`
		link9        = "https://github.com/o/r/pull/9"
		link12       = "https://github.com/o/r/pull/12"
		ours         = `{"author":{"login":"fixer[bot]"},"commit":{"message":"Fix it\n\nBecause."}}`
		theirs       = `{"author":{"login":"somebody"},"commit":{"message":"x"}}`
	)
	f := &Fixer{login: "fixer[bot]"}
	type on = map[string]string // by branch
	for name, x := range map[string]struct {
		pulls, commits        on
		branch, link, message string
		refused               bool
	}{
		"nothing yet":             {branch: first},
		"open":                    {pulls: on{first: open12}, link: link12},
		"merged":                  {pulls: on{first: merged12}, link: link12},
		"merged, then closed":     {pulls: on{first: closed9 + "," + merged12}, link: link12},
		"closed":                  {pulls: on{first: closed9}, commits: on{first: ours}, branch: again, link: link9},
		"closed, then open":       {pulls: on{first: closed9, again: open12}, link: link12},
		"closed, then merged":     {pulls: on{first: closed9, again: merged12}, link: link12},
		"closed twice":            {pulls: on{first: closed9, again: closed12}, link: link12},
		"only a branch":           {commits: on{first: ours}, branch: first, message: "Fix it\n\nBecause."},
		"closed, then a branch":   {pulls: on{first: closed9}, commits: on{again: ours}, branch: again, link: link9, message: "Fix it\n\nBecause."},
		"somebody else's":         {commits: on{first: theirs}, refused: true},
		"closed, somebody else's": {pulls: on{first: closed9}, commits: on{again: theirs}, refused: true},
	} {
		hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			commit := x.commits[strings.TrimPrefix(r.URL.Path, "/repos/o/r/commits/heads/")]
			switch {
			case r.URL.Path == "/repos/o/r/pulls" && r.URL.Query().Get("state") == "all":
				_, _ = io.WriteString(w, "["+x.pulls[strings.TrimPrefix(r.URL.Query().Get("head"), "o:")]+"]")
			case commit != "":
				_, _ = io.WriteString(w, commit)
			default:
				w.WriteHeader(http.StatusUnprocessableEntity)
			}
		}))
		c, err := NewClient(ClientConfig{BaseURL: hub.URL + "/"})
		if err != nil {
			t.Fatal(err)
		}
		branch, link, message, err := c.Earlier(t.Context(), f, "o/r", 7)
		if branch != x.branch || link != x.link || message != x.message || errors.Is(err, ErrRefused) != x.refused || err != nil && !x.refused {
			t.Errorf("%s: %q %q %q %v", name, branch, link, message, err)
		}
		hub.Close()
	}
}

// Whoever reviews a fix reads the issue and the last report themselves, not only the description.
func TestWhatAFixWasAskedFor(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/issues/7":
			_, _ = io.WriteString(w, `{"title":"It breaks","body":"It must also work offline."}`)
		case "/repos/o/r/commits/B":
			_, _ = io.WriteString(w, `{"commit":{"message":"Go on\n\nAll 12 tests passed."}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hub.Close()
	c, err := NewClient(ClientConfig{BaseURL: hub.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	f := &Fixer{login: "fixer[bot]", into: map[string]string{"o/r": "main"}}
	pr := &PR{HeadRepo: "o/r", PRState: PRState{Author: "fixer[bot]", Base: "main", HeadBranch: "looper/fix-7", HeadSHA: "B"}}
	got, err := c.AskedFor(t.Context(), f, "o/r", pr)
	if err != nil || !strings.Contains(got, "It must also work offline.") || !strings.Contains(got, "All 12 tests passed.") {
		t.Fatal(got, err)
	}
	pr.Author = "ann"
	for _, f := range []*Fixer{f, nil} {
		if got, err := c.AskedFor(t.Context(), f, "o/r", pr); got != "" || err != nil {
			t.Fatal(got, err)
		}
	}
}

// Someone else's pull request that does not fit any more is settled in its own branch.
func TestAConflictIsSettledInTheAuthorsBranch(t *testing.T) {
	c, _, _ := fixFolder(t)
	at := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", c.Remote, "-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at("checkout", "-qb", "feature")
	write(c.Remote, "a.txt", "theirs\n")
	at("commit", "-qam", "theirs")
	head := at("rev-parse", "HEAD")
	at("update-ref", "refs/pull/9/head", head)
	at("checkout", "-q", "main")
	write(c.Remote, "a.txt", "License\n=======\nours\n")
	write(c.Remote, "notes.md", "Notes\n=======\n")
	write(c.Remote, ".github/workflows/ci.yml", "on: pull_request\n")
	at("add", "notes.md")
	at("commit", "-qam", "ours")
	target := at("rev-parse", "HEAD")

	dir, remove, err := c.Checkout(t.Context(), "o/r", 9, head, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	_ = os.Remove(filepath.Join(dir, DiffFile))
	// A fork that was not synced since main got its workflow.
	own, fork := c.Remote, t.TempDir()
	if out, err := exec.Command("git", "clone", "-q", "--bare", "--single-branch", "--branch", "feature", own, fork).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	c.Remote = fork
	if _, err := c.Merge(t.Context(), "o/r", "ann/r:feature", dir, 9, head); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "Sync fork") {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", own, "push", "-q", fork, "main").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if _, err := c.Merge(t.Context(), "o/r", "ann/r:feature", dir, 9, head); err != nil {
		t.Fatal(err)
	}
	c.Remote = own
	m, err := c.Merge(t.Context(), "o/r", "ann/r:x", dir, 9, head)
	if err != nil || m.Target != target || strings.Join(m.Conflicts, " ") != "a.txt" {
		t.Fatalf("%+v %v", m, err)
	}
	if ch, err := Changed(t.Context(), dir); err != nil || ch.Diff != "" { // what main brings is not a change of the writer's
		t.Fatal(ch.Diff, err)
	}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = io.WriteString(w, `{"id":3,"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
	}))
	defer hub.Close()
	f, err := NewFixer(&App{ID: 1, Slug: "fixer", PEM: generateTestRSAKeyPEM(t)}, hub.URL, map[string]string{"o/r": "main"})
	if err != nil {
		t.Fatal(err)
	}
	push := func() (string, error) { return f.Push(t.Context(), "o/r", "ann/r:feature", dir, "Merge main", m) }
	// The heading of another file does not make up for a line that is left here.
	_ = os.Remove(filepath.Join(dir, "notes.md"))
	for _, left := range []string{"<<<<<<<\nboth\n", "both\n>>>>>>>\n", "<<<<<<< x\nboth\n", "both\n>>>>>>> x\n", "License\n=======\none\n=======\ntwo\n", "License\n=======\none\r\n=======\r\ntwo\r\n"} {
		write(dir, "a.txt", left)
		if _, err := Changed(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		if _, err := push(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "not settled in a.txt") || at("rev-parse", "feature") != head {
			t.Fatal(left, err)
		}
	}
	write(dir, "a.txt", "both\n")
	write(dir, "moved.txt", "<<<<<<< x\none\n=======\ntwo\n>>>>>>> x\n")
	if _, err := Changed(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := push(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "moved.txt") || at("rev-parse", "feature") != head {
		t.Fatal(err)
	}
	// Nor does it once it is gone from there, if the line in the new file is under something else.
	for _, left := range []string{"one\n=======\ntwo\n", "one\r\n=======\r\ntwo\r\n", "=======\ntwo\n"} {
		write(dir, "moved.txt", left)
		if _, err := Changed(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		if _, err := push(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "moved.txt") || at("rev-parse", "feature") != head {
			t.Fatal(left, err)
		}
	}
	// Nor may a heading lend its line to a second place, whether it stays or moves. The one of notes.md stays here.
	write(dir, "notes.md", "Notes\n=======\n")
	for _, left := range []string{"License\n=======\nboth\n", "one\n=======\ntwo\n"} {
		write(dir, "a.txt", left)
		write(dir, "moved.txt", "License\n=======\ntwo\n")
		if _, err := Changed(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		if _, err := push(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "moved.txt") || at("rev-parse", "feature") != head {
			t.Fatal(left, err)
		}
	}
	_ = os.Remove(filepath.Join(dir, "notes.md"))
	_ = os.Remove(filepath.Join(dir, "moved.txt"))
	write(dir, "a.txt", "License\n=======\nboth\n>>>>>>>>reply\n")
	write(dir, "renamed.md", "Notes\r\n=======\r\n")
	if ch, err := Changed(t.Context(), dir); err != nil || !strings.Contains(ch.Diff, "+both") || strings.Contains(ch.Diff, "ci.yml") {
		t.Fatal(ch.Diff, err)
	}
	hook := filepath.Join(c.Remote, ".git/hooks/pre-receive")
	if err := errors.Join(os.MkdirAll(filepath.Dir(hook), 0o755), os.WriteFile(hook, []byte("#!/bin/sh\necho 'refusing to update workflow without `workflows` permission' >&2; exit 1\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	if _, err := push(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "Sync fork") {
		t.Fatal(err)
	}
	_ = os.Remove(hook)
	made, err := push()
	if err != nil || at("rev-parse", "feature") != made || at("log", "-1", "--format=%P %an", made) != head+" "+target+" fixer[bot]" {
		t.Fatal(made, err)
	}
	if at("show", made+":a.txt") != "License\n=======\nboth\n>>>>>>>>reply" || at("show", made+":.github/workflows/ci.yml") != "on: pull_request" {
		t.Error("the merge is not what was handed in")
	}

	// One more commit on top, with nothing of main.
	at("update-ref", "refs/heads/feature", head)
	alone, gone, err := c.Checkout(t.Context(), "o/r", 9, head, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer gone()
	_ = os.Remove(filepath.Join(alone, DiffFile))
	write(alone, "a.txt", "theirs, finished\n=======\n")
	if _, err := Changed(t.Context(), alone); err != nil {
		t.Fatal(err)
	}
	top, err := c.OnTopOf(t.Context(), "o/r", head)
	if err != nil {
		t.Fatal(err)
	}
	made, err = f.Push(t.Context(), "o/r", "ann/r:feature", alone, "Finish it", top)
	if err != nil || at("rev-parse", "feature") != made || at("log", "-1", "--format=%P %an", made) != head+" fixer[bot]" || at("diff", "--name-only", head, made) != "a.txt" {
		t.Fatal(made, err)
	}
	if _, err := f.Push(t.Context(), "o/r", "ann/r:feature", alone, "Finish it again", top); err == nil {
		t.Error("the author's branch has moved on")
	}
	at("update-ref", "refs/heads/feature", head)

	for name, move := range map[string]func(){
		"added to": func() {
			at("update-ref", "refs/heads/feature", at("commit-tree", head+"^{tree}", "-p", head, "-m", "meanwhile"))
		},
		"taken back": func() { at("update-ref", "refs/heads/feature", head+"~1") },
		"removed":    func() { at("update-ref", "-d", "refs/heads/feature") },
	} {
		move()
		before := at("for-each-ref", "refs/heads/feature")
		if _, err := push(); err == nil || at("for-each-ref", "refs/heads/feature") != before {
			t.Errorf("the branch was %s meanwhile: %v", name, err)
		}
	}

	// Two new names for one file: git's markers are longer then.
	same := strings.Repeat("the same\n", 20)
	write(c.Remote, "b.txt", same)
	at("commit", "-qam", "long")
	at("checkout", "-qb", "renamed")
	at("mv", "b.txt", "c.txt")
	write(c.Remote, "c.txt", same+"theirs\n")
	at("commit", "-qam", "their name")
	theirs := at("rev-parse", "HEAD")
	at("update-ref", "refs/pull/11/head", theirs)
	at("checkout", "-q", "main")
	at("mv", "b.txt", "d.txt")
	write(c.Remote, "d.txt", same+"ours\n")
	at("commit", "-qam", "our name")
	dir, third, err := c.Checkout(t.Context(), "o/r", 11, theirs, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer third()
	_ = os.Remove(filepath.Join(dir, DiffFile))
	if m, err = c.Merge(t.Context(), "o/r", "ann/r:x", dir, 11, theirs); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Push(t.Context(), "o/r", "ann/r:renamed", dir, "Merge main", m); !errors.Is(err, ErrRefused) || at("rev-parse", "renamed") != theirs {
		t.Error(m.Conflicts, err)
	}
	_ = os.Remove(filepath.Join(dir, "c.txt"))
	write(dir, "d.txt", "both\n")
	if _, err := Changed(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Push(t.Context(), "o/r", "ann/r:renamed", dir, "Merge main", m); err != nil {
		t.Error(err)
	}

	// What decides what CI does is not settled here, whoever changed it.
	at("checkout", "-qb", "other", head)
	write(c.Remote, ".github/workflows/ci.yml", "on: theirs\n")
	at("commit", "-qam", "theirs too")
	head = at("rev-parse", "HEAD")
	at("update-ref", "refs/pull/10/head", head)
	at("checkout", "-q", "main")
	dir, again, err := c.Checkout(t.Context(), "o/r", 10, head, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer again()
	if _, err := c.Merge(t.Context(), "o/r", "ann/r:x", dir, 10, head); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), ".github/workflows/ci.yml") {
		t.Error(err)
	}
}
