package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
)

// The script sees the change, whatever characters it has.
func TestAScriptRunsWithTheChange(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	const text = "a 'quote', $HOME and\nCHANGE\n"
	diff := "diff --git a/x b/x\nnew file mode 100644\n--- /dev/null\n+++ b/x\n@@ -0,0 +1,2 @@\n+" + strings.Replace(strings.TrimSuffix(text, "\n"), "\n", "\n+", 1) + "\n"
	for change, want := range map[string]string{"": "none\n", diff: text} {
		script, err := withChange(change, "cat x 2>/dev/null || echo none")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", script)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Errorf("%q %v", out, err)
		}
		_ = os.Remove(filepath.Join(dir, "x"))
	}
	noise := make([]byte, 100_000)
	_, _ = rand.Read(noise)
	if _, err := withChange(string(noise), ""); err == nil {
		t.Error("GitHub would refuse this")
	}
}

func TestWhoseChangeMayBeWritten(t *testing.T) {
	w := world{fixIn: map[string]string{"o/r": "main"}}
	theirs := ghclient.Status{Open: true, Pull: true, Base: "main", From: "ann/r:x", Conflict: true, Shared: true}
	for name, x := range map[string]struct {
		change func(*ghclient.Status)
		want   bool
	}{
		"a conflict":        {func(*ghclient.Status) {}, true},
		"no conflict":       {func(s *ghclient.Status) { s.Conflict = false }, true},
		"not shared":        {func(s *ghclient.Status) { s.Shared = false }, false},
		"closed":            {func(s *ghclient.Status) { s.Open = false }, false},
		"into other branch": {func(s *ghclient.Status) { s.Base = "release" }, false},
		"an issue":          {func(s *ghclient.Status) { *s = ghclient.Status{Open: true} }, true},
	} {
		now := theirs
		if x.change(&now); w.mayFix("O/r", now) != x.want {
			t.Error(name)
		}
	}
}

// The whole way of a change on somebody else's pull request, from reading it to their branch.
func TestAChangeReachesTheBranchOfAnother(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signs := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	for name, x := range map[string]struct {
		from            string
		conflict, trunk bool
		author, branch  string
	}{
		"finished":                   {from: "ann/r"},
		"conflict settled":           {from: "ann/r", conflict: true},
		"finished, no fork":          {from: "o/r"},
		"conflict settled, no fork":  {from: "o/r", conflict: true},
		"a branch of everybody here": {from: "o/r", trunk: true},
		"its own":                    {from: "o/r", author: "fixer[bot]", branch: "looper/fix-7"},
	} {
		t.Run(name, func(t *testing.T) {
			conflict, author, branch := x.conflict, cmp.Or(x.author, "ann"), cmp.Or(x.branch, "feature")
			theirs := t.TempDir()
			at := func(args ...string) string {
				t.Helper()
				out, err := exec.Command("git", append([]string{"-C", theirs, "-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %s", args, out)
				}
				return strings.TrimSpace(string(out))
			}
			write := func(dir, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			at("init", "-q", "-b", "main")
			write(theirs, "one\n")
			at("add", ".")
			at("commit", "-qm", "first")
			at("checkout", "-qb", "feature")
			write(theirs, "theirs\n")
			at("commit", "-qam", "theirs")
			head := at("rev-parse", "HEAD")
			at("update-ref", "refs/pull/9/head", head)
			at("checkout", "-q", "main")
			if conflict {
				write(theirs, "ours\n")
				at("commit", "-qam", "ours")
			}

			mergeable := map[bool]string{true: "dirty", false: "blocked"}[conflict]
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/graphql"): // what GitHub says when it is asked for an issue
					fmt.Fprint(w, `{"data":{"repository":{"issue":null}},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to an Issue with the number of 9."}]}`)
				case strings.HasSuffix(r.URL.Path, "/issues/9"):
					fmt.Fprint(w, `{"number":9,"state":"open","title":"Their title","body":"Their words","pull_request":{"url":"x"}}`)
				case strings.HasSuffix(r.URL.Path, "/pulls/9"):
					fmt.Fprintf(w, `{"number":9,"state":"open","user":{"login":%q},"maintainer_can_modify":%t,"mergeable_state":%q,"base":{"ref":"main"},"head":{"sha":%q,"ref":%q,"repo":{"full_name":%q}}}`, author, x.from != "o/r", mergeable, head, branch, x.from)
				case strings.HasSuffix(r.URL.Path, "/repos/o/r/branches/"+branch):
					fmt.Fprintf(w, `{"name":"feature","protected":%t}`, x.trunk)
				case strings.HasSuffix(r.URL.Path, "/labels"), strings.HasSuffix(r.URL.Path, "/milestones"):
					fmt.Fprint(w, `[]`)
				case r.Method == http.MethodPost: // signing in
					w.WriteHeader(http.StatusCreated)
					fmt.Fprint(w, `{"id":3,"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
				default:
					fmt.Fprint(w, `{"id":3}`)
				}
			}))
			defer hub.Close()
			app, into := &ghclient.App{ID: 1, Slug: "fixer", PEM: signs}, map[string]string{"o/r": "main"}
			c, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: hub.URL, App: app, ActIn: []string{"o/r"}})
			if err != nil {
				t.Fatal(err)
			}
			fixer, err := ghclient.NewFixer(app, hub.URL, into)
			if err != nil {
				t.Fatal(err)
			}
			w := world{Client: c, fixIn: into, fixer: fixer}
			m := ledger.Matter{Repo: "o/r", Number: 9}
			now, err := w.State(t.Context(), m)
			if err != nil || slices.Contains(now.Can, "fix") == x.trunk || now.Shared == (x.trunk || x.author != "") {
				t.Fatal(now, err)
			}
			if !now.Shared {
				return
			}
			fix := w.fix(&ghclient.Checkouts{Dir: t.TempDir(), Remote: theirs}, func(_ context.Context, req codexrpc.FixRequest) (*codexrpc.Fix, int64, error) {
				if !req.Pull || req.Number != 9 || req.Title != "Their title" || req.Body != "Their words" || req.Review != "a finding" || (len(req.Conflicts) > 0) != conflict {
					t.Errorf("%+v", req)
				}
				write(req.Dir, "finished\n")
				return &codexrpc.Fix{Done: true, Title: "Finish it", Body: "Why"}, 0, nil
			})
			done, result, err := fix(t.Context(), m, now, "the brief", "a finding")
			if err != nil || !done {
				t.Fatal(done, result, err)
			}
			if at("show", "feature:a.txt") != "finished" || at("rev-parse", "feature^1") != head || at("log", "-1", "--format=%an", "feature") != "fixer[bot]" {
				t.Error(at("log", "--graph", "--format=%h %an %s", "feature"))
			}
		})
	}
}

// A fix that was closed without being merged gets one more try, once it is said what is different.
func TestASecondTrySaysWhatIsDifferent(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	theirs := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", theirs, "-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	var made []string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/repos/o/r/"):
			var in struct{ Ref, Head, Body string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			made = append(made, in.Ref+in.Head+in.Body)
			fmt.Fprint(w, `{"sha":"made","html_url":"https://github.com/o/r/pull/12"}`)
		case r.Method == http.MethodPost: // signing in
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":3,"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		case strings.HasSuffix(r.URL.Path, "/pulls") && r.URL.Query().Get("head") == "o:looper/fix-7":
			fmt.Fprint(w, `[{"state":"closed","html_url":"https://github.com/o/r/pull/9"}]`)
		case strings.HasSuffix(r.URL.Path, "/pulls"), strings.HasSuffix(r.URL.Path, "/labels"), strings.HasSuffix(r.URL.Path, "/milestones"):
			fmt.Fprint(w, `[]`)
		case strings.Contains(r.URL.Path, "/commits/heads/"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasSuffix(r.URL.Path, "/issues/7"):
			fmt.Fprint(w, `{"number":7,"state":"open","title":"It breaks","body":"Often"}`)
		default:
			fmt.Fprint(w, `{"id":3}`)
		}
	}))
	defer hub.Close()
	app := &ghclient.App{ID: 1, Slug: "fixer", PEM: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))}
	into := map[string]string{"o/r": "main"}
	c, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: hub.URL, App: app, ActIn: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	fixer, err := ghclient.NewFixer(app, hub.URL, into)
	if err != nil {
		t.Fatal(err)
	}
	w, m := world{Client: c, fixIn: into, fixer: fixer}, ledger.Matter{Repo: "o/r", Number: 7}
	status, err := w.Status(t.Context(), "o", "r", 7)
	if err != nil {
		t.Fatal(err)
	}
	wrote := 0
	fix := w.fix(&ghclient.Checkouts{Dir: t.TempDir(), Remote: theirs}, func(_ context.Context, req codexrpc.FixRequest) (*codexrpc.Fix, int64, error) {
		wrote++
		return &codexrpc.Fix{Done: true, Title: "Fix it", Body: "Why"}, 0, os.WriteFile(filepath.Join(req.Dir, "a.txt"), []byte("fixed\n"), 0o644)
	})
	if done, result, err := fix(t.Context(), m, loop.State{Status: status}, "Go on from #9.", ""); done || err != nil || wrote != 0 || !strings.Contains(result, `"Different from #9:"`) {
		t.Fatal(done, result, err, wrote)
	}
	const says = "Different from #9: it keeps the order."
	if done, result, err := fix(t.Context(), m, loop.State{Status: status}, "Go on.\n"+says, ""); !done || err != nil || wrote != 1 {
		t.Fatal(done, result, err, wrote)
	}
	if len(made) != 4 || made[2] != "refs/heads/looper/fix-7-again" || !strings.HasPrefix(made[3], "looper/fix-7-again") || !strings.Contains(made[3], says) {
		t.Errorf("%q", made)
	}
}

// A cause is written down before others are looked at, compared with those of the past day only, and kept
// even if that fails.
func TestFixesWithTheSameCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		facts, err := ledger.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		kept := func(n int) (out []string) {
			m := ledger.Matter{Repo: "o/r", Number: n}
			entries, _ := facts.Entries(m)
			for _, e := range entries {
				if f, err := facts.Read(m, e); err != nil || !f.Quiet {
					t.Error(f, err)
				} else if e.Kind == kindCause {
					out = append(out, f.Text)
				}
			}
			return out
		}
		fix := func(n int, cause string, ask func(codexrpc.Question, any) (int64, error)) error {
			m := ledger.Matter{Repo: "o/r", Number: n}
			run := ledger.Fact{ID: fmt.Sprintf("%d-j-%d.0.run", n, time.Now().Unix()), Kind: kindFixRun, Quiet: true}
			if _, err := facts.Add(m, run); err != nil {
				t.Fatal(err)
			}
			return sameCause(facts, codexrpc.FixRequest{Repo: m.Repo, Number: n, Title: "a title", Body: "the report", Brief: "the brief"}, func(q codexrpc.Question, out any) (int64, error) {
				if !strings.Contains(q.Prompt, "the report") {
					return ask(q, out)
				}
				if len(kept(n)) != 0 && n != 2 || !strings.Contains(q.Prompt, "the brief") {
					t.Error(q.Prompt)
				}
				if cause == "" {
					return 0, errors.New("no cause")
				}
				raw, _ := json.Marshal(map[string]string{"cause": cause})
				return 5, json.Unmarshal(raw, out)
			})
		}
		alone := func(codexrpc.Question, any) (int64, error) {
			t.Error("there is nothing to compare with")
			return 0, nil
		}
		if err := fix(1, "long ago", alone); err != nil {
			t.Error(err)
		}
		time.Sleep(25 * time.Hour)
		if err := fix(2, "no check", alone); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Hour)
		if err := fix(2, "no check, again", alone); err != nil { // not with itself
			t.Error(err)
		}
		if err := fix(3, "never checked", func(q codexrpc.Question, out any) (int64, error) {
			if len(kept(3)) != 1 || !strings.Contains(q.Prompt, "#2: a title\nno check\n") || strings.Contains(q.Prompt, "long ago") {
				t.Error(q.Prompt)
			}
			return 7, json.Unmarshal([]byte(`{"sameAs":2,"why":"one check"}`), out)
		}); err != nil || !slices.Equal(kept(3), []string{"#3: a title\nnever checked", `{"why":"one check","sameAs":2,"tokens":12}`}) {
			t.Errorf("%q %v", kept(3), err)
		}
		if err := fix(5, "", alone); err == nil || len(kept(5)) != 0 {
			t.Errorf("%q %v", kept(5), err)
		}
		if err := fix(4, "other", func(codexrpc.Question, any) (int64, error) { return 0, errors.New("no answer") }); err == nil || len(kept(4)) != 1 {
			t.Errorf("%q %v", kept(4), err)
		}
	})
}
