package github

import (
	"context"
	"fmt"
	"slices"
	"strings"

	gh "github.com/google/go-github/v68/github"
)

// Label is a label that exists in the repository.
type Label struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
	Uses        *int   `json:"uses,omitempty"` // issues and pull requests that have it, closed ones too
}

// labels lists what Looper may use, without the reserved labels, such as those that start other
// automation. from is the cached client for looking and the write client before acting.
func (c *Client) labels(ctx context.Context, from *gh.Client, owner, repo string) ([]Label, error) {
	var out []Label
	opts := &gh.ListOptions{PerPage: 100}
	for {
		page, resp, err := from.Issues.ListLabels(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("list labels: %w", err)
		}
		for _, l := range page {
			if !c.reserved(l.GetName()) {
				out = append(out, Label{Name: l.GetName(), Description: l.GetDescription(), Color: l.GetColor()})
			}
		}
		if resp.NextPage == 0 {
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}

// reserved ignores case, as GitHub does.
func (c *Client) reserved(name string) bool {
	return slices.ContainsFunc(c.reservedLabels, func(prefix string) bool {
		return strings.HasPrefix(strings.ToLower(name), strings.ToLower(prefix))
	})
}

func findLabel(in []Label, name string) *Label {
	i := slices.IndexFunc(in, func(l Label) bool { return strings.EqualFold(l.Name, name) })
	if i < 0 {
		return nil
	}
	return &in[i]
}

const queryUses = `query($owner:String!,$repo:String!,$after:String){repository(owner:$owner,name:$repo){labels(first:100,after:$after){
pageInfo{hasNextPage endCursor} nodes{name issues{totalCount} pullRequests{totalCount}}}}}`

// countUses says how many issues and pull requests have each label, closed ones too.
func (c *Client) countUses(ctx context.Context, owner, repo string, labels []Label) error {
	for vars := map[string]any{"owner": owner, "repo": repo}; ; {
		var got struct {
			Repository struct {
				Labels struct {
					PageInfo struct {
						HasNextPage bool
						EndCursor   string
					}
					Nodes []struct {
						Name                 string
						Issues, PullRequests struct{ TotalCount int }
					}
				}
			}
		}
		if err := c.graphQL(ctx, owner+"/"+repo, queryUses, vars, &got); err != nil {
			return fmt.Errorf("count label use: %w", err)
		}
		found := got.Repository.Labels
		for _, l := range found.Nodes {
			if known := findLabel(labels, l.Name); known != nil {
				known.Uses = gh.Ptr(l.Issues.TotalCount + l.PullRequests.TotalCount)
			}
		}
		if !found.PageInfo.HasNextPage {
			return nil
		}
		vars["after"] = found.PageInfo.EndCursor
	}
}

// Milestone is a milestone of the repository.
type Milestone struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	DueOn       string `json:"dueOn,omitempty"`
	State       string `json:"state"`
	Open        int    `json:"openItems"`
	Closed      int    `json:"closedItems"`
}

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
