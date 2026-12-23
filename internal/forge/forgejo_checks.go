package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// CommitCheck is the current status of an external check or Forgejo Actions
// workflow for one commit. URLs and descriptions are diagnostic context; the
// provider's state is the authority for whether CI is failing.
type CommitCheck struct {
	ID          int64
	Name        string
	State       string
	Description string
	URL         string
	ActionRunID int64
}

const (
	forgejoCombinedStatusPageLimit = 50
	forgejoCombinedStatusMaxPages  = 20
)

// ListCommitChecks selects the newest status for each context, and the newest
// Actions run for each workflow/event/ref. Historical failures must not keep a
// PR in the fixer queue after a successful rerun on the same commit.
func (forgejo *ForgejoClient) ListCommitChecks(ctx context.Context, sha string) ([]CommitCheck, error) {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return nil, nil
	}
	latest, err := forgejo.listCombinedCommitStatuses(ctx, sha)
	if err != nil {
		return nil, err
	}
	checks := make([]CommitCheck, 0, len(latest))
	statusURLs := make(map[string]bool)
	for _, status := range latest {
		checks = append(checks, CommitCheck{ID: status.ID, Name: status.Context, State: strings.ToUpper(status.Status), Description: status.Description, URL: status.TargetURL})
		if status.TargetURL != "" {
			statusURLs[status.TargetURL] = true
		}
	}
	runs, err := forgejo.listCommitActionRuns(ctx, sha)
	if err != nil {
		// Older instances and repositories with Actions disabled can still use
		// external status checks. Authentication and transport errors are not
		// interpreted as an absence of CI.
		var httpErr *ForgejoHTTPError
		if !errors.As(err, &httpErr) || (httpErr.StatusCode != http.StatusNotFound && httpErr.StatusCode != http.StatusMethodNotAllowed) {
			return nil, err
		}
	}
	for _, run := range runs {
		if statusURLs[run.HTMLURL] {
			continue
		}
		name := strings.TrimSpace(run.WorkflowID)
		if name == "" {
			name = run.Title
		}
		if name == "" {
			name = "Forgejo Actions"
		}
		checks = append(checks, CommitCheck{ID: run.ID, Name: name, State: strings.ToUpper(run.Status), Description: run.Title, URL: run.HTMLURL, ActionRunID: run.ID})
	}
	sort.Slice(checks, func(i, j int) bool {
		if checks[i].Name == checks[j].Name {
			return checks[i].ID < checks[j].ID
		}
		return checks[i].Name < checks[j].Name
	})
	return checks, nil
}

// listCombinedCommitStatuses fetches the latest status per unique context via
// Forgejo's combined commit status endpoint (GET /commits/{ref}/status). Unlike
// GET /statuses/{sha}, this avoids scanning unbounded historical status rows.
func (forgejo *ForgejoClient) listCombinedCommitStatuses(ctx context.Context, sha string) (map[string]forgejoCommitStatus, error) {
	latest := make(map[string]forgejoCommitStatus)
	fetched := 0
	path := forgejo.repoPath("commits", url.PathEscape(sha), "status")
	for page := 1; page <= forgejoCombinedStatusMaxPages; page++ {
		query := url.Values{
			"page":  {strconv.Itoa(page)},
			"limit": {strconv.Itoa(forgejoCombinedStatusPageLimit)},
		}
		response, err := forgejo.doRaw(ctx, http.MethodGet, path, query, nil)
		if err != nil {
			return nil, err
		}
		var output forgejoCombinedCommitStatus
		if err := json.Unmarshal(response.body, &output); err != nil {
			return nil, fmt.Errorf("forgejo API decode combined commit status: %w", err)
		}
		if len(output.Statuses) == 0 {
			return latest, nil
		}
		for _, status := range output.Statuses {
			if prior, found := latest[status.Context]; !found || status.ID > prior.ID {
				latest[status.Context] = status
			}
		}
		fetched += len(output.Statuses)

		if !hasMoreCombinedStatusPages(response.header, page, fetched, len(output.Statuses), output.TotalCount) {
			return latest, nil
		}
	}
	return nil, fmt.Errorf("forgejo API combined commit status exceeded %d pages", forgejoCombinedStatusMaxPages)
}

func hasMoreCombinedStatusPages(header http.Header, page, fetched, pageLen, bodyTotalCount int) bool {
	if hasNextPage(header, page) {
		return true
	}
	if totalPages, ok := parseHeaderInt(header, "X-Total-Pages"); ok && totalPages > 0 && page >= totalPages {
		return false
	}
	if totalCount, ok := parseHeaderInt(header, "X-Total-Count"); ok && totalCount >= 0 {
		return fetched < totalCount
	}
	if bodyTotalCount > fetched {
		return true
	}
	return pageLen >= forgejoCombinedStatusPageLimit
}

func parseHeaderInt(header http.Header, name string) (int, bool) {
	raw := strings.TrimSpace(header.Get(name))
	if raw == "" {
		return 0, false
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

func (forgejo *ForgejoClient) listCommitActionRuns(ctx context.Context, sha string) ([]forgejoActionRun, error) {
	latest := make(map[string]forgejoActionRun)
	for page := 1; ; page++ {
		// Do not combine event and head_sha filters: deployed Forgejo versions
		// can incorrectly return no runs when both filters are supplied.
		query := url.Values{"head_sha": {sha}, "page": {strconv.Itoa(page)}, "limit": {"50"}}
		response, err := forgejo.doRaw(ctx, http.MethodGet, forgejo.repoPath("actions", "runs"), query, nil)
		if err != nil {
			return nil, err
		}
		var output struct {
			Runs       *[]forgejoActionRun `json:"workflow_runs"`
			TotalCount int                 `json:"total_count"`
		}
		if err := json.Unmarshal(response.body, &output); err != nil {
			return nil, fmt.Errorf("forgejo API decode action runs: %w", err)
		}
		if output.Runs == nil {
			return nil, fmt.Errorf("forgejo API decode action runs: missing workflow_runs array")
		}
		for _, run := range *output.Runs {
			if !strings.EqualFold(run.CommitSHA, sha) {
				continue
			}
			key := strings.Join([]string{run.WorkflowID, run.Event, run.PrettyRef}, "\x00")
			if run.WorkflowID == "" {
				key = strconv.FormatInt(run.ID, 10)
			}
			if prior, found := latest[key]; !found || run.ID > prior.ID {
				latest[key] = run
			}
		}
		if !hasNextPage(response.header, page) && (len(*output.Runs) == 0 || page*50 >= output.TotalCount) {
			break
		}
	}
	runs := make([]forgejoActionRun, 0, len(latest))
	for _, run := range latest {
		runs = append(runs, run)
	}
	return runs, nil
}

type forgejoCombinedCommitStatus struct {
	State      string                `json:"state"`
	Statuses   []forgejoCommitStatus `json:"statuses"`
	TotalCount int                   `json:"total_count"`
}

type forgejoCommitStatus struct {
	ID          int64  `json:"id"`
	Context     string `json:"context"`
	Status      string `json:"status"`
	Description string `json:"description"`
	TargetURL   string `json:"target_url"`
}

type forgejoActionRun struct {
	ID         int64  `json:"id"`
	WorkflowID string `json:"workflow_id"`
	CommitSHA  string `json:"commit_sha"`
	Event      string `json:"event"`
	PrettyRef  string `json:"prettyref"`
	Status     string `json:"status"`
	Title      string `json:"title"`
	HTMLURL    string `json:"html_url"`
}

// CreateCommitStatus writes a commit status on sha. Forgejo accepts the same
// pending|success|failure|error states as GitHub.
func (forgejo *ForgejoClient) CreateCommitStatus(ctx context.Context, sha, state, statusContext, description, targetURL string) error {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return fmt.Errorf("commit status requires a head SHA")
	}
	payload := map[string]string{"state": state, "context": statusContext}
	if description != "" {
		payload["description"] = description
	}
	if targetURL != "" {
		payload["target_url"] = targetURL
	}
	return forgejo.do(ctx, http.MethodPost, forgejo.repoPath("statuses", sha), nil, payload, nil)
}
