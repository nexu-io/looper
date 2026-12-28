package github

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
			fmt.Fprint(w, `[`+pr+`,{"number":8,"base":{"ref":"main"}},{"number":9,"base":{"ref":"next"}}]`)
		case "/pulls/7":
			fmt.Fprint(w, pr)
		case "/pulls/9":
			fmt.Fprint(w, `{"number":9,"base":{"ref":"main"},"head":{"sha":"abc"}}`)
		case "/pulls/7/files", "/pulls/9/files", "/pulls/7/comments", "/pulls/9/comments", "/labels", "/milestones":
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
	if err != nil || len(s.OpenIssues) != 0 || len(s.OpenPRs) != 1 || s.OpenPRs[0].Number != 7 {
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
	if got := c.Requests("o/r", 0, false, false); len(got) != 0 {
		t.Fatal(got)
	}
	list := strings.Join(c.Requests("o/r", 7, true, true), "\n")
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
	// It moved after the gate read the state.
	comment := &Request{Method: "POST", Path: "issues/7/comments", Text: "hi"}
	if _, err := c.Request(t.Context(), "o/r", 7, "abc", "next", comment); !errors.Is(err, ErrRefused) || len(h.writes) != 0 {
		t.Fatal(err, h.writes)
	}
	h.reads["pulls/7"] = `{"base":{"ref":"next"}}`
	if _, err := c.Request(t.Context(), "o/r", 7, "abc", "next", comment); err != nil || len(h.writes) != 1 {
		t.Fatal(err, h.writes)
	}
}
