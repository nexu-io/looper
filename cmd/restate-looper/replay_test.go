package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
)

// replayCase is a review as it was asked for, what came out, and when.
type replayCase struct {
	req      codexrpc.ReviewRequest
	live     codexrpc.Opinion
	from, to time.Time
}

// Read only as far as this review. Opening a live ledger would remove pending writes.
func replayRequest(root string, n int, id string) (c replayCase, err error) {
	c.req = codexrpc.ReviewRequest{Repo: strings.Replace(filepath.Base(root), "__", "/", 1), PRNumber: n}
	req := &c.req
	dir := filepath.Join(root, strconv.Itoa(n))
	files, err := os.ReadDir(dir)
	if err != nil {
		return c, err
	}
	judgment, step, _ := strings.Cut(strings.TrimSuffix(id, ".result"), ".")
	for _, file := range files {
		p := strings.SplitN(strings.TrimSuffix(file.Name(), ".md"), "_", 3)
		if len(p) != 3 {
			continue
		}
		key, _ := url.PathUnescape(p[2])
		at, _ := time.Parse("20060102T150405.000000000Z", p[0])
		if p[1] == "review-run" && strings.HasPrefix(key, strings.TrimSuffix(id, "result")) {
			c.from = at // the last attempt is the one that gave the result
		}
		if p[1] != "opened" && p[1] != "review" && !(p[1] == "judgment" && key == judgment) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return c, err
		}
		header, body, _ := strings.Cut(strings.TrimSuffix(string(raw), "\n"), "\n")
		var f ledger.Fact
		if err := json.Unmarshal([]byte(header), &f); err != nil {
			return c, err
		}
		switch p[1] {
		case "opened":
			req.Title, req.Body, _ = strings.Cut(body, "\n")
			req.Body = strings.TrimPrefix(req.Body, "\n")
			req.Author = f.By
		case "judgment":
			var j loop.Judgment
			if err := json.Unmarshal([]byte(body), &j); err != nil {
				return c, err
			}
			if i, err := strconv.Atoi(step); err == nil && i >= 0 && i < len(j.Steps) {
				req.Instructions = j.Steps[i].Text
			}
		case "review":
			head, rest, _ := strings.Cut(f.Commit, "@")
			if key == id {
				req.HeadSHA = head
				_, req.BaseRef, _ = strings.Cut(rest, "@")
				c.to = at
				return c, json.Unmarshal([]byte(body), &c.live)
			}
			req.Previous, req.PreviousSHA = body, head
		}
	}
	return c, fmt.Errorf("review %s not found", id)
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

var replayLogTime = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d\d-\d\dT[\d:.]+Z `)

// replayRuns is what ran against the commit while it was reviewed: each script and what it printed.
// It only reads old logs, and starts nothing.
func replayRuns(slug string, c replayCase) (string, error) {
	if c.from.IsZero() {
		return "", fmt.Errorf("no recorded start")
	}
	gh := func(path string, args ...string) (string, error) {
		out, err := exec.Command("gh", append([]string{"api", "-X", "GET", "--allow-escape-sequences", "repos/" + slug + "/actions/" + path}, args...)...).Output()
		return string(out), err
	}
	ids, err := gh("workflows/run-code.yml/runs", "--paginate", "-f", "per_page=100", "-f", "created="+c.from.Format(time.RFC3339)+".."+c.to.Format(time.RFC3339), "--jq", ".workflow_runs[].id")
	if err != nil {
		return "", err
	}
	var found strings.Builder
	runs := strings.Fields(ids)
	slices.Reverse(runs) // oldest first
	for _, run := range runs {
		job, err := gh("runs/"+run+"/jobs", "--jq", ".jobs[0].id")
		if err != nil {
			return "", err
		}
		log, err := gh("jobs/" + strings.TrimSpace(job) + "/logs")
		if err != nil {
			return "", fmt.Errorf("log of run %s: %w", run, err)
		}
		log = replayLogTime.ReplaceAllString(strings.ReplaceAll(log, "\r\n", "\n"), "")
		_, log, _ = strings.Cut(log, "##[group]Run git init")
		env, printed, whole := strings.Cut(log, "\n##[endgroup]\n")
		env, script, ran := strings.Cut(env, "\n  SCRIPT: ")
		if !whole || !ran || !strings.Contains(env, "COMMIT: "+c.req.HeadSHA) {
			continue
		}
		printed, _, _ = strings.Cut(printed, "\nCleaning up orphan processes")
		if len(printed) > 24000 { // as much as the live review saw
			printed = printed[:6000] + "\n... [middle left out] ...\n" + printed[len(printed)-18000:]
		}
		fmt.Fprintf(&found, "=== script ===\n%s\n=== its output ===\n%s\n\n", script, strings.ToValidUTF8(printed, ""))
	}
	if found.Len() == 0 {
		return "", fmt.Errorf("no recorded run")
	}
	return found.String(), nil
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
	runsIn := os.Getenv("LOOPER_REPLAY_RUNS")
	out, dry := os.Getenv("LOOPER_REPLAY_OUT"), os.Getenv("LOOPER_REPLAY_CHECK") == "1"
	policies := []string{os.Getenv("LOOPER_REPLAY_OLD"), os.Getenv("LOOPER_REPLAY_NEW")}
	if root == "" || mirror == "" || !dry && policies[1] == "" {
		t.Fatal("set LOOPER_REPLAY_LEDGER, MIRROR and NEW")
	}
	for _, dir := range policies {
		if dir != "" {
			_, err := os.Stat(filepath.Join(dir, "review.md"))
			check(err)
		}
	}
	if out != "" && !dry {
		check(os.MkdirAll(out, 0700))
	}
	c := ghclient.Checkouts{Dir: t.TempDir(), Remote: filepath.Join(t.TempDir(), "remote.git")}
	_, err = replayGit("clone", "--bare", "--shared", "--", mirror, c.Remote)
	check(err)
	t.Log("Approximate: opening title/body, base at review time, empty AuthorRole and AskedFor. No code runs; recorded runs already hold the answer. Pass means approve_advisory without blocking findings.")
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
		asked, err := replayRequest(root, n, id)
		req := asked.req
		branch := fmt.Sprintf("replay-%d", i)
		ref := cmp.Or(os.Getenv("LOOPER_REPLAY_BASE"), "refs/heads/"+req.BaseRef)
		var base string
		if err == nil {
			base, err = replayGit("-C", mirror, "rev-list", "-1", "--first-parent", "--before="+asked.to.Format(time.RFC3339), "--end-of-options", ref, "--")
		}
		if err == nil && (base == "" || req.BaseRef == "" || req.HeadSHA == "") {
			err = fmt.Errorf("missing head or base %s at %s", ref, asked.to)
		}
		for name, sha := range map[string]string{fmt.Sprintf("refs/pull/%d/head", n): req.HeadSHA, "refs/heads/" + branch: base} {
			if err == nil {
				_, err = replayGit("-C", c.Remote, "update-ref", name, sha)
			}
		}
		var recorded string
		if err != nil {
			summary.Skipped = append(summary.Skipped, line+": "+err.Error())
			continue
		}
		var results [2]struct {
			*codexrpc.Opinion
			Tokens int64 `json:"tokens"`
			Ran    int64 `json:"ran"` // how often it asked to run code; -1 is unknown
		}
		saved := func(k int) string {
			return filepath.Join(out, fmt.Sprintf("%d-%s-%s.json", n, url.PathEscape(id), []string{"old", "new"}[k]))
		}
		if policies[0] == "" { // the live review stands for the old side
			results[0].Opinion, results[0].Ran = &asked.live, -1
		}
		// What is already paid for counts first, whatever happens to the other side.
		for k := range results {
			if result := &results[k]; result.Opinion == nil && out != "" && !dry {
				raw, err := os.ReadFile(saved(k))
				if os.IsNotExist(err) {
					continue
				}
				check(err)
				check(json.Unmarshal(raw, result))
				completed++
				summary.Tokens += result.Tokens
			}
		}
		var pass [2]bool
		ok := true
		for turn := range 2 {
			k := (i + turn) % 2
			result := &results[k]
			side := []string{"old", "new"}[k]
			if result.Opinion == nil {
				if !dry && (summary.Tokens >= limit || summary.Tokens+summary.Tokens/max(1, completed) > limit) {
					summary.BudgetStopped = true
					summary.Skipped = append(summary.Skipped, lines[i:]...)
					break cases
				}
				if runsIn != "" && recorded == "" {
					if recorded, err = replayRuns(runsIn, asked); err != nil {
						summary.Skipped = append(summary.Skipped, line+": "+err.Error())
						continue cases
					}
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
					t.Logf("%s %s...%s %s previous=%s instructions=%d recorded=%d\n%s", line, base, req.HeadSHA, req.Title, req.PreviousSHA, len(req.Instructions), len(recorded), stat)
					continue cases
				}
				if client == nil {
					client, err = codexrpc.Start(t.Context(), codexrpc.DefaultCodexBinary())
					check(err)
					t.Cleanup(func() { _ = client.Close() })
				}
				if recorded != "" {
					req.Run = func(context.Context, string) (string, error) {
						if atomic.AddInt64(&result.Ran, 1) > 1 {
							return "Nothing more was recorded.", nil
						}
						return "Your script was not run. No machine is available for this review. These are scripts that did run against this commit and its base, with their real output:\n\n" + recorded, nil
					}
				}
				ctx := t.Context()
				if out != "" {
					trace := strings.TrimSuffix(saved(k), "json") + "jsonl.gz"
					_ = os.Remove(trace) // of a try without a result
					ctx = codexrpc.Traced(ctx, trace)
				}
				result.Opinion, result.Tokens, err = client.Review(ctx, req, policies[k], "")
				remove()
				summary.Tokens += result.Tokens
				if err != nil {
					summary.Failed = append(summary.Failed, line+" "+side+": "+err.Error())
					ok = false
					continue
				}
				completed++
				if out != "" {
					path := saved(k)
					raw, err := json.MarshalIndent(result, "", " ")
					check(err)
					check(os.WriteFile(path+".tmp", raw, 0600))
					check(os.Rename(path+".tmp", path))
				}
			}
			blocking := []string{}
			for _, f := range result.Findings {
				if f.Blocking {
					blocking = append(blocking, f.Title)
				}
			}
			pass[k] = result.Verdict == "approve_advisory" && len(blocking) == 0
			check(json.NewEncoder(os.Stdout).Encode(map[string]any{"case": line, "side": side, "verdict": result.Verdict, "decider": result.Decider, "blocking": blocking, "tokens": result.Tokens, "ran": result.Ran}))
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

func TestReplayCountsWhatIsAlreadyPaid(t *testing.T) {
	dir := t.TempDir()
	mirror, root, out := filepath.Join(dir, "m"), filepath.Join(dir, "o__r"), filepath.Join(dir, "out")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main", mirror}, {"-C", mirror, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x", "--date=2020-01-01T00:00:00Z"}} {
		if _, err := replayGit(args...); err != nil {
			t.Fatal(err)
		}
	}
	head, err := replayGit("-C", mirror, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"1", "2", "3"} {
		write(filepath.Join(root, n, "20990101T000000.000000000Z_review_"+n+"-a.result.md"), `{"commit":"`+head+`@p@main"}`+"\n"+`{"verdict":"approve_advisory"}`+"\n")
	}
	for _, side := range []string{"old", "new"} {
		write(filepath.Join(out, "1-1-a.result-"+side+".json"), `{"verdict":"approve_advisory","tokens":100}`)
	}
	// Of the second review only the side that comes last is saved, and its logs are gone.
	write(filepath.Join(out, "2-2-a.result-old.json"), `{"verdict":"approve_advisory","tokens":180}`)
	write(filepath.Join(dir, "ids"), "1 1-a.result\n2 2-a.result\n3 3-a.result\n")
	write(filepath.Join(dir, "p", "review.md"), "x")
	for k, v := range map[string]string{"": filepath.Join(dir, "ids"), "_LEDGER": root, "_MIRROR": mirror, "_OUT": out, "_OLD": filepath.Join(dir, "p"), "_NEW": filepath.Join(dir, "p"), "_TOKENS": "400", "_RUNS": "none/none", "_BASE": "", "_CHECK": ""} {
		t.Setenv("LOOPER_REPLAY"+k, v)
	}
	// No gh here, so looking up any old log fails, as when it has expired.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(dir, "bin", "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(dir, "bin"))
	printed, err := os.Create(filepath.Join(dir, "printed"))
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = printed
	defer func() { os.Stdout = stdout }()
	TestReplayReviews(t)
	raw, err := os.ReadFile(printed.Name())
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); !strings.Contains(got, `"Pairs":1`) || !strings.Contains(got, `"Tokens":380,"BudgetStopped":true`) {
		t.Fatalf("what was already paid was not counted: %s", got)
	}
}
