package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	repos, err := parseRepos("O/r:Release/Next, O/s", "o/R:Release/Next", "o/r:Release/Next,o/s:main")
	if err != nil || len(repos) != 2 || repos["o/r"] != "Release/Next" || repos["o/s"] != "" {
		t.Fatal(repos, err)
	}
	for _, tc := range []struct{ list, fix, merge, want string }{
		{"o/r,o/R", "", "", "--repos"},
		{"o/r:next,O/r:main", "", "", "--repos"},
		{"o/r:", "", "", "--repos"},
		{"o/r:next", "o/R:main", "", "--fix-into"},
		{"o/r:next", "", "o/r:next,O/r:Next", "--merge-into"},
	} {
		if _, err := parseRepos(tc.list, tc.fix, tc.merge); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v", tc, err)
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
		{"issues", `"action":"opened","issue":{"number":9}`, -1},
		{"issue_comment", `"comment":{"id":4},"issue":{"number":9}`, -1},
		{"label", `"label":{"name":"bug"}`, -1},
		{"pull_request", `"pull_request":{"number":7}`, -1},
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
				c.why = func(string, int64) (string, error) { logs++; return "log", nil }
				c.pushed = func(string, string, string, string) error { pushes++; return nil }
				raw := fmt.Appendf(nil, `{"repository":{"full_name":%q,"default_branch":"main"},%s}`, slug, strings.ReplaceAll(tc.body, "BASE", base))
				ok, err := c.Receive(tc.event, "id", raw, time.Now())
				want := tc.number >= 0 && base == "next"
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
				m := ledger.Matter{Repo: slug, Number: tc.number}
				if !slices.Equal(*wake, []string{m.String()}) || len(factsOf(t, c, tc.number)) != 1 || (logs == 1) != (tc.event == "check_run") || (pushes == 1) != (tc.event == "push") {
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
			fmt.Fprint(w, `{}`)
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+slug+"/")
		q := r.URL.Query()
		switch path {
		case "pulls":
			if q.Get("state") != "all" || q.Get("base") != "release/Next" || q.Get("sort") != "updated" || q.Get("direction") != "desc" {
				t.Error(r.URL)
			}
			switch q.Get("page") {
			case "1":
				w.Header().Set("Link", `<https://x/?page=2>; rel="next"`)
				fmt.Fprintf(w, `[{"number":7,"state":"closed","base":{"ref":"release/Next"},"created_at":%s,"closed_at":%s,"merged_at":%s,"updated_at":%q},{"number":8,"base":{"ref":"main"},"updated_at":%q}]`, old, old, old, now.Format(time.RFC3339), now.Format(time.RFC3339))
			case "2":
				if round.Load() == 0 {
					fmt.Fprint(w, "[]")
					return
				}
				w.Header().Set("Link", `<https://x/?page=3>; rel="next"`)
				fmt.Fprintf(w, `[{"number":9,"state":"open","base":{"ref":"release/Next"},"created_at":%s,"updated_at":%q},{"number":10,"base":{"ref":"release/Next"},"updated_at":%s}]`, old, now.Format(time.RFC3339), old)
			default:
				t.Error("past since", r.URL)
			}
		case "issues/7/comments", "issues/9/comments":
			fmt.Fprintf(w, `[{"id":11,"body":"comment","created_at":%s}]`, old)
		case "pulls/7/comments", "pulls/9/comments":
			fmt.Fprintf(w, `[{"id":12,"body":"line","created_at":%s}]`, old)
		case "pulls/7/reviews", "pulls/9/reviews":
			fmt.Fprintf(w, `[{"id":13,"body":"review","submitted_at":%s}]`, old)
		default:
			t.Error("unexpected list", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	client, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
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
	if len(*wake) != 4 {
		t.Fatal(*wake)
	}
	*wake = nil
	catchUp()
	if err := c.Hear(t.Context(), client, ledger.Matter{Repo: slug, Number: 9}, now); err != nil {
		t.Fatal(err)
	}
	if len(*wake) != 0 || len(factsOf(t, c, 8))+len(factsOf(t, c, 10)) != 0 {
		t.Fatal(*wake)
	}
	for n, want := range map[int][]string{7: {"opened", "merged", "comment", "line-comment", "review-submitted"}, 9: {"opened", "comment", "line-comment", "review-submitted"}} {
		var kinds []string
		for _, f := range factsOf(t, c, n) {
			kinds = append(kinds, f.Kind)
		}
		if !slices.Equal(kinds, want) {
			t.Fatal(n, kinds)
		}
	}
}

func TestBranchRetargetEdit(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	raw := fmt.Appendf(nil, `{"repository":{"full_name":%q},"action":"edited","pull_request":{"number":7,"base":{"ref":"next"},"title":"change"}}`, slug)
	if ok, err := c.Receive("pull_request", "edit", raw, time.Now()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	m := ledger.Matter{Repo: slug, Number: 7}
	got, err := c.missed(m, &eventItem{Number: 7, Title: "change"})
	if err != nil || len(got) != 1 || got[0].Kind != "opened" || len(*wake) != 1 {
		t.Fatal(got, err, *wake)
	}
}

// A move away stops the alarm. Its move back may be missed and change no words.
func TestBranchReturnCaughtUp(t *testing.T) {
	c, wake := newTestChannel(t)
	c.repos[slug] = "next"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/repos/"+slug+"/") {
		case "issues/7":
			fmt.Fprint(w, `{"pull_request":{}}`)
		case "pulls/7":
			fmt.Fprint(w, `{"base":{"ref":"main"}}`)
		case "pulls":
			fmt.Fprintf(w, `[{"number":7,"state":"open","base":{"ref":"next"},"updated_at":%q}]`, time.Now().UTC().Format(time.RFC3339))
		case "issues/7/comments", "pulls/7/comments", "pulls/7/reviews":
			fmt.Fprint(w, "[]")
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	client, err := ghclient.NewClient(ghclient.ClientConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	w := world{Client: client, heard: c}
	m := ledger.Matter{Repo: slug, Number: 7}
	if _, err := c.ledger.Add(m, ledger.Fact{ID: "opened", Kind: "opened"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.State(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.CatchUp(t.Context(), client, slug, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(*wake, []string{m.String()}) || len(factsOf(t, c, 7)) != 1 {
		t.Fatal(*wake, factsOf(t, c, 7))
	}
}
