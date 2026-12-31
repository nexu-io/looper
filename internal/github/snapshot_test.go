package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClip(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		s    string
		n    int
		want string
	}{
		{"empty input", "", 0, ""},
		{"zero limit", "a", 0, " …[truncated]"},
		{"below limit", "ab", 3, "ab"},
		{"at rune limit", "a字", 2, "a字"},
		{"clip after multibyte rune", "a字b", 2, "a字 …[truncated]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clip(tc.s, tc.n); got != tc.want {
				t.Errorf("clip(%q, %d) = %q, want %q", tc.s, tc.n, got, tc.want)
			}
		})
	}
}

func TestViewPRStatesHowPullRequestsRelate(t *testing.T) {
	t.Parallel()
	pr := func(number, head, headRepo, base string) string {
		return `{"number":` + number + `,"title":"T` + number + `","state":"open","head":{"ref":"` + head + `","sha":"s` + number + `","repo":{"full_name":"` + headRepo + `"}},"base":{"ref":"` + base + `","repo":{"full_name":"o/r"}}}`
	}
	merged := strings.Replace(pr("7", "feat", "o/r", "base-work"), `"state":"open"`, `"state":"closed","merged":true,"labels":[{"name":"bug"}],"locked":true,"assignees":[{"login":"ann"}],"requested_reviewers":[{"login":"bob"}],"requested_teams":[{"slug":"team"}]`, 1)
	replies := map[string]string{
		"/repos/o/r/pulls/7":               merged,
		"/repos/o/r/pulls/7/files":         `[{"filename":"a.go"},{"filename":"b.go"}]`,
		"/repos/o/r/pulls/7/comments":      `[]`,
		"/repos/o/r/pulls/7/commits":       "[" + strings.Repeat(`{"sha":"old"},`, 10) + `{"sha":"s7","commit":{"message":"Drop the role check\n\nWriters may publish.","committer":{"date":"2026-01-02T03:04:05Z"}}}]`,
		"/repos/o/r/commits/s7/check-runs": `{"check_runs":[{"id":61,"name":"build","status":"queued","app":{"slug":"github-actions"}},{"id":62,"name":"no answer","status":"queued","app":{"slug":"github-actions"}},{"id":63,"name":"else","status":"queued","app":{"slug":"other"}},{"id":64,"name":"started","status":"queued","app":{"slug":"github-actions"}}]}`,
		"/repos/o/r/actions/jobs/61":       `{"id":61,"status":"queued","created_at":"2026-01-02T03:04:05Z","labels":["old-machine"]}`,
		"/repos/o/r/actions/jobs/64":       `{"id":64,"status":"in_progress","created_at":"2026-01-02T03:04:05Z","labels":["new-machine"]}`,
		"/repos/o/r/actions/runs":          `{"workflow_runs":[{"name":"CI","status":"completed","conclusion":"action_required","html_url":"https://github.com/o/r/actions/runs/5"}]}`,
		"/repos/o/r/labels":                `[{"name":"bug"}]`,
		"/repos/o/r/milestones":            `[{"title":"v2","number":3,"state":"open"}]`,
		"/repos/o/r/pulls":                 "[" + strings.Join([]string{merged, pr("8", "next", "o/r", "feat"), pr("9", "base-work", "o/r", "main"), pr("10", "base-work", "fork/r", "main")}, ",") + "]",
		"/repos/o/r/pulls/8/files":         `[{"filename":"b.go"},{"filename":"c.go"}]`,
		"/repos/o/r/pulls/9/files":         `[]`,
		"/repos/o/r/pulls/10/files":        `[]`,
	}
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++
		body, ok := replies[r.URL.Path]
		if q := r.URL.Query(); strings.HasSuffix(r.URL.Path, "/runs") && q.Get("status")+q.Get("head_sha") != "action_requireds7" {
			ok = false
		}
		if r.URL.Path == "/repos/o/r/actions/jobs/62" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c, err := NewClient(ClientConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.ViewPR(context.Background(), "o", "r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != "merged" || len(v.Labels) != 1 || len(v.Milestones) != 1 || len(v.Neighbours) != 3 {
		t.Fatalf("view: %+v", v)
	}
	if len(v.Commits) != snapshotCommits || v.Commits[9].SHA != "s7" || v.Commits[9].CommittedAt.Year() != 2026 || !strings.HasSuffix(v.Commits[9].Message, "Writers may publish.") {
		t.Errorf("the latest commits: %+v", v.Commits)
	}
	replies["/repos/o/r/pulls/7"] = strings.Replace(merged, `"sha":"s7"`, `"sha":"s77"`, 1)
	for i, other := range []string{`[{"sha":"s7"}]`, "", `[{"sha":"s77"}]`, ""} { // not up to the head, not to be read, right, and known by now
		replies["/repos/o/r/pulls/7/commits"] = other
		if other == "" {
			delete(replies, "/repos/o/r/pulls/7/commits")
		}
		if v, err := c.ViewPR(t.Context(), "o", "r", 7); err != nil || len(v.Commits) != i/2 {
			t.Errorf("commits %q: %v %+v", other, err, v)
		}
	}
	if asked["/repos/o/r/pulls"] > 2 || asked["/repos/o/r/pulls/7/files"] != 2 {
		t.Errorf("read the open pull requests %d times and the files of this one %d times", asked["/repos/o/r/pulls"], asked["/repos/o/r/pulls/7/files"])
	}
	if s, err := c.Status(t.Context(), "o", "r", 7); err != nil || !s.Pull || asked["/repos/o/r/issues/7"] != 0 {
		t.Errorf("asked whether a known pull request is one: %v %+v", err, s)
	}
	if len(v.Checks) != 5 || v.Checks[4].Conclusion != "action_required" || !strings.HasSuffix(v.Checks[4].HTMLURL, "/runs/5") {
		t.Errorf("a run that waits to be allowed is not shown: %+v", v.Checks)
	}
	if q := v.Checks[0]; !slices.Equal(q.RunsOn, []string{"old-machine"}) || q.QueuedSince.Year() != 2026 || v.Checks[1].RunsOn != nil || v.Checks[2].RunsOn != nil || v.Checks[3].RunsOn != nil {
		t.Errorf("what a queued job waits for: %+v", v.Checks)
	}
	next, below, fork := v.Neighbours[0], v.Neighbours[1], v.Neighbours[2]
	if !next.OnTopOfThis || next.BelowThis || len(next.SharedFiles) != 1 || next.SharedFiles[0] != "b.go" {
		t.Errorf("stacked pull request: %+v", next)
	}
	if !below.BelowThis || below.OnTopOfThis {
		t.Errorf("pull request below: %+v", below)
	}
	if fork.BelowThis || fork.OnTopOfThis {
		t.Errorf("a fork's branch with the same name is not a stack: %+v", fork)
	}
	if !v.Locked || !slices.Equal(v.Assignees, []string{"ann"}) || !slices.Equal(v.RequestedReviewers, []string{"bob", "o/team"}) {
		t.Errorf("setup: %+v", v.Setup)
	}
	// The files of the others are read again only when their code or their target changed.
	replies["/repos/o/r/pulls"] = strings.Replace(replies["/repos/o/r/pulls"], `"sha":"s8"`, `"sha":"new"`, 1)
	replies["/repos/o/r/pulls"] = strings.Replace(replies["/repos/o/r/pulls"], `"base":{"ref":"main"`, `"base":{"ref":"next"`, 1)
	replies["/repos/o/r/pulls/8/files"] = `[]`
	c.known.Delete("open in o/r") // a minute later
	if v, err := c.ViewPR(t.Context(), "o", "r", 7); err != nil || len(v.Neighbours[0].SharedFiles) != 0 {
		t.Errorf("new code: %v %+v", err, v)
	}
	if got := []int{asked["/repos/o/r/pulls/8/files"], asked["/repos/o/r/pulls/9/files"], asked["/repos/o/r/pulls/10/files"]}; !slices.Equal(got, []int{2, 2, 1}) {
		t.Errorf("read the files of the others %v times", got)
	}
	replies["/repos/o/r/pulls"] = strings.Replace(replies["/repos/o/r/pulls"], `"base":{"ref":"main"`, `"base":{"sha":"moved","ref":"main"`, 1)
	replies["/repos/o/r/pulls/10/files"] = `[{"filename":"a.go"}]`
	c.known.Delete("open in o/r")
	if v, err := c.ViewPR(t.Context(), "o", "r", 7); err != nil || !slices.Equal(v.Neighbours[2].SharedFiles, []string{"a.go"}) {
		t.Errorf("only the base commit moved: %v %+v", err, v)
	}
}

func TestViewIssueStatesWhatClosesIt(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/installation") {
			_, _ = io.WriteString(w, `{"id":1}`)
			return
		}
		switch r.URL.Path {
		case "/app/installations/1/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		case "/graphql":
			_, _ = io.WriteString(w, `{"data":{"repository":{"issue":{"closedBy":{"nodes":[{"number":7,"title":"T","state":"OPEN","author":{"login":"ann"}},{"number":8,"title":"U","state":"CLOSED","author":null}]}}}}}`)
		case "/repos/o/r/issues/2":
			_, _ = io.WriteString(w, `{"number":2,"title":"I","state":"open"}`)
		default:
			_, _ = io.WriteString(w, `[]`)
		}
	}))
	defer srv.Close()
	key := generateTestRSAKeyPEM(t)
	for _, in := range []string{"o/r", "o/other"} { // where Looper only watches, GraphQL is not open to it
		c, err := NewClient(ClientConfig{App: &App{ID: 1, Slug: "bot", PEM: key}, BaseURL: srv.URL, ActIn: []string{in}})
		if err != nil {
			t.Fatal(err)
		}
		v, err := c.ViewIssue(context.Background(), "o", "r", 2)
		if err != nil {
			t.Fatal(err)
		}
		if in == "o/other" {
			if len(v.ClosedBy) != 0 {
				t.Fatal(v.ClosedBy)
			}
		} else if len(v.ClosedBy) != 2 || v.ClosedBy[0].Number != 7 || v.ClosedBy[0].State != "OPEN" || v.ClosedBy[0].Author.Login != "ann" || v.ClosedBy[1].State != "CLOSED" {
			t.Fatal(v.ClosedBy)
		}
	}
}

func TestWhyFailed(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/check-runs/5/annotations":
			_, _ = io.WriteString(w, `[{"path":".github","start_line":1,"annotation_level":"warning","message":"near its budget"},{"path":".github","start_line":15,"annotation_level":"failure","message":"timed out"}]`)
		case "/repos/o/r/check-runs/7/annotations", "/repos/o/r/check-runs/8/annotations", "/repos/o/r/check-runs/9/annotations", "/repos/o/r/check-runs/10/annotations", "/repos/o/r/check-runs/11/annotations":
			_, _ = io.WriteString(w, `[{"path":".github","start_line":9,"annotation_level":"failure","message":"Process completed with exit code 1."}]`)
		case "/repos/o/r/actions/jobs/7/logs":
			http.Redirect(w, r, srv.URL+"/log", http.StatusFound)
		case "/repos/o/r/actions/jobs/9/logs", "/repos/o/r/actions/jobs/10/logs", "/repos/o/r/actions/jobs/11/logs":
			http.Redirect(w, r, srv.URL+"/log/"+strings.Split(r.URL.Path, "/")[6], http.StatusFound)
		case "/log/9": // begins, then sends nothing more
			_, _ = io.WriteString(w, "noise\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/log/11": // too long to read to its end
			_, _ = io.WriteString(w, "optional task failed\n##[error]Process completed with exit code 2.\n"+strings.Repeat("x", maxLog)+"\n##[error]Process completed with exit code 1.\n")
		case "/log/10": // ends before the error
			_, _ = io.WriteString(w, "noise\n")
		case "/log":
			_, _ = io.WriteString(w, strings.Repeat("2026-01-01T00:00:00.1Z noise\r\n", 1000)+"2026-01-01T00:00:01.1Z \x1b[31mError: too big\x1b[0m\r\n2026-01-01T00:00:01.2Z ##[error]Process completed with exit code 1.\r\n2026-01-01T00:00:02.1Z Cleaning up")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := NewClient(ClientConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.WhyFailed(context.Background(), "o/r", 5); err != nil || got != ".github:15 timed out" {
		t.Fatal(got, err)
	}
	if got, err := c.WhyFailed(context.Background(), "o/r", 7); err != nil || !strings.HasPrefix(got, ".github:9 Process completed") || !strings.HasSuffix(got, "noise\nError: too big") || len(got) > whyFailed+200 {
		t.Fatal(got, err)
	}
	// Without a log that says more, what there is, and without waiting for long.
	c.logWait = 100 * time.Millisecond
	for _, check := range []int64{8, 9, 10, 11} {
		if got, err := c.WhyFailed(context.Background(), "o/r", check); err != nil || got != ".github:9 Process completed with exit code 1." {
			t.Fatal(check, got, err)
		}
	}
	if _, err := c.WhyFailed(context.Background(), "o/r", 6); !Final(err) {
		t.Fatal(err)
	}
}

// Once GitHub says that it is asked too much, no more jobs are looked up.
func TestQueuedJobsWaitWhenGitHubAsks(t *testing.T) {
	t.Parallel()
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path := strings.TrimPrefix(r.URL.Path, "/repos/o/r/"); {
		case path == "pulls/7":
			_, _ = io.WriteString(w, `{"number":7,"head":{"sha":"s7"}}`)
		case path == "commits/s7/check-runs":
			_, _ = io.WriteString(w, `{"check_runs":[`+strings.Repeat(`{"id":61,"status":"queued","app":{"slug":"github-actions"}},`, 7)+`{"id":61,"status":"queued","app":{"slug":"github-actions"}}]}`)
		case path == "actions/jobs/61":
			if asked++; asked > 1 {
				w.Header().Set("Retry-After", "30")
				w.WriteHeader(http.StatusTooManyRequests)
			}
			_, _ = io.WriteString(w, `{}`)
		default:
			_, _ = io.WriteString(w, `[]`)
		}
	}))
	defer srv.Close()
	c, err := NewClient(ClientConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ViewPR(t.Context(), "o", "r", 7); err == nil || Final(err) || asked != 2 {
		t.Fatalf("asked %d times: %v", asked, err)
	}
}
