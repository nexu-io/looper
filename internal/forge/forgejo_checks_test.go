package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestForgejoCommitChecksUseCombinedStatusSinglePage(t *testing.T) {
	t.Parallel()
	statusRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token super-secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/api/v1/repos/acme/looper/commits/head/status":
			statusRequests++
			if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("limit") != "50" {
				t.Errorf("combined status query = %s, want page=1&limit=50", r.URL.RawQuery)
			}
			w.Header().Set("X-Total-Count", "2")
			_, _ = w.Write([]byte(`{"state":"failure","sha":"head","total_count":2,"statuses":[{"id":4,"context":"unit","status":"success"},{"id":3,"context":"lint","status":"failure","description":"lint failed in app.go","target_url":"https://ci.test/lint"}]}`))
		case "/api/v1/repos/acme/looper/actions/runs":
			if r.URL.Query().Get("head_sha") != "head" || r.URL.Query().Get("event") != "" {
				t.Errorf("action query = %s", r.URL.RawQuery)
			}
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", `</api/v1/repos/acme/looper/actions/runs?page=2>; rel="next"`)
				_, _ = w.Write([]byte(`{"workflow_runs":[{"id":100,"index_in_repo":9,"workflow_id":"ci.yml","commit_sha":"head","status":"success","event":"push","prettyref":"feature","html_url":"https://forge.test/actions/runs/9"},{"id":200,"workflow_id":"other.yml","commit_sha":"another-head","status":"failure"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"workflow_runs":[{"id":99,"workflow_id":"ci.yml","commit_sha":"head","status":"failure","event":"push","prettyref":"feature"},{"id":98,"workflow_id":"deploy.yml","commit_sha":"head","status":"failure","event":"push","prettyref":"feature","title":"Deploy failed","html_url":"https://forge.test/actions/runs/8"}]}`))
			}
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	checks, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
	if err != nil {
		t.Fatal(err)
	}
	if statusRequests != 1 {
		t.Fatalf("combined status requests = %d, want 1", statusRequests)
	}
	if len(checks) != 4 {
		t.Fatalf("checks = %#v, want current status per context/workflow", checks)
	}
	if checks[0].Name != "ci.yml" || checks[0].State != "SUCCESS" || checks[0].ActionRunID != 100 {
		t.Errorf("action rerun = %#v, want success and API ID 100, not display index 9", checks[0])
	}
	if checks[1].Name != "deploy.yml" || checks[1].State != "FAILURE" || checks[1].Description != "Deploy failed" {
		t.Errorf("failed action = %#v", checks[1])
	}
	if checks[2].Name != "lint" || checks[2].URL != "https://ci.test/lint" || checks[2].Description != "lint failed in app.go" {
		t.Errorf("external failure diagnostics = %#v", checks[2])
	}
	if checks[3].Name != "unit" || checks[3].State != "SUCCESS" {
		t.Errorf("status rerun = %#v, historical failure must not remain actionable", checks[3])
	}
}

func TestForgejoCommitChecksPaginatesCombinedStatusAcrossPages(t *testing.T) {
	t.Parallel()
	const totalContexts = 65

	t.Run("with X-Total-Count header", func(t *testing.T) {
		t.Parallel()
		statusRequests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/repos/acme/looper/commits/head/status":
				statusRequests++
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				start := (page - 1) * 50
				end := start + 50
				if end > totalContexts {
					end = totalContexts
				}
				statuses := make([]forgejoCommitStatus, 0, max(0, end-start))
				for i := start; i < end; i++ {
					statuses = append(statuses, forgejoCommitStatus{
						ID:      int64(i + 1),
						Context: fmt.Sprintf("ctx-%02d", i),
						Status:  "success",
					})
				}
				if len(statuses) == 0 {
					_ = json.NewEncoder(w).Encode(forgejoCombinedCommitStatus{})
					return
				}
				// Match Forgejo: X-Total-Count holds total unique contexts while
				// JSON total_count holds the page length.
				w.Header().Set("X-Total-Count", strconv.Itoa(totalContexts))
				_ = json.NewEncoder(w).Encode(forgejoCombinedCommitStatus{
					State:      "success",
					TotalCount: len(statuses),
					Statuses:   statuses,
				})
			case "/api/v1/repos/acme/looper/actions/runs":
				_, _ = w.Write([]byte(`{"workflow_runs":[],"total_count":0}`))
			default:
				t.Errorf("unexpected request %s", r.URL)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		checks, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
		if err != nil {
			t.Fatal(err)
		}
		if statusRequests != 2 {
			t.Fatalf("combined status requests = %d, want 2", statusRequests)
		}
		if len(checks) != totalContexts {
			t.Fatalf("len(checks) = %d, want %d", len(checks), totalContexts)
		}
		if checks[0].Name != "ctx-00" || checks[totalContexts-1].Name != fmt.Sprintf("ctx-%02d", totalContexts-1) {
			t.Errorf("checks bounds = (%q, %q)", checks[0].Name, checks[totalContexts-1].Name)
		}
	})

	t.Run("exact full single page with X-Total-Count stops in one request", func(t *testing.T) {
		t.Parallel()
		statusRequests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/repos/acme/looper/commits/head/status":
				statusRequests++
				statuses := make([]forgejoCommitStatus, 50)
				for i := range statuses {
					statuses[i] = forgejoCommitStatus{ID: int64(i + 1), Context: fmt.Sprintf("ctx-%02d", i), Status: "success"}
				}
				w.Header().Set("X-Total-Count", "50")
				_ = json.NewEncoder(w).Encode(forgejoCombinedCommitStatus{
					State:      "success",
					TotalCount: len(statuses),
					Statuses:   statuses,
				})
			case "/api/v1/repos/acme/looper/actions/runs":
				_, _ = w.Write([]byte(`{"workflow_runs":[],"total_count":0}`))
			default:
				t.Errorf("unexpected request %s", r.URL)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		checks, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
		if err != nil {
			t.Fatal(err)
		}
		if statusRequests != 1 {
			t.Fatalf("combined status requests = %d, want 1", statusRequests)
		}
		if len(checks) != 50 {
			t.Fatalf("len(checks) = %d, want 50", len(checks))
		}
	})

	t.Run("without X-Total-Count header paginates until short page and keeps highest ID", func(t *testing.T) {
		t.Parallel()
		statusRequests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/repos/acme/looper/commits/head/status":
				statusRequests++
				page := r.URL.Query().Get("page")
				switch page {
				case "1":
					statuses := make([]forgejoCommitStatus, 50)
					for i := range statuses {
						statuses[i] = forgejoCommitStatus{ID: int64(i + 10), Context: fmt.Sprintf("ctx-%02d", i), Status: "success"}
					}
					statuses[0] = forgejoCommitStatus{ID: 100, Context: "ctx-00", Status: "success"}
					_ = json.NewEncoder(w).Encode(forgejoCombinedCommitStatus{State: "success", TotalCount: 50, Statuses: statuses})
				case "2":
					// Simulate an overlapping lower-ID duplicate for ctx-00 due to concurrent write shift plus one new context.
					statuses := []forgejoCommitStatus{
						{ID: 5, Context: "ctx-00", Status: "failure"},
						{ID: 60, Context: "ctx-50", Status: "failure", Description: "failed check"},
					}
					_ = json.NewEncoder(w).Encode(forgejoCombinedCommitStatus{State: "failure", TotalCount: 2, Statuses: statuses})
				default:
					t.Errorf("unexpected page %q", page)
					_ = json.NewEncoder(w).Encode(forgejoCombinedCommitStatus{})
				}
			case "/api/v1/repos/acme/looper/actions/runs":
				_, _ = w.Write([]byte(`{"workflow_runs":[],"total_count":0}`))
			default:
				t.Errorf("unexpected request %s", r.URL)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		checks, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
		if err != nil {
			t.Fatal(err)
		}
		if statusRequests != 2 {
			t.Fatalf("combined status requests = %d, want 2", statusRequests)
		}
		if len(checks) != 51 {
			t.Fatalf("len(checks) = %d, want 51", len(checks))
		}
		if checks[0].Name != "ctx-00" || checks[0].ID != 100 || checks[0].State != "SUCCESS" {
			t.Errorf("ctx-00 = %#v, want highest ID 100 SUCCESS", checks[0])
		}
		if checks[50].Name != "ctx-50" || checks[50].State != "FAILURE" || checks[50].Description != "failed check" {
			t.Errorf("ctx-50 = %#v, want FAILURE", checks[50])
		}
	})

	t.Run("bounded page cap stops runaway pagination", func(t *testing.T) {
		t.Parallel()
		statusRequests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/repos/acme/looper/commits/head/status":
				statusRequests++
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				statuses := make([]forgejoCommitStatus, 50)
				for i := range statuses {
					idx := (page-1)*50 + i
					statuses[i] = forgejoCommitStatus{ID: int64(idx + 1), Context: fmt.Sprintf("ctx-%04d", idx), Status: "success"}
				}
				w.Header().Set("X-Total-Count", "50000")
				_ = json.NewEncoder(w).Encode(forgejoCombinedCommitStatus{State: "success", TotalCount: len(statuses), Statuses: statuses})
			case "/api/v1/repos/acme/looper/actions/runs":
				_, _ = w.Write([]byte(`{"workflow_runs":[],"total_count":0}`))
			default:
				t.Errorf("unexpected request %s", r.URL)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		_, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
		if err == nil || !strings.Contains(err.Error(), "exceeded") {
			t.Fatalf("error = %v, want page cap error", err)
		}
		if statusRequests != forgejoCombinedStatusMaxPages {
			t.Fatalf("combined status requests = %d, want cap %d", statusRequests, forgejoCombinedStatusMaxPages)
		}
	})
}

func TestForgejoCommitChecksEmptyAndStatusErrors(t *testing.T) {
	t.Parallel()

	t.Run("empty combined status returns no checks in one request", func(t *testing.T) {
		t.Parallel()
		statusRequests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/repos/acme/looper/commits/unknown-sha/status":
				statusRequests++
				// Forgejo returns HTTP 200 with an empty CombinedStatus (statuses: null)
				// when a SHA has no statuses or does not exist.
				_, _ = w.Write([]byte(`{"state":"","sha":"","total_count":0,"statuses":null}`))
			case "/api/v1/repos/acme/looper/actions/runs":
				_, _ = w.Write([]byte(`{"workflow_runs":[],"total_count":0}`))
			default:
				t.Errorf("unexpected request %s", r.URL)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		checks, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "unknown-sha")
		if err != nil {
			t.Fatalf("ListCommitChecks error = %v", err)
		}
		if statusRequests != 1 {
			t.Fatalf("combined status requests = %d, want 1", statusRequests)
		}
		if len(checks) != 0 {
			t.Fatalf("checks = %#v, want empty", checks)
		}
	})

	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run("combined status HTTP "+strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"message":"error"}`))
			}))
			defer server.Close()

			_, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
			var httpErr *ForgejoHTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != code {
				t.Fatalf("error = %v, want HTTP %d", err, code)
			}
		})
	}

	t.Run("invalid JSON returns decode error", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not-json`))
		}))
		defer server.Close()

		_, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
		if err == nil || !strings.Contains(err.Error(), "decode combined commit status") {
			t.Fatalf("error = %v, want decode error", err)
		}
	})
}

func TestForgejoCommitChecksDoNotHidePermissionOrTransportErrors(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "/commits/") && strings.HasSuffix(r.URL.Path, "/status") {
					w.Header().Set("X-Total-Count", "1")
					_, _ = w.Write([]byte(`{"state":"failure","total_count":1,"statuses":[{"id":1,"context":"unit","status":"failure"}]}`))
					return
				}
				w.WriteHeader(code)
			}))
			defer server.Close()
			checks, err := newForgejoTestClient(t, server.URL).ListCommitChecks(context.Background(), "head")
			if code == http.StatusNotFound || code == http.StatusMethodNotAllowed {
				if err != nil || len(checks) != 1 || checks[0].State != "FAILURE" {
					t.Fatalf("checks = %#v, %v; unavailable Actions must preserve external checks", checks, err)
				}
				return
			}
			var httpErr *ForgejoHTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != code {
				t.Fatalf("error = %v, want HTTP %d", err, code)
			}
		})
	}
}

func TestForgejoPullRequestRetainsUnknownMergeability(t *testing.T) {
	t.Parallel()
	no, yes := false, true
	for _, mergeable := range []*bool{nil, &no, &yes} {
		got := convertPullRequest(forgejoPullRequest{State: "open", Mergeable: mergeable}).Mergeable
		if got != mergeable {
			t.Fatalf("Mergeable = %v, want original tri-state %v", got, mergeable)
		}
	}
}

func TestForgejoCreateCommitStatus(t *testing.T) {
	t.Parallel()
	var got recordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = recordedRequest{Method: r.Method, Path: r.URL.Path, Body: string(body)}
		writeJSON(t, w, http.StatusCreated, map[string]any{"id": 1, "status": "success", "context": "looper/review"})
	}))
	defer server.Close()
	client, err := NewForgejoClient(RepositoryRef{ProviderID: "fj", Kind: ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"}, "token")
	if err != nil {
		t.Fatalf("NewForgejoClient() error = %v", err)
	}
	if err := client.CreateCommitStatus(context.Background(), " abc123 ", "success", "looper/review", "Looper review: clean", ""); err != nil {
		t.Fatalf("CreateCommitStatus() error = %v", err)
	}
	if got.Method != http.MethodPost || got.Path != "/api/v1/repos/acme/looper/statuses/abc123" {
		t.Fatalf("request = %s %s, want POST /api/v1/repos/acme/looper/statuses/abc123", got.Method, got.Path)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(got.Body), &payload); err != nil {
		t.Fatalf("payload %q: %v", got.Body, err)
	}
	if payload["state"] != "success" || payload["context"] != "looper/review" || payload["description"] != "Looper review: clean" {
		t.Fatalf("payload = %#v", payload)
	}
	if _, ok := payload["target_url"]; ok {
		t.Fatalf("payload = %#v, want no empty target_url", payload)
	}
	if err := client.CreateCommitStatus(context.Background(), "", "success", "looper/review", "", ""); err == nil {
		t.Fatal("CreateCommitStatus() error = nil, want missing SHA error")
	}
}
