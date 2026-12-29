package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestApproveWithoutMerging(t *testing.T) {
	key := generateTestRSAKeyPEM(t)
	const approval = "POST /repos/o/r/pulls/5/reviews APPROVE H fine"
	merge := Request{Method: "PUT", Path: "pulls/5/merge", Text: "fine"}
	for _, tc := range []struct {
		name  string
		more  map[string]any
		r     Request
		calls []string
		err   error
	}{
		{"no queue is needed", nil, merge, []string{approval}, nil},
		{"auto-merge would act on it", map[string]any{"autoMergeRequest": map[string]any{}}, merge, nil, ErrRefused},
		{"the queue would act on it", map[string]any{"mergeQueueEntry": map[string]any{}}, merge, nil, ErrRefused},
		{"another branch", map[string]any{"baseRefName": "main"}, merge, nil, ErrWriteBlocked},
		{"a new commit", map[string]any{"headRefOid": "I"}, merge, nil, ErrRefused},
		{"past the review", nil, Request{Method: "POST", Path: "pulls/5/reviews", Fields: `{"event":"APPROVE"}`, Text: "fine"}, nil, ErrRefused},
		{"cancelling a merge", nil, Request{Method: "DELETE", Path: "pulls/5/merge"}, nil, ErrRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := map[string]any{"id": "ID", "state": "OPEN", "baseRefName": "next", "headRefOid": "H", "isMergeQueueEnabled": false}
			for k, v := range tc.more {
				pr[k] = v
			}
			s := &mergeServer{pr: pr}
			srv := httptest.NewServer(s)
			defer srv.Close()
			c, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: key}, BaseURL: srv.URL, CommentIn: []string{"o/r"}, ApproveInto: []string{"O/r:next"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Request(t.Context(), "o/r", 5, "H", "next", &tc.r); !errors.Is(err, tc.err) || !slices.Equal(s.calls, tc.calls) {
				t.Fatal(err, s.calls)
			}
			if c.MayMerge("o/r", "next") || !c.MayApprove("O/r", "next") || c.MayApprove("o/r", "main") {
				t.Fatal("it may merge, or approve elsewhere")
			}
			offered := strings.Join(c.Requests("o/r", 5, true, true), "\n")
			if strings.Count(offered, "/merge ") != 1 || !strings.Contains(offered, "does not merge it") || !strings.Contains(offered, "dismissals") {
				t.Fatal(offered)
			}
			for _, query := range []string{mutEnqueue, mutDequeue, mutNoAuto} {
				if err := c.graphQL(t.Context(), "o/r", query, map[string]any{"id": "ID", "head": "H"}, nil); !errors.Is(err, ErrWriteBlocked) {
					t.Fatal(query, err)
				}
			}
			for _, path := range []string{"check-runs", "merges"} {
				req, _ := c.writeGH.NewRequest(http.MethodPost, "repos/o/r/"+path, nil)
				if _, err := c.writeGH.Do(t.Context(), req, nil); !errors.Is(err, ErrWriteBlocked) {
					t.Fatal(path, err)
				}
			}
			if req, _ := c.writeGH.NewRequest(http.MethodPut, "repos/o/r/pulls/5/merge", nil); true {
				if _, err := c.writeGH.Do(t.Context(), req, nil); !errors.Is(err, ErrWriteBlocked) {
					t.Fatal("GitHub was asked to merge", err)
				}
			}
		})
	}
	for _, cfg := range []ClientConfig{{ApproveInto: []string{"o/r:next"}}, {CommentIn: []string{"o/r"}, ApproveInto: []string{"o/r"}}, {ActIn: []string{"o/r"}, ApproveInto: []string{"o/r:next"}}} {
		cfg.App = &App{ID: 1, Slug: "bot", PEM: key}
		if _, err := NewClient(cfg); err == nil {
			t.Error(cfg)
		}
	}
}

func TestApprovalsOfOlderCommitsAreTakenBack(t *testing.T) {
	var writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path := strings.TrimPrefix(r.URL.Path, "/repos/o/r/"); {
		case strings.HasSuffix(path, "installation"):
			fmt.Fprint(w, `{"id":1}`)
		case strings.HasSuffix(path, "/access_tokens"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		case r.Method != http.MethodGet:
			writes = append(writes, r.Method+" "+path)
			fmt.Fprint(w, `{}`)
		case path == "pulls/7":
			fmt.Fprint(w, `{"number":7,"head":{"sha":"new"}}`)
		case path == "pulls/7/reviews":
			fmt.Fprint(w, `[{"id":1,"state":"APPROVED","commit_id":"old","user":{"login":"bot[bot]"}},{"id":2,"state":"APPROVED","commit_id":"old","user":{"login":"ann"}},
				{"id":3,"state":"COMMENTED","commit_id":"old","user":{"login":"bot[bot]"}},{"id":4,"state":"APPROVED","commit_id":"new","user":{"login":"bot[bot]"}}]`)
		default:
			t.Error("unexpected", r.URL)
		}
	}))
	defer srv.Close()
	app := &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}
	for _, tc := range []struct {
		into []string
		want []string
	}{{nil, nil}, {[]string{"o/r:next"}, []string{"PUT pulls/7/reviews/1/dismissals"}}} {
		c, err := NewClient(ClientConfig{App: app, BaseURL: srv.URL, CommentIn: []string{"o/r"}, ApproveInto: tc.into})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Outdated(t.Context(), "o/r", 7); err != nil || !slices.Equal(writes, tc.want) {
			t.Fatal(err, writes)
		}
	}
}
