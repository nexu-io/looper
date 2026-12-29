package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	gh "github.com/google/go-github/v68/github"
)

// Delivery is one webhook event recorded by GitHub for this App. GitHub records it
// whether or not the App's webhook URL was reachable.
type Delivery struct {
	ID          int64
	GUID        string
	Event       string
	Action      string
	RepoID      int64
	DeliveredAt time.Time
}

// ErrNoPayload means GitHub has no body for a delivery; retrying cannot help.
var ErrNoPayload = errors.New("delivery has no payload")

// ListDeliveriesSince returns deliveries at or after since, oldest first.
func (c *Client) ListDeliveriesSince(ctx context.Context, since time.Time) ([]Delivery, error) {
	var out []Delivery
	opts := &gh.ListCursorOptions{PerPage: 100}
	for {
		page, resp, err := c.eventsGH.Apps.ListHookDeliveries(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("list app hook deliveries: %w", err)
		}
		done := resp.Cursor == ""
		for _, d := range page {
			if d.GetDeliveredAt().Time.Before(since) {
				done = true
				break
			}
			out = append(out, Delivery{
				ID: d.GetID(), GUID: d.GetGUID(), Event: d.GetEvent(), Action: d.GetAction(),
				RepoID: d.GetRepositoryID(), DeliveredAt: d.GetDeliveredAt().Time,
			})
		}
		if done {
			break
		}
		opts.Cursor = resp.Cursor
	}
	slices.Reverse(out)
	return out, nil
}

// DeliveryPayload fetches the original event body. It arrives over an App-authenticated
// API call, so no HMAC check is needed.
func (c *Client) DeliveryPayload(ctx context.Context, id int64) (json.RawMessage, error) {
	d, _, err := c.eventsGH.Apps.GetHookDelivery(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get app hook delivery %d: %w", id, err)
	}
	if d.Request == nil || d.Request.RawPayload == nil {
		return nil, fmt.Errorf("app hook delivery %d: %w", id, ErrNoPayload)
	}
	return *d.Request.RawPayload, nil
}

// RepositoryID resolves owner/repo to its numeric ID.
func (c *Client) RepositoryID(ctx context.Context, owner, repo string) (int64, error) {
	r, _, err := c.gh.Repositories.Get(ctx, owner, repo)
	if err != nil {
		return 0, fmt.Errorf("get repository %s/%s: %w", owner, repo, err)
	}
	return r.GetID(), nil
}
