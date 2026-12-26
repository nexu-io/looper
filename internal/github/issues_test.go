package github

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestChangeIssuesAndMilestones(t *testing.T) {
	t.Parallel()
	var writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/repos/o/r/")
		switch {
		case path == "installation":
			_, _ = io.WriteString(w, `{"id":1}`)
		case strings.HasSuffix(path, "/access_tokens"):
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		case r.Method != http.MethodGet:
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			raw, _ := json.Marshal(in) // sorted
			writes = append(writes, r.Method+" "+path+" "+string(raw))
			if path == "milestones/9" {
				w.WriteHeader(http.StatusNotFound)
			}
			_, _ = io.WriteString(w, `{}`)
		case path == "milestones":
			_, _ = io.WriteString(w, `[{"number":3,"title":"v2","state":"open","description":"New design","due_on":"2026-01-31T08:00:00Z"},{"number":9,"title":"old","state":"closed"}]`)
		case path == "issues" && r.URL.Query().Get("milestone") == "3" && r.URL.Query().Get("state") == "all":
			_, _ = io.WriteString(w, `[{"number":5},{"number":8}]`)
		case path == "issues/5":
			_, _ = io.WriteString(w, `{"number":5,"title":"Old title","body":"Old text","state":"closed","state_reason":"completed","milestone":{"title":"v2"}}`)
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	ctx := t.Context()
	c, err := NewClient(ctx, ClientConfig{AppCreds: &AppCredentials{ID: 1, Slug: "bot", PEM: generateTestRSAKeyPEM(t)}, BaseURL: srv.URL, ActIn: []string{"o/r"}, DisableGHCLI: true})
	if err != nil {
		t.Fatal(err)
	}

	before, err := c.IssueBefore(ctx, "o", "r", 5, &IssueChange{Title: "New"})
	if err != nil || !strings.Contains(before, `"before":{"body":"Old text","milestone":"v2","state":"closed","stateReason":"completed","title":"Old title"}`) {
		t.Errorf("issue: %s %v", before, err)
	}
	before, err = c.MilestoneBefore(ctx, "o", "r", &MilestoneChange{Title: "V2", Remove: true})
	if err != nil || !strings.Contains(before, `"description":"New design","dueOn":"2026-01-31"`) || !strings.Contains(before, `"on":[5,8]`) {
		t.Errorf("milestone: %s %v", before, err)
	}
	if _, err := c.MilestoneBefore(ctx, "o", "r", &MilestoneChange{Title: "v3"}); err != nil {
		t.Error(err)
	}
	for _, ch := range []MilestoneChange{{}, {Title: "gone", Remove: true}, {Title: "gone", NewTitle: "v2"}} {
		if _, err := c.MilestoneBefore(ctx, "o", "r", &ch); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: %v", ch, err)
		}
	}
	if len(writes) != 0 {
		t.Fatalf("looking wrote %q", writes)
	}

	for _, ch := range []IssueChange{
		{State: "not_planned"}, {State: "open"}, {Title: "T", Body: "B", Milestone: "V2"}, {Milestone: "none"},
	} {
		if _, err := c.ChangeIssue(ctx, "o", "r", 5, &ch); err != nil {
			t.Errorf("%+v: %v", ch, err)
		}
	}
	for _, ch := range []IssueChange{{}, {Milestone: "v7"}} {
		if _, err := c.ChangeIssue(ctx, "o", "r", 5, &ch); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: %v", ch, err)
		}
	}
	for _, ch := range []MilestoneChange{
		{Title: "v3", DueOn: "2026-02-01"}, {Title: "v2", State: "closed"}, {Title: "v2", NewTitle: "v2.0"},
		{Title: "v2", Remove: true}, {Title: "old", Remove: true}, {Title: "gone", Remove: true},
	} {
		if _, err := c.ChangeMilestone(ctx, "o", "r", &ch); err != nil {
			t.Errorf("%+v: %v", ch, err)
		}
	}
	if _, err := c.ChangeMilestone(ctx, "o", "r", &MilestoneChange{Title: "v1", NewTitle: "v2"}); !errors.Is(err, ErrRefused) {
		t.Error(err)
	}
	want := []string{
		`PATCH issues/5 {"state":"closed","state_reason":"not_planned"}`,
		`PATCH issues/5 {"state":"open"}`,
		`PATCH issues/5 {"body":"B","milestone":3,"title":"T"}`,
		`PATCH issues/5 {"milestone":null}`,
		`POST milestones {"due_on":"2026-02-01T12:00:00Z","title":"v3"}`,
		`PATCH milestones/3 {"state":"closed"}`,
		`PATCH milestones/3 {"title":"v2.0"}`,
		`DELETE milestones/3 null`,
		`DELETE milestones/9 null`,
	}
	if !slices.Equal(writes, want) {
		t.Errorf("wrote\n%s", strings.Join(writes, "\n"))
	}
	if _, err := c.ChangeIssue(ctx, "o", "other", 5, &IssueChange{State: "completed"}); !errors.Is(err, ErrWriteBlocked) {
		t.Errorf("another repository: %v", err)
	}
}
