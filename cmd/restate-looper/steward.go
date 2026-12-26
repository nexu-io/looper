package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/restateobj"
)

// decisionSchema is the shape of an answer. A repository and a pull request can take
// different steps, and only a pull request reports upwards.
func decisionSchema(pull bool) json.RawMessage {
	actions := []string{"follow", "reply", "label", "close", "fix", "ask_human"}
	if pull {
		actions[0] = "review"
	}
	object := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": slices.Sorted(maps.Keys(props))}
	}
	text, number := map[string]any{"type": "string"}, map[string]any{"type": "integer"}
	list := func(of any) map[string]any { return map[string]any{"type": "array", "items": of} }
	step := map[string]any{"action": map[string]any{"type": "string", "enum": actions}, "why": text, "instructions": text, "labels": list(text)}
	answer := map[string]any{
		"assessment": text, "nextCheckMinutes": number, "memory": text,
		"waitingFor": list(map[string]any{"type": "string", "enum": []string{"ci_passed", "ci_failed"}}),
	}
	if pull {
		report := object(map[string]any{"decisionWanted": text, "facts": text, "sources": list(text)})
		answer["report"] = map[string]any{"anyOf": []any{report, map[string]any{"type": "null"}}}
	} else {
		step["number"] = number
		answer["focus"] = text
	}
	answer["steps"] = list(object(step))
	raw, err := json.Marshal(object(answer))
	if err != nil {
		panic(err) // built from literals
	}
	return raw
}

// modelBucket is the quota shared by every model call.
const modelBucket = "llm-global"

// reviewTurns is what one review can cost: the review, then the maintainer's second look.
const reviewTurns = 2

func newMatter(rt *appRuntime, policiesDir, model, workDir string, limit restateobj.AcquireReq, policyHash string) restateobj.Matter {
	reviewLimit := limit
	reviewLimit.Tokens = reviewTurns
	executor := &codexrpc.CodexReviewExecutor{Client: rt.CodexClient, PoliciesDir: policiesDir, Model: model}
	return restateobj.Matter{
		Reviewer: restateobj.Reviewer{
			Observer: rt.GHClient, Worktrees: rt.Mirrors, PolicyHash: policyHash, Limit: &reviewLimit,
			Dir: filepath.Join(workDir, "shadow"),
			Review: func(ctx context.Context, req codexrpc.ReviewRequest) (*codexrpc.ReviewReport, error) {
				owner, repo, _ := strings.Cut(req.Repo, "/")
				// On an error the role stays empty and the reviewer treats the author as unknown.
				req.AuthorRole, _ = rt.GHClient.Permission(ctx, owner, repo, req.Author)
				return executor.ReviewPR(ctx, req)
			},
		},
		LimitBucket: modelBucket,
		Limit:       &limit,
		Repository:  rt.GHClient.SnapshotRepo,
		PullRequest: rt.GHClient.ViewPR,
		Permission:  rt.GHClient.Permission,
		Dir:         filepath.Join(workDir, "steward"),
		Login:       rt.GHClient.Login(),
		CanAct:      rt.GHClient.CanAct,
		Act: func(ctx context.Context, owner, repo, key string, step restateobj.Step) (string, error) {
			if step.Action == "label" {
				if err := rt.GHClient.ChangeLabels(ctx, owner, repo, step.Number, step.Labels); err != nil {
					return "", err
				}
				return "done", nil
			}
			url, err := rt.GHClient.CommentOnce(ctx, owner, repo, step.Number, key, step.Instructions)
			if err != nil {
				return "", err
			}
			return "posted: " + url, nil
		},
		Decide: func(ctx context.Context, in restateobj.View) (restateobj.Decision, int64, error) {
			var d restateobj.Decision
			role, goals, what := "steward.md", (*string)(nil), in.Repo
			if in.PullRequest != nil {
				role, goals, what = "pull-request.md", &in.Brief.Goals, restateobj.PullKey(in.Repo, in.PullRequest.Number)
			} else {
				goals = &in.Repository.Goals
			}
			if *goals == "" {
				*goals = localGoals(workDir, in.Repo)
			}
			// Read each time, so editing the policy takes effect without a restart.
			var policy []byte
			for _, name := range []string{role, "common.md"} {
				part, err := os.ReadFile(filepath.Join(policiesDir, name))
				if err != nil {
					return d, 0, err
				}
				policy = append(append(policy, part...), '\n')
			}
			raw, err := json.Marshal(in)
			if err != nil {
				return d, 0, err
			}
			// An empty directory: the model gets its facts from the prompt, not from this machine.
			// Under the work directory, because the sandbox cannot read the system temp directory.
			absWorkDir, err := filepath.Abs(workDir)
			if err != nil {
				return d, 0, err
			}
			cwd, err := os.MkdirTemp(absWorkDir, "decide-cwd-")
			if err != nil {
				return d, 0, err
			}
			defer os.RemoveAll(cwd)
			start := time.Now()
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			tokens, err := rt.CodexClient.AskJSON(ctx, codexrpc.AskRequest{
				Instructions: string(policy), Cwd: cwd, Model: model, Schema: decisionSchema(in.PullRequest != nil),
				Prompt: "Decide what is needed now. Current situation as JSON:\n" + string(raw),
			}, &d)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[matter] %s: decision failed: %v\n", what, err)
				return d, tokens, err
			}
			fmt.Printf("[matter] %s: %d signals -> %d steps in %s, %d tokens\n", what, len(in.Signals), len(d.Steps), time.Since(start).Round(time.Second), tokens)
			return d, tokens, nil
		},
	}
}

// localGoals is used until the repo has its own LOOPER.md.
func localGoals(workDir, repo string) string {
	raw, err := os.ReadFile(filepath.Join(workDir, "goals", strings.ReplaceAll(repo, "/", "__")+".md"))
	if err != nil {
		return ""
	}
	return string(raw)
}
