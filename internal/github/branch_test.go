package github

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestBranchSnapshot(t *testing.T) {
	const pr = `{"number":7,"base":{"ref":"next"},"head":{"sha":"abc"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/repos/o/r") {
		case "":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/pulls":
			if r.URL.Query().Get("base") != "next" || r.URL.Query().Get("state") != "open" {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `[`+pr+`,{"number":9,"base":{"ref":"next"}}]`)
		case "/pulls/7":
			fmt.Fprint(w, pr)
		case "/pulls/9":
			fmt.Fprint(w, `{"number":9,"base":{"ref":"next"},"head":{"sha":"abc"}}`)
		case "/pulls/7/files", "/pulls/9/files", "/pulls/7/comments", "/pulls/9/comments", "/pulls/7/commits", "/labels", "/milestones":
			fmt.Fprint(w, `[]`)
		case "/commits/abc/check-runs", "/actions/runs", "/issues/7":
			fmt.Fprint(w, `{}`)
		default:
			t.Error("unexpected read", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, err := NewClient(ClientConfig{BaseURL: srv.URL, Bases: map[string]string{"o/r": "next"}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.SnapshotRepo(t.Context(), "o", "r")
	if err != nil || len(s.OpenIssues) != 0 || len(s.OpenPRs) != 2 || s.OpenPRs[0].Number != 7 {
		t.Fatal(s, err)
	}
	v, err := c.ViewPR(t.Context(), "o", "r", 7)
	if err != nil || len(v.Neighbours) != 1 || v.Neighbours[0].Number != 9 {
		t.Fatal(v, err)
	}
}

func TestBranchRules(t *testing.T) {
	h, c := newRequestHub(t)
	c.bases = map[string]string{"o/r": "next"}
	if got := Requests(0, false, false, true); len(got) != 0 {
		t.Fatal(got)
	}
	list := strings.Join(Requests(7, true, true, true), "\n")
	if strings.Contains(list, "PATCH pulls/7 (base)") || !strings.Contains(list, "POST issues/7/comments") {
		t.Fatal(list)
	}
	for _, rule := range rules {
		if rule.on != "repo" && rule.path != aPull {
			continue
		}
		n := 0
		if rule.on == "pull" {
			n = 7
		}
		path := strings.NewReplacer("{label}", "bug", "{id}", "3", "{n}", "7").Replace(rule.path)
		r := &Request{Method: rule.method, Path: path}
		switch rule.path {
		case "issues":
			r.Fields = `{"title":"x"}`
		case "labels", "labels/{label}":
			if rule.method != "DELETE" {
				r.Fields = `{"color":"ffffff"}`
			}
		case "labels/{label}/merged":
			r.Fields = `{"into":"other"}`
		case "milestones", "milestones/{id}":
			if rule.method != "DELETE" {
				r.Fields = `{"title":"x"}`
			}
		case aPull:
			r.Fields = `{"base":"main"}`
		}
		if _, err := c.RequestNeeds("O/r", n, r); !errors.Is(err, ErrRefused) {
			t.Error(path, err)
		}
		if _, err := c.Request(t.Context(), "o/r", n, "abc", "next", r); !errors.Is(err, ErrRefused) {
			t.Error(path, err)
		}
	}
	// Everything else about a pull request still works.
	comment := &Request{Method: "POST", Path: "issues/7/comments", Text: "hi"}
	if _, err := c.Request(t.Context(), "o/r", 7, "abc", "next", comment); err != nil || len(h.writes) != 1 {
		t.Fatal(err, h.writes)
	}
}

// The queue of another branch gets no check, even if --merge-into names that branch.
func TestBranchQueueCheck(t *testing.T) {
	s := &mergeServer{}
	srv := httptest.NewServer(s)
	defer srv.Close()
	c, err := NewClient(ClientConfig{
		App: &App{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL,
		Bases: map[string]string{"o/r": "next"}, ActIn: []string{"o/r"}, MergeInto: []string{"o/r:main", "o/r:next"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, branch := range []string{"main", "next"} {
		if err := c.Queued(t.Context(), "o/r", "refs/heads/gh-readonly-queue/"+branch+"/pr-5-abc123", "G", "github-merge-queue[bot]"); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(s.calls, []string{"Looper: into next G success"}) {
		t.Fatalf("%q", s.calls)
	}
}
