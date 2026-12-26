package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// requestHub answers reads from a table and keeps every write.
type requestHub struct {
	reads  map[string]string
	writes []string
	merge  string // what is pending
	stale  int    // how often the old commit is still shown after an update; negative: always
}

func (h *requestHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasSuffix(r.URL.Path, "/installation"):
		_, _ = io.WriteString(w, `{"id":1}`)
		return
	case strings.HasSuffix(r.URL.Path, "/access_tokens"):
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/repos/o/r/")
	if strings.Contains(string(raw), "reviewThreads") {
		_, _ = io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{},"nodes":[{"id":"T","isResolved":true,"comments":{"nodes":[{"fullDatabaseId":"20"}]}}]}}}}}`)
		return
	}
	if strings.Contains(string(raw), "isMergeQueueEnabled") {
		_, _ = fmt.Fprintf(w, `{"data":{"repository":{"pullRequest":{"id":"PR","state":"OPEN","headRefOid":"abc","baseRefName":"main"%s}}}}`, h.merge)
		return
	}
	if r.Method == http.MethodGet {
		if r.URL.Query().Get("base") != "" {
			path += "?base=" + r.URL.Query().Get("base")
		}
		answer, ok := h.reads[path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if path == "pulls/7" && slices.ContainsFunc(h.writes, func(s string) bool { return strings.Contains(s, "/update-branch") }) {
			if h.stale == 0 {
				answer = strings.Replace(answer, `"sha":"abc"`, `"sha":"new"`, 1)
			}
			h.stale--
		}
		_, _ = io.WriteString(w, answer)
		return
	}
	h.writes = append(h.writes, r.Method+" "+path+" "+strings.TrimSpace(string(raw)))
	switch {
	case strings.HasSuffix(path, "/update-branch"):
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"message":"Updating"}`)
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case strings.HasSuffix(path, "/reactions"):
		_, _ = io.WriteString(w, `{"id":98,"content":"eyes"}`)
	default:
		_, _ = io.WriteString(w, `{"id":99,"html_url":"there"}`)
	}
}

func newRequestHub(t *testing.T) (*requestHub, *Client) {
	pr := func(merged bool, branch string) string {
		return fmt.Sprintf(`{"number":7,"node_id":"PR","merged":%v,"draft":false,"head":{"ref":%q,"sha":"abc","repo":{"id":1,"full_name":"o/r"}},"base":{"ref":"main","repo":{"id":1,"default_branch":"main"}},"user":{"login":"ann","id":5}}`, merged, branch)
	}
	h := &requestHub{reads: map[string]string{
		"issues/7": `{"number":7,"id":700,"node_id":"I","url":"u","assignees":[{"login":"ann","id":5}],"type":null}`, "issues/8": `{"number":8,"id":12345678901}`,
		"issues": `[{"number":5},{"number":8}]`, "labels": `[{"name":"bug"},{"name":"a/b c"},{"name":"looper:up"}]`, "labels/bug": `{"name":"bug","color":"d73a4a"}`, "labels/looper:up": `{"name":"looper:up"}`,
		"milestones/3":        `{"number":3,"title":"v2","due_on":"2026-01-31T08:00:00Z"}`,
		"issues/7/sub_issues": `[]`, "issues/7/dependencies/blocked_by": `[]`, "issues/7/reactions": `[]`,
		"pulls/7": pr(true, "feat/x y"), "pulls/7/reviews/30": `{"id":30,"state":"CHANGES_REQUESTED","user":{"login":"bot[bot]"},"pull_request_url":"https://x/repos/o/r/pulls/7"}`,
		"pulls/7/reviews/31": `{"id":31,"state":"CHANGES_REQUESTED","user":{"login":"ann"}}`, "pulls/7/reviews/32": `{"id":32,"state":"APPROVED","user":null}`,
		"issues/comments/10": `{"id":10,"node_id":"C","body":"old","issue_url":"https://x/repos/o/r/issues/7","user":{"login":"bot[bot]"}}`,
		"issues/comments/12": `{"id":12,"issue_url":"https://x/repos/o/r/issues/7","user":{"login":"ann"}}`,
		"pulls/comments/23":  `{"id":23,"pull_request_url":"https://x/repos/o/r/pulls/7","user":{"login":"bot[bot]"}}`,
		"issues/comments/11": `{"id":11,"issue_url":"https://x/repos/o/r/issues/17","user":{"login":"bot[bot]"}}`,
		"pulls/comments/20":  `{"id":20,"pull_request_url":"https://x/repos/o/r/pulls/7"}`,
		"pulls/comments/21":  `{"id":21,"in_reply_to_id":20,"pull_request_url":"https://x/repos/o/r/pulls/7"}`,
		"pulls/comments/22":  `{"id":22,"pull_request_url":"https://x/repos/o/r/pulls/8"}`,
		"actions/runs/40":    `{"id":40,"head_sha":"abc","event":"pull_request","head_branch":"feat/x y","head_repository":{"full_name":"o/r"}}`, "actions/runs/41": `{"id":41,"head_sha":"other","event":"pull_request","head_branch":"feat/x y","head_repository":{"full_name":"o/r"}}`, "actions/runs/42": `{"id":42,"head_sha":"abc","event":"push","head_branch":"feat/x y","head_repository":{"full_name":"o/r"}}`, "actions/runs/43": `{"id":43,"head_sha":"abc","event":"pull_request","head_branch":"twin","head_repository":{"full_name":"o/r"}}`,
		"git/ref/heads/feat/x%20y": `{"object":{"sha":"abc"}}`, "git/ref/heads/main": `{"object":{"sha":"abc"}}`,
		"branches/feat%2Fx%20y": `{"protected":false,"commit":{"sha":"abc"}}`, "pulls": `[]`, "pulls?base=feat/x y": `[]`,
	}}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL, ActIn: []string{"O/r", ""}, ReservedLabels: []string{"looper:", ""}})
	if err != nil {
		t.Fatal(err)
	}
	return h, c
}

func number(path string) int {
	if first, _, more := strings.Cut(path, "/"); first == "labels" || first == "milestones" || !more {
		return 0
	}
	return 7
}

func TestRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ method, path, body, sent string }{
		{"POST", "issues/7/comments", `{"body":"hi"}`, `POST issues/7/comments {"body":"hi"}`},
		{"PATCH", "issues/7", `{"type":"Bug"}`, `PATCH issues/7 {"type":"Bug"}`},
		{"PATCH", "issues/7", `{"state":"closed","state_reason":"not_planned","milestone":null}`, `PATCH issues/7 {"milestone":null,"state":"closed","state_reason":"not_planned"}`},
		{"POST", "issues/7/labels", `{"labels":["Bug","a/b c"]}`, `POST issues/7/labels {"labels":["Bug","a/b c"]}`},
		{"DELETE", "issues/7/labels/a/b c", "", `DELETE issues/7/labels/a%2Fb%20c `},
		{"POST", "issues", `{"title":"it breaks","body":"often"}`, `POST issues {"body":"often","title":"it breaks"}`},
		{"POST", "labels", `{"name":"new"}`, `POST labels {"name":"new"}`},
		{"PATCH", "labels/bug", `{"description":"It is broken"}`, `PATCH labels/bug {"description":"It is broken"}`},
		{"DELETE", "labels/bug", "", `DELETE labels/bug `},
		{"POST", "milestones", `{"title":"v3","due_on":"2026-02-01T12:00:00Z"}`, `POST milestones {"due_on":"2026-02-01T12:00:00Z","title":"v3"}`},
		{"PATCH", "milestones/3", `{"state":"closed"}`, `PATCH milestones/3 {"state":"closed"}`},
		{"DELETE", "milestones/3", "", `DELETE milestones/3 `},
		{"POST", "/issues/7/assignees", `{"assignees":["ann"]}`, `POST issues/7/assignees {"assignees":["ann"]}`},
		{"DELETE", "issues/7/assignees", `{"assignees":["ann"]}`, `DELETE issues/7/assignees {"assignees":["ann"]}`},
		{"PUT", "issues/7/lock", "", `PUT issues/7/lock `},
		{"PUT", "issues/7/pin", "", `pinIssue {"id":"I"}`},
		{"POST", "issues/7/sub_issues", `{"sub_issue_id":8}`, `POST issues/7/sub_issues {"sub_issue_id":12345678901}`},
		{"DELETE", "issues/7/dependencies/blocked_by/8", "", `DELETE issues/7/dependencies/blocked_by/12345678901 `},
		{"PATCH", "issues/comments/10", `{"body":"new"}`, `PATCH issues/comments/10 {"body":"new"}`},
		{"PATCH", "pulls/comments/23", `{"body":"new"}`, `PATCH pulls/comments/23 {"body":"new"}`},
		{"DELETE", "issues/comments/10", "", `DELETE issues/comments/10 `},
		{"PUT", "issues/comments/10/hidden", `{"classifier":"SPAM"}`, `minimizeComment {"classifier":"SPAM","id":"C"}`},
		{"POST", "issues/comments/10/reactions", `{"content":"+1"}`, `POST issues/comments/10/reactions {"content":"+1"}`},
		{"PUT", "pulls/7/draft", "", `convertPullRequestToDraft {"id":"PR"}`},
		{"DELETE", "pulls/7/draft", "", `markPullRequestReadyForReview {"id":"PR"}`},
		{"PUT", "pulls/comments/21/resolved", "", `resolveReviewThread {"id":"T"}`},
		{"POST", "pulls/7/comments/20/replies", `{"body":"ok"}`, `POST pulls/7/comments/20/replies {"body":"ok"}`},
		{"POST", "pulls/7/reviews", `{"event":"REQUEST_CHANGES","body":"no"}`, `POST pulls/7/reviews {"body":"no","commit_id":"abc","event":"REQUEST_CHANGES"}`},
		{"PUT", "pulls/7/reviews/30/dismissals", `{"message":"done"}`, `PUT pulls/7/reviews/30/dismissals {"message":"done"}`},
		{"PATCH", "pulls/7", `{"base":"next"}`, `PATCH pulls/7 {"base":"next"}`},
		{"PUT", "pulls/7/update-branch", "", `PUT pulls/7/update-branch {"expected_head_sha":"abc"}`},
		{"POST", "actions/runs/40/rerun-failed-jobs", "", `POST actions/runs/40/rerun-failed-jobs `},
		{"DELETE", "git/refs/heads/feat/x y", "", `DELETE git/refs/heads/feat/x%20y `},
	} {
		h, c := newRequestHub(t)
		r, n := &Request{Method: tc.method, Path: tc.path, Fields: tc.body}, number(tc.path)
		before, err := c.RequestBefore(t.Context(), "o/r", n, r)
		if err != nil || len(h.writes) != 0 {
			t.Errorf("%s %s: record %v %v", tc.method, tc.path, err, h.writes)
			continue
		}
		if strings.Contains(before, `url"`) || tc.path == "issues/comments/10" && !strings.Contains(before, `"body":"old"`) ||
			(tc.path == "milestones/3" || tc.path == "labels/bug") && !strings.Contains(before, `[5,8]]`) {
			t.Errorf("%s: record %s", tc.path, before)
		}
		if _, err := c.Request(t.Context(), "o/r", n, "abc", "main", r); err != nil {
			t.Errorf("%s %s: %v", tc.method, tc.path, err)
			continue
		}
		sent := strings.Join(h.writes, "\n")
		if name, vars, ok := strings.Cut(tc.sent, " {"); ok && !strings.Contains(name, " ") {
			if len(h.writes) != 1 || !strings.Contains(sent, name+"(") || !strings.Contains(sent, `"variables":{`+vars) {
				t.Errorf("sent %s, want %s", sent, tc.sent)
			}
		} else if sent != tc.sent {
			t.Errorf("sent %s\nwant %s", sent, tc.sent)
		}
	}
}

// To take something back, Looper needs GitHub's number for it, also when there is no link.
func TestRequestSaysWhatItMade(t *testing.T) {
	t.Parallel()
	_, c := newRequestHub(t)
	for _, tc := range [][3]string{{"issues/7/labels", `{"labels":["bug"]}`, "\nid 99 there"}, {"issues/7/reactions", `{"content":"eyes"}`, "\nid 98"}} {
		did, err := c.Request(t.Context(), "o/r", 7, "abc", "main", &Request{Method: "POST", Path: tc[0], Fields: tc[1]})
		if err != nil || !strings.HasSuffix(did, tc[2]) {
			t.Errorf("%s: %q %v", tc[0], did, err)
		}
	}
}

func TestRequestsLooperMayNotMake(t *testing.T) {
	t.Parallel()
	h, c := newRequestHub(t)
	for _, r := range [][3]string{
		{"PATCH", "issues/8", `{"type":"Bug"}`}, {"PATCH", "issues/7", `{"labels":["looper:up"]}`}, {"PATCH", "issues/7", ""}, {"POST", "issues/7/comments", ""},
		{"POST", "issues/7/labels", `{"labels":[]}`}, {"POST", "issues/7/labels", `{"labels":null}`}, {"POST", "issues/7/labels", `{"labels":["made-up"]}`}, {"POST", "issues/7/labels", `{"labels":["bug","Looper:up"]}`}, {"POST", "issues/7/labels", `{"labels":[{"name":"looper:up"}]}`}, {"DELETE", "issues/7/labels/looper:up", ""},
		{"POST", "issues", `{"title":"only the repository opens issues"}`}, {"DELETE", "labels/bug", ""}, {"DELETE", "milestones/3", ""}, {"DELETE", "issues/7", ""},
		{"PATCH", "pulls/7", `{"base":"x","state":"closed"}`}, {"PATCH", "issues/7", `[1]`},
		{"POST", "pulls/7/reviews", ""}, {"POST", "pulls/8/reviews", `{"event":"COMMENT"}`},
		{"PATCH", "issues/comments/11", `{"body":"x"}`}, {"PATCH", "issues/comments/12", `{"body":"x"}`}, {"PATCH", "pulls/comments/20", `{"body":"x"}`}, {"DELETE", "issues/comments/11", ""}, {"DELETE", "issues/comments/12", ""}, {"DELETE", "pulls/comments/20", ""}, {"PUT", "pulls/comments/22/resolved", ""}, {"POST", "pulls/7/comments/22/replies", `{"body":"x"}`},
		{"PUT", "pulls/7/reviews/31/dismissals", `{"message":"x"}`}, {"PUT", "pulls/7/reviews/32/dismissals", `{"message":"x"}`},
		{"POST", "actions/runs/41/rerun", ""}, {"POST", "actions/runs/42/rerun", ""}, {"POST", "actions/runs/43/rerun", ""}, {"POST", "issues/7/sub_issues", `{"sub_issue_id":8,"replace_parent":true}`}, {"POST", "actions/workflows/1/dispatches", ""},
		{"DELETE", "git/refs/heads/main", ""}, {"DELETE", "git/refs/heads/../../../other", ""}, {"POST", "git/refs", "{}"}, {"PUT", "contents/x", "{}"}, {"DELETE", "", ""},
		{"POST", "../../o/other/issues/7/assignees", ""}, {"POST", "issues/7/../8/assignees", ""}, {"POST", "issues/7/assignees?x=1", ""}, {"POST", "issues/07/assignees", ""},
	} {
		if before, err := c.RequestBefore(t.Context(), "o/r", 7, &Request{Method: r[0], Path: r[1], Fields: r[2]}); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %s %v", r, before, err)
		}
	}
	for _, r := range [][3]string{
		{"PATCH", "labels/looper:up", `{"color":"000000"}`}, {"DELETE", "labels/looper:up", ""}, {"POST", "labels", `{"name":"LOOPER:new"}`}, {"PATCH", "labels/bug", `{"new_name":"Looper:up"}`},
		{"PUT", "labels/bug/merged", `{"into":"looper:up"}`}, {"PUT", "labels/looper:up/merged", `{"into":"bug"}`}, {"POST", "labels", `{"name":"a,b"}`}, {"DELETE", "labels/..", ""}, {"DELETE", "labels", ""},
		{"POST", "issues/7/comments", `{"body":"x"}`}, {"PATCH", "milestones/3", `{"number":4}`}, {"PATCH", "", `{"archived":true}`},
	} {
		if before, err := c.RequestBefore(t.Context(), "o/r", 0, &Request{Method: r[0], Path: r[1], Fields: r[2]}); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %s %v", r, before, err)
		}
	}
	for _, slug := range []string{"o/other", ""} {
		if _, err := c.RequestBefore(t.Context(), slug, 7, &Request{Method: "PUT", Path: "issues/7/lock"}); !errors.Is(err, ErrWriteBlocked) {
			t.Errorf("another repository %q: %v", slug, err)
		}
	}
	// Seen, but not for Looper to decide: these need a branch it may merge into.
	for _, r := range []*Request{{Method: "PUT", Path: "pulls/7/merge"}, {Method: "POST", Path: "pulls/7/reviews", Fields: `{"event":"APPROVE"}`}} {
		if needs, err := c.RequestNeeds("o/r", 7, r); err != nil || needs != Reviewed {
			t.Errorf("%s needs %v %v", r.Path, needs, err)
		}
		if _, err := c.Request(t.Context(), "o/r", 7, "abc", "main", r); !errors.Is(err, ErrWriteBlocked) {
			t.Errorf("%s: %v", r.Path, err)
		}
	}
	if len(h.writes) != 0 {
		t.Errorf("sent %q", h.writes)
	}

	branch := &Request{Method: "DELETE", Path: "git/refs/heads/feat/x y"}
	for path, answer := range map[string]string{
		"pulls": `[{"number":9}]`, "pulls?base=feat/x y": `[{"number":9}]`, "branches/feat%2Fx%20y": `{"protected":true,"commit":{"sha":"abc"}}`,
		"pulls/7": strings.Replace(h.reads["pulls/7"], `"merged":true`, `"merged":false`, 1),
	} {
		h, c := newRequestHub(t)
		h.reads[path] = answer
		if _, err := c.RequestBefore(t.Context(), "o/r", 7, branch); !errors.Is(err, ErrRefused) {
			t.Errorf("a branch still needed (%s) may be removed: %v", path, err)
		}
	}
	h.reads["branches/feat%2Fx%20y"] = `{"protected":false,"commit":{"sha":"newer"}}`
	if _, err := c.RequestBefore(t.Context(), "o/r", 7, branch); !errors.Is(err, ErrRefused) {
		t.Errorf("a branch with commits that were not merged may be removed: %v", err)
	}
}

// While GitHub may merge by itself, for example because it refused to cancel, what it merges stays
// as reviewed.
func TestNoChangeUnderAPendingMerge(t *testing.T) {
	t.Parallel()
	for _, pending := range []string{`,"autoMergeRequest":{"enabledAt":"x"}`, `,"mergeQueueEntry":{"id":"x"}`} {
		for _, r := range []*Request{{Method: "PUT", Path: "pulls/7/update-branch"}, {Method: "PATCH", Path: "pulls/7", Fields: `{"base":"next"}`}} {
			h, c := newRequestHub(t)
			h.merge = pending
			if _, err := c.RequestBefore(t.Context(), "o/r", 7, r); !errors.Is(err, ErrRefused) {
				t.Errorf("%s with %s: %v", r.Path, pending, err)
			}
			// It may also have been scheduled after the first look.
			if _, err := c.Request(t.Context(), "o/r", 7, "abc", "main", r); !errors.Is(err, ErrRefused) || len(h.writes) != 0 {
				t.Errorf("%s with %s: %v, sent %q", r.Path, pending, err, h.writes)
			}
		}
	}
}

// GitHub accepts an update before it shows the new commit. The step ends only with that commit, so
// a merge after it cannot use the review of the old one.
func TestAnUpdateEndsWithTheNewCommit(t *testing.T) {
	t.Parallel()
	h, c := newRequestHub(t)
	h.stale = 1
	update := &Request{Method: "PUT", Path: "pulls/7/update-branch"}
	if did, err := c.Request(t.Context(), "o/r", 7, "abc", "main", update); err != nil || !strings.HasSuffix(did, "it is now new") {
		t.Errorf("%q %v", did, err)
	}
	h, c = newRequestHub(t)
	h.stale = -1
	ctx, stop := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer stop()
	if _, err := c.Request(ctx, "o/r", 7, "abc", "main", update); err == nil || errors.Is(err, ErrRefused) {
		t.Errorf("no new commit, but the step ended: %v", err)
	}
}

// An update puts commits on a branch. That must be this pull request's own.
func TestNoUpdateOfASharedBranch(t *testing.T) {
	t.Parallel()
	for path, answer := range map[string]string{
		"pulls": `[{"number":9}]`, "pulls?base=feat/x y": `[{"number":9}]`, "branches/feat%2Fx%20y": `{"protected":true,"commit":{"sha":"abc"}}`,
		"pulls/7": `{"number":7,"head":{"ref":"main","sha":"abc","repo":{"id":1}},"base":{"ref":"next","repo":{"id":1,"default_branch":"main"}}}`,
	} {
		h, c := newRequestHub(t)
		h.reads[path] = answer
		if _, err := c.Request(t.Context(), "o/r", 7, "abc", "main", &Request{Method: "PUT", Path: "pulls/7/update-branch"}); !errors.Is(err, ErrRefused) || len(h.writes) != 0 {
			t.Errorf("%s: %v %q", path, err, h.writes)
		}
	}
}

func TestActInNeedsTheApp(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "personal")
	for _, creds := range []*App{nil, {ID: 1, PEM: generateTestRSAKeyPEM(t)}} {
		if _, err := NewClient(ClientConfig{App: creds, ActIn: []string{"o/r"}}); err == nil {
			t.Fatal("Looper would speak as a person")
		}
	}
	if _, err := NewClient(ClientConfig{ActIn: []string{""}}); err != nil {
		t.Fatalf("no repositories listed must still work: %v", err)
	}
}

// The write guard knows the same rules, whoever calls it.
func TestTheGuardKnowsTheRules(t *testing.T) {
	t.Parallel()
	h, c := newRequestHub(t)
	allowed := func(method, path, body string) bool {
		req, err := c.writeGH.NewRequest(method, path, json.RawMessage(body))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.writeGH.Do(t.Context(), req, nil)
		return !errors.Is(err, ErrWriteBlocked)
	}
	for _, ok := range [][2]string{{"POST", "repos/O/r/issues/7/assignees"}, {"DELETE", "repos/o/r/git/refs/heads/a/b"}, {"POST", "repos/o/r/actions/runs/1/rerun"}, {"DELETE", "repos/o/r/issues/7/labels/a%2Fb"}} {
		if !allowed(ok[0], ok[1], `{}`) {
			t.Errorf("%v is blocked", ok)
		}
	}
	sent := len(h.writes)
	for _, bad := range [][2]string{
		{"PUT", "repos/o/r/pulls/7/merge"}, {"POST", "repos/o/other/issues/7/assignees"}, {"DELETE", "repos/o/r"}, {"PATCH", "repos/o/r"}, {"PUT", "repos/o/r/issues/7/pin"},
		{"PATCH", "repos/o/r/git/refs/heads/a"}, {"POST", "repos/o/r/git/refs"}, {"PUT", "repos/o/r/contents/x"}, {"POST", "repos/o/r/actions/runs/1/approve"}, {"DELETE", "repos/o/r/actions/runs/1"}, {"PUT", "repos/o/r/collaborators/x"},
		{"PATCH", "repos/o/other/issues/7"}, {"DELETE", "repos/o/r/issues/7"}, {"POST", "repos/o/r/issues/7"}, {"DELETE", "repos/o/r/issues/7/labels"}, {"PUT", "repos/o/r/labels/bug/merged"}, {"POST", "repos/o/r/check-runs"},
		{"PATCH", "repos/o/r/labels"}, {"DELETE", "repos/o/r/labels"}, {"DELETE", "repos/o/r/labels/.."}, {"DELETE", "repos/o/other/labels/bug"}, {"POST", "repos/o/other/milestones"}, {"POST", "repos/o/other/issues"},
		{"POST", "repos/o/r/issues/7/labels/../../../../other/r/issues/7/comments"}, {"POST", "repos/o%2Fr/x/issues/7/comments"},
	} {
		if allowed(bad[0], bad[1], `{}`) {
			t.Errorf("%v is allowed", bad)
		}
	}
	const reviews = "repos/o/r/pulls/7/reviews"
	if allowed("POST", reviews, `{"event":"APPROVE"}`) || allowed("POST", reviews, `{}`) || len(h.writes) != sent {
		t.Error("only reviews that approve nothing may pass")
	}
	if !allowed("POST", reviews, `{"event":"COMMENT"}`) {
		t.Error("a review with comments is blocked")
	}
	for _, q := range []string{mutAutoMerge, mutEnqueue, "", "mutation{x}"} {
		if err := c.graphQL(t.Context(), "o/r", q, nil, nil); !errors.Is(err, ErrWriteBlocked) {
			t.Errorf("%q: %v", q, err)
		}
	}
}
