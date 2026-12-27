package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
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
	for name, conflict := range map[string]bool{"finished": false, "conflict settled": true} {
		t.Run(name, func(t *testing.T) {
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
					fmt.Fprintf(w, `{"number":9,"state":"open","user":{"login":"ann"},"maintainer_can_modify":true,"mergeable_state":%q,"base":{"ref":"main"},"head":{"sha":%q,"ref":"feature","repo":{"full_name":"ann/r"}}}`, mergeable, head)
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
			if err != nil || !now.MayFix {
				t.Fatal(now, err)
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
