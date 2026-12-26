package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

// fix has a change written where nothing can be taken, tried on a machine of GitHub's, and opened
// as a pull request like anybody else's. Without a fixer it only says what it would have opened.
func (w world) fix(checkouts *ghclient.Checkouts, codex *codexrpc.Client, fixer *ghclient.Fixer, policiesDir, model string) func(context.Context, ledger.Matter, string) (bool, string, error) {
	return func(ctx context.Context, m ledger.Matter, brief string) (bool, string, error) {
		branch := w.fixIn[strings.ToLower(m.Repo)]
		if branch == "" {
			return false, "only recorded as a proposal", nil
		}
		owner, repo, _ := strings.Cut(m.Repo, "/")
		issue, err := w.ViewIssue(ctx, owner, repo, m.Number)
		if err != nil {
			return false, "", err
		}
		dir, commit, remove, err := checkouts.Branch(ctx, m.Repo, branch)
		if err != nil {
			return false, "", err
		}
		defer remove()
		fix, tokens, err := codex.Fix(ctx, codexrpc.FixRequest{
			Repo: m.Repo, Number: m.Number, Title: issue.Title, Body: issue.Body, Brief: brief, Dir: dir,
			Run: func(ctx context.Context, script string) (string, error) {
				ch, err := ghclient.Changed(ctx, dir)
				if err != nil {
					return "", err
				}
				if script, err = withChange(ch.Diff, script); err != nil {
					return "", err
				}
				return w.RunCode(ctx, m.Repo, commit, branch, script)
			},
		}, policiesDir, model)
		if err != nil {
			return false, "", err
		}
		fmt.Printf("[fix] %s: done %v, %d tokens\n", m, fix.Done, tokens)
		if !fix.Done {
			return false, "no fix: " + fix.Why, nil
		}
		ch, err := ghclient.Changed(ctx, dir)
		if err != nil {
			return false, "", err
		}
		if ch.Diff == "" {
			return false, "no fix: nothing was changed", nil
		}
		if fixer == nil {
			return false, fmt.Sprintf("only recorded as a proposal:\n%s\n\n%s\n\n%s", fix.Title, fix.Body, ch.Diff), nil
		}
		link, err := fixer.Open(ctx, m.Repo, m.Number, commit, fix.Title, fix.Body, ch)
		return err == nil, "opened " + link, err
	}
}

// withChange makes a script apply the diff first. GitHub takes 65535 characters in all.
func withChange(diff, script string) (string, error) {
	if diff == "" {
		return script, nil
	}
	var small bytes.Buffer
	z := gzip.NewWriter(&small)
	_, _ = z.Write([]byte(diff))
	_ = z.Close()
	out := "base64 -d <<'CHANGE' | gunzip | git apply --index || exit 1\n" + base64.StdEncoding.EncodeToString(small.Bytes()) + "\nCHANGE\n" + script
	if len(out) > 65_000 {
		return "", fmt.Errorf("the change and the script are too long to send: %d characters", len(out))
	}
	return out, nil
}
