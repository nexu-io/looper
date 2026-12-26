package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// RunCode is a branch with one workflow, .github/workflows/run-code.yml, and nothing else. It gets
// no secrets and no permissions, and what is cached there reaches no other branch.
const (
	RunCode     = "run-code"
	runCodePath = "actions/workflows/run-code.yml/dispatches"
)

var logTime = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d\d-\d\dT[\d:.]+Z `)

// RunCode runs a script against one commit on a machine of GitHub's that is thrown away afterwards,
// and returns what it printed and how it ended.
func (c *Client) RunCode(ctx context.Context, slug, commit, base, script string) (string, error) {
	if c.runIn == "" {
		return "", errors.New("no repository to run code in")
	}
	owner, repo, _ := strings.Cut(c.runIn, "/")
	req, err := c.writeGH.NewRequest(http.MethodPost, fmt.Sprintf("repos/%s/%s", c.runIn, runCodePath), map[string]any{
		"ref": RunCode, "return_run_details": true,
		"inputs": map[string]string{"repository": slug, "commit": commit, "base": base, "script": script},
	})
	if err != nil {
		return "", err
	}
	var started struct {
		ID int64 `json:"workflow_run_id"`
	}
	if _, err := c.writeGH.Do(ctx, req, &started); err != nil {
		return "", fmt.Errorf("start a machine: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(c.runPoll):
		}
		jobs, _, err := c.writeGH.Actions.ListWorkflowJobs(ctx, owner, repo, started.ID, nil)
		if err != nil {
			return "", fmt.Errorf("look at run %d: %w", started.ID, err)
		}
		if len(jobs.Jobs) == 0 || jobs.Jobs[0].GetStatus() != "completed" {
			continue
		}
		job := jobs.Jobs[0]
		at, _, err := c.writeGH.Actions.GetWorkflowJobLogs(ctx, owner, repo, job.GetID(), 1)
		if err != nil {
			return "", fmt.Errorf("find the output of run %d: %w", started.ID, err)
		}
		out, err := download(ctx, at.String())
		if err != nil {
			return "", fmt.Errorf("read the output of run %d: %w", started.ID, err)
		}
		return printed(out) + "\n[ended: " + job.GetConclusion() + "]", nil
	}
}

func download(ctx context.Context, link string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	return string(raw), err
}

// printed is what the script itself wrote, without the middle if it is long.
func printed(log string) string {
	log = logTime.ReplaceAllString(strings.ReplaceAll(log, "\r\n", "\n"), "")
	if _, step, ok := strings.Cut(log, "##[group]Run git init"); ok {
		_, log, _ = strings.Cut(step, "\n##[endgroup]\n")
	}
	log, _, _ = strings.Cut(log, "\nCleaning up orphan processes")
	const start, end = 6000, 18000
	if len(log) > start+end {
		log = log[:start] + "\n... [middle left out] ...\n" + log[len(log)-end:]
	}
	return strings.ToValidUTF8(strings.TrimSpace(log), "")
}
