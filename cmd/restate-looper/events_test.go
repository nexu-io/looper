package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	ghclient "restate-looper/internal/github"
)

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
	return json.RawMessage(fmt.Sprintf(`{"action":"opened","pull_request":{"number":%d,"head":{"sha":"abc"}},"repository":{"full_name":"nexu-io/looper"}}`, id)), nil
}

func TestDeliveryPullerFiltersRetriesAndResumes(t *testing.T) {
	t.Parallel()
	down := false
	var keys []string
	restate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		keys = append(keys, r.Header.Get("idempotency-key"))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer restate.Close()

	ctx := context.Background()
	t0 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	cursor := filepath.Join(t.TempDir(), "cursor")
	src := &fakeDeliveries{all: []ghclient.Delivery{
		{ID: 1, GUID: "before-first-run", Event: "pull_request", Action: "opened", RepoID: 7, DeliveredAt: t0.Add(-time.Second)},
	}}
	fwd := newEventForwarder(restate.URL)
	open := func() *deliveryPuller {
		p, err := newDeliveryPuller(src, fwd, map[int64]bool{7: true}, cursor, t0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := open()
	if n, err := p.Poll(ctx, t0); err != nil || n != 0 {
		t.Fatalf("first run must not replay history: n=%d err=%v", n, err)
	}

	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	src.all = append(src.all,
		ghclient.Delivery{ID: 2, GUID: "other-repo", Event: "pull_request", Action: "opened", RepoID: 8, DeliveredAt: at(1)},
		ghclient.Delivery{ID: 3, GUID: "want-closed", Event: "pull_request", Action: "closed", RepoID: 7, DeliveredAt: at(1)},
		ghclient.Delivery{ID: 40, GUID: "no-payload", Event: "pull_request", Action: "opened", RepoID: 7, DeliveredAt: at(1)},
		ghclient.Delivery{ID: 4, GUID: "want-a", Event: "pull_request", Action: "opened", RepoID: 7, DeliveredAt: at(1)},
		ghclient.Delivery{ID: 5, GUID: "want-b", Event: "pull_request", Action: "synchronize", RepoID: 7, DeliveredAt: at(10)},
	)
	down = true
	if _, err := p.Poll(ctx, at(11)); err == nil {
		t.Fatal("expected an error while Restate is down")
	}

	// A new process resumes from the saved cursor and delivers what was missed.
	down = false
	p = open()
	if n, err := p.Poll(ctx, at(12)); err != nil || n != 3 {
		t.Fatalf("resume: n=%d err=%v", n, err)
	}
	if n, err := p.Poll(ctx, at(13)); err != nil || n != 0 {
		t.Fatalf("already seen events were sent again: n=%d err=%v", n, err)
	}
	if fmt.Sprint(keys) != "[want-closed want-a want-b]" {
		t.Fatalf("unexpected events: %v", keys)
	}
}

func TestLocalServiceURL(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		":9080":          "http://127.0.0.1:9080",
		"0.0.0.0:9080":   "http://127.0.0.1:9080",
		"[::]:9080":      "http://127.0.0.1:9080",
		"10.0.0.5:9080":  "http://10.0.0.5:9080",
		"127.0.0.1:9080": "http://127.0.0.1:9080",
	} {
		if got, err := localServiceURL(in); err != nil || got != want {
			t.Errorf("localServiceURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestToSignalKeepsTheNewestWordsAndRole(t *testing.T) {
	t.Parallel()
	var p eventPayload
	raw := `{"action":"created","sender":{"login":"ann"},"issue":{"number":5,"title":"Crash","author_association":"NONE"},"comment":{"body":"still broken","author_association":"MEMBER"}}`
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	s := toSignal("issue_comment", "g", p, time.Now())
	if s.Number != 5 || s.Text != "still broken" || s.Association != "MEMBER" || s.Sender != "ann" {
		t.Fatalf("comment signal: %+v", s)
	}
	p = eventPayload{}
	if err := json.Unmarshal([]byte(`{"action":"completed","check_run":{"name":"CI","status":"completed","conclusion":"failure","pull_requests":[{"number":9}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	if s = toSignal("check_run", "g", p, time.Now()); s.Number != 9 || s.Text != "CI completed failure" {
		t.Fatalf("check signal: %+v", s)
	}
}
