package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunCode(t *testing.T) {
	var hub *httptest.Server
	asked, looks := "", 0
	hub = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/repos/o/r/actions/") {
		case "/repos/x/y":
			_, _ = io.WriteString(w, `{"private":false}`)
		case "/repos/x/private":
			_, _ = io.WriteString(w, `{"private":true}`)
		case "/repos/x/unknown":
			_, _ = io.WriteString(w, `{}`)
		case "/repos/x/gone":
			http.NotFound(w, r)
		case "workflows/run-code.yml/dispatches":
			raw, _ := io.ReadAll(r.Body)
			asked = string(raw)
			_, _ = io.WriteString(w, `{"workflow_run_id":5}`)
		case "runs/5/jobs":
			if looks++; looks < 2 {
				_, _ = io.WriteString(w, `{"jobs":[{"id":6,"status":"in_progress"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"jobs":[{"id":6,"status":"completed","conclusion":"failure"}]}`)
		case "jobs/6/logs":
			http.Redirect(w, r, hub.URL+"/log", http.StatusFound)
		default:
			at := "2026-12-26T14:26:22.3008910Z "
			_, _ = io.WriteString(w, "\ufeff"+at+"##[group]Runner\n"+at+"##[endgroup]\n"+at+"##[group]Run git init -q\n"+at+"  SCRIPT: echo hi\nexit 1\n"+at+"##[endgroup]\n"+at+"hi\n"+at+"##[error]Process completed with exit code 1.\n"+at+"Cleaning up orphan processes\n")
		}
	}))
	defer hub.Close()
	c, err := NewClient(ClientConfig{BaseURL: hub.URL, RunIn: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	c.runPoll = time.Millisecond
	got, err := c.RunCode(t.Context(), "x/y", 42, "abc", "main", "echo hi\nexit 1")
	if want := "hi\n##[error]Process completed with exit code 1.\n[ended: failure]"; err != nil || got != want {
		t.Errorf("%q %v", got, err)
	}
	for _, part := range []string{`"ref":"run-code"`, `"repository":"x/y"`, `"commit":"abc"`, `"base":"main"`, `"script":"echo hi\nexit 1"`} {
		if !strings.Contains(asked, part) {
			t.Errorf("no %s in %s", part, asked)
		}
	}

	// The logs may be public, and a fix is part of its script.
	for _, slug := range []string{"x/private", "x/unknown", "x/gone"} {
		asked = ""
		if _, err := c.RunCode(t.Context(), slug, 42, "abc", "main", "echo secret"); err == nil || asked != "" {
			t.Errorf("%s was sent elsewhere: %q %v", slug, asked, err)
		}
	}

	// Another branch may have secrets, or share its cache with others.
	for path, ref := range map[string]string{
		"repos/o/r/actions/workflows/run-code.yml/dispatches": "main", "repos/o/r/actions/workflows/release.yml/dispatches": "run-code", "repos/o/other/actions/workflows/run-code.yml/dispatches": "run-code",
	} {
		req, _ := c.writeGH.NewRequest(http.MethodPost, path, map[string]string{"ref": ref})
		if _, err := c.writeGH.Do(t.Context(), req, nil); !errors.Is(err, ErrWriteBlocked) {
			t.Errorf("%s on %s: %v", path, ref, err)
		}
	}
	none, _ := NewClient(ClientConfig{BaseURL: hub.URL})
	if _, err := none.RunCode(t.Context(), "x/y", 42, "abc", "main", ""); err == nil {
		t.Error("ran without a repository to run in")
	}
}

func TestPrintedLeavesOutTheMiddle(t *testing.T) {
	if got := printed("first" + strings.Repeat("x", 50000) + "last"); len(got) > 25000 || !strings.HasPrefix(got, "first") || !strings.HasSuffix(got, "last") {
		t.Error(len(got))
	}
}

// Use a fake clock so even a stuck run can reach the review deadline.
func TestRunCodeWait(t *testing.T) {
	for _, tc := range []struct {
		name                string
		dispatches, cancels int
		want                string
	}{
		{"no jobs", 2, 1, "fresh"},
		{"queued then running", 1, 0, "fresh"},
		{"both queued", 2, 2, "no evidence"},
		{"cancel conflicts", 2, 2, "did not observe"},
		{"slow poll", 2, 2, "no evidence"},
		{"streaming log", 1, 0, "fresh"},
		{"stalled log", 1, 0, "fresh"},
		{"long job", 1, 0, "fresh"},
		{"read errors", 1, 0, "fresh"},
		{"persistent error", 1, 0, "look at run"},
		{"dispatch error", 1, 0, "start a machine"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 45*time.Minute)
				defer cancel()
				var dispatched, canceled int
				var sent time.Time
				reads := map[string]int{}
				old := http.DefaultTransport
				defer func() { http.DefaultTransport = old }()
				http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
					w := httptest.NewRecorder()
					path := strings.TrimPrefix(r.URL.Path, "/repos/o/r/actions/")
					reads[path]++
					switch path {
					case "/repos/x/y":
						fmt.Fprint(w, `{"private":false}`)
					case "workflows/run-code.yml/dispatches":
						dispatched++
						sent = time.Now()
						if tc.name == "dispatch error" {
							return nil, syscall.ECONNRESET
						}
						fmt.Fprintf(w, `{"workflow_run_id":%d}`, dispatched)
					case fmt.Sprintf("runs/%d/cancel", dispatched):
						if r.Method != "POST" || time.Since(sent) < time.Minute || time.Since(sent) > 4*time.Minute {
							t.Fatalf("unexpected cancel after %v", time.Since(sent))
						}
						canceled++
						if tc.name == "slow poll" && time.Since(sent) != 2*time.Minute {
							t.Errorf("cancel after %v", time.Since(sent))
						}
						if tc.name == "no jobs" || tc.name == "cancel conflicts" {
							w.WriteHeader(409)
						} else {
							w.WriteHeader(202)
						}
					case fmt.Sprintf("runs/%d/jobs", dispatched):
						switch {
						case tc.name == "no jobs" && dispatched == 1:
							fmt.Fprint(w, `{"jobs":[]}`)
						case tc.name == "slow poll" && time.Since(sent) >= 110*time.Second:
							<-r.Context().Done()
							return nil, r.Context().Err()
						case tc.name == "slow poll" || tc.name == "cancel conflicts" || tc.name == "both queued" || tc.name == "queued then running" && reads[path] < 3:
							fmt.Fprint(w, `{"jobs":[{"id":7,"status":"queued","started_at":"2026-12-28T00:00:00Z"}]}`)
						case tc.name == "long job" && time.Since(sent) < 6*time.Minute:
							fmt.Fprint(w, `{"jobs":[{"id":7,"status":"in_progress"}]}`)
						case tc.name == "persistent error" || tc.name == "read errors" && reads[path] == 1:
							return nil, syscall.ECONNRESET
						default:
							fmt.Fprint(w, `{"jobs":[{"id":7,"status":"completed","conclusion":"success"}]}`)
						}
					case "jobs/7/logs":
						if tc.name == "read errors" && reads[path] == 1 {
							return nil, context.DeadlineExceeded
						}
						w.Header().Set("Location", "https://logs.example/output")
						w.WriteHeader(302)
					case "/output":
						if tc.name == "read errors" && reads[path] == 1 {
							return nil, io.ErrUnexpectedEOF
						}
						if tc.name == "streaming log" || tc.name == "stalled log" && reads[path] == 1 {
							resp := w.Result()
							resp.Body = &slowLog{ctx: r.Context(), stalled: tc.name == "stalled log"}
							return resp, nil
						}
						fmt.Fprint(w, "fresh")
					default:
						t.Fatalf("unexpected request %s", path)
					}
					return w.Result(), nil
				})
				c, err := NewClient(ClientConfig{RunIn: "o/r"})
				if err != nil {
					t.Fatal(err)
				}
				got, err := c.RunCode(ctx, "x/y", 42, "abc", "main", "echo hi")
				if tc.name == "streaming log" && reads["/output"] != 1 || tc.name == "stalled log" && reads["/output"] != 2 {
					t.Errorf("log downloads: %d", reads["/output"])
				}
				// go-github replaces the 409 body. Let the HTTP client timer expire in fake time.
				time.Sleep(31 * time.Second)
				if dispatched != tc.dispatches || canceled != tc.cancels || !strings.Contains(fmt.Sprint(got, err), tc.want) {
					t.Fatalf("dispatches=%d cancels=%d result=%q err=%v", dispatched, canceled, got, err)
				}
				if tc.name == "persistent error" && reads["runs/1/jobs"] != 3 {
					t.Fatal(reads)
				}
			})
		})
	}
}

func TestCancelRunGuard(t *testing.T) {
	guard := actGuardTransport{runIn: "o/r", repos: []string{"o/r", "o/other"}}
	ctx := context.WithValue(t.Context(), cancelRunKey{}, int64(5))
	for _, tc := range []struct {
		ctx          context.Context
		method, repo string
		id           int
		allow        bool
	}{
		{ctx, "POST", "o/r", 5, true},
		{t.Context(), "POST", "o/r", 5, false},
		{ctx, "POST", "o/other", 5, false},
		{ctx, "POST", "o/r", 6, false},
		{ctx, "DELETE", "o/r", 5, false},
	} {
		req, err := http.NewRequestWithContext(tc.ctx, tc.method, fmt.Sprintf("/repos/%s/actions/runs/%d/cancel", tc.repo, tc.id), nil)
		if err != nil {
			t.Fatal(err)
		}
		if guard.allows(req) != tc.allow {
			t.Errorf("%s %s: want allowed=%v", tc.method, req.URL, tc.allow)
		}
	}
}

type slowLog struct {
	ctx       context.Context
	stalled   bool
	chunks    int
	remaining int
}

func (l *slowLog) Close() error { return nil }

func (l *slowLog) Read(p []byte) (int, error) {
	if l.stalled {
		<-l.ctx.Done()
		return 0, l.ctx.Err()
	}
	// Deliver 18 MiB over 63 seconds, with no gap longer than 21 seconds.
	if l.remaining == 0 {
		if l.chunks == 3 {
			return copy(p, "fresh"), io.EOF
		}
		select {
		case <-l.ctx.Done():
			return 0, l.ctx.Err()
		case <-time.After(21 * time.Second):
			l.chunks++
			l.remaining = 6 << 20
		}
	}
	n := min(len(p), l.remaining)
	clear(p[:n])
	l.remaining -= n
	return n, nil
}
