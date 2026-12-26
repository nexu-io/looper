package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	gh "github.com/google/go-github/v68/github"
)

// IssueChange changes an issue or pull request. Empty fields stay as they are.
type IssueChange struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	State     string `json:"state"`     // open, completed or not_planned; the last two close it
	Milestone string `json:"milestone"` // a title, or "none"
}

// Milestone is a milestone of the repository.
type Milestone struct {
	Number      int    `json:"-"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	DueOn       string `json:"dueOn,omitempty"`
	State       string `json:"state"`
	Open        int    `json:"openItems"`
	Closed      int    `json:"closedItems"`
}

// MilestoneChange creates, changes or removes one of the repository's milestones.
type MilestoneChange struct {
	Title       string `json:"title"`
	NewTitle    string `json:"newTitle"`
	Description string `json:"description"`
	DueOn       string `json:"dueOn"` // YYYY-MM-DD
	State       string `json:"state"` // open or closed
	Remove      bool   `json:"remove"`
}

const noMilestone = "none"

func (c *Client) milestones(ctx context.Context, from *gh.Client, owner, repo string) (out []Milestone, err error) {
	opts := &gh.MilestoneListOptions{State: "all", ListOptions: gh.ListOptions{PerPage: 100}}
	for page := 1; page > 0; {
		opts.Page = page
		found, resp, err := from.Issues.ListMilestones(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("list milestones: %w", err)
		}
		for _, m := range found {
			one := Milestone{Number: m.GetNumber(), Title: m.GetTitle(), Description: m.GetDescription(), State: m.GetState(), Open: m.GetOpenIssues(), Closed: m.GetClosedIssues()}
			if m.DueOn != nil {
				one.DueOn = m.DueOn.UTC().Format("2006-01-02")
			}
			out = append(out, one)
		}
		page = resp.NextPage
	}
	return out, nil
}

func findMilestone(in []Milestone, title string) *Milestone {
	for i := range in {
		if strings.EqualFold(in[i].Title, title) {
			return &in[i]
		}
	}
	return nil
}

// IssueBefore describes an issue or pull request as it is, which is what an undo needs.
func (c *Client) IssueBefore(ctx context.Context, owner, repo string, number int, ch *IssueChange) (string, error) {
	it, _, err := c.writeGH.Issues.Get(ctx, owner, repo, number)
	if err != nil {
		return "", fmt.Errorf("get #%d: %w", number, err)
	}
	raw, err := json.Marshal(map[string]any{"change": ch, "before": map[string]string{
		"title": it.GetTitle(), "body": it.GetBody(), "state": it.GetState(), "stateReason": it.GetStateReason(), "milestone": it.GetMilestone().GetTitle(),
	}})
	return string(raw), err
}

// ChangeIssue edits, closes or reopens an issue or pull request.
func (c *Client) ChangeIssue(ctx context.Context, owner, repo string, number int, ch *IssueChange) (string, error) {
	fields := map[string]any{}
	if ch.Title != "" {
		fields["title"] = ch.Title
	}
	if ch.Body != "" {
		fields["body"] = ch.Body
	}
	switch ch.State {
	case "":
	case "open":
		fields["state"] = "open"
	default:
		fields["state"], fields["state_reason"] = "closed", ch.State
	}
	switch ch.Milestone {
	case "":
	case noMilestone:
		fields["milestone"] = nil
	default:
		all, err := c.milestones(ctx, c.writeGH, owner, repo)
		if err != nil {
			return "", err
		}
		m := findMilestone(all, ch.Milestone)
		if m == nil {
			return "", fmt.Errorf("%w: there is no milestone %q", ErrRefused, ch.Milestone)
		}
		fields["milestone"] = m.Number
	}
	if len(fields) == 0 {
		return "", fmt.Errorf("%w: nothing to change", ErrRefused)
	}
	raw, _ := json.Marshal(ch)
	return string(raw), c.write(ctx, http.MethodPatch, fmt.Sprintf("repos/%s/%s/issues/%d", owner, repo, number), fields)
}

// MilestoneBefore describes the milestone a change is about and everything that belongs to it.
func (c *Client) MilestoneBefore(ctx context.Context, owner, repo string, ch *MilestoneChange) (string, error) {
	all, err := c.milestones(ctx, c.writeGH, owner, repo)
	if err != nil {
		return "", err
	}
	m := findMilestone(all, ch.Title)
	if m == nil {
		if ch.Title == "" || ch.Remove || ch.NewTitle != "" {
			return "", fmt.Errorf("%w: there is no milestone %q", ErrRefused, ch.Title)
		}
		return `{"before":"there was none"}`, nil
	}
	items, err := c.issues(ctx, owner, repo, &gh.IssueListByRepoOptions{Milestone: fmt.Sprint(m.Number)})
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(map[string]any{"change": ch, "before": m, "on": numbers(items)})
	return string(raw), err
}

// ChangeMilestone carries out a change and says what it did.
func (c *Client) ChangeMilestone(ctx context.Context, owner, repo string, ch *MilestoneChange) (string, error) {
	all, err := c.milestones(ctx, c.writeGH, owner, repo)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("repos/%s/%s/milestones", owner, repo)
	m := findMilestone(all, ch.Title)
	if ch.Remove {
		if m == nil {
			return fmt.Sprintf("%q is gone", ch.Title), nil
		}
		return fmt.Sprintf("removed %q", m.Title), c.write(ctx, http.MethodDelete, fmt.Sprintf("%s/%d", path, m.Number), nil)
	}
	fields, method, title := map[string]any{}, http.MethodPatch, ch.NewTitle
	if m == nil && ch.NewTitle != "" {
		return "", fmt.Errorf("%w: there is no milestone %q", ErrRefused, ch.Title)
	}
	if m == nil {
		method, title = http.MethodPost, ch.Title
	} else {
		path = fmt.Sprintf("%s/%d", path, m.Number)
	}
	for name, value := range map[string]string{"title": title, "description": ch.Description, "state": ch.State} {
		if value != "" {
			fields[name] = value
		}
	}
	if ch.DueOn != "" {
		fields["due_on"] = ch.DueOn + "T12:00:00Z" // GitHub keeps only the day, in its own time zone
	}
	if len(fields) == 0 {
		return "", fmt.Errorf("%w: nothing to change", ErrRefused)
	}
	raw, _ := json.Marshal(ch)
	return string(raw), c.write(ctx, method, path, fields)
}

func numbers(items []*gh.Issue) []int {
	out := []int{}
	for _, it := range items {
		out = append(out, it.GetNumber())
	}
	return out
}

// issues lists all issues and pull requests that match, closed ones too, as they are right now.
func (c *Client) issues(ctx context.Context, owner, repo string, opts *gh.IssueListByRepoOptions) (out []*gh.Issue, err error) {
	opts.State, opts.PerPage = "all", 100
	for page := 1; page > 0; {
		opts.Page = page
		items, resp, err := c.writeGH.Issues.ListByRepo(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("list issues: %w", err)
		}
		out = append(out, items...)
		page = resp.NextPage
	}
	return out, nil
}

func (c *Client) write(ctx context.Context, method, path string, fields any) error {
	req, err := c.writeGH.NewRequest(method, path, fields)
	if err != nil {
		return err
	}
	resp, err := c.writeGH.Do(ctx, req, nil)
	if method == http.MethodDelete && resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil // already gone
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	return nil
}
