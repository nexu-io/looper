package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Changed passes on every issue, pull request and comment changed since then, as GitHub's own
// JSON. They have the same shape as in webhook payloads. what is issue, comment or line_comment.
func (c *Client) Changed(ctx context.Context, slug string, since time.Time, each func(what string, raw json.RawMessage) error) error {
	for _, list := range []struct{ what, path string }{
		{"issue", "issues?state=all&"}, {"comment", "issues/comments?"}, {"line_comment", "pulls/comments?"},
	} {
		for page := 1; page > 0; {
			path := fmt.Sprintf("repos/%s/%ssort=updated&direction=asc&per_page=100&page=%d", slug, list.path, page)
			if !since.IsZero() {
				path += "&since=" + since.UTC().Format(time.RFC3339)
			}
			req, err := c.gh.NewRequest(http.MethodGet, path, nil)
			if err != nil {
				return err
			}
			var items []json.RawMessage
			resp, err := c.gh.Do(ctx, req, &items)
			if err != nil {
				return fmt.Errorf("list %ss of %s: %w", strings.ReplaceAll(list.what, "_", " "), slug, err)
			}
			for _, raw := range items {
				if err := each(list.what, raw); err != nil {
					return err
				}
			}
			page = resp.NextPage
		}
	}
	return nil
}
