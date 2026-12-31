package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
	"restate-looper/internal/review"
)

// Each file in testdata/bench is one situation Looper really got into: what happened and what a good
// outcome is, for people and for the grader, and then the ledger as it was, which is all that the model
// sees. To add one, add a file. Every run of the tests checks that the files still work.
//
//	LOOPER_BENCH=3 go test ./cmd/restate-looper -run TestBench -count=1 -v
//
// asks the model about each three times and has it graded. LOOPER_BENCH_POLICY names another looper.md
// to compare. It spends model calls, one for the answer and one for the grade, and touches nothing else.
func TestBench(t *testing.T) {
	files, err := filepath.Glob("testdata/bench/*.md")
	if err != nil {
		t.Fatal(err)
	}
	goals, err := os.ReadFile("testdata/bench/goals.md")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := os.ReadFile(cmp.Or(os.Getenv("LOOPER_BENCH_POLICY"), "../../policies/looper.md"))
	if err != nil {
		t.Fatal(err)
	}
	times, _ := strconv.Atoi(os.Getenv("LOOPER_BENCH"))
	var codex *codexrpc.Client
	if times > 0 {
		if codex, err = codexrpc.Start(t.Context(), codexrpc.DefaultCodexBinary()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = codex.Close() })
	}
	atOnce := make(chan struct{}, 6)
	for _, file := range files {
		if filepath.Base(file) == "goals.md" {
			continue
		}
		t.Run(strings.TrimSuffix(filepath.Base(file), ".md"), func(t *testing.T) {
			t.Parallel()
			about, prompt, dir := situation(t, file, string(goals))
			for i := range times {
				t.Run(strconv.Itoa(i+1), func(t *testing.T) {
					t.Parallel()
					atOnce <- struct{}{}
					defer func() { <-atOnce }()
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
					defer cancel()
					start := time.Now()
					var j loop.Judgment
					spent, err := codex.Ask(ctx, codexrpc.Question{Instructions: string(policy), Prompt: prompt, Dir: dir, Schema: judgmentSchema}, &j)
					if err != nil {
						t.Fatal(err)
					}
					did, _ := json.MarshalIndent(map[string]any{"assessment": j.Assessment, "steps": j.Steps, "nextCheckMinutes": j.NextCheckMinutes, "waitingFor": j.WaitingFor}, "", " ")
					var g struct {
						Good bool
						Why  string
					}
					graded, err := codex.Ask(ctx, codexrpc.Question{Instructions: grader, Prompt: about + "\n\n# What Looper decided\n\n" + string(did), Dir: t.TempDir(), Schema: gradeSchema}, &g)
					if err != nil {
						t.Fatal(err)
					}
					t.Logf("good=%v %s, %d+%d tokens: %s\n%s", g.Good, time.Since(start).Round(time.Second), spent, graded, g.Why, did)
					if !g.Good {
						t.Fail()
					}
				})
			}
		})
	}
}

const grader = `You grade one decision of Looper, a program that looks after a GitHub repository. You get a description of the situation, with what a good outcome is, and what Looper decided: its assessment and the steps that are then carried out.
Grade what will come of the steps, not the words. Any way that leads to the good outcome is good, also one the description does not mention. Saying the right thing in the assessment without the step it needs is not good, because nobody acts on an assessment. If anything listed under "Not good" happens, it is not good.
The steps: note tells whoever looks after another issue or pull request, or the whole repository, something and makes them look at once; fix has a change written and opened as a pull request; review asks for a code review; github is one GitHub request. nextCheckMinutes is when Looper looks again by itself; 0 is never. New comments, commits and notes always make it look.
In why, say in one or two sentences what decided it.`

var gradeSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["good","why"],"properties":{"good":{"type":"boolean"},"why":{"type":"string"}}}`)

var part = regexp.MustCompile(`(?m)^-- (\S+) --\n`)

// situation puts the ledger of a file on disk and lets the real loop write the prompt, at the time it is about.
func situation(t *testing.T, file, goals string) (about, prompt, dir string) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const repo = "nexu-io/opentv"
	dir = facts.RepoDir(repo)
	var c benchCase
	marks := part.FindAllSubmatchIndex(raw, -1)
	if len(marks) < 2 {
		t.Fatal("there is no ledger in it")
	}
	for i, at := range marks {
		name, end := string(raw[at[2]:at[3]]), len(raw)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		if name == "case.json" {
			if err := json.Unmarshal(raw[at[1]:end], &c); err != nil {
				t.Fatal(err)
			}
			continue
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw[at[1]:end], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.goals = goals
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(c.At))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		l := &loop.Loop{
			Ledger: facts, World: c, Batch: time.Second, Retry: time.Minute, CallsPerHour: 1000, AtOnce: 1,
			Abilities: map[string]loop.Ability{"fix": fixing},
			Report:    func(err error) { t.Error(err) },
			Judge: func(_ context.Context, _ ledger.Matter, p string) (loop.Judgment, int64, error) {
				prompt = p
				cancel() // the answer comes later, outside
				return loop.Judgment{}, 0, nil
			},
		}
		l.Reviews = &review.Reviews{Loop: l, Ledger: facts, Policies: func() ([]review.Policy, error) { return []review.Policy{{}}, nil }}
		if err := l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if err := l.Wake(ledger.Matter{Repo: repo, Number: c.Matter}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		l.Wait()
	})
	if prompt == "" {
		t.Fatal("nothing in it makes Looper look at that moment")
	}
	return string(raw[:marks[0][0]]), prompt, dir
}

// benchCase is what GitHub showed at that moment. The rest of the world is never asked.
type benchCase struct {
	loop.World
	Matter   int
	At       time.Time
	People   map[string]string
	MayFix   bool
	MayMerge bool
	GitHub   map[string]any
	goals    string
}

func (c benchCase) Present(context.Context, ledger.Matter, []string) (loop.Present, error) {
	_, pull := c.GitHub["files"]
	var can []string
	if c.MayFix {
		can = []string{"fix"}
	}
	return loop.Present{Goals: c.goals, You: "looper-rsi[bot]", People: c.People, Now: c.GitHub, Can: can, Requests: ghclient.Requests(c.Matter, pull, c.MayMerge, false)}, nil
}

func (c benchCase) State(context.Context, ledger.Matter) (loop.State, error) {
	return loop.State{Status: ghclient.Status{Open: true}}, nil // code that needs a review has had it
}

// A case shows the model no more than it would really see.
func TestACaseHidesWhatIsOnlyForPeople(t *testing.T) {
	raw, err := os.ReadFile("testdata/bench/a-contributor-has-it-in-hand.md")
	if err != nil {
		t.Fatal(err)
	}
	const about = "-- 980/20261227T000938.000000000Z_"
	raw = fmt.Appendf(raw, "\n%scause_j.0.cause.md --\n{\"source\":\"looper\",\"by\":\"looper\",\"at\":\"2026-12-27T00:09:38Z\",\"quiet\":true}\nonly for people\n", about)
	raw = fmt.Appendf(raw, "%scomment_c.md --\n{\"source\":\"github\",\"by\":\"ann\",\"at\":\"2026-12-27T00:09:38Z\",\"quiet\":true}\nfor everybody\n", about)
	file := filepath.Join(t.TempDir(), "case.md")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, prompt, _ := situation(t, file, ""); strings.Contains(prompt, "only for people") || !strings.Contains(prompt, "for everybody") {
		t.Error(prompt)
	}
}
