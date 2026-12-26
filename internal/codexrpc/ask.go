package codexrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// AskRequest is one question to the model with a JSON-schema answer. The model can read the files in Cwd and nothing else.
type AskRequest struct {
	Instructions string
	Prompt       string
	Cwd          string
	Model        string
	Schema       json.RawMessage
}

// AskJSON runs one turn on a fresh read-only thread, decodes the answer into out, and
// returns the total tokens used.
func (c *AppServerClient) AskJSON(ctx context.Context, req AskRequest, out any) (int64, error) {
	ephemeral := true
	th, err := c.StartThread(ctx, ThreadStartParams{
		Cwd: req.Cwd, ApprovalPolicy: ApprovalUntrusted, ApprovalsReviewer: ReviewerUser,
		DeveloperInstructions: req.Instructions, Ephemeral: &ephemeral, Model: req.Model,
	})
	if err != nil {
		return 0, err
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = c.UnsubscribeThread(uctx, th.Thread.ID)
	}()
	res, err := c.StartTurn(ctx, th.Thread.ID, req.Prompt, TurnOptions{Cwd: req.Cwd, Model: req.Model, OutputSchema: req.Schema, ReadRoot: req.Cwd})
	if err != nil {
		return 0, err
	}
	for _, b := range res.BlockedApprovals {
		fmt.Printf("[codex] refused in %s: %s\n", req.Cwd, b.Command)
	}
	var tokens int64
	if res.TokenUsage != nil {
		tokens = res.TokenUsage.Total.TotalTokens
	}
	if res.Status == TurnStatusFailed {
		if res.Error != nil && res.Error.Message != "" {
			return tokens, errors.New(res.Error.Message)
		}
		return tokens, errors.New("codex turn failed")
	}
	if err := json.Unmarshal([]byte(extractJSONObject(res.Text)), out); err != nil {
		return tokens, fmt.Errorf("model answer is not the requested JSON: %w", err)
	}
	return tokens, nil
}
