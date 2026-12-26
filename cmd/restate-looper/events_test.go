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
	return json.RawMessage(fmt.Sprintf(`{"action":"opened","pull_request":{"number":%d,"head":{"sha":"abc"}},"repository":{"name":"looper","owner":{"login":"nexu-io"}}}`, id)), nil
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
	fwd := newEventForwarder(restate.URL, "p")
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
		ghclient.Delivery{ID: 3, GUID: "closed", Event: "pull_request", Action: "closed", RepoID: 7, DeliveredAt: at(1)},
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
	if n, err := p.Poll(ctx, at(12)); err != nil || n != 2 {
		t.Fatalf("resume: n=%d err=%v", n, err)
	}
	if n, err := p.Poll(ctx, at(13)); err != nil || n != 0 {
		t.Fatalf("already seen events were sent again: n=%d err=%v", n, err)
	}
	if fmt.Sprint(keys) != "[want-a want-b]" {
		t.Fatalf("unexpected events: %v", keys)
	}
}
