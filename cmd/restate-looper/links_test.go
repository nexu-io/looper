package main

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// The ways links between an issue, #2 here, and pull requests come and go on GitHub. hears lists the
// facts that #2 should get and be woken by, "?" one that does not exist yet. A gap says why it does not
// get them; the test fails once it does, so that the gap comes off the list. Events that come while
// Looper is down are TestDeliveryPullerFiltersRetriesAndResumes.
func TestHowLinksReachAnIssue(t *testing.T) {
	t.Parallel()
	const linked = "pull-request-linked"
	type step func(t *testing.T, c *channel)
	send := func(event, action, by, item string) step {
		return func(t *testing.T, c *channel) {
			t.Helper()
			body := fmt.Sprintf(`{"action":%q,"sender":{"login":%q},%s,"repository":{"full_name":%q,"default_branch":"main"}}`, action, by, item, slug)
			if _, err := c.Receive(event, fmt.Sprintf("%x", sha256.Sum256([]byte(action+item))), []byte(body), time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	pull := func(n int, action, by, text string) step {
		return send("pull_request", action, by, fmt.Sprintf(`"pull_request":{"number":%d,"title":"T","body":%q,"user":{"login":"bob"},"html_url":"https://github.com/%s/pull/%d","closed_at":"2026-01-06T00:00:00Z"%s}`,
			n, text, slug, n, map[bool]string{true: `,"merged_at":"2026-01-06T00:00:00Z"`}[action == "closed" && by == "queue"]))
	}
	issue := func(action string) step {
		return send("issues", action, "ann", fmt.Sprintf(`"issue":{"number":2,"title":"I","user":{"login":"ann"},"html_url":"https://github.com/%s/issues/2","closed_at":"2026-01-06T00:00:00Z"}`, slug))
	}
	catchUp := func(text string) step {
		return func(t *testing.T, c *channel) {
			t.Helper()
			src := &fakeChanges{items: [][2]string{{"issue", fmt.Sprintf(`{"number":7,"title":"T","body":%q,"state":"open","created_at":"2026-01-06T00:00:00Z","updated_at":"2026-01-06T00:00:00Z","user":{"login":"bob"},"html_url":"https://github.com/%s/pull/7","pull_request":{}}`, text, slug)}}}
			if err := c.CatchUp(t.Context(), src, slug, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)); err != nil {
				t.Fatal(err)
			}
		}
	}
	const own = "looper[bot]"
	for _, tc := range []struct {
		name  string
		steps []step
		hears []string
		gap   string
	}{
		{name: "opened with the link", steps: []step{pull(7, "opened", "bob", "Fixes #2")}, hears: []string{linked}},
		{name: "linked later", steps: []step{pull(7, "opened", "bob", "soon"), pull(7, "edited", "bob", "Fixes #2")}, hears: []string{linked}},
		{name: "several issues in one", steps: []step{pull(7, "opened", "bob", "Fixes #3, fixes #2")}, hears: []string{linked}},
		{name: "two pull requests for one issue", steps: []step{pull(7, "opened", "bob", "Fixes #2"), pull(8, "opened", "eve", "Closes #2")}, hears: []string{linked, linked}},
		{name: "with the name of the repository", steps: []step{pull(7, "opened", "bob", "Closes Nexu-IO/looper#2")}, hears: []string{linked}},
		{name: "with the address of the issue", steps: []step{pull(7, "opened", "bob", "Fixes https://github.com/"+slug+"/issues/2")}, hears: []string{linked}},
		{name: "only mentioned", steps: []step{pull(7, "opened", "bob", "Refs #2, related to #2")}},
		{name: "another repository", steps: []step{pull(7, "opened", "bob", "Fixes other/repo#2, fixes https://github.com/other/repo/issues/2")}},
		{name: "the same event twice", steps: []step{pull(7, "opened", "bob", "Fixes #2"), pull(7, "opened", "bob", "Fixes #2")}, hears: []string{linked}},
		{name: "the event never came", steps: []step{catchUp("Fixes #2"), catchUp("Fixes #2")}, hears: []string{linked}},
		{name: "the event came after catching up", steps: []step{catchUp("Fixes #2"), pull(7, "opened", "bob", "Fixes #2")}, hears: []string{linked}},
		{name: "the issue is reopened", steps: []step{pull(7, "opened", "bob", "Fixes #2"), pull(7, "closed", "queue", "Fixes #2"), issue("closed"), issue("reopened")}, hears: []string{linked, "closed", "reopened"}},

		{name: "in a comment of the template", steps: []step{pull(7, "opened", "bob", "<!-- for example:\n`Fixes #2 -->")}},
		{name: "in an example", steps: []step{pull(7, "opened", "bob", "It says `Fixes #2` there, not Fixes `x` #2.")}},
		{name: "in a block of code", steps: []step{pull(7, "opened", "bob", "So:\n```md\n`\nFixes #2\n```\n~~~\nFixes #2\n~~~\n> ```\n> Fixes #2")}},
		{name: "after all of these", steps: []step{pull(7, "opened", "bob", "<!-- a -->\n```go\nx\n```\n~~~\ny\n~~~\nThe `<!--` and a ` alone. Fixes #2")}, hears: []string{linked}},
		{name: "Looper adds the link itself", steps: []step{pull(7, "opened", "bob", "soon"), pull(7, "edited", own, "Fixes #2")}, hears: []string{linked}, gap: "what Looper does is quiet, but another matter did it"},
		{name: "the link is taken away", steps: []step{pull(7, "opened", "bob", "Fixes #2"), pull(7, "edited", "bob", "Part of #2")}, hears: []string{linked, "?"}, gap: "nothing says that a link is gone"},
		{name: "closed without a merge", steps: []step{pull(7, "opened", "bob", "Fixes #2"), pull(7, "closed", "bob", "Fixes #2")}, hears: []string{linked, "?"}, gap: "it depends on a note from the pull request"},
		{name: "reopened", steps: []step{pull(7, "opened", "bob", "Fixes #2"), pull(7, "closed", "bob", "Fixes #2"), pull(7, "reopened", "bob", "Fixes #2")}, hears: []string{linked, "?", "?"}, gap: "it depends on a note from the pull request"},
		{name: "reverted", steps: []step{pull(7, "opened", "bob", "Fixes #2"), pull(7, "closed", "queue", "Fixes #2"), issue("closed"), pull(9, "opened", "ann", "Reverts "+slug+"#7")}, hears: []string{linked, "closed", "?"}, gap: "it depends on a note from the pull request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, woken := newTestChannel(t)
			issue("opened")(t, c)
			*woken = nil
			for _, s := range tc.steps {
				s(t, c)
			}
			var got []string
			for _, f := range factsOf(t, c, 2)[1:] {
				if !f.Quiet {
					got = append(got, f.Kind)
				}
			}
			if n := len(slices.DeleteFunc(*woken, func(m string) bool { return m != slug+"#2" })); n != len(got) {
				t.Fatalf("%d facts woke it %d times", len(got), n)
			}
			if ok := slices.Equal(got, tc.hears); ok != (tc.gap == "") {
				t.Fatalf("heard %q, want %q, gap %q", got, tc.hears, tc.gap)
			}
		})
	}
}

// Of the description of #850, only what it closes hears of it, and no pull request is closed by another.
func TestOnlyIssuesHearThatTheyAreClosed(t *testing.T) {
	c, woken := newTestChannel(t)
	for _, thing := range []string{"issues/848", "issues/849", "pull/12", "pull/13"} {
		event, item, n := "issues", "issue", thing[strings.Index(thing, "/")+1:]
		if strings.HasPrefix(thing, "pull/") {
			event, item = "pull_request", "pull_request"
		}
		if _, err := c.Receive(event, thing, fmt.Appendf(nil, `{"action":"opened",%q:{"number":%s,"html_url":"https://github.com/%s/%s"},"repository":{"full_name":%q}}`, item, n, slug, thing, slug), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	*woken = nil
	text := "Fixes #848. The cut could fall inside `#1234` and leave `Fixes #12`, which GitHub links.\n\nFixes #849. Fixes #13."
	if _, err := c.Receive("pull_request", "850", fmt.Appendf(nil, `{"action":"opened","pull_request":{"number":850,"title":"T","body":%q,"html_url":"https://github.com/%s/pull/850"},"repository":{"full_name":%q}}`, text, slug, slug), time.Now()); err != nil {
		t.Fatal(err)
	}
	if want := []string{slug + "#848", slug + "#849", slug + "#850"}; !slices.Equal(*woken, want) {
		t.Fatal(*woken)
	}
}
