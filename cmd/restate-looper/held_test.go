package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
)

// EXPERIMENT, not to be merged. See experiment/README.md. Reads a mirror and a copy of the ledger, writes
// only below HELD_OUT, sends nothing to GitHub.
//
//	now    as it is live
//	told   the same, and what other pull requests are held for comes after the first look
//	again  the review that approved it in the trial, settled again with that
type heldCase struct {
	ID, Head, Title, Body, Author, Role string
	N                                   int
	At                                  time.Time
	Leads                               [][2]any // pull request and commit
}

// reviewIn finds the review of a commit in a copy of the ledger.
func reviewIn(t *testing.T, root string, n int, head string) (string, codexrpc.Opinion) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(root, strconv.Itoa(n), "*_review_*.md"))
	for _, file := range slices.Backward(files) {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		first, text, _ := strings.Cut(string(raw), "\n")
		var f ledger.Fact
		var o codexrpc.Opinion
		if json.Unmarshal([]byte(first), &f) == nil && strings.HasPrefix(f.Commit, head) {
			if err := json.Unmarshal([]byte(text), &o); err != nil {
				t.Fatal(err)
			}
			return strings.TrimSpace(text), o
		}
	}
	t.Fatalf("no review of #%d at %s in %s", n, head, root)
	return "", codexrpc.Opinion{}
}

func TestHeld(t *testing.T) {
	cases, root, out, mirror := os.Getenv("HELD_CASES"), os.Getenv("HELD_LEDGER"), os.Getenv("HELD_OUT"), os.Getenv("HELD_MIRROR")
	if cases == "" || root == "" || out == "" || mirror == "" {
		t.Skip("set HELD_CASES, HELD_LEDGER, HELD_OUT and HELD_MIRROR")
	}
	check := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dry := os.Getenv("HELD_CHECK") == "1"
	out, err := filepath.Abs(out)
	check(t, err)
	check(t, os.MkdirAll(out, 0o700))
	work, err := os.MkdirTemp(out, "work-") // new each time: its mirror points to a remote that ends with this run
	check(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	raw, err := os.ReadFile(cases)
	check(t, err)
	var list []heldCase
	check(t, json.Unmarshal(raw, &list))
	c := &ghclient.Checkouts{Dir: work, Remote: filepath.Join(t.TempDir(), "remote.git")}
	_, err = replayGit("clone", "--bare", "--shared", "--", mirror, c.Remote)
	check(t, err)
	leads := map[string]string{}
	before := map[string]string{}
	for i := range list {
		o := &list[i]
		base, err := replayGit("-C", mirror, "rev-list", "-1", "--first-parent", "--before="+o.At.Format(time.RFC3339), "refs/heads/next", "--")
		check(t, err)
		_, err = replayGit("-C", c.Remote, "update-ref", "refs/heads/base-"+o.ID, base)
		check(t, err)
		_, err = replayGit("-C", c.Remote, "update-ref", fmt.Sprintf("refs/pull/%d/head", 900000+i), o.Head)
		check(t, err)
		if o.Title == "" { // as it was opened
			files, _ := filepath.Glob(filepath.Join(root, strconv.Itoa(o.N), "*_opened_*.md"))
			if len(files) == 0 {
				t.Fatalf("#%d is not in the ledger", o.N)
			}
			raw, err := os.ReadFile(files[0])
			check(t, err)
			first, text, _ := strings.Cut(string(raw), "\n")
			var f ledger.Fact
			check(t, json.Unmarshal([]byte(first), &f))
			o.Author = f.By
			o.Title, o.Body, _ = strings.Cut(strings.TrimSpace(text), "\n")
		}
		before[o.ID], _ = reviewIn(t, root, o.N, o.Head)
		var all []string
		for _, lead := range o.Leads {
			n, head := int(lead[0].(float64)), lead[1].(string)
			_, its := reviewIn(t, root, n, head)
			problems := slices.DeleteFunc(its.Findings, func(f codexrpc.ReviewFinding) bool { return !f.Blocking })
			if len(problems) == 0 {
				t.Fatalf("#%d at %s was not held", n, head)
			}
			raw, err := json.MarshalIndent(problems, "", " ")
			check(t, err)
			all = append(all, fmt.Sprintf("#%d:\n%s", n, raw))
		}
		slices.Sort(all)
		leads[o.ID] = strings.Join(all, "\n\n")
	}
	var codex string
	if !dry {
		codex, err = exec.LookPath(codexrpc.DefaultCodexBinary())
		check(t, err)
	}
	only := func(name, v string) bool {
		s := os.Getenv(name)
		return s == "" || slices.Contains(strings.Split(s, ","), v)
	}
	runs := map[string]int{"now": 3, "told": 3, "again": 5}
	t.Run("all", func(t *testing.T) {
		for i, o := range list {
			for _, arm := range []string{"told", "again", "now"} {
				if arm == "again" && o.N == 10293 || !only("HELD_ONLY", o.ID) || !only("HELD_ARMS", arm) {
					continue // that one was held already
				}
				for run := range runs[arm] {
					if arm == "now" && o.N != 10331 && run > 0 { // the other two are in the comparison of diffs
						continue
					}
					if n, _ := strconv.Atoi(os.Getenv("HELD_TIMES")); n > 0 && run >= n {
						continue
					}
					name := fmt.Sprintf("%s-%s-%d", o.ID, arm, run+1)
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						file := filepath.Join(out, name+".json")
						if _, err := os.Stat(file); err == nil {
							t.Skip("already done")
						}
						number := 900000 + i
						dir, remove, err := c.Checkout(t.Context(), "nexu-io/open-design", number, o.Head, "base-"+o.ID)
						check(t, err)
						defer remove()
						for _, lead := range o.Leads { // the rule itself, on the real history
							if yes, err := c.Shares(t.Context(), "nexu-io/open-design", number, o.Head, lead[1].(string)); err != nil || !yes {
								t.Fatalf("%v shares nothing: %v", lead, err)
							}
						}
						diff, err := replayDiff(dir)
						check(t, err)
						req := codexrpc.ReviewRequest{Repo: "nexu-io/open-design", PRNumber: o.N, Title: o.Title, Body: o.Body, Author: o.Author, AuthorRole: o.Role,
							HeadSHA: o.Head, BaseRef: "next", WorktreePath: dir, Diff: diff}
						if arm != "now" {
							req.Elsewhere = leads[o.ID]
						}
						if arm == "again" {
							req.Again, req.Previous, req.PreviousSHA = true, before[o.ID], o.Head
						}
						if dry {
							t.Logf("%s: diff %d, leads %d, previous %d bytes, by %s: %s", name, len(diff), len(req.Elsewhere), len(req.Previous), o.Author, o.Title)
							return
						}
						// Everything codex says is kept beside the result, the first draft and failed tries too.
						bin := filepath.Join(t.TempDir(), "codex")
						check(t, os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\n'%s' \"$@\" | tee -a '%s'\n", codex, filepath.Join(out, name+".jsonl"))), 0o700))
						client, err := codexrpc.Start(t.Context(), bin)
						check(t, err)
						defer client.Close()
						start := time.Now()
						opinion, tokens, err := client.Review(t.Context(), req, "../../policies", "")
						check(t, err)
						raw, err := json.MarshalIndent(map[string]any{"id": o.ID, "arm": arm, "run": run + 1, "tokens": tokens, "seconds": int(time.Since(start).Seconds()), "review": opinion}, "", " ")
						check(t, err)
						check(t, os.WriteFile(file, raw, 0o600))
						t.Logf("%s: %s, %d findings, %d tokens", name, opinion.Verdict, len(opinion.Findings), tokens)
					})
				}
			}
		}
	})
}

// approved is GitHub with an approval by Looper that a later review no longer supports.
type approved struct {
	loop.World
	requests []string
}

func (a approved) Present(context.Context, ledger.Matter, []string) (loop.Present, error) {
	return loop.Present{You: "looper-rsi[bot]", People: map[string]string{"ann": "write"}, Head: heldHead, Requests: a.requests, Now: map[string]any{
		"number": 41, "title": "Resume an action after sign-in", "author": "ann", "state": "open", "draft": false, "base": "next", "headSha": heldHead, "mergeableState": "clean",
		"files": []string{"studio/src/scenario/useScenarioRun.ts"}, "checks": []any{map[string]any{"name": "next-gate", "status": "completed", "conclusion": "success"}},
		"otherOpenPullRequests": []any{map[string]any{"number": 40, "title": "Verify the account before drafts are shown", "base": "next", "sharedFiles": []string{"studio/src/scenario/useScenarioRun.ts"}}}}}, nil
}

func (a approved) State(context.Context, ledger.Matter) (loop.State, error) {
	return loop.State{Status: ghclient.Status{Open: true}}, nil
}

const heldHead = "8e887f1b7bf3e0f6f9ec5709f1588003c62e2538"

// TestTakeBack asks for the judgment that follows when the second look holds what Looper has approved, with
// looper.md as it was and as it is now.
func TestTakeBack(t *testing.T) {
	out := os.Getenv("HELD_JUDGE_OUT")
	if out == "" {
		t.Skip("set HELD_JUDGE_OUT")
	}
	const repo = "o/r"
	facts, err := ledger.Open(filepath.Join(t.TempDir(), "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	var prompt string
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC).Sub(time.Now()))
		m := ledger.Matter{Repo: repo, Number: 41}
		add := func(after time.Duration, m ledger.Matter, f ledger.Fact) {
			time.Sleep(after)
			f.At = time.Now().UTC()
			if f.Source == "" {
				f.Source, f.By = "looper", "looper"
			}
			if _, err := facts.Add(m, f); err != nil {
				t.Fatal(err)
			}
		}
		say := func(v any) string { raw, _ := json.MarshalIndent(v, "", " "); return string(raw) }
		commit := heldHead + "@p@next"
		problem := codexrpc.ReviewFinding{Severity: "high", Blocking: true, File: "studio/src/scenario/useScenarioRun.ts", Line: 319, Title: "Scenario cleanup can save a private draft under another account",
			Detail:     "Hiding the Scenario editor while the account is verified flushes dirty fields at once. The leave epoch has not advanced, so both guards pass, and the previous user's brief is saved in a new run of the account that signed in.",
			Suggestion: "Refuse to save while the owner is being verified, and keep the field dirty."}
		add(0, ledger.Matter{Repo: repo, Number: 40}, ledger.Fact{Source: "github", By: "ann", ID: "opened", Kind: "opened", Text: "Verify the account before drafts are shown"})
		add(time.Second, m, ledger.Fact{Source: "github", By: "ann", ID: "opened", Kind: "opened", Link: "https://github.com/o/r/pull/41", Text: "Resume an action after sign-in\n\nStacked on #40. After a verified sign-in the action that was interrupted goes on, once."})
		add(time.Second, m, ledger.Fact{ID: "41-new-code-1", Kind: "review-asked", Commit: commit, Quiet: true, Text: "started for commit " + heldHead})
		add(3*time.Minute, m, ledger.Fact{ID: "41-new-code-1.result", Kind: "review", Commit: commit, Text: say(codexrpc.Opinion{Verdict: "approve_advisory", Enough: true, Decider: "looper", SafeToRun: true, Summary: "Sign-in recovery improves and nothing holds the merge."})})
		add(20*time.Second, m, ledger.Fact{ID: "41-abc-3", Kind: "judgment", Quiet: true, Text: say(loop.Judgment{Assessment: "The review approves this commit and the checks passed.", NextCheckMinutes: 1440, Head: heldHead, Through: "9",
			Steps: []loop.Step{{Action: "github", Why: "It is sound.", Request: &ghclient.Request{Method: "PUT", Path: "pulls/41/merge"}}}})})
		add(2*time.Second, m, ledger.Fact{ID: "41-abc-3.0", Kind: "did-github", Quiet: true, Text: "github: PUT pulls/41/merge\napproved; a person has to merge it"})
		add(3*time.Second, m, ledger.Fact{Source: "github", By: "looper-rsi[bot]", ID: "review-6544000001", Kind: "review-submitted", Quiet: true, Commit: heldHead, Link: "https://github.com/o/r/pull/41#pullrequestreview-6544000001", Text: "approved"})
		add(time.Minute, m, ledger.Fact{ID: "again-40-new-code-1.result", Kind: "review-asked", Commit: commit, Quiet: true, Text: "approved before; another pull request with some of the same commits was held since"})
		add(2*time.Minute, m, ledger.Fact{ID: "again-40-new-code-1.result.result", Kind: "review", Commit: commit, Text: say(codexrpc.Opinion{Verdict: "request_changes_advisory", Enough: true, Decider: "looper", SafeToRun: true, Findings: []codexrpc.ReviewFinding{problem},
			Summary: "The problem that holds #40 is in this commit too: the same lines, reached in the same way. I no longer recommend merging it before that is fixed."})})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		l := &loop.Loop{Ledger: facts, World: approved{requests: takeBackRequests()}, Batch: time.Second, Retry: time.Minute, CallsPerHour: 1000, AtOnce: 1, Report: func(err error) { t.Error(err) },
			Judge: func(_ context.Context, _ ledger.Matter, p string) (loop.Judgment, int64, error) {
				prompt = p
				cancel()
				return loop.Judgment{}, 0, nil
			}}
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if err := l.Wake(m); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		l.Wait()
	})
	if !strings.Contains(prompt, "dismissals") || !strings.Contains(prompt, "6544000001") || !strings.Contains(prompt, "I no longer recommend") {
		t.Fatalf("the prompt lacks what it needs:\n%s", prompt)
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "prompt.md"), []byte(prompt), 0o600); err != nil {
		t.Fatal(err)
	}
	times, _ := strconv.Atoi(cmp.Or(os.Getenv("HELD_TIMES"), "5"))
	if os.Getenv("HELD_CHECK") == "1" {
		return
	}
	codex, err := codexrpc.Start(t.Context(), codexrpc.DefaultCodexBinary())
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	t.Run("all", func(t *testing.T) {
		for _, arm := range []string{"old", "new"} {
			raw, err := os.ReadFile(map[string]string{"old": "../../experiment/looper-old.md", "new": "../../policies/looper.md"}[arm])
			if err != nil {
				t.Fatal(err)
			}
			for run := range times {
				t.Run(fmt.Sprintf("%s-%d", arm, run+1), func(t *testing.T) {
					t.Parallel()
					var j loop.Judgment
					tokens, err := codex.Ask(t.Context(), codexrpc.Question{Instructions: string(raw), Prompt: prompt, Dir: facts.RepoDir(repo), Schema: judgmentSchema}, &j)
					if err != nil {
						t.Fatal(err)
					}
					said, _ := json.MarshalIndent(map[string]any{"arm": arm, "run": run + 1, "tokens": tokens, "judgment": j}, "", " ")
					if err := os.WriteFile(filepath.Join(out, fmt.Sprintf("%s-%d.json", arm, run+1)), said, 0o600); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	})
}

// takeBackRequests is what may be done where Looper only comments and approves, as in the trial.
func takeBackRequests() []string {
	var out []string
	for _, r := range ghclient.Requests(41, true, true, true) {
		switch {
		case strings.HasPrefix(r, "DELETE pulls/41/merge"):
			continue
		case strings.HasPrefix(r, "PUT pulls/41/merge"):
			r = strings.Replace(r, "and puts it into the merge queue, which refuses it until the checks have passed", "and does not merge it, which people do here; not while GitHub would then merge it by itself", 1)
		}
		out = append(out, r)
	}
	return out
}
