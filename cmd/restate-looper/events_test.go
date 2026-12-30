package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

const slug = "nexu-io/looper"

func newTestChannel(t *testing.T) (*channel, *[]string) {
	t.Helper()
	l, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var woken []string
	return &channel{ledger: l, self: "looper[bot]", repos: map[string]string{slug: ""}, wake: func(m ledger.Matter) error {
		woken = append(woken, m.String())
		return nil
	}}, &woken
}

func factsOf(t *testing.T, c *channel, n int) (out []ledger.Fact) {
	t.Helper()
	m := ledger.Matter{Repo: slug, Number: n}
	es, err := c.ledger.Entries(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		f, err := c.ledger.Read(m, e)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
	return out
}

type fakeDeliveries struct{ all []ghclient.Delivery }

func (f *fakeDeliveries) ListDeliveriesSince(_ context.Context, since time.Time) ([]ghclient.Delivery, error) {
	var out []ghclient.Delivery
	for _, d := range f.all {
		if !d.DeliveredAt.Before(since) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDeliveries) DeliveryPayload(_ context.Context, id int64) (json.RawMessage, error) {
	if id == 40 {
		return nil, ghclient.ErrNoPayload
	}
	return json.RawMessage(fmt.Sprintf(`{"action":"synchronize","pull_request":{"number":%d,"head":{"sha":"abc"}},"repository":{"full_name":"nexu-io/looper"}}`, id)), nil
}

func TestDeliveryPullerFiltersRetriesAndResumes(t *testing.T) {
	t.Parallel()
	ctx, t0 := context.Background(), time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	cursor := filepath.Join(t.TempDir(), "cursor")
	src := &fakeDeliveries{all: []ghclient.Delivery{{ID: 1, GUID: "before-first-run", Event: "pull_request", RepoID: 7, DeliveredAt: at(-1)}}}
	c, _ := newTestChannel(t)
	open := func() *deliveryPuller {
		p, err := newDeliveryPuller(src, c, map[int64]bool{7: true}, cursor, t0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := open()
	if n, err := p.Poll(ctx, t0); err != nil || n != 0 {
		t.Fatalf("first run must not replay history: n=%d err=%v", n, err)
	}
	src.all = append(src.all,
		ghclient.Delivery{ID: 10, GUID: "a", Event: "pull_request", RepoID: 7, DeliveredAt: at(5)},
		ghclient.Delivery{ID: 20, GUID: "other-repo", Event: "pull_request", RepoID: 8, DeliveredAt: at(6)},
		ghclient.Delivery{ID: 40, GUID: "no-payload", Event: "pull_request", RepoID: 7, DeliveredAt: at(7)},
		ghclient.Delivery{ID: 41, GUID: "job", Event: "workflow_job", Action: "completed", RepoID: 7, DeliveredAt: at(7)},
		ghclient.Delivery{ID: 42, GUID: "begun", Event: "check_run", Action: "created", RepoID: 7, DeliveredAt: at(7)},
		ghclient.Delivery{ID: 43, GUID: "done", Event: "check_run", Action: "completed", RepoID: 7, DeliveredAt: at(7)},
		ghclient.Delivery{ID: 50, GUID: "b", Event: "pull_request", RepoID: 7, DeliveredAt: at(8)},
	)
	write := c.ledger.Write
	c.ledger.Write = func(path string, raw []byte) error {
		if strings.Contains(path, "_b.md") {
			if at7, err := os.ReadFile(cursor); err != nil || strings.TrimSpace(string(at7)) != at(7).Format(time.RFC3339Nano) {
				t.Errorf("stopped here, a restart would begin again at %s (%v)", at7, err)
			}
			return errors.New("disk full")
		}
		return write(path, raw)
	}
	if n, err := p.Poll(ctx, at(9)); err == nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if len(factsOf(t, c, 41)) != 0 || len(factsOf(t, c, 42)) != 0 || len(factsOf(t, c, 43)) != 1 {
		t.Error("of checks, runs and jobs only a finished check is read")
	}
	c.ledger.Write = write
	if n, err := open().Poll(ctx, at(10)); err != nil || len(factsOf(t, c, 50)) != 1 || len(factsOf(t, c, 10)) != 1 || len(factsOf(t, c, 20)) != 0 {
		t.Fatalf("after a restart the failed one is read again and nothing twice: n=%d err=%v", n, err)
	}
}

// slowDeliveries answers only once as many are being read as may be. It has no body for events 2 to 4,
// and never gives event 7.
type slowDeliveries struct {
	fakeDeliveries
	mu    sync.Mutex
	asked map[int64]int
	full  chan struct{}
}

func (s *slowDeliveries) DeliveryPayload(ctx context.Context, id int64) (json.RawMessage, error) {
	s.mu.Lock()
	s.asked[id]++
	if len(s.asked) == deliveriesAtOnce && s.asked[id] == 1 {
		close(s.full)
	}
	s.mu.Unlock()
	select {
	case <-s.full:
	case <-time.After(5 * time.Second):
		return nil, errors.New("read one at a time")
	}
	if id >= 2 && id <= 4 {
		return nil, ghclient.ErrNoPayload
	}
	if id == 7 {
		return nil, errors.New("GitHub is down")
	}
	return s.fakeDeliveries.DeliveryPayload(ctx, id)
}

// Events are read a few at a time but recorded in order: none is passed over, and only one that failed
// is asked for again, once a poll.
func TestDeliveriesAreReadTogetherAndRecordedInOrder(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	c, _ := newTestChannel(t)
	src := &slowDeliveries{asked: map[int64]int{}, full: make(chan struct{})}
	p, err := newDeliveryPuller(src, c, map[int64]bool{7: true}, filepath.Join(t.TempDir(), "cursor"), t0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range int64(20) {
		src.all = append(src.all, ghclient.Delivery{ID: i + 1, GUID: fmt.Sprint(i + 1), Event: "pull_request", RepoID: 7, DeliveredAt: t0.Add(time.Duration(i+3) * time.Minute)})
	}
	for i, want := range []int{3, 0, 0} {
		if n, err := p.Poll(t.Context(), t0.Add(time.Hour)); err == nil || n != want {
			t.Fatalf("poll %d: n=%d err=%v", i, n, err)
		}
	}
	if !p.cursor.Equal(src.all[5].DeliveredAt) || len(factsOf(t, c, 8)) != 0 {
		t.Fatalf("went past the event that could not be read, to %s", p.cursor)
	}
	for id, n := range src.asked {
		if want := map[bool]int{true: 3, false: 1}[id == 7]; n != want || id > 14 {
			t.Errorf("event %d was asked for %d times", id, n)
		}
	}
}

func TestEventsBecomeFacts(t *testing.T) {
	t.Parallel()
	c, woken := newTestChannel(t)
	const repo = `,"repository":{"full_name":"Nexu-IO/looper","default_branch":"main"}}`
	for i, e := range []struct{ event, body string }{
		{"pull_request", `{"action":"opened","sender":{"login":"ann"},"pull_request":{"number":7,"title":"T","body":"B","user":{"login":"ann"}}`},
		{"issue_comment", `{"action":"created","sender":{"login":"bob"},"issue":{"number":7,"title":"T","pull_request":{}},"comment":{"id":5,"body":"please\nlook","user":{"login":"bob"},"html_url":"L"}`},
		{"issue_comment", `{"action":"created","sender":{"login":"looper[bot]"},"issue":{"number":7,"title":"T"},"comment":{"id":6,"body":"mine","user":{"login":"looper[bot]"}}`},
		{"issue_comment", `{"action":"edited","sender":{"login":"bob"},"issue":{"number":7},"comment":{"id":5,"body":"changed","updated_at":"2026-01-01T00:00:01Z","user":{"login":"bob"}}`},
		{"pull_request_review_comment", `{"action":"created","sender":{"login":"bob"},"pull_request":{"number":7},"comment":{"id":5,"body":"why","path":"a.go","line":3,"user":{"login":"bob"}}`},
		{"pull_request_review", `{"action":"submitted","sender":{"login":"bob"},"pull_request":{"number":7},"review":{"id":9,"state":"changes_requested","body":"no"}`},
		{"pull_request", `{"action":"closed","sender":{"login":"ann"},"pull_request":{"number":7,"title":"T","closed_at":"2026-01-01T00:00:00Z","merged_at":"2026-01-01T00:00:00Z"}`},
		{"pull_request", `{"action":"enqueued","sender":{"login":"looper[bot]"},"pull_request":{"number":10,"title":"T"}`},
		{"pull_request", `{"action":"dequeued","reason":"CI_FAILURE","sender":{"login":"looper[bot]"},"pull_request":{"number":10,"title":"T"}`},
		{"pull_request", `{"action":"closed","sender":{"login":"looper[bot]"},"pull_request":{"number":10,"title":"T","closed_at":"2026-01-01T00:00:00Z","merged_at":"2026-01-01T00:00:00Z"}`},
		// A stack of pull requests can share one check run; a fork's has none.
		{"check_run", `{"action":"completed","check_run":{"name":"lint","status":"completed","conclusion":"failure","pull_requests":[{"number":8},{"number":9}]}`},
		{"check_suite", `{"action":"completed","check_suite":{"status":"completed","conclusion":"success","pull_requests":[]}`},
		{"check_run", `{"action":"created","check_run":{"name":"lint","status":"in_progress","pull_requests":[{"number":8}]}`},
		{"push", `{"ref":"refs/heads/main","commits":[{"id":"abc","message":"fix"}]`},
	} {
		for range 2 { // GitHub may deliver twice
			if ok, err := c.Receive(e.event, fmt.Sprint("guid", i), []byte(e.body+repo), time.Now()); err != nil || !ok {
				t.Fatalf("%s: %v %v", e.event, ok, err)
			}
		}
	}
	show := func(n int) (out []string) {
		for _, f := range factsOf(t, c, n) {
			out = append(out, fmt.Sprintf("%s by %s quiet=%v: %s", f.Kind, f.By, f.Quiet, f.Text))
		}
		return out
	}
	for n, want := range map[int][]string{
		7: {
			"opened by ann quiet=false: T\n\nB", "comment by bob quiet=false: please\nlook", "comment by looper[bot] quiet=true: mine",
			"comment-edited by bob quiet=false: changed", "line-comment by bob quiet=false: a.go:3\nwhy",
			"review-submitted by bob quiet=false: changes_requested\nno", "merged by ann quiet=false: T",
		},
		8:  {"ci-failed by  quiet=false: check_run lint completed failure", "ci-progress by  quiet=false: check_run lint in_progress"},
		9:  {"ci-failed by  quiet=false: check_run lint completed failure"},
		10: {"pull-request.enqueued by looper[bot] quiet=true: T", "pull-request.dequeued by looper[bot] quiet=false: left the merge queue: CI_FAILURE", "merged by looper[bot] quiet=false: T"},
		0:  {"ci-passed by  quiet=false: check_suite completed success", "push by  quiet=false: refs/heads/main\nabc fix"},
	} {
		if got := show(n); !slices.Equal(got, want) {
			t.Errorf("#%d:\n%s", n, strings.Join(got, "\n"))
		}
	}
	if len(*woken) != 13 {
		t.Errorf("woken %d: %v", len(*woken), *woken)
	}
	if ok, err := c.Receive("push", "x", []byte(`{"repository":{"full_name":"other/repo"}}`), time.Now()); ok || err != nil {
		t.Error("recorded an event of another repository", err)
	}
	if _, err := c.Receive("push", "x", []byte(`{`), time.Now()); !errors.Is(err, errBadEvent) {
		t.Error(err)
	}
}

// An issue hears once of each pull request that closes it, from an event or from catching up.
func TestAnIssueHearsWhoClosesIt(t *testing.T) {
	t.Parallel()
	c, woken := newTestChannel(t)
	const repo = `,"repository":{"full_name":"Nexu-IO/looper","default_branch":"main"}}`
	sent := 0
	send := func(event, body string) {
		t.Helper()
		sent++
		if _, err := c.Receive(event, fmt.Sprint("guid", sent), []byte(body+repo), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{2, 3, 4} {
		send("issues", fmt.Sprintf(`{"action":"opened","issue":{"number":%d,"title":"I","user":{"login":"ann"},"html_url":"https://x/issues/%d"}`, n, n))
	}
	*woken = nil
	pull := func(action, text string) string {
		return fmt.Sprintf(`{"action":%q,"sender":{"login":"bob"},"pull_request":{"number":7,"title":"T","body":%q,"user":{"login":"bob"},"html_url":"https://x/pull/7"}`, action, text)
	}
	send("pull_request", pull("opened", "Fixes #2, see #3.\nprefixes #4, closes #99"))
	send("pull_request", pull("edited", "Fixes #2\nResolves: #3"))
	send("issues", `{"action":"edited","sender":{"login":"ann"},"issue":{"number":2,"title":"I","body":"fixes #4","html_url":"https://x/issues/2"}`)
	want := []string{slug + "#2", slug + "#7", slug + "#3", slug + "#7", slug + "#2"}
	if !slices.Equal(*woken, want) {
		t.Fatal(*woken)
	}
	got := factsOf(t, c, 2)
	if len(got) != 3 || got[1].Kind != "pull-request-linked" || got[1].By != "bob" || got[1].Text != "#7 says that it closes this: T" || got[1].Link != "https://x/pull/7" {
		t.Fatal(got)
	}
	if len(factsOf(t, c, 4)) != 1 || len(factsOf(t, c, 99)) != 0 {
		t.Fatal("an issue heard of a pull request that does not close it")
	}
	src := &fakeChanges{items: [][2]string{{"issue", `{"number":8,"title":"U","body":"close #4","state":"open","created_at":"2026-01-06T00:00:00Z","user":{"login":"eve"},"html_url":"https://x/pull/8","pull_request":{}}`}}}
	for range 2 {
		if err := c.CatchUp(t.Context(), src, slug, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	if got := factsOf(t, c, 4); len(got) != 2 || got[1].Quiet {
		t.Fatal(got)
	}
}

// What was recorded before waking failed is not lost, and who was woken is not woken again.
func TestAMissedWakeIsMadeUpFor(t *testing.T) {
	t.Parallel()
	for _, broken := range []int{2, 3, 7} {
		c, woken := newTestChannel(t)
		for _, n := range []int{2, 3} {
			if _, err := c.add(ledger.Matter{Repo: slug, Number: n}, ledger.Fact{ID: "o", Kind: "opened"}, true); err != nil {
				t.Fatal(err)
			}
		}
		wake, fails := c.wake, true
		c.wake = func(m ledger.Matter) error {
			if m.Number == broken && fails {
				fails = false
				return errors.New("the disk is full")
			}
			return wake(m)
		}
		for i := range 3 {
			_, err := c.Receive("pull_request", "guid", []byte(`{"action":"opened","pull_request":{"number":7,"title":"T","body":"Fixes #2, fixes #3","user":{"login":"bob"},"html_url":"https://x/pull/7"},"repository":{"full_name":"nexu-io/looper"}}`), time.Now())
			if (err != nil) != (i == 0) {
				t.Fatal(broken, i, err)
			}
		}
		if want := []string{slug + "#2", slug + "#3", slug + "#7"}; !slices.Equal(*woken, want) {
			t.Error(broken, *woken)
		}
	}
}

func TestAMissedWakeForAnEditedReview(t *testing.T) {
	t.Parallel()
	c, woken := newTestChannel(t)
	send := func(action, body string) error {
		_, err := c.Receive("pull_request_review", "guid "+action, []byte(fmt.Sprintf(`{"action":%q,"review":{"id":2,"state":"commented","body":%q,"submitted_at":"2026-01-05T00:01:00Z","user":{"login":"ann"}},"pull_request":{"number":7},"repository":{"full_name":"nexu-io/looper"}}`, action, body)), time.Now())
		return err
	}
	if err := send("submitted", "fine"); err != nil {
		t.Fatal(err)
	}
	*woken = nil
	wake := c.wake
	c.wake = func(ledger.Matter) error { return errors.New("the disk is full") }
	if err := send("edited", "not fine"); err == nil {
		t.Fatal("not tried again")
	}
	c.wake = wake
	for range 2 {
		if err := send("edited", "not fine"); err != nil {
			t.Fatal(err)
		}
	}
	if len(*woken) != 1 || len(factsOf(t, c, 7)) != 2 {
		t.Fatal(*woken, factsOf(t, c, 7))
	}
}

// Ten issues hear of a pull request, whatever else it names.
func TestOnlyIssuesFromHereCount(t *testing.T) {
	t.Parallel()
	c, _ := newTestChannel(t)
	for n := 1; n <= 11; n++ {
		if _, err := c.add(ledger.Matter{Repo: slug, Number: n}, ledger.Fact{ID: "o", Kind: "opened"}, true); err != nil {
			t.Fatal(err)
		}
	}
	body := strings.Repeat("Fixes other/repo#5\n", 10) + strings.Repeat("Fixes "+slug+"#1\n", 10)
	for n := 2; n <= 11; n++ {
		body += fmt.Sprintf("Fixes #%d\n", n)
	}
	m := ledger.Matter{Repo: slug, Number: 20}
	if _, err := c.add(m, ledger.Fact{ID: "o", Kind: "opened", Link: "https://x/pull/20", Text: "T\n" + body}, false); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 11; n++ {
		if got := len(factsOf(t, c, n)) == 2; got != (n <= 10) {
			t.Errorf("#%d heard of it: %v", n, got)
		}
	}
}

type fakeChanges struct {
	since   []time.Time
	items   [][2]string
	reviews []string
}

func (f *fakeChanges) Changed(_ context.Context, _ string, since time.Time, each func(string, json.RawMessage) error) error {
	f.since = append(f.since, since)
	for _, it := range f.items {
		if err := each(it[0], json.RawMessage(it[1])); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeChanges) Said(ctx context.Context, slug string, number int, each func(string, json.RawMessage) error) error {
	if err := each("issue", json.RawMessage(fmt.Sprintf(`{"number":%d,"title":"T","state":"open","pull_request":{}}`, number))); err != nil {
		return err
	}
	return f.Changed(ctx, slug, time.Time{}, each)
}

func (f *fakeChanges) Reviews(_ context.Context, _ string, _ int, each func(json.RawMessage) error) error {
	for _, it := range f.reviews {
		if err := each(json.RawMessage(it)); err != nil {
			return err
		}
	}
	return nil
}

// Before a merge Looper reads what no event has told it. What it knows already is no news.
func TestHear(t *testing.T) {
	t.Parallel()
	c, woken := newTestChannel(t)
	at := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	if _, err := c.Receive("pull_request", "opened", []byte(`{"action":"opened","sender":{"login":"ann"},"pull_request":{"number":3,"title":"T","html_url":"https://x/pull/3"},"repository":{"full_name":"nexu-io/looper"}}`), at); err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{
		`"comment":{"id":1,"body":"drafted","path":"a.go","line":2,"created_at":"2026-01-05T00:00:00Z","user":{"login":"ann"}}`,
		`"review":{"id":2,"state":"commented","body":"fine","submitted_at":"2026-01-05T00:01:00Z","user":{"login":"ann"}}`,
	} {
		event, action := "pull_request_review_comment", "created"
		if i == 1 {
			event, action = "pull_request_review", "submitted"
		}
		if _, err := c.Receive(event, fmt.Sprint(i), []byte(`{"action":"`+action+`","sender":{"login":"ann"},"pull_request":{"number":3},"repository":{"full_name":"nexu-io/looper"},`+body+`}`), at); err != nil {
			t.Fatal(err)
		}
	}
	src := &fakeChanges{
		items: [][2]string{{"line_comment", `{"id":1,"body":"drafted","path":"a.go","line":2,"pull_request_url":"https://x/pulls/3","created_at":"2026-01-05T00:00:00Z","updated_at":"2026-01-05T00:01:00Z","user":{"login":"ann"}}`}},
		reviews: []string{
			`{"id":2,"state":"COMMENTED","body":"fine","submitted_at":"2026-01-05T00:01:00Z","user":{"login":"ann"}}`,
			`{"id":3,"state":"COMMENTED","body":"long ago","submitted_at":"2026-01-01T00:00:00Z","user":{"login":"ann"}}`,
		},
	}
	*woken = nil
	hear := func() []ledger.Fact {
		t.Helper()
		if err := c.Hear(t.Context(), src, ledger.Matter{Repo: slug, Number: 3}, at); err != nil {
			t.Fatal(err)
		}
		return factsOf(t, c, 3)
	}
	if got := hear(); len(got) != 3 || len(*woken) != 0 {
		t.Fatal(got, *woken)
	}
	src.reviews = append(src.reviews, `{"id":4,"state":"COMMENTED","body":"please wait","submitted_at":"2026-01-05T00:02:00Z","user":{"login":"bob"}}`)
	src.items = append(src.items, [2]string{"comment", `{"id":5,"body":"me too","issue_url":"https://x/issues/3","created_at":"2026-01-05T00:03:00Z","updated_at":"2026-01-05T00:03:00Z","user":{"login":"ann"}}`})
	hear()
	if got := hear(); len(got) != 5 || len(*woken) != 2 {
		t.Fatal(got, *woken)
	}
	// Somebody rewrites a review, and its event comes after we have read it.
	src.reviews[0] = `{"id":2,"state":"DISMISSED","body":"not fine","submitted_at":"2026-01-05T00:01:00Z","user":{"login":"ann"}}`
	hear()
	if _, err := c.Receive("pull_request_review", "late", []byte(`{"action":"edited","sender":{"login":"ann"},"pull_request":{"number":3},"repository":{"full_name":"nexu-io/looper"},"review":{"id":2,"state":"commented","body":"not fine","submitted_at":"2026-01-05T00:01:00Z","user":{"login":"ann"}}}`), at); err != nil {
		t.Fatal(err)
	}
	if got := hear(); len(got) != 6 || len(*woken) != 3 || !slices.ContainsFunc(got, func(f ledger.Fact) bool { return f.Kind == "review-edited" && strings.HasSuffix(f.Text, "not fine") }) {
		t.Fatal(got, *woken)
	}
	// Words that were taken back come again. Its event, late, says nothing new.
	const again = `{"id":2,"state":"DISMISSED","body":"not fine","submitted_at":"2026-01-05T00:01:00Z","user":{"login":"ann"}}`
	for _, now := range []string{strings.Replace(again, "not fine", "fine", 1), again} {
		src.reviews[0] = now
		hear()
	}
	if _, err := c.Receive("pull_request_review", "again", []byte(`{"action":"edited","sender":{"login":"ann"},"pull_request":{"number":3},"repository":{"full_name":"nexu-io/looper"},"review":`+again+`}`), at); err != nil {
		t.Fatal(err)
	}
	if got := hear(); len(got) != 8 || len(*woken) != 5 || !strings.HasSuffix(got[7].Text, "\nnot fine") {
		t.Fatal(got, *woken)
	}
}

func TestCatchUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c, woken := newTestChannel(t)
	boundary := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	const old = `{"number":3,"title":"Old","body":"b","state":"closed","closed_at":"2026-01-02T00:00:00Z","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","user":{"login":"ann"},"pull_request":{"merged_at":"2026-01-02T00:00:00Z"}}`
	const edited = `{"id":5,"body":"words","issue_url":"https://x/issues/3","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T09:00:00Z","user":{"login":"bob"}}`
	src := &fakeChanges{items: [][2]string{
		{"issue", old},
		{"issue", `{"number":4,"title":"Four","body":"","state":"closed","closed_at":"2026-01-02T00:00:00Z","created_at":"2026-01-01T00:00:00Z","user":{"login":"ann"}}`},
		{"comment", edited},
		{"line_comment", `{"id":5,"body":"why","path":"a.go","line":2,"pull_request_url":"https://x/pulls/3","created_at":"2026-01-01T00:00:00Z","user":{"login":"bob"}}`},
		// Written while the history was being read; its own event comes later.
		{"comment", `{"id":7,"body":"just now","issue_url":"https://x/issues/3","created_at":"2026-01-05T00:01:00Z","updated_at":"2026-01-05T00:01:00Z","user":{"login":"bob"}}`},
	}}
	kinds := func(n int) (out []string) {
		for _, f := range factsOf(t, c, n) {
			out = append(out, fmt.Sprintf("%s %v", f.Kind, f.Quiet))
		}
		return out
	}
	if err := c.CatchUp(ctx, src, slug, boundary); err != nil {
		t.Fatal(err)
	}
	want := []string{"opened true", "merged true", "comment-edited true", "line-comment true", "comment false"}
	if got := kinds(3); !slices.Equal(got, want) || !slices.Equal(*woken, []string{slug + "#3"}) {
		t.Fatal(got, *woken)
	}
	// Later: the same things again, and what no event told us.
	src.items = append([][2]string{src.items[0], src.items[2]},
		[2]string{"comment", `{"id":6,"body":"missed","issue_url":"https://x/issues/3","created_at":"2026-01-01T00:00:00Z","user":{"login":"bob"}}`},
		[2]string{"issue", `{"number":4,"title":"Four, again","body":"","state":"open","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-06T00:00:00Z","user":{"login":"ann"}}`})
	for range 2 {
		if err := c.CatchUp(ctx, src, slug, boundary); err != nil {
			t.Fatal(err)
		}
	}
	if got := kinds(3); !slices.Equal(got, append(want, "comment false")) {
		t.Fatal(got)
	}
	if got := kinds(4); !slices.Equal(got, []string{"opened true", "closed true", "edited false", "reopened false"}) || len(*woken) != 4 {
		t.Fatal(got, *woken)
	}
	if !src.since[0].IsZero() || time.Since(src.since[1]) > 2*time.Hour {
		t.Fatal(src.since)
	}
	if at, _, err := c.caughtUpAt(slug); err != nil || time.Since(at) > time.Minute {
		t.Fatal("a restart would read it all again", at, err)
	}
	c.repos[slug] = "next"
	if at, _, err := c.caughtUpAt(slug); err != nil || !at.IsZero() {
		t.Fatal("the history of another branch was never read", at, err)
	}
}

// What reviewers said before Looper came is history too: it must know it, and wake nobody.
func TestCatchUpReadsOldReviews(t *testing.T) {
	t.Parallel()
	c, woken := newTestChannel(t)
	src := &fakeChanges{
		items: [][2]string{
			{"issue", `{"number":3,"title":"Open","state":"open","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","user":{"login":"ann"},"pull_request":{}}`},
			{"issue", `{"number":4,"title":"An issue","state":"open","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","user":{"login":"ann"}}`},
		},
		reviews: []string{`{"id":2,"state":"COMMENTED","body":"fix this first","submitted_at":"2026-01-02T00:00:00Z","user":{"login":"bob"}}`},
	}
	for range 2 {
		if err := c.CatchUp(t.Context(), src, slug, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	got := factsOf(t, c, 3)
	if len(got) != 2 || got[1].Text != "commented\nfix this first" || got[1].By != "bob" || !got[1].Quiet || len(factsOf(t, c, 4)) != 1 || len(*woken) != 0 {
		t.Fatal(got, *woken)
	}
}

// The checks of code a review ran are passed over where reviews run code, and nowhere else.
func TestChecksOfCodeAReviewRan(t *testing.T) {
	t.Parallel()
	for runIn, want := range map[string]int{slug: 0, "nexu-io/other": 2, "": 2} {
		c, woken := newTestChannel(t)
		c.runIn = runIn
		for event, check := range map[string]string{
			"check_run":   `{"status":"completed","conclusion":"failure","check_suite":{"head_branch":"run-code"},"pull_requests":[{"number":7}]}`,
			"check_suite": `{"status":"completed","conclusion":"failure","head_branch":"run-code","pull_requests":[{"number":7}]}`,
		} {
			if _, err := c.Receive(event, event, fmt.Appendf(nil, `{"action":"completed",%q:%s,"repository":{"full_name":%q}}`, event, check, slug), time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		if got := len(factsOf(t, c, 7)); got != want || len(*woken) != want {
			t.Errorf("run in %q: %d facts, woken %v, want %d", runIn, got, *woken, want)
		}
	}
}

// What checks and pull requests already say wakes nobody, and the queue's own branches are passed on.
func TestEventsThatRepeatOthers(t *testing.T) {
	t.Parallel()
	c, woken := newTestChannel(t)
	var pushed []string
	c.pushed = func(repo, ref, sha, by string) error {
		pushed = append(pushed, strings.Join([]string{repo, ref, sha, by}, " "))
		return nil
	}
	for i, e := range []struct{ event, body string }{
		{"push", `{"ref":"refs/heads/feat/x","after":"a","sender":{"login":"ann"}`},
		{"push", `{"ref":"refs/heads/gh-readonly-queue/main/pr-7-abc","after":"b","sender":{"login":"github-merge-queue[bot]"}`},
		{"check_run", `{"action":"completed","sender":{"login":"ann"},"check_run":{"name":"Looper","status":"completed","conclusion":"success","app":{"slug":"looper"},"pull_requests":[]}`},
	} {
		if _, err := c.Receive(e.event, fmt.Sprint(i), []byte(e.body+`,"repository":{"full_name":"nexu-io/looper","default_branch":"main"}}`), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if len(*woken) != 0 || len(factsOf(t, c, 0)) != 2 {
		t.Errorf("woken %v, facts %+v", *woken, factsOf(t, c, 0))
	}
	if want := []string{"nexu-io/looper refs/heads/feat/x a ann", "nexu-io/looper refs/heads/gh-readonly-queue/main/pr-7-abc b github-merge-queue[bot]"}; !slices.Equal(pushed, want) {
		t.Errorf("passed on %q", pushed)
	}
	c.pushed = func(string, string, string, string) error { return errors.New("502") }
	if _, err := c.Receive("push", "z", []byte(`{"ref":"refs/heads/x","repository":{"full_name":"nexu-io/looper"}}`), time.Now()); err == nil {
		t.Error("a failure was forgotten instead of tried again")
	}
}

// A failed check is recorded with its reason, and not before GitHub could be asked for it.
func TestAFailedCheckSaysWhy(t *testing.T) {
	t.Parallel()
	c, _ := newTestChannel(t)
	down := errors.New("502")
	c.why = func(repo string, check int64) (string, error) {
		return fmt.Sprintf("%s %d timed out", repo, check), down
	}
	receive := func(conclusion string) error {
		_, err := c.Receive("check_run", conclusion, fmt.Appendf(nil, `{"action":"completed","check_run":{"id":5,"name":"test","status":"completed","conclusion":%q},"repository":{"full_name":%q}}`, conclusion, slug), time.Now())
		return err
	}
	if err := receive("failure"); !errors.Is(err, down) || len(factsOf(t, c, 0)) != 0 {
		t.Fatal(err, factsOf(t, c, 0))
	}
	down = nil
	if err := errors.Join(receive("failure"), receive("success")); err != nil {
		t.Fatal(err)
	}
	got := factsOf(t, c, 0)
	if len(got) != 2 || got[0].Text != "check_run test completed failure\n"+slug+" 5 timed out" || strings.Contains(got[1].Text, "timed out") {
		t.Fatal(got)
	}
}
