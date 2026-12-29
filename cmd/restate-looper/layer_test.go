package main

import (
	"cmp"
	"encoding/json"
	"fmt"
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

// EXPERIMENT, not to be merged. Reviews stacked commits of open-design again, with what each adds first.
// Reads the mirror, writes only below LAYER_OUT, sends nothing to GitHub. See experiment/README.md.
func TestLayers(t *testing.T) {
	cases, out, mirror := os.Getenv("LAYER_CASES"), os.Getenv("LAYER_OUT"), os.Getenv("LAYER_MIRROR")
	if cases == "" || out == "" || mirror == "" {
		t.Skip("set LAYER_CASES, LAYER_OUT and LAYER_MIRROR")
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
		Layers                              []struct{ Arm, Below, Commit string }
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
		for _, times := range strings.Split(cmp.Or(os.Getenv("LAYER_TIMES"), "1,2,3"), ",") {
			for i, o := range list {
				for _, layer := range o.Layers {
					arm := layer.Arm
					name := o.ID + "-" + arm + "-" + times
					if !only("LAYER_ONLY", o.ID) || !only("LAYER_ARMS", arm) {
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
						below, own := "", []byte(nil)
						if layer.Commit != "" { // else the review as it is without this change
							ok, err := c.Own(t.Context(), "nexu-io/open-design", dir, 900000+i, o.Head, layer.Commit)
							check(t, err)
							if !ok {
								t.Fatal("no layer")
							}
							own, err = os.ReadFile(filepath.Join(dir, ghclient.OwnDiffFile))
							check(t, err)
							below = layer.Below + " at " + layer.Commit
						}
						diff, err := os.ReadFile(filepath.Join(dir, ghclient.DiffFile))
						check(t, err)
						t.Logf("%s: adds %d of %d bytes", name, len(own), len(diff))
						if os.Getenv("LAYER_CHECK") != "" {
							return
						}
						// Everything codex says is kept beside the result: first draft, commands, sub-agents, tokens of each.
						// Every attempt keeps its own, also one that fails.
						attempt := filepath.Join(out, fmt.Sprintf("%s.%d", name, time.Now().UnixNano()))
						bin := filepath.Join(t.TempDir(), "codex")
						check(t, os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\n'%s' \"$@\" | tee '%s'\n", codex, attempt+".jsonl")), 0o700))
						client, err := codexrpc.Start(t.Context(), bin)
						check(t, err)
						defer client.Close()
						req := codexrpc.ReviewRequest{Repo: "nexu-io/open-design", PRNumber: o.N, Title: o.Title, Body: o.Body, Author: o.Author, AuthorRole: o.Role,
							HeadSHA: o.Head, BaseRef: "next", WorktreePath: dir, Below: below, Diff: string(diff)}
						start := time.Now()
						opinion, tokens, err := client.Review(t.Context(), req, "../../policies", "")
						failure := ""
						if err != nil {
							failure = err.Error()
						}
						raw, jsonErr := json.MarshalIndent(map[string]any{"id": o.ID, "pr": o.N, "arm": arm, "run": times, "head": o.Head, "diffBytes": len(diff), "ownBytes": len(own), "seconds": int(time.Since(start).Seconds()), "tokens": tokens, "error": failure, "review": opinion}, "", " ")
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
