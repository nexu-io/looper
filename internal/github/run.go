package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// RunCode is a branch with one workflow, .github/workflows/run-code.yml, and nothing else. It gets
// no secrets and no permissions, and what is cached there reaches no other branch.
const (
	RunCode     = "run-code"
	runCodePath = "actions/workflows/run-code.yml/dispatches"
)

var logTime = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d\d-\d\dT[\d:.]+Z `)

// maxLog is how much of a log is read. A longer one goes one byte over it, and its end is not known.
const maxLog = 20 << 20

// exitCode is how GitHub begins the error of a step whose command failed.
const exitCode = "Process completed with exit code"

var colors = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// RunCode runs a script against one commit on a machine of GitHub's that is thrown away afterwards,
// and returns what it printed and how it ended.
func (c *Client) RunCode(ctx context.Context, slug string, number int, commit, base, script string) (string, error) {
	if c.runIn == "" {
		return "", errors.New("no repository to run code in")
	}
	// The script goes to another repository, and a fix is part of it. Not knowing counts as private.
	owner, repo, _ := strings.Cut(slug, "/")
	about, _, err := c.gh.Repositories.Get(ctx, owner, repo)
	if err != nil {
		return "", fmt.Errorf("look whether %s is public: %w", slug, err)
	}
	if about.Private == nil || about.GetPrivate() {
		return "", errors.New("this repository is private, so its code is never run elsewhere. Answer from what you can read")
	}
	owner, repo, _ = strings.Cut(c.runIn, "/")
	for attempt := 1; attempt <= 2; attempt++ {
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
		if started.ID <= 0 {
			return "", errors.New("dispatch returned no run ID")
		}
		fmt.Printf("[run] %s#%d: %s run %d (attempt %d)\n", slug, number, c.runIn, started.ID, attempt)
		job, err := c.waitJob(ctx, owner, repo, started.ID)
		if err != nil {
			return "", fmt.Errorf("look at run %d: %w", started.ID, err)
		}
		if job == nil {
			// Only this dispatch response grants permission to cancel that run.
			stop := context.WithValue(ctx, cancelRunKey{}, started.ID)
			resp, err := c.writeGH.Actions.CancelWorkflowRunByID(stop, owner, repo, started.ID)
			if err != nil && (resp == nil || resp.StatusCode != http.StatusAccepted) {
				fmt.Printf("[run] %s#%d: could not cancel run %d: %v\n", slug, number, started.ID, err)
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue
		}
		out, err := readRun(ctx, func(ctx context.Context) (string, error) { return c.jobLog(ctx, c.runIn, job.GetID()) })
		if err != nil {
			return "", fmt.Errorf("read the output of run %d: %w", started.ID, err)
		}
		return printed(out) + "\n[ended: " + job.GetConclusion() + "]", nil
	}
	return "", errors.New("We did not observe the script start within the wait limit on either attempt. This provides no evidence about the code")
}

// waitJob returns nil without an error when the queue wait expires before we see a job start.
// Even a queued job can have a started_at timestamp.
func (c *Client) waitJob(ctx context.Context, owner, repo string, id int64) (*gh.WorkflowJob, error) {
	queue, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	poll := queue
	for {
		select {
		case <-poll.Done():
			return nil, ctx.Err()
		case <-time.After(c.runPoll):
		}
		jobs, err := readRun(poll, func(ctx context.Context) (*gh.Jobs, error) {
			jobs, _, err := c.writeGH.Actions.ListWorkflowJobs(ctx, owner, repo, id, nil)
			return jobs, err
		})
		if poll.Err() != nil {
			// Queue expiry abandons this attempt. Parent cancellation ends both.
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		if len(jobs.Jobs) > 0 {
			switch jobs.Jobs[0].GetStatus() {
			case "completed":
				return jobs.Jobs[0], nil
			case "in_progress":
				poll = ctx
				cancel()
			}
		}
	}
}

// Retry only reads. A lost dispatch response may already have started a machine.
func readRun[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		// The GitHub client bounds API calls. Log downloads have an idle timeout.
		v, err := read(ctx)
		var network net.Error
		if err == nil || attempt == 3 || !(errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, ctx.Err()
		case <-time.After(time.Duration(attempt) * time.Second):
		}
	}
}

// jobLog is what a job of a workflow printed. Its check has the same ID.
func (c *Client) jobLog(ctx context.Context, slug string, id int64) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	at, _, err := c.writeGH.Actions.GetWorkflowJobLogs(ctx, owner, repo, id, 1)
	if err != nil {
		return "", err
	}
	return download(ctx, at.String())
}

const logIdleTimeout = 30 * time.Second

type logReader struct {
	io.Reader
	idle *time.Timer
}

func (r logReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.idle.Reset(logIdleTimeout)
	}
	return n, err
}

func download(ctx context.Context, link string) (string, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(logIdleTimeout, func() { cancel(context.DeadlineExceeded) })
	defer idle.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", context.Cause(ctx)
		}
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(resp.Status)
	}
	idle.Reset(logIdleTimeout)
	raw, err := io.ReadAll(io.LimitReader(logReader{resp.Body, idle}, maxLog+1))
	if err != nil && ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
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

// lastWords is what a job printed right before the step that failed ended, or "" if the log does
// not get that far.
func lastWords(log string) string {
	if len(log) > maxLog { // the error found could be of an earlier step
		return ""
	}
	log = colors.ReplaceAllString(logTime.ReplaceAllString(strings.ReplaceAll(log, "\r\n", "\n"), ""), "")
	log = log[:max(0, strings.LastIndex(log, "##[error]"+exitCode))]
	return strings.ToValidUTF8(strings.TrimSpace(log[max(0, len(log)-whyFailed):]), "")
}
