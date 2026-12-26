package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/restateobj"
)

var decisionSchema = json.RawMessage(`{
  "type": "object", "additionalProperties": false,
  "required": ["assessment", "steps", "nextCheckMinutes", "memory"],
  "properties": {
    "assessment": {"type": "string"},
    "steps": {"type": "array", "items": {
      "type": "object", "additionalProperties": false,
      "required": ["action", "number", "why", "instructions", "labels"],
      "properties": {
        "action": {"type": "string", "enum": ["review_pr", "reply", "label", "close", "fix", "ask_human"]},
        "number": {"type": "integer"},
        "why": {"type": "string"},
        "instructions": {"type": "string"},
        "labels": {"type": "array", "items": {"type": "string"}}
      }}},
    "nextCheckMinutes": {"type": "integer"},
    "memory": {"type": "string"}
  }
}`)

// modelBucket is the quota shared by every model call.
const modelBucket = "llm-global"

func newSteward(rt *appRuntime, policiesDir, model, workDir string, limit restateobj.AcquireReq, policyHash string) *restateobj.Steward {
	dir := filepath.Join(workDir, "steward")
	return &restateobj.Steward{
		PolicyHash:  policyHash,
		LimitBucket: modelBucket,
		Limit:       &limit,
		Snapshot:    rt.GHClient.SnapshotRepo,
		Permission:  rt.GHClient.Permission,
		Dir:         dir,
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
		Decide: func(ctx context.Context, in restateobj.DecideInput) (restateobj.Decision, int64, error) {
			var d restateobj.Decision
			// Read each time, so editing the policy takes effect without a restart.
			policy, err := os.ReadFile(filepath.Join(policiesDir, "steward.md"))
			if err != nil {
				return d, 0, err
			}
			if in.Snapshot.Goals == "" {
				in.Snapshot.Goals = localGoals(workDir, in.Repo)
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
			cwd, err := os.MkdirTemp(absWorkDir, "steward-cwd-")
			if err != nil {
				return d, 0, err
			}
			defer os.RemoveAll(cwd)
			start := time.Now()
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			tokens, err := rt.CodexClient.AskJSON(ctx, codexrpc.AskRequest{
				Instructions: string(policy), Cwd: cwd, Model: model, Schema: decisionSchema,
				Prompt: "Decide what this repository needs now. Current situation as JSON:\n" + string(raw),
			}, &d)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[steward] %s: decision failed: %v\n", in.Repo, err)
				return d, tokens, err
			}
			fmt.Printf("[steward] %s: %d signals -> %d steps in %s, %d tokens\n", in.Repo, len(in.Signals), len(d.Steps), time.Since(start).Round(time.Second), tokens)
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
