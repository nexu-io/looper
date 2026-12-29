package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
)

// EXPERIMENT, not to be merged. Reviews old commits of open-design again, giving the diff in three ways.
// Reads the mirror, writes only below SWARM_OUT, sends nothing to GitHub. See experiment/README.md.
func TestSwarm(t *testing.T) {
	cases, out, mirror := os.Getenv("SWARM_CASES"), os.Getenv("SWARM_OUT"), os.Getenv("SWARM_MIRROR")
	if cases == "" || out == "" || mirror == "" {
		t.Skip("set SWARM_CASES, SWARM_OUT and SWARM_MIRROR")
	}
	check := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	out, err := filepath.Abs(out)
	check(t, err)
	check(t, os.MkdirAll(out, 0o700))
	raw, err := os.ReadFile(cases)
	check(t, err)
	var list []struct {
		ID, Head, Title, Body, Author, Role string
		N                                   int
		At                                  time.Time
	}
	check(t, json.Unmarshal(raw, &list))
	codex, err := exec.LookPath(codexrpc.DefaultCodexBinary())
	check(t, err)
	work, err := os.MkdirTemp(out, "work-") // not in the temporary folder, which sessions may not read; its mirror is for this run only
	check(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(work) })
	c := ghclient.Checkouts{Dir: work, Remote: filepath.Join(t.TempDir(), "remote.git")}
	_, err = replayGit("clone", "--bare", "--shared", "--", mirror, c.Remote)
	check(t, err)
	for i, o := range list {
		base, err := replayGit("-C", mirror, "rev-list", "-1", "--first-parent", "--before="+o.At.Format(time.RFC3339), "refs/heads/next", "--")
		check(t, err)
		_, err = replayGit("-C", c.Remote, "update-ref", "refs/heads/base-"+o.ID, base)
		check(t, err)
		_, err = replayGit("-C", c.Remote, "update-ref", fmt.Sprintf("refs/pull/%d/head", 900000+i), o.Head) // the same pull request may be here twice
		check(t, err)
	}
	only := func(name, v string) bool {
		s := os.Getenv(name)
		return s == "" || slices.Contains(strings.Split(s, ","), v)
	}
	chosen := 0
	t.Run("all", func(t *testing.T) {
		for _, times := range strings.Split(cmp.Or(os.Getenv("SWARM_TIMES"), "1,2"), ",") {
			for i, o := range list {
				for _, arm := range []string{"now", "files", "swarm"} {
					name := o.ID + "-" + arm + "-" + times
					if !only("SWARM_ONLY", o.ID) || !only("SWARM_ARMS", arm) {
						continue
					}
					chosen++
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						file := filepath.Join(out, name+".json")
						if _, err := os.Stat(file); err == nil {
							t.Skip("already done")
						}
						dir, remove, err := c.Checkout(t.Context(), "nexu-io/open-design", 900000+i, o.Head, "base-"+o.ID)
						check(t, err)
						defer remove()
						f, err := os.Open(filepath.Join(dir, ghclient.DiffFile))
						check(t, err)
						defer f.Close()
						info, err := f.Stat()
						check(t, err)
						diff, err := io.ReadAll(io.LimitReader(f, 1<<20))
						check(t, err)
						// Everything codex says is kept beside the result: first draft, commands, sub-agents, tokens of each.
						// Every attempt keeps its own, also one that fails.
						attempt := filepath.Join(out, fmt.Sprintf("%s.%d", name, time.Now().UnixNano()))
						bin := filepath.Join(t.TempDir(), "codex")
						check(t, os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\n'%s' \"$@\" | tee '%s'\n", codex, attempt+".jsonl")), 0o700))
						client, err := codexrpc.Start(t.Context(), bin)
						check(t, err)
						defer client.Close()
						req := codexrpc.ReviewRequest{Repo: "nexu-io/open-design", PRNumber: o.N, Title: o.Title, Body: o.Body, Author: o.Author, AuthorRole: o.Role,
							HeadSHA: o.Head, BaseRef: "next", WorktreePath: dir, Diff: string(diff), DiffSize: info.Size(), Arm: arm}
						policies := "../../experiment/policies-new"
						if arm == "now" {
							req.Arm, policies = "", "../../policies"
						}
						start := time.Now()
						opinion, tokens, err := client.Review(t.Context(), req, policies, "")
						failure := ""
						if err != nil {
							failure = err.Error()
						}
						raw, jsonErr := json.MarshalIndent(map[string]any{"id": o.ID, "pr": o.N, "arm": arm, "run": times, "head": o.Head, "diffBytes": info.Size(), "seconds": int(time.Since(start).Seconds()), "tokens": tokens, "error": failure, "review": opinion}, "", " ")
						check(t, jsonErr)
						check(t, os.WriteFile(attempt+".attempt", raw, 0o600))
						check(t, err)
						check(t, os.Rename(attempt+".attempt", file))
						check(t, os.Rename(attempt+".jsonl", file+"l"))
						t.Logf("%s: %s, %d findings, %s", name, opinion.Verdict, len(opinion.Findings), time.Since(start).Round(time.Second))
					})
				}
			}
		}
	})
	if chosen == 0 {
		t.Fatal("nothing to review")
	}
}
