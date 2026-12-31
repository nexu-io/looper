package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

func TestBranchFlags(t *testing.T) {
	for _, list := range []string{"o/r,o/R", "o/r:next,O/r", "o/r:"} {
		if err := runServe([]string{"--repos", list, "--work-dir", t.TempDir(), "--app-creds", "missing"}); err == nil || !strings.Contains(err.Error(), "--repos") {
			t.Errorf("%s: %v", list, err)
		}
	}
}

func TestBranchEvents(t *testing.T) {
	const pull = `"pull_request":{"number":7,"base":{"ref":"BASE"}}`
	const check = `{"status":"completed","conclusion":"failure","head_branch":"next","pull_requests":[{"number":7,"base":{"ref":"BASE"}}]}`
	for _, tc := range []struct {
		event, body string
		number      int // -1 for events that never belong
	}{
		{"pull_request", `"action":"opened",` + pull, 7},
		{"pull_request_review", `"review":{"id":1},"action":"submitted",` + pull, 7},
		{"pull_request_review_comment", `"comment":{"id":2},` + pull, 7},
		{"issue_comment", `"comment":{"id":3},"issue":{"number":7,"pull_request":{}}`, 7},
		{"check_run", `"check_run":` + check, 7},
		{"check_suite", `"check_suite":` + check, 7},
		{"check_run", `"check_run":{"check_suite":{"head_branch":"BASE"},"status":"completed","conclusion":"failure"}`, 0},
		{"check_suite", `"check_suite":{"head_branch":"BASE","pull_requests":[]}`, 0},
		{"push", `"ref":"refs/heads/BASE"`, 0},
		{"issues", `"action":"opened","issue":{"number":9}`, 9}, // issues belong to no branch
		{"issue_comment", `"comment":{"id":4},"issue":{"number":9}`, 9},
		{"label", `"label":{"name":"bug"}`, -1},
		{"pull_request", `"pull_request":{"number":7}`, -1},
		{"create", `"ref":"next","ref_type":"branch"`, -1},
		{"check_run", `"check_run":{"status":"completed","head_branch":"next","pull_requests":[{"number":7}]}`, -1},
		{"push", `"ref":"refs/tags/next"`, -1},
	} {
		for _, base := range []string{"main", "next"} {
			t.Run(tc.event+"/"+base, func(t *testing.T) {
				c, wake := newTestChannel(t)
				c.repos[slug] = "next"
				lookups, logs, pushes := 0, 0, 0
				c.base = func(repo string, n int) (string, error) {
					if repo != slug || n != 7 {
						t.Fatal(repo, n)
					}
					lookups++
					return base, nil
				}
				c.issue = func(_ string, _ int, each func(string, json.RawMessage) error) error {
					return each("issue", json.RawMessage(`{"number":9,"state":"open"}`))
				}
				c.why = func(string, int64) (string, error) { logs++; return "log", nil }
				c.pushed = func(string, string, string, string) error { pushes++; return nil }
				raw := fmt.Appendf(nil, `{"repository":{"full_name":%q,"default_branch":"main"},%s}`, slug, strings.ReplaceAll(tc.body, "BASE", base))
				ok, err := c.Receive(tc.event, "id", raw, time.Now())
				want := tc.number == 9 || tc.number >= 0 && base == "next"
				if err != nil || ok != want {
					t.Errorf("accepted=%v want=%v err=%v", ok, want, err)
				}
				if (lookups == 1) != (tc.event == "issue_comment" && tc.number == 7) || lookups > 1 {
					t.Errorf("%d base reads", lookups)
				}
				if !want {
					if _, err := os.Stat(c.ledger.RepoDir(slug)); !os.IsNotExist(err) || len(*wake)+logs+pushes != 0 {
						t.Fatalf("dropped event left files or called hooks: %v %v logs=%d pushes=%d", err, *wake, logs, pushes)
					}
					return
				}
				facts := 1
				if tc.event == "issue_comment" && tc.number == 9 { // and that it was opened
					facts = 2
				}
				m := ledger.Matter{Repo: slug, Number: tc.number}
				if !slices.Equal(slices.Compact(*wake), []string{m.String()}) || len(factsOf(t, c, tc.number)) != facts || (logs == 1) != (tc.event == "check_run") || (pushes == 1) != (tc.event == "push") {
					t.Fatal(*wake, logs, pushes)
				}
			})
		}
	}
}

func TestBranchSharedCheck(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	logs := 0
	c.why = func(string, int64) (string, error) { logs++; return "log", nil }
	raw := fmt.Appendf(nil, `{"repository":{"full_name":%q},"check_run":{"status":"completed","conclusion":"failure","pull_requests":[{"number":6,"base":{"ref":"main"}},{"number":7,"base":{"ref":"next"}}]}}`, slug)
	ok, err := c.Receive("check_run", "mixed", raw, time.Now())
	if !ok || err != nil || logs != 1 || !slices.Equal(*wake, []string{slug + "#7"}) || len(factsOf(t, c, 6))+len(factsOf(t, c, 0)) != 0 || len(factsOf(t, c, 7)) != 1 {
		t.Fatal(ok, err, logs, *wake)
	}
}

// An issue from before Looper came is not judged by its last word alone.
func TestBranchIssueHasAPast(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	reads, broken := 0, true
	c.issue = func(_ string, n int, each func(string, json.RawMessage) error) error {
		if reads++; broken {
			return errors.New("GitHub went away")
		}
		return errors.Join(
			each("comment", fmt.Appendf(nil, `{"id":1,"issue_url":"x/%d","body":"not now","created_at":"2026-01-02T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`, n)),
			each("comment", fmt.Appendf(nil, `{"id":2,"issue_url":"x/%d","body":"any news?","created_at":"2026-01-05T00:00:00Z","updated_at":"2026-01-05T00:00:00Z"}`, n)),
			each("issue", fmt.Appendf(nil, `{"number":%d,"title":"T","state":"open","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-05T00:00:00Z"}`, n)))
	}
	raw := fmt.Appendf(nil, `{"action":"created","repository":{"full_name":%q},"issue":{"number":9},"comment":{"id":2,"body":"any news?","created_at":"2026-01-05T00:00:00Z"}}`, slug)
	if ok, err := c.Receive("issue_comment", "a", raw, time.Now()); ok || err == nil || len(factsOf(t, c, 9)) != 1 {
		t.Fatal(ok, err, *wake)
	}
	broken = false
	for range 2 {
		if ok, err := c.Receive("issue_comment", "a", raw, time.Now()); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	quiet := map[string]bool{}
	for _, f := range factsOf(t, c, 9) {
		quiet[f.ID] = f.Quiet
	}
	if want := map[string]bool{"opened": true, "comment-1": true, "comment-2": false}; !maps.Equal(quiet, want) || len(*wake) == 0 || reads != 2 {
		t.Fatal(quiet, *wake, reads)
	}
}

// Keeping a long discussion can break off, which "opened" shows by coming last. Whatever is heard next
// reads the rest before that, and leaves everything since the last catch-up, or just before it, as news.
func TestBranchIssueBrokeOff(t *testing.T) {
	for _, way := range []string{"comment", "label", "opened", "catch-up"} {
		t.Run(way, func(t *testing.T) {
			c, wake := newTestChannel(t)
			c.repos[slug] = "next"
			m, now := ledger.Matter{Repo: slug, Number: 9}, time.Now().UTC().Add(time.Minute)
			comment := func(id int, at time.Time) string {
				return fmt.Sprintf(`{"id":%d,"html_url":"https://x/%s/issues/9#c","issue_url":"issues/9","created_at":%q,"updated_at":%[3]q}`, id, slug, at.Format(time.RFC3339))
			}
			const opened = `{"number":9,"state":"open","created_at":"2026-01-01T00:00:00Z"}`
			old := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
			c.issue = func(_ string, _ int, each func(string, json.RawMessage) error) error {
				for _, raw := range []string{comment(1, old), comment(2, now.Add(-2*time.Minute)), comment(3, now)} {
					if err := each("comment", json.RawMessage(raw)); err != nil {
						return err
					}
				}
				return each("issue", json.RawMessage(opened))
			}
			src := &fakeChanges{}
			if err := c.CatchUp(t.Context(), src, slug, time.Now()); err != nil {
				t.Fatal(err)
			}
			write, writes := c.ledger.Write, 0
			c.ledger.Write = func(path string, raw []byte) error {
				if writes++; writes == 3 {
					return errors.New("the plug was pulled")
				}
				return write(path, raw)
			}
			hear := func(way string) (err error) {
				switch way {
				case "catch-up":
					src.items = [][2]string{{"comment", comment(3, now)}}
					return c.CatchUp(t.Context(), src, slug, time.Now())
				case "label":
					_, err = c.Receive("issues", "label", fmt.Appendf(nil, `{"action":"labeled","label":{"name":"bug"},"repository":{"full_name":%q},"issue":{"number":9}}`, slug), now.Add(time.Hour))
				case "opened":
					_, err = c.Receive("issues", "o", fmt.Appendf(nil, `{"action":"opened","repository":{"full_name":%q},"issue":%s}`, slug, opened), now)
				case "comment":
					_, err = c.Receive("issue_comment", "a", fmt.Appendf(nil, `{"action":"created","repository":{"full_name":%q},"issue":{"number":9},"comment":%s}`, slug, comment(3, now)), time.Now())
				}
				return err
			}
			complete := func() bool {
				has, err := c.ledger.Has(m, "opened")
				if err != nil {
					t.Fatal(err)
				}
				return has
			}
			if err := hear("catch-up"); err == nil || complete() {
				t.Fatal("it did not break off", err)
			}
			c.wake = func(ledger.Matter) error {
				if complete() {
					*wake = append(*wake, "")
				}
				return nil
			}
			if err := hear(way); err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, f := range factsOf(t, c, 9) {
				ids = append(ids, fmt.Sprint(f.ID, f.Quiet))
			}
			want := []string{"comment-1true", "comment-2false", "comment-3false", "openedtrue"}
			if way == "label" {
				want = slices.Insert(want, 2, "labelfalse")
			}
			if !slices.Equal(ids, want) || len(*wake) != 1 {
				t.Fatal(ids, *wake)
			}
		})
	}
}

// An edit can be the first thing heard of an issue. It says no more than that it was opened does.
func TestBranchIssueEditedFirst(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	const old = `"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"`
	reads := 0
	c.issue = func(_ string, _ int, each func(string, json.RawMessage) error) error {
		reads++
		return errors.Join(each("comment", json.RawMessage(`{"id":1,"issue_url":"issues/9","body":"not now",`+old+`}`)), each("issue", json.RawMessage(`{"number":9,"title":"T","body":"new","state":"open",`+old+`}`)))
	}
	hear := func(event, id, body string) {
		t.Helper()
		raw := fmt.Appendf(nil, `{"repository":{"full_name":%q},%s}`, slug, body)
		if ok, err := c.Receive(event, id, raw, time.Now()); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	ids := func() (out []string) {
		for _, f := range factsOf(t, c, 9) {
			out = append(out, fmt.Sprint(f.ID, f.Quiet))
		}
		return out
	}
	hear("issues", "e", `"action":"edited","issue":{"number":9,"title":"T","body":"new"}`)
	if want := []string{"efalse", "comment-1true", "openedtrue"}; !slices.Equal(ids(), want) || len(*wake) == 0 {
		t.Fatal(ids(), *wake)
	}
	// What was kept as old is news when it is delivered after all, once.
	*wake = nil
	for range 2 {
		hear("issue_comment", "c", `"action":"created","issue":{"number":9},"comment":{"id":1,"body":"not now",`+old+`}`)
	}
	if want := []string{"efalse", "comment-1true", "openedtrue", "comment-1-heardfalse"}; !slices.Equal(ids(), want) || len(*wake) != 1 || reads != 1 {
		t.Fatal(ids(), *wake, reads)
	}
}

// GitHub refuses the second page of the comments, where somebody says no. Neither way in may go on without it.
func TestBranchIssuePastIsWhole(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	now := time.Now().UTC().Format(time.RFC3339)
	comment := func(id int, at string) string {
		return fmt.Sprintf(`{"id":%d,"html_url":"https://x/%s/issues/9#c","issue_url":"issues/9","created_at":%q,"updated_at":%[3]q}`, id, slug, at)
	}
	var refuses atomic.Bool
	refuses.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path := strings.TrimPrefix(r.URL.Path, "/repos/"+slug+"/"); {
		case path == "issues/9":
			fmt.Fprint(w, `{"number":9,"state":"open","created_at":"2026-01-01T00:00:00Z"}`)
		case path == "issues/9/comments" && r.URL.Query().Get("page") == "1":
			w.Header().Set("Link", `<https://x/?page=2>; rel="next"`)
			fmt.Fprintf(w, "[%s]", comment(1, "2026-01-02T00:00:00Z"))
		case path == "issues/9/comments" && refuses.Load():
			w.WriteHeader(403)
		case path == "issues/9/comments":
			fmt.Fprintf(w, "[%s,%s]", comment(2, "2026-01-03T00:00:00Z"), comment(3, now))
		case path == "issues/comments":
			fmt.Fprintf(w, "[%s]", comment(3, now))
		default:
			fmt.Fprint(w, "[]")
		}
	}))
	defer srv.Close()
	client, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: srv.URL, Bases: c.repos})
	if err != nil {
		t.Fatal(err)
	}
	c.issue = issuesOf(t.Context(), client)
	if err := c.CatchUp(t.Context(), client, slug, time.Now()); err != nil { // the first time, without issues
		t.Fatal(err)
	}
	raw := fmt.Appendf(nil, `{"action":"created","repository":{"full_name":%q},"issue":{"number":9},"comment":%s}`, slug, comment(3, now))
	if ok, err := c.Receive("issue_comment", "a", raw, time.Now()); ok || !errors.Is(err, errBadEvent) {
		t.Fatal(ok, err)
	}
	if err := c.CatchUp(t.Context(), client, slug, time.Now()); err == nil {
		t.Fatal("caught up without the second page")
	}
	if has, err := c.ledger.Has(ledger.Matter{Repo: slug, Number: 9}, "opened"); has || err != nil {
		t.Fatal("it looks complete", err)
	}
	refuses.Store(false)
	if ok, err := c.Receive("issue_comment", "a", raw, time.Now()); !ok || err != nil || len(*wake) == 0 || len(factsOf(t, c, 9)) != 4 {
		t.Fatal(ok, err, *wake, factsOf(t, c, 9))
	}
}

type commentDelivery struct{ fakeDeliveries }

func (*commentDelivery) DeliveryPayload(context.Context, int64) (json.RawMessage, error) {
	return fmt.Appendf(nil, `{"repository":{"full_name":%q},"issue":{"number":7,"pull_request":{}},"comment":{"id":5}}`, slug), nil
}

func TestBranchCommentRetries(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/"+slug+"/pulls/7" {
			t.Error(r.URL.Path)
		}
		switch reads.Add(1) {
		case 1:
			w.WriteHeader(502)
		case 2:
			w.WriteHeader(500)
		case 3:
			fmt.Fprint(w, `{"base":{"ref":"next"}}`)
		default:
			fmt.Fprint(w, `{"base":{"ref":"main"}}`)
		}
	}))
	defer srv.Close()
	client, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	c.base = func(repo string, n int) (string, error) { return client.PullBase(t.Context(), repo, n) }
	now := time.Now()
	src := &commentDelivery{}
	src.all = []ghclient.Delivery{{RepoID: 1, ID: 10, Event: "issue_comment", GUID: "c", DeliveredAt: now}}
	p, err := newDeliveryPuller(src, c, map[int64]bool{1: true}, filepath.Join(t.TempDir(), "cursor"), now)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if n, err := p.Poll(t.Context(), now); err == nil || n != 0 || len(*wake) != 0 || len(factsOf(t, c, 7)) != 0 || reads.Load() != int32(i+1) {
			t.Fatal(n, err, *wake, reads.Load())
		}
	}
	if n, err := p.Poll(t.Context(), now); err != nil || n != 1 || len(*wake) != 1 {
		t.Fatal(n, err, *wake)
	}
	body, _ := src.DeliveryPayload(t.Context(), 10)
	if ok, err := c.Receive("issue_comment", "another", body, now); ok || err != nil || reads.Load() != 4 || len(*wake) != 1 {
		t.Fatal("known PR changed base", ok, err, reads.Load())
	}
}

func TestBranchCatchUp(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "release/Next"
	const old = `"2023-01-01T00:00:00Z"`
	now := time.Now().UTC()
	var round atomic.Int32
	var hearing atomic.Bool
	var body atomic.Value
	body.Store("does this")
	issue := func(n int, at string) string {
		return fmt.Sprintf(`{"number":%d,"html_url":"https://x/%s/issues/%[1]d","state":"open","created_at":%[3]s,"updated_at":%[3]s}`, n, slug, at)
	}
	comment := func(n int, at string) string {
		return fmt.Sprintf(`{"id":%d,"html_url":"https://x/%s/issues/%[1]d#c","issue_url":"issues/%[1]d","created_at":%[3]s,"updated_at":%[3]s}`, n, slug, at)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+slug+"/")
		q := r.URL.Query()
		switch path {
		case "pulls":
			if q.Get("state") != "all" || q.Get("base") != "release/Next" {
				t.Error(r.URL)
			}
			switch q.Get("page") {
			case "1":
				w.Header().Set("Link", `<https://x/?page=2>; rel="next"`)
				fmt.Fprintf(w, `[{"number":7,"state":"closed","base":{"ref":"release/Next"},"created_at":%s,"closed_at":%s,"merged_at":%s,"updated_at":%q}]`, old, old, old, now.Format(time.RFC3339))
			case "2":
				w.Header().Set("Link", `<https://x/?page=3>; rel="next"`)
				if round.Load() == 0 {
					fmt.Fprint(w, "[]")
					return
				}
				if hearing.Load() {
					t.Error("one pull request is no reason to list all")
				}
				fmt.Fprintf(w, `[{"number":9,"body":%q,"state":"open","base":{"ref":"release/Next"},"created_at":%s,"updated_at":%q},{"number":10,"base":{"ref":"release/Next"},"updated_at":%s}]`, body.Load(), old, now.Format(time.RFC3339), old)
			case "3":
				if round.Load() > 0 {
					t.Error("read on after the first old one")
				}
				fmt.Fprint(w, "[]")
			}
		case "issues", "issues/comments":
			if round.Load() == 0 || hearing.Load() || q.Get("since") == "" {
				t.Error("only news of issues is read", r.URL)
			}
			// 20 is older than Looper, 22 was missed, and the pull request goes into another branch.
			new := now.Add(time.Minute).Format(time.RFC3339)
			if path == "issues" {
				fmt.Fprintf(w, `[%s,%s,{"number":21,"html_url":"https://x/%s/pull/21","pull_request":{},"updated_at":%q}]`, issue(20, old), issue(22, `"`+new+`"`), slug, new)
			} else {
				fmt.Fprintf(w, `[%s,{"id":14,"html_url":"https://x/%s/pull/21#c","issue_url":"issues/21","created_at":%q}]`, comment(22, `"`+new+`"`), slug, new)
			}
		case "issues/20":
			fmt.Fprint(w, issue(20, old))
		case "issues/22":
			fmt.Fprint(w, issue(22, `"`+now.Add(time.Minute).Format(time.RFC3339)+`"`))
		case "issues/20/comments":
			fmt.Fprintf(w, "[%s]", comment(20, old))
		case "issues/22/comments":
			fmt.Fprintf(w, "[%s]", comment(22, `"`+now.Add(time.Minute).Format(time.RFC3339)+`"`))
		case "pulls/9":
			fmt.Fprintf(w, `{"number":9,"body":%q,"state":"open","base":{"ref":"release/Next"},"created_at":%s,"updated_at":%q}`, body.Load(), old, now.Format(time.RFC3339))
		case "issues/7/comments", "issues/9/comments":
			fmt.Fprintf(w, `[{"id":11,"issue_url":%q,"body":"comment","created_at":%s}]`, strings.TrimSuffix(path, "/comments"), old)
		case "pulls/7/comments", "pulls/9/comments":
			fmt.Fprintf(w, `[{"id":12,"pull_request_url":%q,"body":"line","created_at":%s}]`, strings.TrimSuffix(path, "/comments"), old)
		case "pulls/9/reviews":
			fmt.Fprintf(w, `[{"id":13,"body":"review","submitted_at":%s}]`, old)
		default:
			t.Error("unexpected list", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	client, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: srv.URL, Bases: c.repos})
	if err != nil {
		t.Fatal(err)
	}
	c.issue = func(repo string, n int, each func(string, json.RawMessage) error) error {
		return client.Issue(t.Context(), repo, n, each)
	}
	catchUp := func() {
		t.Helper()
		if err := c.CatchUp(t.Context(), client, slug, now); err != nil {
			t.Fatal(err)
		}
		round.Add(1)
	}
	catchUp()
	if len(*wake) != 0 {
		t.Fatal(*wake)
	}
	catchUp()
	if !slices.Contains(*wake, slug+"#22") || len(factsOf(t, c, 21)) != 0 {
		t.Fatal(*wake)
	}
	*wake = nil
	catchUp()
	hearing.Store(true)
	if err := c.Hear(t.Context(), client, ledger.Matter{Repo: slug, Number: 9}, now); err != nil {
		t.Fatal(err)
	}
	if len(*wake) != 0 || len(factsOf(t, c, 10)) != 0 {
		t.Fatal(*wake)
	}
	// A description that changes just before the merge counts, like a comment.
	body.Store("do not merge")
	if err := c.Hear(t.Context(), client, ledger.Matter{Repo: slug, Number: 9}, now.Add(-time.Hour)); err != nil || len(*wake) != 1 {
		t.Fatal(err, *wake)
	}
	for _, f := range factsOf(t, c, 20) {
		if !f.Quiet {
			t.Fatal("old words are no news", f)
		}
	}
	for n, want := range map[int][]string{7: {"opened", "merged", "comment", "line-comment"}, 9: {"opened", "review-submitted", "comment", "line-comment", "edited"}, 20: {"comment", "opened"}, 22: {"comment", "opened"}} {
		var kinds []string
		for _, f := range factsOf(t, c, n) {
			kinds = append(kinds, f.Kind)
		}
		if !slices.Equal(kinds, want) {
			t.Fatal(n, kinds)
		}
	}
}

// Somebody objects in a review while GitHub still lists the comments.
func TestHearReadsReviewsLast(t *testing.T) {
	for _, base := range []string{"", "next"} {
		for _, slow := range []string{"issues/9/comments", "pulls/9/comments"} {
			t.Run(base+" "+slow, func(t *testing.T) {
				c, wake := newTestChannel(t)
				c.repos[slug] = base
				now := time.Now().UTC().Format(time.RFC3339)
				var waits atomic.Bool
				var reads atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					reads.Add(1)
					switch path := strings.TrimPrefix(r.URL.Path, "/repos/"+slug+"/"); {
					case path == "pulls/9":
						fmt.Fprintf(w, `{"number":9,"title":"T","state":"open","base":{"ref":"next"},"pull_request":{},"created_at":%q,"updated_at":%[1]q}`, now)
					case path == "pulls/9/reviews" && waits.Load():
						fmt.Fprintf(w, `[{"id":13,"state":"COMMENTED","body":"wait","submitted_at":%q,"user":{"login":"ann"}}]`, now)
					case path == slow && r.URL.Query().Get("page") == "1":
						w.Header().Set("Link", `<https://x/?page=2>; rel="next"`)
						fmt.Fprint(w, "[]")
					case path == slow:
						waits.Store(true)
						fmt.Fprint(w, "[]")
					default:
						fmt.Fprint(w, "[]")
					}
				}))
				defer srv.Close()
				client, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: srv.URL, Bases: c.repos})
				if err != nil {
					t.Fatal(err)
				}
				if err := c.Hear(t.Context(), client, ledger.Matter{Repo: slug, Number: 9}, time.Now().Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
				if got := factsOf(t, c, 9); len(*wake) == 0 || !slices.ContainsFunc(got, func(f ledger.Fact) bool { return strings.HasSuffix(f.Text, "wait") }) || reads.Load() != 5 {
					t.Fatal(got, reads.Load())
				}
			})
		}
	}
}

// history is a repository with an old pull request into each branch, listed as GitHub does.
type history struct {
	c     *channel
	since []time.Time
}

func (h *history) Changed(_ context.Context, slug string, since time.Time, each func(string, json.RawMessage) error) error {
	h.since = append(h.since, since)
	at := time.Now().AddDate(0, 0, -30).UTC().Truncate(time.Second)
	if at.Before(since) {
		return nil
	}
	for i, base := range []string{"main", "next", "release/a+b"} {
		if only := h.c.repos[slug]; only != "" && only != base && !strings.HasPrefix(only, "sk-") {
			continue
		}
		for what, raw := range map[string]string{
			"issue":   `{"number":%d,"title":"Old","state":"open","created_at":%q,"updated_at":%[2]q,"pull_request":{}}`,
			"comment": `{"id":5,"issue_url":"https://x/issues/%d","body":"wait","created_at":%q,"updated_at":%[2]q}`,
		} {
			if err := each(what, fmt.Appendf(nil, raw, i+1, at.Format(time.RFC3339))); err != nil {
				return err
			}
		}
	}
	return nil
}

func (*history) Said(context.Context, string, int, func(string, json.RawMessage) error) error {
	return nil
}

func (*history) Reviews(context.Context, string, int, func(json.RawMessage) error) error { return nil }

func TestAnotherBranchHasAHistoryToo(t *testing.T) {
	const key = "abcdefghijklmnopqrstuvwxyz" // the ledger keeps no name like this
	for _, way := range [][]string{{"main", "next"}, {"main", "release/a+b"}, {"main", ""}, {"", "main"}, {"main", "next", "main"}, {"sk-" + key + "a", "sk-" + key + "b"}} {
		t.Run(strings.Join(way, " then "), func(t *testing.T) {
			c, wake := newTestChannel(t)
			src := &history{c: c}
			facts := func(c *channel) (out []string) {
				for n := 1; n < 4; n++ {
					for _, f := range factsOf(t, c, n) {
						out = append(out, fmt.Sprint(n, f.Kind, f.ID, f.Quiet))
					}
				}
				slices.Sort(out)
				return out
			}
			want := map[string]bool{}
			for _, base := range way {
				c.repos[slug] = base
				for range 2 {
					if err := c.CatchUp(t.Context(), src, slug, time.Now()); err != nil {
						t.Fatal(err)
					}
				}
				if last := src.since[len(src.since)-2:]; !last[0].IsZero() || last[1].IsZero() {
					t.Fatal("the whole history is read once for each: ", last)
				}
				fresh, _ := newTestChannel(t)
				fresh.repos[slug] = base
				if err := fresh.CatchUp(t.Context(), &history{c: fresh}, slug, time.Now()); err != nil {
					t.Fatal(err)
				}
				for _, f := range facts(fresh) {
					want[f] = true
				}
				for _, f := range factsOf(t, c, 0) {
					if strings.Contains(f.Text, key) {
						t.Fatal(f.Text)
					}
				}
			}
			if got := facts(c); len(want) == 0 || !slices.Equal(got, slices.Sorted(maps.Keys(want))) || len(*wake) != 0 {
				t.Fatal(got, want, *wake)
			}
		})
	}
}

// broken fails after it has listed everything.
type broken struct{ *fakeChanges }

func (b broken) Changed(ctx context.Context, slug string, since time.Time, each func(string, json.RawMessage) error) error {
	return errors.Join(b.fakeChanges.Changed(ctx, slug, since, each), errors.New("GitHub went away"))
}

// The same branch, whose name the ledger hides, four times: the history, nothing new, a failure, and
// what was missed.
func TestAHiddenBranchHearsWhatWasMissed(t *testing.T) {
	for _, before := range []bool{true, false} { // the failure comes before or after the comment was read
		c, woken := newTestChannel(t)
		c.repos[slug] = "sk-abcdefghijklmnopqrstuvwxyz"
		src := &fakeChanges{items: [][2]string{{"issue", `{"number":3,"title":"Old","state":"open","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`}}}
		missed := [2]string{"comment", `{"id":5,"body":"missed","issue_url":"https://x/issues/3","created_at":"2026-01-02T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`}
		catchUp := func(from changeSource, fails bool) {
			t.Helper()
			if err := c.CatchUp(t.Context(), from, slug, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)); (err != nil) != fails {
				t.Fatal(err)
			}
		}
		catchUp(src, false)
		catchUp(src, false)
		if len(*woken) != 0 {
			t.Fatal(*woken)
		}
		if !before {
			src.items = append(src.items, missed)
		}
		catchUp(broken{src}, true)
		if before {
			src.items = append(src.items, missed)
		}
		catchUp(src, false)
		whole := 0
		for _, since := range src.since {
			if since.IsZero() {
				whole++
			}
		}
		if facts := factsOf(t, c, 3); whole != 1 || len(src.since) != 4 || len(facts) != 2 || facts[1].Quiet || !slices.Equal(*woken, []string{slug + "#3"}) {
			t.Fatal(whole, src.since, facts, *woken)
		}
	}
}

// Without this, a branch with a merge queue would never get the check that its queue waits for.
func TestBranchQueue(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	var pushed []string
	c.pushed = func(_, ref, _, _ string) error { pushed = append(pushed, ref); return nil }
	const ref = "refs/heads/gh-readonly-queue/next/pr-7-0123456789012345678901234567890123456789"
	ok, err := c.Receive("push", "queue", fmt.Appendf(nil, `{"repository":{"full_name":%q},"ref":%q}`, slug, ref), time.Now())
	if ok || err != nil || !slices.Equal(pushed, []string{ref}) || len(*wake)+len(factsOf(t, c, 0)) != 0 {
		t.Fatal(ok, err, pushed, *wake)
	}
}
