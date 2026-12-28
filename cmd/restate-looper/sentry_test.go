package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProductionErrors(t *testing.T) {
	c, woken := newTestChannel(t)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("invented\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := parseSentry(slug+"=org/42/stable/desktop", file, "ou_owner", c.repos)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		q := r.URL.Query()
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer invented" || q.Get("project") != "42" || q.Get("environment") != "stable" || q.Get("statsPeriod") != "14d" {
			t.Error("wrong request")
		}
		if r.URL.Path == "/sessions/" {
			if n == 3 {
				http.Error(w, "invented", 503)
				return
			}
			if n == 6 {
				fmt.Fprint(w, `{"groups":null}`)
				return
			}
			fmt.Fprint(w, `{"groups":[
 {"by":{"release":"desktop@1.9"},"totals":{"sum(session)":40},"series":{"sum(session)":[40,0,0]}},
 {"by":{"release":"desktop-beta@9.9"},"totals":{"sum(session)":55},"series":{"sum(session)":[55]}},
 {"by":{"release":"desktop@1.10"},"totals":{"sum(session)":30},"series":{"sum(session)":[20,8,2]}}]}`)
			return
		}
		if r.URL.Path != "/events/" || q.Get("query") != "release:desktop@*" || q.Get("sort") != "-count()" || q.Get("per_page") != "100" {
			t.Error("wrong events query")
		}
		switch strings.Join(q["field"], ",") {
		case "title,culprit,level,process_role,count(),count_unique(user)":
			fmt.Fprint(w, `{"data":[
 {"title":"Error: /private/file for user@example.org","level":"warning","culprit":"/private/file","process_role":null,"count()":34,"count_unique(user)":2},
 {"title":"TypeError: window_error","level":"error","culprit":"leave(src/Node)","process_role":"renderer","count()":12,"count_unique(user)":8}]}`)
		case "title,culprit,level,process_role,count(),release,os.name":
			fmt.Fprint(w, `{"data":[
 {"title":"TypeError: window_error","level":"error","culprit":"leave(src/Node)","process_role":"renderer","release":"desktop@1.9","os.name":"Windows","count()":9},
 {"title":"TypeError: window_error","level":"error","culprit":"leave(src/Node)","process_role":"renderer","release":"desktop@1.10","os.name":"macOS","count()":3}]}`)
		default:
			t.Error("wrong fields")
		}
	}))
	defer server.Close()
	s.base = server.URL + "/"
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	for range 2 {
		err := s.read(t.Context(), c, now)
		if err == nil || strings.Contains(err.Error(), "invented") || strings.Contains(err.Error(), "?") || len(factsOf(t, c, 0)) != 0 {
			t.Fatal("unsafe or missing failure")
		}
	}
	for range 2 {
		if err := s.read(t.Context(), c, now); err != nil {
			t.Fatal(err)
		}
	}
	facts := factsOf(t, c, 0)
	if calls.Load() != 9 || len(facts) != 1 || len(*woken) != 1 || (*woken)[0] != slug {
		t.Fatal(calls.Load(), len(facts), *woken)
	}
	f := facts[0]
	if f.ID != "production-errors-2026-03-04" || f.Kind != "production-errors" || f.Source != "sentry" || f.By != "sentry" || f.Quiet {
		t.Fatal(f.ID)
	}
	const want = `What users of released versions ran into in the past 14 days. Devices leave out many repeats, so users say more than reports.

App starts per version (a version without starts in the last day reports nothing: its errors are unknown, not zero):
Last day includes yesterday and today so far.
- 1.10: 30, last day 10
- 1.9: 40, last day 0

Problems, most users first:
- error TypeError window_error in leave(src/Node) [renderer]: 8 users, 12 reports; 1.10 3, 1.9 9; Windows 9, macOS 3
- unknown Error unknown in unknown: 2 users, 34 reports`
	if f.Text != want {
		t.Fatalf("got %q", f.Text)
	}
}

func TestTellLark(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	script := `#!/bin/sh
[ "$#" = 10 ] && [ "$1 $2 $3 $4 $5 $6 $7" = "im +messages-send --as bot --user-id ou_owner --text" ] &&
[ "$8" = - ] && [ "$(/bin/cat)" = 'o/r#12
$private' ] && [ "$9" = --idempotency-key ] && [ "${10}" = step ] || exit 1
exit "$RESULT"
`
	if err := os.WriteFile(filepath.Join(dir, "lark-cli"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"0", "7"} {
		t.Setenv("RESULT", code)
		err := tellLark("ou_owner")(t.Context(), "step", "o/r#12\n$private")
		if (err == nil) != (code == "0") {
			t.Fatal(code, err)
		}
	}
}

func TestSentryNeedsOwnerTokenAndRepository(t *testing.T) {
	const value = "o/r=org/42/stable/app"
	for _, tc := range []struct{ spec, file, owner string }{
		{value, "", "ou_owner"}, {value, "file", ""}, {"a/b=org/42/stable/app", "file", "ou_owner"},
		{"o/r=org/id/stable/app", "file", "ou_owner"}, {value + "/extra", "file", "ou_owner"},
	} {
		if _, err := parseSentry(tc.spec, tc.file, tc.owner, map[string]string{"o/r": "stable"}); err == nil {
			t.Fatal(tc.spec)
		}
	}
}

func TestNamesDoNotPass(t *testing.T) {
	n := 1
	var rows []eventCounts
	for _, title := range []string{"Alice: smith", "Alice", "smith", "TypeError: smith", "Error: launch-failed"} {
		rows = append(rows, eventCounts{problem: problem{Title: title, Level: "fatal"}, Users: &n, Reports: &n})
	}
	got, err := (&sentryProject{}).summary(rows, nil, nil, false)
	if err != nil || strings.Contains(got, "Alice") || strings.Contains(got, "smith") || strings.Count(got, "fatal unknown unknown:") != 3 ||
		!strings.Contains(got, "fatal TypeError unknown:") || !strings.Contains(got, "fatal Error launch-failed:") {
		t.Fatal(err, got)
	}
}

func TestOnlyCodeLocationsPass(t *testing.T) {
	for culprit, ok := range map[string]bool{
		"?(index-CMfSqNE6)": true, "<anonymous>(src/routes/[id]/Page)": true, "render(@scope/ui/dist/index.js)": true,
		"start(/Users/someone/app/main)": false, "start(../../Users/someone/main)": false, "send(someone@example.org)": false, "GET /api/users": false,
	} {
		if (allowed(location, culprit) == culprit) != ok {
			t.Error(culprit)
		}
	}
}

func TestProductionErrorsFitPrompt(t *testing.T) {
	n := 10
	rows := make([]eventCounts, 25)
	for i := range rows {
		rows[i] = eventCounts{problem: problem{Title: "TypeError: window_error", Level: "error", Culprit: "handleMagneticLeave(src/components/canvas/nodes/NodeFrame)", Process: "renderer"}, Users: &n, Reports: &n}
	}
	s := sentryProject{prefix: "app@"}
	details := make([]eventCounts, 100)
	for i := range details {
		details[i] = rows[0]
		details[i].Release = fmt.Sprintf("app@1.%d", i%4)
		details[i].System = "Linux"
	}
	got, err := s.summary(rows, details, nil, false)
	if err != nil || len(got) >= 6000 || strings.Count(got, "TypeError") != 25 || !strings.Contains(got, "more rows") {
		t.Fatal(err, len(got))
	}
}

func TestOnlyWithTellIsItMentioned(t *testing.T) {
	plain, err := os.ReadFile("../../policies/looper.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, tell := range []bool{false, true} {
		got, schema, err := instructed("../../policies", tell)
		if err != nil || (got == string(plain)) == tell || !strings.HasPrefix(got, string(plain)) || strings.Contains(string(schema), `"tell"`) != tell {
			t.Fatal(tell, err)
		}
	}
}
