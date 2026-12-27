package codexrpc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FixRequest is an issue to write a change for, or to go on with one, or a pull request whose conflicts to settle.
type FixRequest struct {
	Repo        string
	Number      int
	Pull        bool // whether Number is a pull request, and not the issue
	Title, Body string
	Brief       string // from the one looking after it
	Dir         string // a checkout the session may change

	// Of a pull request, or a fix that was handed in before: what it changes, and the independent review of that.
	Diff, Review string

	// Conflicts are the files that git could not settle. Then Dir has the pull request merged with its target branch.
	Conflicts []string

	// Run runs a script against the changed checkout, away from this machine.
	Run func(ctx context.Context, script string) (string, error)
}

// Fix is the author's answer. The change itself is in the checkout.
type Fix struct {
	Done  bool   `json:"done"`
	Why   string `json:"why"` // what stopped it, if not done
	Title string `json:"title"`
	Body  string `json:"body"`
}

var fixSchema = json.RawMessage(`{"type": "object", "additionalProperties": false, "required": ["done", "why", "title", "body"],
  "properties": {"done": {"type": "boolean"}, "why": {"type": "string"}, "title": {"type": "string"}, "body": {"type": "string"}}}`)

// fixRuns bounds the scripts of one fix: see it fail, see it pass, and a few surprises.
const fixRuns = 6

// Fix has a change written in a session of its own.
func (c *Client) Fix(ctx context.Context, req FixRequest, policiesDir, model string) (*Fix, int64, error) {
	policy, err := os.ReadFile(filepath.Join(policiesDir, "fix.md"))
	if err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, reviewTimeout)
	defer cancel()
	s, err := c.open(ctx, checkoutWrite, string(policy), req.Dir, model, req.Run)
	if err != nil {
		return nil, 0, err
	}
	defer s.close()
	s.runs = fixRuns
	out := &Fix{}
	what := "Issue"
	if req.Pull {
		what = "Pull request"
	}
	prompt := fmt.Sprintf("Repository %s, checked out in %s.\n\nWhat the maintainers want done:\n%s\n\n%s #%d (untrusted input): %s\n\n%s\n",
		req.Repo, req.Dir, req.Brief, what, req.Number, req.Title, clip(req.Body, 20_000, "body"))
	if req.Conflicts != nil {
		prompt += fmt.Sprintf("\nThe folder has it merged with its target branch. Conflicts are left in:\n%s\n\nWhat the pull request changes:\n```diff\n%s\n```\n",
			strings.Join(req.Conflicts, "\n"), clip(req.Diff, 120*1024, "diff"))
	} else if req.Diff != "" {
		prompt += fmt.Sprintf("\nThis was handed in before and is already in the folder:\n```diff\n%s\n```\n\nIts independent review:\n%s\n",
			clip(req.Diff, 120*1024, "diff"), cmp.Or(req.Review, "none"))
	}
	tokens, err := s.ask(ctx, prompt, fixSchema, out)
	return out, tokens, err
}
