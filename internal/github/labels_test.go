package github

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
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
	if r.URL.Path == "/graphql" { // one label per page
		names := slices.Sorted(maps.Keys(h.labels))
		var in struct{ Variables struct{ After string } }
		_ = json.NewDecoder(r.Body).Decode(&in)
		i := slices.Index(names, in.Variables.After) + 1
		n := 0
		for _, has := range h.on {
			if slices.Contains(has, names[i]) {
				n++
			}
		}
		_, _ = fmt.Fprintf(w, `{"data":{"repository":{"labels":{"pageInfo":{"hasNextPage":%v,"endCursor":%q},"nodes":[{"name":%q,"issues":{"totalCount":%d},"pullRequests":{"totalCount":1}}]}}}}`, i+1 < len(names), names[i], h.labels[names[i]]["name"], n)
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
		for n := range 250 {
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
		page, per := 1, 100
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		if page*per < len(out) {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=%d>; rel="next"`, r.Host, r.URL.Path, page+1))
		}
		_ = json.NewEncoder(w).Encode(out[min((page-1)*per, len(out)):min(page*per, len(out))])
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
	case one && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(h.labels[name])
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
		var in struct{ Labels []string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if l := strings.ToLower(in.Labels[0]); !slices.Contains(h.on[number], l) {
			h.on[number] = append(h.on[number], l)
		}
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

func mergeLabels(t *testing.T, c *Client, from, into string) error {
	_, err := c.Request(t.Context(), "o/r", 0, "", "", &Request{Method: "PUT", Path: "labels/" + from + "/merged", Fields: `{"into":"` + into + `"}`})
	return err
}

// Losing any of the writes and trying again ends the same.
func TestMergeLabels(t *testing.T) {
	t.Parallel()
	const all = "map[1:[bug] 2:[bug] 3:[bug] 4:[looper:up bug]]"
	for try := range 12 {
		h, c := newLabelHub(t)
		h.failAt, h.done = try/2, try%2 == 1
		err := mergeLabels(t, c, "kind/bug", "BUG")
		if lost := try/2 > 0 && h.writes >= try/2; lost != (err != nil) {
			t.Fatalf("write %d lost: %v", try/2, err)
		}
		h.failAt = 0
		if again := mergeLabels(t, c, "kind/bug", "BUG"); again != nil && h.labels["kind/bug"] != nil {
			t.Fatal(again)
		}
		if h.labels["kind/bug"] != nil || h.labels["bug"] == nil || fmt.Sprint(h.on) != all {
			t.Errorf("write %d lost: %s", try/2, h)
		}
	}
}

func TestAMergeLosesNothing(t *testing.T) {
	t.Parallel()
	h, c := newLabelHub(t)
	as := h.String()
	for _, into := range []string{"gone", "KIND/bug", "", "looper:up"} {
		if err := mergeLabels(t, c, "kind/bug", into); !Final(err) || h.String() != as {
			t.Fatalf("into %q: %v %s", into, err, h)
		}
	}
	before, err := c.RequestBefore(t.Context(), "o/r", 0, &Request{Method: "PUT", Path: "labels/kind/bug/merged", Fields: `{"into":"bug"}`})
	if err != nil || !strings.Contains(before, `[2,3,4]`) || !strings.Contains(before, `[1,3]`) {
		t.Fatalf("it cannot be told who had both: %s %v", before, err)
	}
	for n := 10; n < 250; n++ { // several pages
		h.on[n] = []string{"kind/bug"}
	}
	h.moving = func() { h.on[7] = []string{"kind/bug"} } // somebody uses the old label meanwhile
	if err := mergeLabels(t, c, "kind/bug", "bug"); err != nil || !slices.Equal(h.on[7], []string{"bug"}) || !slices.Equal(h.on[249], []string{"bug"}) {
		t.Fatal(err, h)
	}
}

// Steps of one judgment follow each other within the minute GitHub lets answers be cached.
func TestLabelChangesSeeEachOther(t *testing.T) {
	t.Parallel()
	h, c := newLabelHub(t)
	if _, err := c.Request(t.Context(), "o/r", 0, "", "", &Request{Method: "POST", Path: "labels", Fields: `{"name":"defect"}`}); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"kind/bug", "bug"} {
		if err := mergeLabels(t, c, from, "defect"); err != nil {
			t.Fatal(err)
		}
	}
	if err := mergeLabels(t, c, "defect", "bug"); !Final(err) {
		t.Fatalf("a removed label came back: %v", err)
	}
	labels := []Label{{Name: "looper:up"}, {Name: "Defect"}, {Name: "new"}}
	if err := c.countUses(t.Context(), "o", "r", labels); err != nil || *labels[0].Uses != 2 || *labels[1].Uses != 5 || labels[2].Uses != nil {
		t.Fatal(err, labels, h)
	}
}
