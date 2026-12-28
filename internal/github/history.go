package github

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// Changed passes on every issue, pull request and comment changed since then, as GitHub's own
// JSON. They have the same shape as in webhook payloads. what is issue, comment or line_comment.
// Of a repository with one branch to look after it is only the pull requests into that.
func (c *Client) Changed(ctx context.Context, slug string, since time.Time, each func(what string, raw json.RawMessage) error) error {
	if base := c.bases[slug]; base != "" {
		return c.changedInto(ctx, slug, base, since, each)
	}
	for _, list := range []struct{ what, path string }{
		{"issue", "issues?state=all&"}, {"comment", "issues/comments?"}, {"line_comment", "pulls/comments?"},
	} {
		path := list.path + "sort=updated&direction=asc&"
		if !since.IsZero() {
			path += "since=" + since.UTC().Format(time.RFC3339) + "&"
		}
		if err := c.each(ctx, slug, path, func(raw json.RawMessage) error { return each(list.what, raw) }); err != nil {
			return fmt.Errorf("list %ss of %s: %w", strings.ReplaceAll(list.what, "_", " "), slug, err)
		}
	}
	return nil
}

func (c *Client) changedInto(ctx context.Context, slug, base string, since time.Time, each func(what string, raw json.RawMessage) error) error {
	return c.each(ctx, slug, "pulls?state=all&base="+url.QueryEscape(base)+"&", func(raw json.RawMessage) error {
		var pr gh.PullRequest
		if err := json.Unmarshal(raw, &pr); err != nil || pr.GetUpdatedAt().Before(since) { // GitHub cannot leave these out
			return err
		}
		if err := each("issue", raw); err != nil {
			return err
		}
		for _, list := range []struct{ what, path string }{{"comment", "issues"}, {"line_comment", "pulls"}} {
			path := fmt.Sprintf("%s/%d/comments?", list.path, pr.GetNumber())
			if err := c.each(ctx, slug, path, func(raw json.RawMessage) error { return each(list.what, raw) }); err != nil {
				return err
			}
		}
		return nil
	})
}

// Reviews passes on every review of a pull request.
func (c *Client) Reviews(ctx context.Context, slug string, number int, each func(raw json.RawMessage) error) error {
	if err := c.each(ctx, slug, fmt.Sprintf("pulls/%d/reviews?", number), each); err != nil {
		return fmt.Errorf("list reviews of %s#%d: %w", slug, number, err)
	}
	return nil
}

// WhyFailed is what GitHub shows about a failed check: a step that ran out of time, or the errors
// its tools reported. If that is only an exit code, the end of the log says more.
func (c *Client) WhyFailed(ctx context.Context, slug string, check int64) (string, error) {
	var out []string
	var onlyCode bool
	err := c.each(ctx, slug, fmt.Sprintf("check-runs/%d/annotations?", check), func(raw json.RawMessage) error {
		var a gh.CheckRunAnnotation
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if a.GetAnnotationLevel() == "failure" {
			onlyCode = len(out) == 0 && strings.HasPrefix(a.GetMessage(), exitCode)
			out = append(out, fmt.Sprintf("%s:%d %s", a.GetPath(), a.GetStartLine(), a.GetMessage()))
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("read why check %d of %s failed: %w", check, slug, err)
	}
	why := clip(strings.Join(out, "\n"), whyFailed)
	if onlyCode {
		// Logs can be gone for good or never arrive, and other events wait meanwhile.
		ctx, cancel := context.WithTimeout(ctx, c.logWait)
		defer cancel()
		if log, err := c.jobLog(ctx, slug, check); err == nil && lastWords(log) != "" {
			why += "\nThe end of its log, printed by the code it ran:\n" + lastWords(log)
		}
	}
	return why, nil
}

// each reads a list without the cache, which would keep every one of these addresses forever.
func (c *Client) each(ctx context.Context, slug, path string, each func(raw json.RawMessage) error) error {
	all, err := pages(math.MaxInt, func(at gh.ListOptions) (items []json.RawMessage, resp *gh.Response, err error) {
		req, err := c.writeGH.NewRequest(http.MethodGet, fmt.Sprintf("repos/%s/%sper_page=100&page=%d", slug, path, at.Page), nil)
		if err != nil {
			return nil, nil, err
		}
		resp, err = c.writeGH.Do(ctx, req, &items)
		return items, resp, err
	})
	if err != nil {
		return err
	}
	for _, raw := range all {
		if err := each(raw); err != nil {
			return err
		}
	}
	return nil
}
