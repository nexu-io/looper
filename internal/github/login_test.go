package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What git gets can read one repository, and is not the token that may act there.
func TestReadTokenOnlyReadsOneRepository(t *testing.T) {
	t.Parallel()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/installation") {
			_, _ = io.WriteString(w, `{"id":5}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		asked = append(asked, string(raw))
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"token":"t%d","expires_at":%q}`, len(asked), time.Now().Add(time.Hour).Format(time.RFC3339))
	}))
	defer srv.Close()
	c, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"o/r", "O/r"} {
		if token, err := c.ReadToken(t.Context(), slug); err != nil || token != "t1" {
			t.Errorf("%s: %q %v", slug, token, err)
		}
	}
	var got struct {
		Repositories []string
		Permissions  map[string]string
	}
	if len(asked) != 1 || json.Unmarshal([]byte(asked[0]), &got) != nil || fmt.Sprint(got) != "{[r] map[contents:read]}" {
		t.Errorf("asked for %q", asked)
	}
	none, _ := NewClient(ClientConfig{BaseURL: srv.URL})
	if _, err := none.ReadToken(t.Context(), "o/r"); err == nil {
		t.Error("a token without an App")
	}
}

func TestCheckoutsSignIn(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	origin, work := filepath.Join(tmp, "origin.git"), filepath.Join(tmp, "work")
	for _, args := range [][]string{
		{"init", "--bare", origin}, {"clone", origin, work},
		{"-C", work, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "--allow-empty", "-m", "one"},
		{"-C", work, "push", "origin", "HEAD:refs/heads/main"},
	} {
		if _, err := git(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
	signedIn := 0
	c := &Checkouts{Dir: filepath.Join(tmp, "own"), Remote: origin, Login: func(_ context.Context, slug string) (string, error) {
		if signedIn++; slug != "o/r" {
			t.Errorf("signed in to %s", slug)
		}
		return "canary5521", nil
	}}
	dir, _, remove, err := c.Branch(t.Context(), "o/r", "main")
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	if signedIn != 2 { // to clone, and to fetch
		t.Errorf("signed in %d times", signedIn)
	}
	// Neither the copy nor the folder the model reads may hold the token.
	for _, at := range []string{c.Dir, dir} {
		_ = filepath.WalkDir(at, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "canary5521") || strings.Contains(string(raw), "extraheader") {
					t.Errorf("the token is in %s", path)
				}
			}
			return nil
		})
	}
	no := errors.New("not installed")
	c.Login = func(context.Context, string) (string, error) { return "", no }
	if _, _, _, err := c.Branch(t.Context(), "o/r", "main"); !errors.Is(err, no) {
		t.Errorf("went on without signing in: %v", err)
	}
}

func TestSignedInOnlyToGitHub(t *testing.T) {
	t.Parallel()
	for url, want := range map[string]bool{"https://github.com/o/r.git": true, "https://github.com.evil.example/o/r.git": false, "http://github.com/o/r.git": false, "https://example.com/o/r.git": false} {
		out, _ := gitWith(t.Context(), signedIn("x"), "config", "--get-urlmatch", "http.extraheader", url)
		if strings.Contains(out, "Authorization: Basic eC1hY2Nlc3MtdG9rZW46eA==") != want {
			t.Errorf("%s: %q", url, out)
		}
	}
}
