package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
)

// Reads for a review end when GitHub refuses for good, and are tried again when it is only down.
func TestRefusedReadsAreFinal(t *testing.T) {
	for status, want := range map[int]bool{403: true, 404: true, 408: false, 409: false, 500: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		c, err := ghclient.NewClient(t.Context(), ghclient.ClientConfig{Token: "t", BaseURL: srv.URL + "/"})
		if err != nil {
			t.Fatal(err)
		}
		w := world{Client: c}
		_, meta := w.FetchPRMetadata(t.Context(), "o", "r", 1)
		_, diff := w.FetchPRDiff(t.Context(), "o", "r", 1)
		_, state := w.State(t.Context(), ledger.Matter{Repo: "o/r", Number: 1})
		for i, err := range []error{meta, diff, state} {
			if err == nil || errors.Is(err, loop.ErrFinal) != want {
				t.Errorf("%d, read %d: %v", status, i, err)
			}
		}
		srv.Close()
	}
}
