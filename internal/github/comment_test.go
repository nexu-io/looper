package github

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func commentsOnly(t *testing.T) (*requestHub, *Client) {
	h, c := newRequestHub(t)
	only, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: strings.TrimSuffix(c.gh.BaseURL.String(), "/"), CommentIn: []string{"O/r"}})
	if err != nil {
		t.Fatal(err)
	}
	return h, only
}

func TestOnlyCommentsGetThrough(t *testing.T) {
	h, c := commentsOnly(t)
	for _, r := range []Request{
		{Method: "POST", Path: "issues/7/comments", Text: "hi"},
		{Method: "PATCH", Path: "issues/comments/10", Text: "better"},
		{Method: "DELETE", Path: "issues/comments/10"},
		{Method: "POST", Path: "pulls/7/reviews", Fields: `{"event":"COMMENT"}`, Text: "look"},
		{Method: "POST", Path: "pulls/7/comments/20/replies", Text: "yes"},
	} {
		if _, err := c.Request(t.Context(), "o/r", 7, "abc", "main", &r); err != nil {
			t.Error(r.Method, r.Path, err)
		}
	}
	if len(h.writes) != 5 {
		t.Fatal(h.writes)
	}
	for _, r := range []Request{
		{Method: "PATCH", Path: "issues/comments/12", Text: "not mine"},
		{Method: "POST", Path: "pulls/7/reviews", Fields: `{"event":"REQUEST_CHANGES"}`, Text: "no"},
		{Method: "POST", Path: "pulls/7/reviews", Fields: `{"event":"APPROVE"}`, Text: "yes"},
		{Method: "POST", Path: "pulls/7/reviews", Text: "a draft"},
		{Method: "PATCH", Path: "issues/7", Fields: `{"state":"closed"}`},
		{Method: "PUT", Path: "pulls/7/merge"},
	} {
		if _, err := c.Request(t.Context(), "o/r", 7, "abc", "main", &r); !errors.Is(err, ErrRefused) {
			t.Error(r.Method, r.Path, r.Fields, err)
		}
	}
	if len(h.writes) != 5 {
		t.Fatal(h.writes)
	}
}

// Whatever a new rule allows elsewhere, it has to be named here before it holds for comments only.
func TestOnlyCommentsAreOffered(t *testing.T) {
	_, c := commentsOnly(t)
	var got []string
	for _, n := range []int{0, 7} {
		for _, s := range c.Requests("o/r", n, n > 0, true) {
			got = append(got, strings.Join(strings.Fields(s)[:2], " "))
			if strings.Contains(s, "REQUEST_CHANGES") {
				t.Error(s)
			}
		}
	}
	if want := []string{
		"POST issues/7/comments", "PATCH issues/comments/{id}", "DELETE issues/comments/{id}", "POST pulls/7/reviews",
		"POST pulls/7/comments/{id}/replies", "PATCH pulls/comments/{id}", "DELETE pulls/comments/{id}",
	}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

// The last line holds even if something else sends the request.
func TestOnlyCommentsPassTheGuard(t *testing.T) {
	_, c := commentsOnly(t)
	for _, tc := range []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPost, "repos/o/r/pulls/7/reviews", map[string]any{"event": "APPROVE"}},
		{http.MethodPost, "repos/o/r/pulls/7/reviews", map[string]any{"event": "REQUEST_CHANGES"}},
		{http.MethodPost, "repos/o/r/pulls/7/reviews", map[string]any{"body": "a draft"}},
		{http.MethodPatch, "repos/o/r/issues/7", map[string]any{"state": "closed"}},
		{http.MethodPost, "repos/o/r/check-runs", map[string]any{"name": "x"}},
		{http.MethodPost, "repos/o/r/actions/runs/40/approve", nil},
		{http.MethodPost, "repos/o/other/issues/7/comments", map[string]any{"body": "x"}},
		{http.MethodPost, "graphql", map[string]any{"query": mutHide}},
		{http.MethodPost, "graphql", map[string]any{"query": mutEnqueue}},
	} {
		req, err := c.writeGH.NewRequest(tc.method, tc.path, tc.body)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.writeGH.Do(context.WithValue(t.Context(), graphQLRepoKey{}, "o/r"), req, nil)
		if !errors.Is(err, ErrWriteBlocked) {
			t.Error(tc.method, tc.path, tc.body, err)
		}
	}
}

func TestOnlyCommentsIsNotMore(t *testing.T) {
	app := &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}
	for _, cfg := range []ClientConfig{
		{App: app, ActIn: []string{"o/r"}, CommentIn: []string{"O/r"}},
		{App: app, CommentIn: []string{"o/r"}, MergeInto: []string{"o/r:main"}},
		{App: app, CommentIn: []string{"o/r"}, RunIn: "O/r"},
		{CommentIn: []string{"o/r"}},
	} {
		if _, err := NewClient(cfg); err == nil {
			t.Error(cfg)
		}
	}
}
