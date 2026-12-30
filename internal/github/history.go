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
// Of a repository with one branch to look after it is only the pull requests into that, and the issues,
// except the first time: the old ones of all branches can be thousands.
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
	// GitHub cannot leave out the old ones, but it can list them last.
	err := c.until(ctx, slug, "pulls?state=all&sort=updated&direction=desc&base="+url.QueryEscape(base)+"&", func(raw json.RawMessage) (old bool, err error) {
		var pr gh.PullRequest
		err = json.Unmarshal(raw, &pr)
		return pr.GetUpdatedAt().Before(since), err
	}, func(raw json.RawMessage) error {
		var pr gh.PullRequest
		if err := json.Unmarshal(raw, &pr); err != nil {
			return err
		}
		if err := each("issue", raw); err != nil {
			return err
		}
		return c.comments(ctx, slug, pr.GetNumber(), each)
	})
	if err != nil {
		return err
	}
	if since.IsZero() {
		return nil
	}
	for _, list := range []struct{ what, path string }{{"comment", "issues/comments?"}, {"issue", "issues?state=all&"}} {
		err := c.each(ctx, slug, list.path+"sort=updated&direction=asc&since="+since.UTC().Format(time.RFC3339)+"&", func(raw json.RawMessage) error {
			var it struct {
				Link string `json:"html_url"`
			}
			if err := json.Unmarshal(raw, &it); err != nil || !OnIssue(slug, it.Link) {
				return err
			}
			return each(list.what, raw)
		})
		if err != nil {
			return fmt.Errorf("list %ss of %s: %w", list.what, slug, err)
		}
	}
	return nil
}

// OnIssue says whether an address is that of an issue or a comment on one, and not of a pull request.
func OnIssue(slug, link string) bool {
	return strings.Contains(strings.ToLower(link), "/"+strings.ToLower(slug)+"/issues/")
}

// Issue passes on every comment on one issue and then the issue, once it has read all of them.
func (c *Client) Issue(ctx context.Context, slug string, number int, each func(what string, raw json.RawMessage) error) error {
	req, err := c.writeGH.NewRequest(http.MethodGet, fmt.Sprintf("repos/%s/issues/%d", slug, number), nil)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if _, err := c.writeGH.Do(ctx, req, &raw); err != nil {
		return fmt.Errorf("get %s#%d: %w", slug, number, err)
	}
	if err := c.each(ctx, slug, fmt.Sprintf("issues/%d/comments?", number), func(raw json.RawMessage) error { return each("comment", raw) }); err != nil {
		return err
	}
	return each("issue", raw)
}

// Said passes on every comment on one pull request and then the pull request, like Changed.
func (c *Client) Said(ctx context.Context, slug string, number int, each func(what string, raw json.RawMessage) error) error {
	if err := c.comments(ctx, slug, number, each); err != nil {
		return err
	}
	req, err := c.writeGH.NewRequest(http.MethodGet, fmt.Sprintf("repos/%s/pulls/%d", slug, number), nil)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if _, err := c.writeGH.Do(ctx, req, &raw); err != nil {
		return fmt.Errorf("get %s#%d: %w", slug, number, err)
	}
	return each("issue", raw)
}

func (c *Client) comments(ctx context.Context, slug string, number int, each func(what string, raw json.RawMessage) error) error {
	for _, list := range []struct{ what, path string }{{"comment", "issues"}, {"line_comment", "pulls"}} {
		if err := c.each(ctx, slug, fmt.Sprintf("%s/%d/comments?", list.path, number), func(raw json.RawMessage) error { return each(list.what, raw) }); err != nil {
			return err
		}
	}
	return nil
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
	return c.until(ctx, slug, path, func(json.RawMessage) (bool, error) { return false, nil }, each)
}

// until is each up to the first item that is old.
func (c *Client) until(ctx context.Context, slug, path string, old func(raw json.RawMessage) (bool, error), each func(raw json.RawMessage) error) error {
	all, err := pages(math.MaxInt, func(at gh.ListOptions) (items []json.RawMessage, resp *gh.Response, err error) {
		req, err := c.writeGH.NewRequest(http.MethodGet, fmt.Sprintf("repos/%s/%sper_page=100&page=%d", slug, path, at.Page), nil)
		if err != nil {
			return nil, nil, err
		}
		if resp, err = c.writeGH.Do(ctx, req, &items); err != nil {
			return nil, resp, err
		}
		for i, raw := range items {
			if done, err := old(raw); err != nil {
				return nil, resp, err
			} else if done {
				items, resp.NextPage = items[:i], 0
				break
			}
		}
		return items, resp, nil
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
