package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	gh "github.com/google/go-github/v68/github"
)

// Label is a label that exists in the repository.
type Label struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
	Uses        *int   `json:"uses,omitempty"` // issues and pull requests that have it
}

// LabelChange creates, changes, merges or removes one of the repository's labels.
type LabelChange struct {
	Name        string `json:"name"`
	NewName     string `json:"newName"` // an existing label: merge into it
	Description string `json:"description"`
	Color       string `json:"color"`
	Remove      bool   `json:"remove"`
}

// ErrUnknownLabel is returned for labels the repository does not have or Looper may not touch.
var ErrUnknownLabel = errors.New("no such label in this repository")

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

// labelPair reads the labels a change is about as they are now; nil means there is none. Without
// a new name both are the same.
func (c *Client) labelPair(ctx context.Context, owner, repo string, ch *LabelChange) (from, to *Label, err error) {
	if !c.CanAct(owner + "/" + repo) {
		return nil, nil, fmt.Errorf("%w: labels of %s/%s", ErrWriteBlocked, owner, repo)
	}
	if ch.Name == "" {
		return nil, nil, fmt.Errorf("%w: no name given", ErrUnknownLabel)
	}
	for _, name := range []string{ch.Name, ch.NewName} {
		if c.reserved(name) {
			return nil, nil, fmt.Errorf("%w: %q is reserved for other automation", ErrUnknownLabel, name)
		}
		if strings.Contains(name, ",") { // GitHub cannot list the issues that have it
			return nil, nil, fmt.Errorf("%w: %q has a comma", ErrUnknownLabel, name)
		}
	}
	known, err := c.labels(ctx, c.writeGH, owner, repo)
	if err != nil {
		return nil, nil, err
	}
	from = findLabel(known, ch.Name)
	if ch.NewName == "" {
		return from, from, nil
	}
	return from, findLabel(known, ch.NewName), nil
}

// LabelsBefore describes the labels a change is about, and the issues and pull requests that have
// them. GitHub forgets all of it when a label is removed, so it is what an undo needs.
func (c *Client) LabelsBefore(ctx context.Context, owner, repo string, ch *LabelChange) (string, error) {
	from, to, err := c.labelPair(ctx, owner, repo, ch)
	if err != nil {
		return "", err
	}
	if from == nil && (ch.Remove || ch.NewName != "") {
		return "", fmt.Errorf("%w: %q", ErrUnknownLabel, ch.Name)
	}
	type before struct {
		Label
		On []int `json:"on"`
	}
	out := []before{}
	for _, l := range []*Label{from, to} {
		if l == nil || len(out) == 1 && out[0].Name == l.Name {
			continue
		}
		items, err := c.labelled(ctx, owner, repo, l.Name)
		if err != nil {
			return "", err
		}
		b := before{Label: *l, On: []int{}}
		for _, it := range items {
			b.On = append(b.On, it.GetNumber())
		}
		out = append(out, b)
	}
	raw, err := json.Marshal(map[string]any{"change": ch, "before": out})
	return string(raw), err
}

// ChangeLabel carries out a change and says what it did. Doing it again after an interruption
// finishes what is left.
func (c *Client) ChangeLabel(ctx context.Context, owner, repo string, ch *LabelChange) (string, error) {
	from, to, err := c.labelPair(ctx, owner, repo, ch)
	if err != nil {
		return "", err
	}
	edit := map[string]string{}
	if ch.Description != "" {
		edit["description"] = ch.Description
	}
	if ch.Color != "" {
		edit["color"] = strings.TrimPrefix(ch.Color, "#")
	}
	switch {
	case ch.Remove && ch.NewName == "":
		return fmt.Sprintf("removed %q", ch.Name), c.removeLabel(ctx, owner, repo, from)
	case from == nil && ch.NewName == "":
		edit["name"] = ch.Name
		return fmt.Sprintf("created %q", ch.Name), c.writeLabel(ctx, http.MethodPost, owner, repo, "", edit)
	case from == nil && to == nil:
		return "", fmt.Errorf("%w: %q", ErrUnknownLabel, ch.Name)
	case to == nil || from != nil && from.Name == to.Name: // free, or its own name
		if ch.NewName != "" {
			edit["new_name"] = ch.NewName
		}
		raw, _ := json.Marshal(edit)
		return fmt.Sprintf("changed %q: %s", from.Name, raw), c.writeLabel(ctx, http.MethodPatch, owner, repo, from.Name, edit)
	}
	// Merge. The target comes first: if GitHub refuses the new fields, nothing was moved or removed.
	if len(edit) > 0 {
		if err := c.writeLabel(ctx, http.MethodPatch, owner, repo, to.Name, edit); err != nil {
			return "", err
		}
	}
	if from != nil { // nil if this was interrupted after removing it
		for range 2 { // moving many takes a while; look again for what got the label meanwhile
			if err := c.moveLabel(ctx, owner, repo, from.Name, to.Name); err != nil {
				return "", err
			}
		}
		if err := c.removeLabel(ctx, owner, repo, from); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("everything labelled %q is now labelled %q", ch.Name, to.Name), nil
}

// moveLabel gives everything labelled from the label to as well.
func (c *Client) moveLabel(ctx context.Context, owner, repo, from, to string) error {
	items, err := c.labelled(ctx, owner, repo, from)
	if err != nil {
		return err
	}
	for _, it := range items {
		if slices.ContainsFunc(it.Labels, func(l *gh.Label) bool { return strings.EqualFold(l.GetName(), to) }) {
			continue
		}
		if _, _, err := c.writeGH.Issues.AddLabelsToIssue(ctx, owner, repo, it.GetNumber(), []string{to}); err != nil {
			return fmt.Errorf("move #%d to %s: %w", it.GetNumber(), to, err)
		}
	}
	return nil
}

func (c *Client) writeLabel(ctx context.Context, method, owner, repo, name string, fields map[string]string) error {
	path := fmt.Sprintf("repos/%s/%s/labels", owner, repo)
	if name != "" {
		path += "/" + url.PathEscape(name)
	}
	req, err := c.writeGH.NewRequest(method, path, fields)
	if err != nil {
		return err
	}
	if _, err := c.writeGH.Do(ctx, req, nil); err != nil {
		return fmt.Errorf("write label: %w", err)
	}
	return nil
}

func (c *Client) removeLabel(ctx context.Context, owner, repo string, l *Label) error {
	if l == nil {
		return nil // already gone
	}
	resp, err := c.writeGH.Issues.DeleteLabel(ctx, owner, repo, url.PathEscape(l.Name))
	if err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound) {
		return fmt.Errorf("remove label %s: %w", l.Name, err)
	}
	return nil
}

// labelled lists every issue and pull request that has the label, closed ones too.
func (c *Client) labelled(ctx context.Context, owner, repo, name string) (out []*gh.Issue, err error) {
	opts := &gh.IssueListByRepoOptions{State: "all", Labels: []string{name}, ListOptions: gh.ListOptions{PerPage: 100}}
	for page := 1; page > 0; {
		opts.Page = page
		items, resp, err := c.writeGH.Issues.ListByRepo(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("list what is labelled %s: %w", name, err)
		}
		out = append(out, items...)
		page = resp.NextPage
	}
	return out, nil
}

// countUses says how many of the most recently updated issues and pull requests have each label,
// and how many it looked at.
func (c *Client) countUses(ctx context.Context, owner, repo string, labels []Label) (looked int, err error) {
	for i := range labels {
		labels[i].Uses = new(int)
	}
	opts := &gh.IssueListByRepoOptions{State: "all", Sort: "updated", Direction: "desc", ListOptions: gh.ListOptions{PerPage: 100}}
	for page := 1; page > 0 && page <= labelUsePages; {
		opts.Page = page
		items, resp, err := c.gh.Issues.ListByRepo(ctx, owner, repo, opts)
		if err != nil {
			return 0, fmt.Errorf("count label use: %w", err)
		}
		looked += len(items)
		for _, it := range items {
			for _, l := range it.Labels {
				if known := findLabel(labels, l.GetName()); known != nil {
					*known.Uses++
				}
			}
		}
		page = resp.NextPage
	}
	return looked, nil
}
