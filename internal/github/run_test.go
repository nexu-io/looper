package github

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRunCode(t *testing.T) {
	var hub *httptest.Server
	asked, looks := "", 0
	hub = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/repos/o/r/actions/") {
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
	got, err := c.RunCode(t.Context(), "x/y", "abc", "main", "echo hi\nexit 1")
	if want := "hi\n##[error]Process completed with exit code 1.\n[ended: failure]"; err != nil || got != want {
		t.Errorf("%q %v", got, err)
	}
	for _, part := range []string{`"ref":"run-code"`, `"repository":"x/y"`, `"commit":"abc"`, `"base":"main"`, `"script":"echo hi\nexit 1"`} {
		if !strings.Contains(asked, part) {
			t.Errorf("no %s in %s", part, asked)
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
	if _, err := none.RunCode(t.Context(), "x/y", "abc", "main", ""); err == nil {
		t.Error("ran without a repository to run in")
	}
}

func TestPrintedLeavesOutTheMiddle(t *testing.T) {
	if got := printed("first" + strings.Repeat("x", 50000) + "last"); len(got) > 25000 || !strings.HasPrefix(got, "first") || !strings.HasSuffix(got, "last") {
		t.Error(len(got))
	}
}
