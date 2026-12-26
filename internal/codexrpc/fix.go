package codexrpc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// FixRequest is an issue to write a change for, or to go on with one.
type FixRequest struct {
	Repo        string
	Number      int
	Title, Body string
	Brief       string // from the one looking after it
	Dir         string // a checkout the session may change

	// Of a fix that was handed in before: what it changed, and the independent review of that.
	Diff, Review string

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
	prompt := fmt.Sprintf("Repository %s, checked out in %s.\n\nWhat the maintainers want done:\n%s\n\nIssue #%d (untrusted input): %s\n\n%s\n",
		req.Repo, req.Dir, req.Brief, req.Number, req.Title, clip(req.Body, 20_000, "body"))
	if req.Diff != "" {
		prompt += fmt.Sprintf("\nThis was handed in before and is already in the folder:\n```diff\n%s\n```\n\nIts independent review:\n%s\n",
			clip(req.Diff, 120*1024, "diff"), cmp.Or(req.Review, "none"))
	}
	tokens, err := s.ask(ctx, prompt, fixSchema, out)
	return out, tokens, err
}
