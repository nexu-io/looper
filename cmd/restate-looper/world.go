package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
)

// world is GitHub as the loop sees it.
type world struct {
	*ghclient.Client
	workDir string
}

func (w world) Present(ctx context.Context, m ledger.Matter, who []string) (loop.Present, error) {
	owner, repo, _ := strings.Cut(m.Repo, "/")
	p := loop.Present{You: w.Login(), People: map[string]string{}}
	var err error
	if p.Goals, err = w.Goals(ctx, owner, repo); err != nil {
		return p, err
	}
	if p.Goals == "" { // until the repository has its own LOOPER.md
		raw, _ := os.ReadFile(filepath.Join(w.workDir, "goals", owner+"__"+repo+".md"))
		p.Goals = string(raw)
	}
	pull := false
	if m.Number != 0 {
		if _, pull, _, _, err = w.OpenState(ctx, owner, repo, m.Number); err != nil {
			return p, err
		}
	}
	switch {
	case m.Number == 0:
		s, err := w.SnapshotRepo(ctx, owner, repo)
		if err != nil {
			return p, err
		}
		p.Now = s
		for _, pr := range s.OpenPRs {
			who = append(who, pr.Author)
		}
	case pull:
		v, err := w.ViewPR(ctx, owner, repo, m.Number)
		if err != nil {
			return p, err
		}
		p.Now, p.Head, p.MayMerge, who = v, v.HeadSHA, w.MayMerge(m.Repo, v.Base), append(who, v.Author)
	default:
		v, err := w.ViewIssue(ctx, owner, repo, m.Number)
		if err != nil {
			return p, err
		}
		p.Now, who = v, append(who, v.Author)
	}
	for _, login := range who {
		if _, done := p.People[login]; done || login == "" {
			continue
		}
		if p.People[login], err = w.Permission(ctx, owner, repo, login); err != nil {
			p.People[login] = "unknown"
		}
	}
	return p, nil
}

func (w world) State(ctx context.Context, m ledger.Matter) (s loop.State, err error) {
	owner, repo, _ := strings.Cut(m.Repo, "/")
	s.Open, s.Pull, s.Head, s.Base, err = w.OpenState(ctx, owner, repo, m.Number)
	s.MayMerge = s.Pull && w.MayMerge(m.Repo, s.Base)
	return s, final(err)
}

var refusals = []int{http.StatusForbidden, http.StatusNotFound, http.StatusNotAcceptable, http.StatusGone, http.StatusUnprocessableEntity}

// final marks what GitHub refused for good. Rate limits have their own error types.
func final(err error) error {
	var refused *gh.ErrorResponse
	if errors.Is(err, ghclient.ErrWriteBlocked) || errors.Is(err, ghclient.ErrUnknownLabel) || errors.Is(err, ghclient.ErrRefused) ||
		errors.As(err, &refused) && slices.Contains(refusals, refused.Response.StatusCode) {
		return errors.Join(loop.ErrFinal, err)
	}
	return err
}

func (w world) Before(ctx context.Context, m ledger.Matter, step loop.Step) (before string, err error) {
	owner, repo, _ := strings.Cut(m.Repo, "/")
	missing := fmt.Errorf("%w: the change is missing", loop.ErrFinal)
	switch step.Action {
	case "edit_label":
		if step.LabelChange == nil {
			return "", missing
		}
		before, err = w.LabelsBefore(ctx, owner, repo, step.LabelChange)
	case "edit_milestone":
		if step.MilestoneChange == nil {
			return "", missing
		}
		before, err = w.MilestoneBefore(ctx, owner, repo, step.MilestoneChange)
	case "edit":
		if step.IssueChange == nil {
			return "", missing
		}
		before, err = w.IssueBefore(ctx, owner, repo, m.Number, step.IssueChange)
	case "github":
		if step.Request == nil {
			return "", missing
		}
		before, err = w.RequestBefore(ctx, owner, repo, m.Number, step.Request)
	}
	return before, final(err)
}

func (w world) Act(ctx context.Context, m ledger.Matter, key string, since time.Time, now loop.State, step loop.Step) (string, error) {
	owner, repo, _ := strings.Cut(m.Repo, "/")
	switch step.Action {
	case "approve":
		url, err := w.Approve(ctx, owner, repo, m.Number, now.Head, now.Base, step.Text)
		return url, final(err)
	case "merge":
		how, err := w.Merge(ctx, owner, repo, m.Number, now.Head, now.Base)
		return how, final(err)
	case "cancel_merge":
		how, err := w.CancelMerge(ctx, owner, repo, m.Number, now.Head, now.Base)
		return how, final(err)
	case "github":
		did, err := w.Request(ctx, owner, repo, m.Number, now.Head, step.Request)
		return did, final(err)
	}
	if step.Action == "label" {
		if err := w.ChangeLabels(ctx, owner, repo, m.Number, step.Labels); err != nil {
			return "", final(err)
		}
		return strings.Join(step.Labels, ", "), nil
	}
	if step.Action == "edit_label" {
		did, err := w.ChangeLabel(ctx, owner, repo, step.LabelChange)
		return did, final(err)
	}
	if step.Action == "edit_milestone" {
		did, err := w.ChangeMilestone(ctx, owner, repo, step.MilestoneChange)
		return did, final(err)
	}
	if step.Action == "edit" {
		did, err := w.ChangeIssue(ctx, owner, repo, m.Number, step.IssueChange)
		return did, final(err)
	}
	if step.Action == "open_issue" {
		title, body, _ := strings.Cut(strings.TrimSpace(step.Text), "\n")
		url, err := w.OpenIssueOnce(ctx, owner, repo, key, since, strings.TrimLeft(title, "# "), body)
		return url + "\n" + step.Text, final(err)
	}
	url, err := w.CommentOnce(ctx, owner, repo, m.Number, key, since, step.Text)
	return url + "\n" + step.Text, final(err)
}

func (w world) FetchPRMetadata(ctx context.Context, owner, repo string, number int) (*ghclient.PRMetadata, error) {
	meta, err := w.Client.FetchPRMetadata(ctx, owner, repo, number)
	return meta, final(err)
}

func (w world) FetchPRDiff(ctx context.Context, owner, repo string, number int) (string, error) {
	diff, err := w.Client.FetchPRDiff(ctx, owner, repo, number)
	return diff, final(err)
}

// judgmentSchema is the shape of an answer, the same for every matter.
var judgmentSchema = func() json.RawMessage {
	object := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": slices.Sorted(maps.Keys(props))}
	}
	text := map[string]any{"type": "string"}
	list := func(of any) map[string]any { return map[string]any{"type": "array", "items": of} }
	enum := func(of ...string) map[string]any { return map[string]any{"type": "string", "enum": of} }
	yes := map[string]any{"type": "boolean"}
	orNull := func(props map[string]any) map[string]any {
		return map[string]any{"anyOf": []any{map[string]any{"type": "null"}, object(props)}}
	}
	raw, err := json.Marshal(object(map[string]any{
		"assessment": text, "nextCheckMinutes": map[string]any{"type": "integer"}, "waitingFor": list(enum("ci-passed", "ci-failed")),
		"steps": list(object(map[string]any{
			"action": enum("note", "review", "reply", "label", "edit", "ask_human", "open_issue", "edit_label", "edit_milestone", "approve", "merge", "cancel_merge", "github", "fix"),
			"to":     text, "why": text, "text": text, "labels": list(text),
			"labelChange": orNull(map[string]any{"name": text, "newName": text, "description": text, "color": text, "remove": yes}),
			"milestoneChange": orNull(map[string]any{
				"title": text, "newTitle": text, "description": text, "dueOn": text, "state": enum("", "open", "closed"), "remove": yes,
			}),
			"issueChange": orNull(map[string]any{"title": text, "body": text, "state": enum("", "open", "completed", "not_planned"), "milestone": text}),
			"request":     orNull(map[string]any{"method": enum("POST", "PUT", "PATCH", "DELETE"), "path": text, "body": text}),
		})),
	}))
	if err != nil {
		panic(err) // built from literals
	}
	return raw
}()

func newLoop(rt *appRuntime, facts *ledger.Ledger, policiesDir, model, workDir string) *loop.Loop {
	w := world{rt.GHClient, workDir}
	executor := &codexrpc.CodexReviewExecutor{Client: rt.CodexClient, PoliciesDir: policiesDir, Model: model}
	return &loop.Loop{
		Ledger: facts, World: w,
		Batch: 20 * time.Second, Retry: 10 * time.Minute, PublicPerDay: 1000,
		Review: loop.Reviewer{
			Observer: w, Worktrees: rt.Mirrors, PolicyHash: func() string { return computePolicyHash(policiesDir) },
			Run: func(ctx context.Context, req codexrpc.ReviewRequest) (*codexrpc.ReviewReport, error) {
				owner, repo, _ := strings.Cut(req.Repo, "/")
				// On an error the role stays empty and the reviewer treats the author as unknown.
				req.AuthorRole, _ = rt.GHClient.Permission(ctx, owner, repo, req.Author)
				return executor.ReviewPR(ctx, req)
			},
		},
		Judge: func(ctx context.Context, m ledger.Matter, prompt string) (j loop.Judgment, tokens int64, err error) {
			// Read each time, so editing the policy takes effect without a restart.
			policy, err := os.ReadFile(filepath.Join(policiesDir, "looper.md"))
			if err != nil {
				return j, 0, err
			}
			dir, err := filepath.Abs(facts.RepoDir(m.Repo))
			if err != nil {
				return j, 0, err
			}
			ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			defer cancel()
			tokens, err = rt.CodexClient.AskJSON(ctx, codexrpc.AskRequest{
				Instructions: string(policy), Prompt: prompt, Cwd: dir, Model: model, Schema: judgmentSchema,
			}, &j)
			if err != nil {
				return j, tokens, fmt.Errorf("after %d tokens: %w", tokens, err)
			}
			return j, tokens, nil
		},
	}
}
