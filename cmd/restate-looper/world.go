package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
	"restate-looper/internal/loop"
)

// world is GitHub as the loop sees it.
type world struct {
	*ghclient.Client
	workDir string
	heard   *channel
	fixIn   map[string]string // lowercase owner/repo -> the branch that fixes start from and go into
	fixer   *ghclient.Fixer   // nil if fixes are only written down
}

func (w world) Hear(ctx context.Context, m ledger.Matter, since time.Time) error {
	return final(w.heard.Hear(ctx, w.Client, m, since))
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
	mayMerge := false
	var now ghclient.Status
	if m.Number != 0 {
		if now, err = w.Status(ctx, owner, repo, m.Number); err != nil {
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
	case now.Pull:
		v, err := w.ViewPR(ctx, owner, repo, m.Number)
		if err != nil {
			return p, err
		}
		p.Now, p.Head, who = v, v.HeadSHA, append(who, v.Author)
		mayMerge = w.MayApprove(m.Repo, v.Base)
	default:
		v, err := w.ViewIssue(ctx, owner, repo, m.Number)
		if err != nil {
			return p, err
		}
		p.Now, who = v, append(who, v.Author)
	}
	p.MayFix = w.mayFix(m.Repo, now)
	if w.CanAct(m.Repo) {
		p.Requests = w.Requests(m.Repo, m.Number, now.Pull, mayMerge)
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
	s.Status, err = w.Status(ctx, owner, repo, m.Number)
	s.Shared = s.Shared && w.fixer.Issue(m.Repo, s.Status) == 0 // nobody has to be told about its own
	s.MayMerge, s.MayFix = s.Pull && w.MayApprove(m.Repo, s.Base), w.mayFix(m.Repo, s.Status)
	return s, final(err)
}

// final marks what asking again cannot change.
func final(err error) error {
	if ghclient.Final(err) {
		return errors.Join(loop.ErrFinal, err)
	}
	return err
}

func (w world) Needs(m ledger.Matter, step loop.Step) (ghclient.Needs, error) {
	return w.RequestNeeds(m.Repo, m.Number, request(step))
}

func (w world) Before(ctx context.Context, m ledger.Matter, step loop.Step) (string, error) {
	before, err := w.RequestBefore(ctx, m.Repo, m.Number, request(step))
	return before, final(err)
}

func (w world) Act(ctx context.Context, m ledger.Matter, now loop.State, step loop.Step, still func() error) (string, error) {
	r := request(step)
	if r != nil {
		r.Still = still
	}
	did, err := w.Request(ctx, m.Repo, m.Number, now.Head, now.Base, r)
	return did, final(err)
}

func request(step loop.Step) *ghclient.Request {
	if step.Request == nil {
		return nil
	}
	r := *step.Request
	r.Text = step.Text
	return &r
}

func (w world) FetchPR(ctx context.Context, owner, repo string, number int) (*ghclient.PR, error) {
	pr, err := w.Client.FetchPR(ctx, owner, repo, number)
	if err == nil {
		pr.AskedFor, err = w.AskedFor(ctx, w.fixer, owner+"/"+repo, pr)
	}
	return pr, final(err)
}

func (w world) Agreed(ctx context.Context, m ledger.Matter, head string, since time.Time) (bool, error) {
	owner, repo, _ := strings.Cut(m.Repo, "/")
	ok, err := w.Client.Agreed(ctx, owner, repo, m.Number, head, since)
	return ok, final(err)
}

// The shape of an answer, the same for every matter.
var judgmentSchema, schemaWithTell = answers("note", "review", "fix", "github"), answers("note", "review", "fix", "github", "tell")

func answers(actions ...string) json.RawMessage {
	object := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": slices.Sorted(maps.Keys(props))}
	}
	text := map[string]any{"type": "string"}
	list := func(of any) map[string]any { return map[string]any{"type": "array", "items": of} }
	enum := func(of ...string) map[string]any { return map[string]any{"type": "string", "enum": of} }
	raw, err := json.Marshal(object(map[string]any{
		"assessment": text, "nextCheckMinutes": map[string]any{"type": "integer"}, "waitingFor": list(enum("ci-passed", "ci-failed")),
		"steps": list(object(map[string]any{
			"action": enum(actions...), "to": text, "why": text, "text": text,
			"request": map[string]any{"anyOf": []any{map[string]any{"type": "null"}, object(map[string]any{
				"method": enum("POST", "PUT", "PATCH", "DELETE"), "path": text, "fields": text,
			})}},
		})),
	}))
	if err != nil {
		panic(err) // built from literals
	}
	return raw
}

var patrolSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["notes"],"properties":{"notes":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["to","text"],"properties":{"to":{"type":"array","items":{"type":"integer"}},"text":{"type":"string"}}}}}}`)

func patrol(ctx context.Context, codex *codexrpc.Client, policiesDir, model, dir, list string) ([]loop.PatrolNote, int64, error) {
	policy, err := os.ReadFile(filepath.Join(policiesDir, "patrol.md"))
	if err != nil {
		return nil, 0, err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var out struct{ Notes []loop.PatrolNote }
	tokens, err := codex.Ask(ctx, codexrpc.Question{Instructions: string(policy), Prompt: list, Dir: dir, Model: model, Schema: patrolSchema}, &out)
	return out.Notes, tokens, err
}

// instructed is what the model is told and may answer. Without private messages it reads nothing about them.
func instructed(policiesDir string, tell bool) (string, json.RawMessage, error) {
	policy, err := os.ReadFile(filepath.Join(policiesDir, "looper.md"))
	if err != nil || !tell {
		return string(policy), judgmentSchema, err
	}
	more, err := os.ReadFile(filepath.Join(policiesDir, "tell.md"))
	return string(policy) + string(more), schemaWithTell, err
}

func newLoop(ch *channel, client *ghclient.Client, codex *codexrpc.Client, facts *ledger.Ledger, policiesDir, model, workDir string, runCode bool, fixIn map[string]string, fixer *ghclient.Fixer, people []string) *loop.Loop {
	w := world{client, workDir, ch, fixIn, fixer}
	checkouts := &ghclient.Checkouts{Dir: workDir, People: people}
	var l *loop.Loop
	l = &loop.Loop{
		Ledger: facts, World: w, Bases: ch.repos,
		Batch: 3 * time.Second, Retry: 10 * time.Minute, PublicPerDay: 1000,
		Review: loop.Reviewer{
			Observer: w, Checkout: checkouts.Checkout, ForPeople: checkouts.ForPeople, Shares: checkouts.Shares, Policies: func() ([]loop.Policy, error) { return reviewPolicies(policiesDir) },
			Run: func(ctx context.Context, req codexrpc.ReviewRequest, policy string) (*codexrpc.Opinion, int64, error) {
				owner, repo, _ := strings.Cut(req.Repo, "/")
				// On an error the role stays empty and the reviewer treats the author as unknown.
				req.AuthorRole, _ = client.Permission(ctx, owner, repo, req.Author)
				if runCode {
					req.Run = func(ctx context.Context, script string) (string, error) {
						out, err := client.RunCode(ctx, req.Repo, req.PRNumber, req.HeadSHA, req.BaseRef, script)
						fmt.Printf("[review] %s#%d ran %d bytes of script: %v\n", req.Repo, req.PRNumber, len(script), err)
						return out, err
					}
				}
				return codex.Review(ctx, req, policy, model)
			},
		},
		Judge: func(ctx context.Context, m ledger.Matter, prompt string) (j loop.Judgment, tokens int64, err error) {
			// Read each time, so editing the policy takes effect without a restart.
			instructions, schema, err := instructed(policiesDir, l.Tell != nil)
			if err != nil {
				return j, 0, err
			}
			dir, err := filepath.Abs(facts.RepoDir(m.Repo))
			if err != nil {
				return j, 0, err
			}
			ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			defer cancel()
			tokens, err = codex.Ask(ctx, codexrpc.Question{
				Instructions: instructions, Prompt: prompt, Dir: dir, Model: model, Schema: schema,
			}, &j)
			if err != nil {
				return j, tokens, fmt.Errorf("after %d tokens: %w", tokens, err)
			}
			j.Instructions = instructions
			return j, tokens, nil
		},
	}
	l.Patrol = func(ctx context.Context, m ledger.Matter, list string) ([]loop.PatrolNote, int64, error) {
		return patrol(ctx, codex, policiesDir, model, facts.RepoDir(m.Repo), list)
	}
	if len(fixIn) > 0 {
		l.Fix = w.fix(checkouts, func(ctx context.Context, req codexrpc.FixRequest) (*codexrpc.Fix, int64, error) {
			if !req.Pull && req.Diff == "" { // the first change for an issue
				if err := sameCause(facts, req, func(q codexrpc.Question, out any) (int64, error) {
					ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
					defer cancel()
					q.Dir, q.Model = req.Dir, model
					return codex.Ask(ctx, q, out)
				}); err != nil && ctx.Err() == nil {
					l.Report(fmt.Errorf("%s#%d: its cause was not compared: %w", req.Repo, req.Number, err))
				}
			}
			return codex.Fix(ctx, req, policiesDir, model)
		})
	}
	return l
}
