package github

import (
	"context"
	"errors"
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

// What it could do elsewhere is asked for and only recorded, if it is about this pull request and well formed.
func TestTheRestIsOnlyProposed(t *testing.T) {
	h, c := commentsOnly(t)
	c.bases = map[string]string{"o/r": "main"}
	offered := strings.Join(c.Proposals("o/r", 7, true), "\n")
	for _, s := range []string{"event is REQUEST_CHANGES", "PUT pulls/7/merge (body): approves this commit with body as its words and merges it", "PATCH issues/7 "} {
		if !strings.Contains(offered, s) {
			t.Error(s, offered)
		}
	}
	for _, s := range []string{"POST issues/7/comments", "PATCH pulls/7 ", "issues/7/pin"} {
		if strings.Contains(offered, s) {
			t.Error(s, offered)
		}
	}
	if got := c.Proposals("o/r", 0, false); len(got) != 0 {
		t.Error(got)
	}
	if _, acts := newRequestHub(t); len(acts.Proposals("o/r", 7, true)) != 0 {
		t.Error("nothing is left to propose where it may do everything")
	}
	for _, tc := range []struct {
		r        Request
		proposal bool
	}{
		{Request{Method: "PATCH", Path: "issues/7", Fields: `{"state":"closed"}`}, true},
		{Request{Method: "PUT", Path: "pulls/7/merge", Text: "fine"}, true},
		{Request{Method: "POST", Path: "pulls/7/reviews", Fields: `{"event":"REQUEST_CHANGES"}`, Text: "no"}, true},
		{Request{Method: "POST", Path: "pulls/7/reviews", Fields: `{"event":"APPROVE"}`, Text: "yes"}, false},
		{Request{Method: "PATCH", Path: "issues/8", Fields: `{"state":"closed"}`}, false},
		{Request{Method: "PATCH", Path: "issues/7", Fields: `{"color":"red"}`}, false},
		{Request{Method: "PATCH", Path: "pulls/7", Fields: `{"base":"main"}`}, false},
		{Request{Method: "PUT", Path: "pulls/7/anything"}, false},
	} {
		if _, err := c.RequestNeeds("o/r", 7, &tc.r); !errors.Is(err, ErrRefused) || errors.Is(err, ErrProposal) != tc.proposal {
			t.Error(tc.r, err)
		}
		if _, err := c.Request(t.Context(), "o/r", 7, "abc", "main", &tc.r); !errors.Is(err, ErrRefused) {
			t.Error(tc.r, err)
		}
	}
	if len(h.writes) != 0 {
		t.Fatal(h.writes)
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

// It may take back an approval, but not lift an objection it made when it could still do more here.
func TestOnlyApprovalsAreDismissed(t *testing.T) {
	for state, want := range map[string]error{"APPROVED": nil, "CHANGES_REQUESTED": ErrRefused} {
		h, c := commentsOnly(t)
		c.approveInto = []string{"o/r:main"}
		c.writeGH.Client().Transport.(*actGuardTransport).approve = c.approveInto
		h.reads["pulls/7/reviews/30"] = `{"id":30,"state":"` + state + `","user":{"login":"bot[bot]"},"pull_request_url":"https://x/repos/o/r/pulls/7"}`
		r := &Request{Method: "PUT", Path: "pulls/7/reviews/30/dismissals", Fields: `{"message":"it breaks"}`}
		if _, err := c.Request(t.Context(), "o/r", 7, "abc", "main", r); !errors.Is(err, want) || (len(h.writes) == 1) != (want == nil) {
			t.Error(state, err, h.writes)
		}
	}
}
