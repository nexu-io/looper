package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// labelHub is GitHub's labels: names ignore case, and removing one takes it off everything.
type labelHub struct {
	labels map[string]map[string]string // lowercase name -> fields
	on     map[int][]string             // lowercase
	writes int
	failAt int    // this write is lost, 0 for none
	done   bool   // it was carried out and only the answer is lost
	moving func() // before the first label is put on something
}

func (h *labelHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=60") // as GitHub says
	switch {
	case strings.HasSuffix(r.URL.Path, "/installation"):
		_, _ = io.WriteString(w, `{"id":1}`)
		return
	case strings.HasSuffix(r.URL.Path, "/access_tokens"):
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		return
	}
	if r.Method != http.MethodGet {
		if h.writes++; h.writes == h.failAt {
			if h.done {
				h.failAt = 0
				h.writes--
				h.ServeHTTP(httptest.NewRecorder(), r)
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/repos/o/r/")
	raw, one := strings.CutPrefix(rest, "labels/")
	name, _ := url.PathUnescape(raw)
	name = strings.ToLower(name)
	var number int
	switch {
	case r.Method == http.MethodGet && rest == "labels":
		out := []map[string]string{}
		for _, l := range h.labels {
			out = append(out, l)
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet && rest == "issues":
		want := strings.ToLower(r.URL.Query().Get("labels"))
		out := []map[string]any{}
		for n := range 10 {
			has := []map[string]string{}
			for _, l := range h.on[n] {
				has = append(has, h.labels[l])
			}
			if want == "" && len(has) > 0 || slices.Contains(h.on[n], want) {
				out = append(out, map[string]any{"number": n, "labels": has})
			}
		}
		if r.URL.Query().Get("state") != "all" {
			out = nil
		}
		// One per page, as if there were many.
		page := 1
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		if page < len(out) {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=%d>; rel="next"`, r.Host, r.URL.Path, page+1))
		}
		_ = json.NewEncoder(w).Encode(out[min(page-1, len(out)):min(page, len(out))])
	case r.Method == http.MethodPost && rest == "labels":
		in := map[string]string{}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if h.labels[strings.ToLower(in["name"])] != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		h.labels[strings.ToLower(in["name"])] = in
		_, _ = io.WriteString(w, `{}`)
	case one && h.labels[name] == nil:
		w.WriteHeader(http.StatusNotFound)
	case one && r.Method == http.MethodPatch:
		in := map[string]string{}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["color"] == "red" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		l, to := h.labels[name], name
		if in["new_name"] != "" {
			l["name"], to = in["new_name"], strings.ToLower(in["new_name"])
		}
		for _, k := range []string{"description", "color"} {
			if in[k] != "" {
				l[k] = in[k]
			}
		}
		delete(h.labels, name)
		h.labels[to] = l
		for _, has := range h.on {
			if i := slices.Index(has, name); i >= 0 {
				has[i] = to
			}
		}
		_, _ = io.WriteString(w, `{}`)
	case one && r.Method == http.MethodDelete:
		delete(h.labels, name)
		for n, has := range h.on {
			h.on[n] = slices.DeleteFunc(has, func(l string) bool { return l == name })
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		if _, err := fmt.Sscanf(rest, "issues/%d/labels", &number); err != nil {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if h.moving != nil {
			h.moving()
			h.moving = nil
		}
		var in []string
		_ = json.NewDecoder(r.Body).Decode(&in)
		h.on[number] = append(h.on[number], strings.ToLower(in[0]))
		_, _ = io.WriteString(w, `[]`)
	}
}

func newLabelHub(t *testing.T) (*labelHub, *Client) {
	h := &labelHub{
		labels: map[string]map[string]string{
			"bug":       {"name": "bug", "color": "d73a4a"},
			"kind/bug":  {"name": "kind/bug", "color": "ffffff", "description": "Managed by looper"},
			"looper:up": {"name": "looper:up"},
		},
		on: map[int][]string{1: {"bug"}, 2: {"kind/bug"}, 3: {"bug", "kind/bug"}, 4: {"kind/bug", "looper:up"}},
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(t.Context(), ClientConfig{AppCreds: &AppCredentials{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL, ActIn: []string{"o/r"}, ReservedLabels: []string{"looper:"}, DisableGHCLI: true})
	if err != nil {
		t.Fatal(err)
	}
	return h, c
}

func (h *labelHub) String() string { return fmt.Sprint(h.labels, h.on) }

func TestChangeLabel(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change LabelChange
		before string // the labels in the record
		check  func(h *labelHub) bool
	}{
		"create": {LabelChange{Name: "docs", Description: "Text", Color: "#0075ca"}, `[]`,
			func(h *labelHub) bool { return h.labels["docs"]["color"] == "0075ca" && len(h.labels) == 4 }},
		"describe": {LabelChange{Name: "Bug", Description: "It is broken"}, `[{"name":"bug","color":"d73a4a","on":[1,3]}]`,
			func(h *labelHub) bool {
				return h.labels["bug"]["description"] == "It is broken" && h.labels["bug"]["color"] == "d73a4a" && len(h.on[1]) == 1
			}},
		"rename": {LabelChange{Name: "kind/bug", NewName: "defect"}, `[{"name":"kind/bug","description":"Managed by looper","color":"ffffff","on":[2,3,4]}]`,
			func(h *labelHub) bool {
				return h.labels["defect"] != nil && h.on[2][0] == "defect" && len(h.labels) == 3
			}},
		"change case": {LabelChange{Name: "bug", NewName: "Bug"}, `[{"name":"bug","color":"d73a4a","on":[1,3]}]`,
			func(h *labelHub) bool { return h.labels["bug"]["name"] == "Bug" && len(h.on[1]) == 1 }},
		"merge": {LabelChange{Name: "kind/bug", NewName: "BUG", Description: "Broken"}, `[{"name":"kind/bug","description":"Managed by looper","color":"ffffff","on":[2,3,4]},{"name":"bug","color":"d73a4a","on":[1,3]}]`,
			func(h *labelHub) bool {
				return h.labels["kind/bug"] == nil && h.labels["bug"]["description"] == "Broken" && fmt.Sprint(h.on) == "map[1:[bug] 2:[bug] 3:[bug] 4:[looper:up bug]]"
			}},
		"remove": {LabelChange{Name: "kind/bug", Remove: true}, `[{"name":"kind/bug","description":"Managed by looper","color":"ffffff","on":[2,3,4]}]`,
			func(h *labelHub) bool {
				return h.labels["kind/bug"] == nil && len(h.on[2]) == 0 && len(h.on[3]) == 1 && len(h.labels) == 2
			}},
	} {
		// Losing any of the writes and trying again ends the same, and so does doing it twice.
		for try := range 12 {
			failAt := try / 2
			h, c := newLabelHub(t)
			h.done = try%2 == 1
			before, err := c.LabelsBefore(t.Context(), "o", "r", &tc.change)
			if err != nil || !strings.Contains(before, `"before":`+tc.before) || h.writes != 0 {
				t.Fatalf("%s: record %s %v", name, before, err)
			}
			h.failAt = failAt
			_, err = c.ChangeLabel(t.Context(), "o", "r", &tc.change)
			if lost := failAt > 0 && h.writes >= failAt; lost != (err != nil) {
				t.Fatalf("%s, write %d lost: %v", name, failAt, err)
			}
			h.failAt = 0
			for range 2 {
				if _, err := c.ChangeLabel(t.Context(), "o", "r", &tc.change); err != nil {
					t.Fatalf("%s again: %v", name, err)
				}
			}
			if !tc.check(h) {
				t.Errorf("%s, write %d lost: %s", name, failAt, h)
			}
		}
	}
}

func TestLabelsLooperMayNotChange(t *testing.T) {
	t.Parallel()
	h, c := newLabelHub(t)
	as := h.String()
	for _, ch := range []LabelChange{
		{}, {Remove: true}, {Name: "gone", Remove: true}, {Name: "gone", NewName: "other"}, {Name: "gone", NewName: "bug"}, {Name: "a,b"},
		{Name: "looper:up", Remove: true}, {Name: "Looper:up", Remove: true}, {Name: "looper:new"}, {Name: "bug", NewName: "LOOPER:up"}, {Name: "looper:up", NewName: "bug"},
	} {
		if _, err := c.LabelsBefore(t.Context(), "o", "r", &ch); !errors.Is(err, ErrUnknownLabel) {
			t.Errorf("%+v: %v", ch, err)
		}
	}
	if _, err := c.LabelsBefore(t.Context(), "o", "other", &LabelChange{Name: "bug", Remove: true}); !errors.Is(err, ErrWriteBlocked) {
		t.Errorf("another repository: %v", err)
	}
	for _, ch := range []LabelChange{{Name: "Looper:up", Remove: true}, {Name: "bug", NewName: "Looper:up"}, {Name: "looper:new"}} {
		if _, err := c.ChangeLabel(t.Context(), "o", "r", &ch); !errors.Is(err, ErrUnknownLabel) {
			t.Errorf("%+v was carried out: %v", ch, err)
		}
	}
	if h.writes != 0 || h.String() != as {
		t.Errorf("something changed: %s", h)
	}
}

// Steps of one judgment follow each other within the minute GitHub lets answers be cached.
func TestLabelChangesSeeEachOther(t *testing.T) {
	t.Parallel()
	h, c := newLabelHub(t)
	for _, ch := range []LabelChange{{Name: "defect"}, {Name: "kind/bug", NewName: "defect"}, {Name: "bug", NewName: "defect"}} {
		if _, err := c.ChangeLabel(t.Context(), "o", "r", &ch); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.ChangeLabels(t.Context(), "o", "r", 5, []string{"bug"}); !errors.Is(err, ErrUnknownLabel) {
		t.Fatalf("a removed label came back: %v", err)
	}
	labels := []Label{{Name: "Defect"}, {Name: "new"}}
	looked, err := c.countUses(t.Context(), "o", "r", labels)
	if err != nil || looked != 4 || *labels[0].Uses != 4 || *labels[1].Uses != 0 {
		t.Fatal(looked, err, h)
	}
}

func TestAMergeLosesNothing(t *testing.T) {
	t.Parallel()
	h, c := newLabelHub(t)
	as := h.String()
	if _, err := c.ChangeLabel(t.Context(), "o", "r", &LabelChange{Name: "kind/bug", NewName: "bug", Color: "red"}); err == nil || h.String() != as {
		t.Fatalf("refused, yet something changed: %v %s", err, h)
	}
	h.moving = func() { h.on[7] = []string{"kind/bug"} } // somebody uses the old label meanwhile
	if _, err := c.ChangeLabel(t.Context(), "o", "r", &LabelChange{Name: "kind/bug", NewName: "bug"}); err != nil || !slices.Equal(h.on[7], []string{"bug"}) {
		t.Fatal(err, h)
	}
}
