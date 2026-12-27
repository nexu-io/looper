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

// mergeServer is a GitHub with one pull request.
type mergeServer struct {
	mu      sync.Mutex
	pr      map[string]any
	refuse  map[string]string // mutation -> error type
	calls   []string
	badAuth bool
}

func (s *mergeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasSuffix(r.URL.Path, "/installation"):
		_, _ = io.WriteString(w, `{"id":1}`)
	case strings.HasSuffix(r.URL.Path, "/access_tokens"):
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
	case r.URL.Path == "/graphql":
		s.badAuth = s.badAuth || r.Header.Get("Authorization") != "token t" // the App itself cannot read a pull request
		var in struct {
			Query     string
			Variables map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if strings.HasPrefix(in.Query, "query") {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": s.pr}}})
			return
		}
		name := in.Query[strings.Index(in.Query, "{")+1:]
		name = name[:strings.Index(name, "(")]
		head, _ := in.Variables["head"].(string)
		if in.Variables["id"] != "ID" || head != "" && !strings.Contains(in.Query, "pullRequestId:$id,expectedHeadOid:$head") {
			name += " is not pinned"
		}
		s.calls = append(s.calls, name+" "+head)
		if s.refuse[name] == "TIMEOUT" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if s.refuse[name] == "MOVED" { // to another branch, just now
			s.pr["baseRefName"], s.refuse[name] = "main", "UNPROCESSABLE"
		}
		if kind := s.refuse[name]; kind != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": nil, "errors": []map[string]any{{"type": kind, "message": name + " says no"}}})
			return
		}
		_, _ = io.WriteString(w, `{"data":{}}`)
	case strings.HasSuffix(r.URL.Path, "/max/permission"):
		_, _ = io.WriteString(w, `{"permission":"write"}`)
	case r.Method == http.MethodGet:
		_, _ = io.WriteString(w, `{}`)
	case strings.HasSuffix(r.URL.Path, "/check-runs"):
		var in struct {
			Name       string
			Head       string `json:"head_sha"`
			Conclusion string
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.calls = append(s.calls, in.Name+" "+in.Head+" "+in.Conclusion)
		_, _ = io.WriteString(w, `{}`)
	default:
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.calls = append(s.calls, r.Method+" "+r.URL.Path+" "+in["event"].(string)+" "+in["commit_id"].(string)+" "+in["body"].(string))
		_, _ = io.WriteString(w, `{"html_url":"u"}`)
	}
}

func TestMergeUsesTheQueueThenAutoMerge(t *testing.T) {
	ctx := context.Background()
	key := generateTestRSAKeyPEM(t)
	open := func(more map[string]any) map[string]any {
		pr := map[string]any{"id": "ID", "state": "OPEN", "baseRefName": "v2/x", "headRefOid": "H", "isMergeQueueEnabled": true}
		for k, v := range more {
			pr[k] = v
		}
		return pr
	}
	still := func() error { return nil }
	ask := func(method, path, fields string) func(*Client) (string, error) {
		return func(c *Client) (string, error) {
			return c.Request(ctx, "o/r", 5, "H", "v2/x", &Request{Method: method, Path: path, Fields: fields, Text: "fine", Still: func() error { return still() }})
		}
	}
	revoked := "Looper: into v2/x H action_required"
	merge, cancel := ask("PUT", "pulls/5/merge", ""), ask("DELETE", "pulls/5/merge", "")
	approved := func(calls ...string) []string {
		return append([]string{"POST /repos/o/r/pulls/5/reviews APPROVE H fine", "Looper: into v2/x H success"}, calls...)
	}
	pinned, old := ask("PUT", "pulls/5/merge", `{"sha":"H"}`), ask("PUT", "pulls/5/merge", `{"sha":"G"}`)
	enqueue := "enqueuePullRequest"
	for _, c := range []struct {
		name   string
		pr     map[string]any
		refuse map[string]string
		do     func(*Client) (string, error)
		calls  []string
		out    string
		err    error
	}{
		{"queue", open(nil), nil, merge, approved(enqueue + " H"), "in the merge queue", nil},
		{"the model names the commit", open(nil), nil, pinned, approved(enqueue + " H"), "in the merge queue", nil},
		{"the model means another commit", open(nil), nil, old, nil, "", ErrRefused},
		{"not ready for the queue", open(nil), map[string]string{enqueue: "UNPROCESSABLE"}, merge, approved(enqueue + " H"), "", ErrRefused},
		{"no queue", open(map[string]any{"isMergeQueueEnabled": false}), nil, merge, nil, "", ErrRefused},
		{"already queued", open(map[string]any{"mergeQueueEntry": map[string]any{"id": "q"}}), nil, merge, approved(), "in the merge queue", nil},
		{"already automatic", open(map[string]any{"autoMergeRequest": map[string]any{}}), nil, merge, approved(), "GitHub merges it", nil},
		{"already merged", open(map[string]any{"state": "MERGED"}), nil, merge, nil, "", ErrRefused},
		{"new commit", open(map[string]any{"headRefOid": "I"}), nil, merge, nil, "", ErrRefused},
		{"moved while asking the queue", open(nil), map[string]string{enqueue: "MOVED"}, merge, approved(enqueue + " H"), "", ErrRefused},
		{"moved to another allowed branch", open(map[string]any{"baseRefName": "v3"}), nil, merge, nil, "", ErrRefused},
		{"other branch", open(map[string]any{"baseRefName": "main"}), nil, merge, nil, "", ErrWriteBlocked},
		{"closed", open(map[string]any{"state": "CLOSED"}), nil, merge, nil, "", ErrRefused},
		{"cancel", open(map[string]any{"mergeQueueEntry": map[string]any{}, "autoMergeRequest": map[string]any{}}), nil, cancel, []string{"Looper: into v2/x H action_required", "disablePullRequestAutoMerge ", "dequeuePullRequest "}, "will not", nil},
		{"auto-merge stays on", open(map[string]any{"mergeQueueEntry": map[string]any{}, "autoMergeRequest": map[string]any{}}), map[string]string{"disablePullRequestAutoMerge": "UNPROCESSABLE"}, cancel, []string{"Looper: into v2/x H action_required", "disablePullRequestAutoMerge ", "dequeuePullRequest "}, "", ErrRefused},
		{"stays in the queue", open(map[string]any{"mergeQueueEntry": map[string]any{}, "autoMergeRequest": map[string]any{}}), map[string]string{"dequeuePullRequest": "UNPROCESSABLE"}, cancel, []string{"Looper: into v2/x H action_required", "disablePullRequestAutoMerge ", "dequeuePullRequest "}, "", ErrRefused},
		{"cancel too late", open(map[string]any{"state": "MERGED"}), nil, cancel, nil, "", ErrRefused},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &mergeServer{pr: c.pr, refuse: c.refuse}
			srv := httptest.NewServer(s)
			defer srv.Close()
			cl, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: key}, BaseURL: srv.URL, ActIn: []string{"o/r", "o/quiet"}, MergeInto: []string{"O/r:v2/x", "o/r:v3", ""}})
			if err != nil {
				t.Fatal(err)
			}
			out, err := c.do(cl)
			if !errors.Is(err, c.err) || (err == nil) != (c.err == nil) || !strings.HasPrefix(out, c.out) && !strings.Contains(out, c.out) || !slices.Equal(s.calls, c.calls) || s.badAuth {
				t.Fatalf("%q %v, calls %q", out, err, s.calls)
			}
			// The transport itself refuses everything else.
			if err := cl.graphQL(ctx, "o/r", `mutation{deleteRef(input:{refId:"x"}){clientMutationId}}`, nil, nil); !errors.Is(err, ErrWriteBlocked) {
				t.Fatalf("another mutation went through: %v", err)
			}
			if err := cl.graphQL(ctx, "o/quiet", mutNoAuto, map[string]any{"id": "ID"}, nil); !errors.Is(err, ErrWriteBlocked) {
				t.Fatalf("another repository went through: %v", err)
			}
			for _, path := range []string{"repos/o/quiet/check-runs", "repos/o/quiet/pulls/5/reviews", "repos/o/r/pulls/5/merge", "repos/o/r/pulls/5/reviews/1/events"} {
				req, _ := cl.writeGH.NewRequest("POST", path, nil)
				if _, err := cl.writeGH.Do(ctx, req, nil); !errors.Is(err, ErrWriteBlocked) {
					t.Fatalf("%s went through: %v", path, err)
				}
			}
		})
	}
	s := &mergeServer{pr: open(nil), refuse: map[string]string{enqueue: "TIMEOUT"}}
	srv := httptest.NewServer(s)
	defer srv.Close()
	cl, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: key}, BaseURL: srv.URL, ActIn: []string{"o/r"}, MergeInto: []string{"o/r:v2/x"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := merge(cl); err == nil || Final(err) {
		t.Fatalf("an outage of the queue must be tried again: %v", err)
	}
	// What changes while it approves stops the merge and takes the check back.
	objection := errors.New("please wait")
	for name, during := range map[string]func() error{
		"objection":              func() error { return objection },
		"other branch":           func() error { s.pr["baseRefName"] = "main"; return nil },
		"another allowed branch": func() error { s.pr["baseRefName"] = "v3"; return nil },
		"new commit":             func() error { s.pr["headRefOid"] = "I"; return nil },
	} {
		s.pr, s.refuse, s.calls, still = open(nil), nil, nil, during
		if _, err := merge(cl); err == nil || name == "objection" && !errors.Is(err, objection) || !slices.Equal(s.calls, approved(revoked)) {
			t.Fatalf("%s: %v, calls %q", name, err, s.calls)
		}
	}
	s.pr = open(map[string]any{"mergeQueueEntry": map[string]any{}, "autoMergeRequest": map[string]any{}})
	s.refuse = map[string]string{"disablePullRequestAutoMerge": "UNPROCESSABLE", "dequeuePullRequest": "TIMEOUT"}
	if _, err := cancel(cl); err == nil || Final(err) {
		t.Fatalf("taking back must go on while a part had no answer, whatever else was refused: %v", err)
	}
	if _, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: key}, ActIn: []string{"o/r"}, MergeInto: []string{"o/other:main"}}); err == nil {
		t.Fatal("merging was allowed in a repository Looper may not act in")
	}
}

// Only what GitHub's own queue built gets the check without a judgment.
func TestQueuedPassesTheCheckOn(t *testing.T) {
	t.Parallel()
	s := &mergeServer{}
	srv := httptest.NewServer(s)
	defer srv.Close()
	c, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL, ActIn: []string{"o/r"}, MergeInto: []string{"o/r:v2/x"}})
	if err != nil {
		t.Fatal(err)
	}
	ref, queue := "refs/heads/gh-readonly-queue/v2/x/pr-5-abc123", "github-merge-queue[bot]"
	for _, x := range [][4]string{
		{"o/r", ref, "G", "ann"}, {"o/r", ref, "0000000", queue}, {"o/other", ref, "G", queue}, {"o/r", "refs/heads/v2/x", "G", queue},
		{"o/r", "refs/heads/gh-readonly-queue/main/pr-5-abc123", "G", queue}, {"o/r", ref, "G", queue},
	} {
		if err := c.Queued(t.Context(), x[0], x[1], x[2], x[3]); err != nil {
			t.Fatal(x, err)
		}
	}
	if !slices.Equal(s.calls, []string{"Looper: into v2/x G success"}) {
		t.Fatalf("%q", s.calls)
	}
}

// When a review leaves the decision to a person, only what people who may write did on GitHub counts.
func TestAgreed(t *testing.T) {
	t.Parallel()
	key := generateTestRSAKeyPEM(t)
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	review := func(who, kind, state, commit string) map[string]any {
		return map[string]any{"state": state, "author": map[string]any{"login": who, "__typename": kind}, "commit": map[string]any{"oid": commit}}
	}
	comment := func(who string, after time.Duration) map[string]any {
		return map[string]any{"author": map[string]any{"login": who}, "createdAt": since.Add(after)}
	}
	gone := map[string]any{"author": nil, "createdAt": since.Add(1)}
	for name, x := range map[string]struct {
		author            string
		reviews, comments []map[string]any
		want              bool
	}{
		"nothing":                         {"eve", nil, nil, false},
		"approved":                        {"eve", []map[string]any{review("max", "User", "APPROVED", "H")}, nil, true},
		"approved other code":             {"eve", []map[string]any{review("max", "User", "APPROVED", "I")}, nil, false},
		"approval dismissed":              {"eve", []map[string]any{review("max", "User", "DISMISSED", "H")}, nil, false},
		"asked for changes":               {"eve", []map[string]any{review("max", "User", "CHANGES_REQUESTED", "H")}, nil, false},
		"approved by Looper":              {"eve", []map[string]any{review("bot", "Bot", "APPROVED", "H")}, nil, false},
		"a maintainer's own":              {"max", nil, []map[string]any{comment("eve", 1), comment("max", 1)}, true},
		"a maintainer's own, said before": {"max", nil, []map[string]any{comment("max", -1)}, false},
		"a maintainer's own, others talk": {"max", nil, []map[string]any{comment("ann", 1), gone}, false},
		"an outsider's own":               {"eve", nil, []map[string]any{comment("eve", 1)}, false},
		"only words from a maintainer":    {"eve", nil, []map[string]any{comment("max", 1)}, false},
	} {
		srv := httptest.NewServer(&mergeServer{pr: map[string]any{
			"author": map[string]any{"login": x.author}, "comments": map[string]any{"nodes": x.comments}, "latestOpinionatedReviews": map[string]any{"nodes": x.reviews},
		}})
		defer srv.Close()
		c, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: key}, BaseURL: srv.URL, ActIn: []string{"o/r"}})
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := c.Agreed(t.Context(), "o", "r", 5, "H", since); ok != x.want || err != nil {
			t.Errorf("%s: %v %v", name, ok, err)
		}
	}
}
