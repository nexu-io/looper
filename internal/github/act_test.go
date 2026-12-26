package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestActInNeverUsesAPersonalToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "personal")
	for _, creds := range []*AppCredentials{nil, {ID: 1, PEM: generateTestRSAKeyPEM(t)}} {
		if _, err := NewClient(context.Background(), ClientConfig{AppCreds: creds, ActIn: []string{"o/r"}}); err == nil {
			t.Fatal("Looper would speak as a person")
		}
	}
	if _, err := NewClient(context.Background(), ClientConfig{ActIn: []string{""}, DisableGHCLI: true}); err != nil {
		t.Fatalf("no repositories listed must still work: %v", err)
	}
}

func TestActInAllowsOnlyCommentsLabelsAndIssues(t *testing.T) {
	var mu sync.Mutex
	var writes, comments []string // and new issues
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/installation") {
			_, _ = io.WriteString(w, `{"id":1}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/access_tokens") {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
			return
		}
		if r.Method == http.MethodGet {
			if strings.HasSuffix(r.URL.Path, "/labels") {
				_, _ = io.WriteString(w, `[{"name":"bug"},{"name":"a/b c"},{"name":"dispatch/implement"}]`)
				return
			}
			out := []map[string]any{}
			for _, c := range comments {
				out = append(out, map[string]any{"body": c, "html_url": "first", "user": map[string]any{"login": "bot[bot]"}})
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		writes = append(writes, r.Method+" "+r.URL.EscapedPath())
		if strings.HasSuffix(r.URL.Path, "/comments") || strings.HasSuffix(r.URL.Path, "/issues") {
			var in struct{ Body string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			comments = append(comments, in.Body)
			_, _ = io.WriteString(w, `{"html_url":"first"}`)
			return
		}
		_, _ = io.WriteString(w, `[]`)
	}))
	defer srv.Close()
	ctx := context.Background()
	c, err := NewClient(ctx, ClientConfig{AppCreds: &AppCredentials{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL, ActIn: []string{"O/R", ""}, ReservedLabels: []string{"dispatch/", ""}, DisableGHCLI: true})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if url, err := c.CommentOnce(ctx, "o", "r", 5, "1-5-reply", time.Now(), "hello"); err != nil || url != "first" {
			t.Fatalf("comment: %q %v", url, err)
		}
	}
	for range 2 {
		if url, err := c.OpenIssueOnce(ctx, "o", "r", "1-0", time.Now(), "it breaks", "often"); err != nil || url != "first" {
			t.Fatalf("issue: %q %v", url, err)
		}
	}
	if err := c.ChangeLabels(ctx, "o", "r", 5, []string{"bug", "-a/b c"}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"made-up", "dispatch/implement", "-dispatch/implement"} {
		if err := c.ChangeLabels(ctx, "o", "r", 5, []string{"bug", l}); err == nil {
			t.Fatalf("label %q was accepted", l)
		}
	}
	want := []string{"POST /repos/o/r/issues/5/comments", "POST /repos/o/r/issues", "POST /repos/o/r/issues/5/labels", "DELETE /repos/o/r/issues/5/labels/a%2Fb%20c"}
	if !slices.Equal(writes, want) {
		t.Fatalf("writes %q", writes)
	}

	if _, err := c.CommentOnce(ctx, "o", "other", 5, "k", time.Now(), "hello"); !errors.Is(err, ErrWriteBlocked) {
		t.Fatalf("commented in another repository: %v", err)
	}
	if _, err := c.OpenIssueOnce(ctx, "o", "other", "k", time.Now(), "a", "b"); !errors.Is(err, ErrWriteBlocked) {
		t.Fatalf("opened an issue in another repository: %v", err)
	}
	if c.CanAct("") {
		t.Fatal("an empty name must not match")
	}
	for _, req := range [][2]string{
		{"PUT", "repos/o/r/pulls/5/merge"}, {"PATCH", "repos/o/other/issues/5"}, {"PATCH", "repos/o/r/issues/comments/5"}, {"PATCH", "repos/o/r/pulls/5"}, {"DELETE", "repos/o/r/issues/5"}, {"PUT", "repos/o/r/issues/5/lock"}, {"PATCH", "repos/o/r"}, {"PATCH", "repos/o/r/labels"}, {"PATCH", "repos/o/other/labels/bug"}, {"POST", "repos/o/other/labels"}, {"DELETE", "repos/o/other/labels/bug"}, {"DELETE", "repos/o/r/labels/.."}, {"DELETE", "repos/o/r/labels"}, {"DELETE", "repos/o/other/milestones/1"}, {"POST", "repos/o/other/milestones"}, {"POST", "repos/o/other/issues"}, {"POST", "repos/o/r/issues/5"}, {"POST", "repos/o/r/pulls/5/reviews"},
		{"DELETE", "repos/o/r/issues/5/labels"}, {"DELETE", "repos/o/r/issues/comments/5"}, {"POST", "repos/o/r/git/refs"}, {"PUT", "repos/o/r/contents/x"},
		{"POST", "repos/o/r/issues/5/labels/../../../../other/r/issues/5/comments"}, {"POST", "repos/o%2Fr/x/issues/5/comments"},
	} {
		r, err := c.writeGH.NewRequest(req[0], req[1], nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.writeGH.Do(ctx, r, nil); !errors.Is(err, ErrWriteBlocked) {
			t.Errorf("%s %s was not blocked: %v", req[0], req[1], err)
		}
	}
}

// Between a comment and the retry that looks for it, a busy thread can fill many pages.
func TestCommentOnceLooksThroughAllPages(t *testing.T) {
	t.Parallel()
	posts := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/app/"):
			_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		case r.URL.Path == "/repos/o/r/installation":
			_, _ = io.WriteString(w, `{"id":1}`)
		case r.Method == http.MethodPost:
			posts++
			_, _ = io.WriteString(w, `{}`)
		case r.URL.Query().Get("page") == "2":
			_, _ = io.WriteString(w, `[{"body":"x <!-- looper:k -->","html_url":"there","user":{"login":"bot[bot]"}}]`)
		default:
			w.Header().Set("Link", "<"+srv.URL+r.URL.Path+`?page=2>; rel="next"`)
			_, _ = io.WriteString(w, `[{"body":"other","user":{"login":"ann"}}]`)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c, err := NewClient(ctx, ClientConfig{AppCreds: &AppCredentials{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL, ActIn: []string{"o/r"}, DisableGHCLI: true})
	if err != nil {
		t.Fatal(err)
	}
	if url, err := c.CommentOnce(ctx, "o", "r", 5, "k", time.Now(), "x"); err != nil || url != "there" || posts != 0 {
		t.Fatal(url, err, posts)
	}
}
