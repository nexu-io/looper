package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
)

// Read only as far as this review. Opening a live ledger would remove pending writes.
func replayRequest(root string, n int, id string) (codexrpc.ReviewRequest, time.Time, error) {
	req := codexrpc.ReviewRequest{Repo: strings.Replace(filepath.Base(root), "__", "/", 1), PRNumber: n}
	dir := filepath.Join(root, strconv.Itoa(n))
	files, err := os.ReadDir(dir)
	if err != nil {
		return req, time.Time{}, err
	}
	judgment, step, _ := strings.Cut(strings.TrimSuffix(id, ".result"), ".")
	for _, file := range files {
		p := strings.SplitN(strings.TrimSuffix(file.Name(), ".md"), "_", 3)
		if len(p) != 3 {
			continue
		}
		key, _ := url.PathUnescape(p[2])
		if p[1] != "opened" && p[1] != "review" && !(p[1] == "judgment" && key == judgment) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return req, time.Time{}, err
		}
		header, body, _ := strings.Cut(strings.TrimSuffix(string(raw), "\n"), "\n")
		var f ledger.Fact
		if err := json.Unmarshal([]byte(header), &f); err != nil {
			return req, time.Time{}, err
		}
		switch p[1] {
		case "opened":
			req.Title, req.Body, _ = strings.Cut(body, "\n")
			req.Body = strings.TrimPrefix(req.Body, "\n")
			req.Author = f.By
		case "judgment":
			var j loop.Judgment
			if err := json.Unmarshal([]byte(body), &j); err != nil {
				return req, time.Time{}, err
			}
			if i, err := strconv.Atoi(step); err == nil && i >= 0 && i < len(j.Steps) {
				req.Instructions = j.Steps[i].Text
			}
		case "review":
			head, rest, _ := strings.Cut(f.Commit, "@")
			if key == id {
				req.HeadSHA = head
				_, req.BaseRef, _ = strings.Cut(rest, "@")
				seen, err := time.Parse("20060102T150405.000000000Z", p[0])
				return req, seen, err
			}
			req.Previous, req.PreviousSHA = body, head
		}
	}
	return req, time.Time{}, fmt.Errorf("review %s not found", id)
}

func replayGit(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_ALLOW_PROTOCOL=file", "GIT_NO_LAZY_FETCH=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, exit.Stderr)
	}
	return strings.TrimSpace(string(out)), err
}

// Keep the same prefix as Reviewer.prepare. The whole patch stays in the worktree.
func replayDiff(dir string) (string, error) {
	f, err := os.Open(filepath.Join(dir, ghclient.DiffFile))
	if err != nil {
		return "", err
	}
	defer f.Close()
	diff, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err == nil && len(diff) == 0 {
		err = fmt.Errorf("empty diff")
	}
	return string(diff), err
}

func TestReplayReviews(t *testing.T) {
	if os.Getenv("LOOPER_REPLAY") == "" {
		t.Skip("set LOOPER_REPLAY to a list of reviews")
	}
	t.Chdir("../..")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ids, err := os.ReadFile(os.Getenv("LOOPER_REPLAY"))
	check(err)
	limit, err := strconv.ParseInt(cmp.Or(os.Getenv("LOOPER_REPLAY_TOKENS"), "3400000"), 10, 64)
	check(err)
	root, mirror := os.Getenv("LOOPER_REPLAY_LEDGER"), os.Getenv("LOOPER_REPLAY_MIRROR")
	out, dry := os.Getenv("LOOPER_REPLAY_OUT"), os.Getenv("LOOPER_REPLAY_CHECK") == "1"
	policies := []string{os.Getenv("LOOPER_REPLAY_OLD"), os.Getenv("LOOPER_REPLAY_NEW")}
	if root == "" || mirror == "" || !dry && (policies[0] == "" || policies[1] == "") {
		t.Fatal("set LOOPER_REPLAY_LEDGER, MIRROR and both policy directories (OLD, NEW)")
	}
	if out != "" && !dry {
		check(os.MkdirAll(out, 0700))
	}
	c := ghclient.Checkouts{Dir: t.TempDir(), Remote: filepath.Join(t.TempDir(), "remote.git")}
	_, err = replayGit("clone", "--bare", "--shared", "--", mirror, c.Remote)
	check(err)
	t.Log("Approximate: opening title/body, base at review time, empty AuthorRole and AskedFor. No code runs. Pass means approve_advisory without blocking findings.")
	var client *codexrpc.Client
	var completed int64
	var summary struct {
		Pairs                                     int
		BlockToPass, PassToBlock, Skipped, Failed []string
		Tokens                                    int64
		BudgetStopped                             bool
	}
	lines := strings.Split(strings.TrimSpace(string(ids)), "\n")
cases:
	for i, line := range lines {
		var n int
		var id, extra string
		if count, _ := fmt.Sscan(line, &n, &id, &extra); count != 2 || n <= 0 {
			t.Fatalf("invalid case %q", line)
		}
		req, seen, err := replayRequest(root, n, id)
		branch := fmt.Sprintf("replay-%d", i)
		ref := cmp.Or(os.Getenv("LOOPER_REPLAY_BASE"), "refs/heads/"+req.BaseRef)
		var base string
		if err == nil {
			base, err = replayGit("-C", mirror, "rev-list", "-1", "--before="+seen.Format(time.RFC3339), "--end-of-options", ref, "--")
		}
		if err == nil && (base == "" || req.BaseRef == "" || req.HeadSHA == "") {
			err = fmt.Errorf("missing head or base %s at %s", ref, seen)
		}
		for name, sha := range map[string]string{fmt.Sprintf("refs/pull/%d/head", n): req.HeadSHA, "refs/heads/" + branch: base} {
			if err == nil {
				_, err = replayGit("-C", c.Remote, "update-ref", name, sha)
			}
		}
		if err != nil {
			summary.Skipped = append(summary.Skipped, line+": "+err.Error())
			continue
		}
		var pass [2]bool
		ok := true
		for turn := range 2 {
			k := (i + turn) % 2
			side := []string{"old", "new"}[k]
			path := filepath.Join(out, fmt.Sprintf("%d-%s-%s.json", n, url.PathEscape(id), side))
			var result struct {
				*codexrpc.Opinion
				Tokens int64 `json:"tokens"`
			}
			if out != "" && !dry {
				raw, err := os.ReadFile(path)
				if !os.IsNotExist(err) {
					check(err)
					check(json.Unmarshal(raw, &result))
				}
			}
			if result.Opinion == nil {
				if !dry && (summary.Tokens >= limit || summary.Tokens+summary.Tokens/max(1, completed) > limit) {
					summary.BudgetStopped = true
					summary.Skipped = append(summary.Skipped, lines[i:]...)
					break cases
				}
				dir, remove, err := c.Checkout(t.Context(), req.Repo, n, req.HeadSHA, branch)
				if err == nil {
					req.WorktreePath = dir
					req.Diff, err = replayDiff(dir)
					if err != nil || dry {
						remove()
					}
				}
				if err != nil {
					summary.Skipped = append(summary.Skipped, line+": "+err.Error())
					continue cases
				}
				if dry {
					stat, _, _ := strings.Cut(req.Diff, "\n\n")
					t.Logf("%s %s...%s %s previous=%s instructions=%d\n%s", line, base, req.HeadSHA, req.Title, req.PreviousSHA, len(req.Instructions), stat)
					continue cases
				}
				if client == nil {
					client, err = codexrpc.Start(t.Context(), codexrpc.DefaultCodexBinary())
					check(err)
					t.Cleanup(func() { _ = client.Close() })
				}
				result.Opinion, result.Tokens, err = client.Review(t.Context(), req, policies[k], "")
				remove()
				if err != nil {
					summary.Tokens += result.Tokens
					summary.Failed = append(summary.Failed, line+" "+side+": "+err.Error())
					ok = false
					continue
				}
				if out != "" {
					raw, err := json.MarshalIndent(result, "", " ")
					check(err)
					check(os.WriteFile(path+".tmp", raw, 0600))
					check(os.Rename(path+".tmp", path))
				}
			}
			completed++
			summary.Tokens += result.Tokens
			blocking := []string{}
			for _, f := range result.Findings {
				if f.Blocking {
					blocking = append(blocking, f.Title)
				}
			}
			pass[k] = result.Verdict == "approve_advisory" && len(blocking) == 0
			check(json.NewEncoder(os.Stdout).Encode(map[string]any{"case": line, "side": side, "verdict": result.Verdict, "decider": result.Decider, "blocking": blocking, "tokens": result.Tokens}))
		}
		if ok {
			summary.Pairs++
			if pass[0] && !pass[1] {
				summary.PassToBlock = append(summary.PassToBlock, line)
			} else if !pass[0] && pass[1] {
				summary.BlockToPass = append(summary.BlockToPass, line)
			}
		}
	}
	check(json.NewEncoder(os.Stdout).Encode(summary))
}
