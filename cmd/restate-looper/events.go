package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/ledger"
)

// errBadEvent marks events that can never succeed, so callers must not retry them.
var errBadEvent = errors.New("bad event")

// channel turns what GitHub reports into facts, without judging importance. Event
// deliveries and the daily catch-up share it; a thing reported twice has one ID and is kept once.
type channel struct {
	ledger *ledger.Ledger
	self   string            // our own account; its actions are recorded but wake nobody
	repos  map[string]string // lowercase owner/repo -> target branch, or empty for all
	base   func(repo string, number int) (string, error)
	runIn  string // lowercase owner/repo where reviews run code, on a branch of its own
	wake   func(ledger.Matter) error
	pushed func(repo, ref, sha, by string) error          // told about every push
	why    func(repo string, check int64) (string, error) // what GitHub says about a failed check
	asleep sync.Map                                       // matters that could not be woken, until an event is delivered again
}

// eventItem is an issue, pull request, comment or review. Webhooks and the REST API agree on its shape.
type eventItem struct {
	ID          int64     `json:"id"`
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	Link        string    `json:"html_url"`
	Path        string    `json:"path"`
	Line        int       `json:"line"`
	IssueURL    string    `json:"issue_url"`
	PullURL     string    `json:"pull_request_url"`
	CommitID    string    `json:"commit_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	SubmittedAt time.Time `json:"submitted_at"`
	ClosedAt    time.Time `json:"closed_at"`
	MergedAt    time.Time `json:"merged_at"`
	User        struct {
		Login string `json:"login"`
	} `json:"user"`
	Base struct{ Ref string } `json:"base"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
	// Set on an issue that is really a pull request.
	PullRequest *struct {
		MergedAt time.Time `json:"merged_at"`
	} `json:"pull_request"`
}

type checkPull struct {
	Number int                  `json:"number"`
	Base   struct{ Ref string } `json:"base"`
}

type checkItem struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadSHA    string `json:"head_sha"`
	HeadBranch string `json:"head_branch"`
	Suite      struct {
		HeadBranch string `json:"head_branch"`
	} `json:"check_suite"`
	Link         string      `json:"html_url"`
	PullRequests []checkPull `json:"pull_requests"`
	App          struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

type eventPayload struct {
	Action string `json:"action"`
	Sender struct {
		Login string `json:"login"`
	} `json:"sender"`
	Repository struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repository"`
	Issue       *eventItem `json:"issue"`
	PullRequest *eventItem `json:"pull_request"`
	Comment     *eventItem `json:"comment"`
	Review      *eventItem `json:"review"`
	CheckRun    *checkItem `json:"check_run"`
	CheckSuite  *checkItem `json:"check_suite"`
	Label       struct {
		Name string `json:"name"`
	} `json:"label"`
	Reason  string `json:"reason"` // why it left the merge queue
	Ref     string `json:"ref"`
	After   string `json:"after"`
	Commits []struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	} `json:"commits"`
}

func (it *eventItem) opened() ledger.Fact {
	return ledger.Fact{ID: "opened", Kind: "opened", By: it.User.Login, At: it.CreatedAt, Link: it.Link, Text: strings.TrimSpace(it.Title + "\n\n" + it.Body)}
}

func (it *eventItem) ended() ledger.Fact {
	f := ledger.Fact{ID: fmt.Sprintf("ended-%d", it.ClosedAt.Unix()), Kind: "closed", At: it.ClosedAt, Link: it.Link, Text: it.Title}
	if !it.MergedAt.IsZero() || it.PullRequest != nil && !it.PullRequest.MergedAt.IsZero() {
		f.Kind = "merged"
	}
	return f
}

// comment is one version of a comment; an edit is a new fact.
func (it *eventItem) comment(kind string, edited bool) ledger.Fact {
	f := ledger.Fact{ID: fmt.Sprintf("%s-%d", kind, it.ID), Kind: kind, By: it.User.Login, At: it.CreatedAt, Link: it.Link, Commit: it.CommitID, Text: it.Body}
	if edited {
		f.ID, f.Kind, f.At = fmt.Sprintf("%s-%d", f.ID, it.UpdatedAt.Unix()), kind+"-edited", it.UpdatedAt
	}
	if it.Path != "" {
		f.Text = fmt.Sprintf("%s:%d\n%s", it.Path, it.Line, it.Body)
	}
	return f
}

// review is what a review says. GitHub does not say when it was edited; add tells versions apart.
func (it *eventItem) review(edited bool) ledger.Fact {
	f := ledger.Fact{ID: fmt.Sprintf("review-%d", it.ID), Kind: "review-submitted", By: it.User.Login, At: it.SubmittedAt, Link: it.Link, Commit: it.CommitID, Text: strings.TrimSpace(strings.ToLower(it.State) + "\n" + it.Body)}
	if edited {
		f.Kind = "review-edited"
	}
	return f
}

var notKind = regexp.MustCompile(`[^a-z0-9.]+`)

// facts reads one webhook payload. Most give one fact; a check can belong to several pull requests.
func (p *eventPayload) facts(event, guid string, at time.Time) (numbers []int, f ledger.Fact) {
	f = ledger.Fact{ID: guid, Kind: notKind.ReplaceAllString(strings.ToLower(event+"."+p.Action), "-"), At: at}
	f.Kind = strings.Trim(f.Kind, ".-")
	item := p.PullRequest
	if item == nil {
		item = p.Issue
	}
	if item != nil {
		numbers = []int{item.Number}
		f.Link, f.Text = item.Link, item.Title
	}
	switch {
	case p.CheckRun != nil || p.CheckSuite != nil:
		c := p.CheckRun
		if c == nil {
			c = p.CheckSuite
		}
		numbers = nil
		for _, pr := range c.PullRequests {
			numbers = append(numbers, pr.Number)
		}
		f.Kind, f.Link, f.Commit = ciKind(event, c), c.Link, c.HeadSHA
		if c.App.Slug != "" {
			f.By = c.App.Slug + "[bot]"
		}
		f.Text = strings.Join(strings.Fields(strings.Join([]string{event, c.Name, c.Status, c.Conclusion}, " ")), " ")
	case p.Comment != nil && p.Action != "deleted":
		kind := "comment"
		if event == "pull_request_review_comment" {
			kind = "line-comment"
		}
		f = p.Comment.comment(kind, p.Action == "edited")
	case p.Comment != nil:
		f.Link, f.Text = p.Comment.Link, "The comment is gone: "+p.Comment.Link
	case p.Review != nil && (p.Action == "submitted" || p.Action == "edited"):
		f = p.Review.review(p.Action == "edited")
	case item != nil && p.Action == "opened":
		f = item.opened()
	case item != nil && p.Action == "closed":
		f = item.ended()
	case item != nil && p.Action == "edited":
		f.Kind, f.Text = "edited", item.opened().Text
	case item != nil && p.Action == "reopened":
		f.Kind = "reopened"
	case p.Action == "synchronize":
		f.Commit, f.Text = item.Head.SHA, "new commits, the head is now "+item.Head.SHA
	case p.Action == "dequeued":
		f.Text = strings.TrimSpace("left the merge queue: " + p.Reason)
	case p.Label.Name != "":
		f.Text = p.Label.Name
	case p.Ref != "":
		f.Text = p.Ref
		for _, c := range p.Commits {
			f.Text += "\n" + c.ID + " " + c.Message
		}
	}
	if f.By == "" {
		f.By = p.Sender.Login
	}
	return numbers, f
}

// ciKind sorts CI events into progress and results. A suite passes once; its runs pass one by one.
func ciKind(event string, c *checkItem) string {
	switch {
	case c.Status != "completed":
		return "ci-progress"
	case !slices.Contains([]string{"success", "neutral", "skipped"}, c.Conclusion):
		return "ci-failed"
	case event == "check_suite":
		return "ci-passed"
	default:
		return "ci-progress"
	}
}

// On a shared check only the matching pull requests hear the result. Only a check
// with none to begin with can belong to the branch itself.
func (c *channel) onBranch(p *eventPayload, event, repo, base string) (bool, error) {
	switch event {
	case "pull_request", "pull_request_review", "pull_request_review_comment":
		return p.PullRequest != nil && p.PullRequest.Number > 0 && p.PullRequest.Base.Ref == base, nil
	case "issue_comment":
		if p.Issue == nil || p.Issue.PullRequest == nil || p.Issue.Number <= 0 {
			return false, nil
		}
		// Even a known pull request may have changed its target.
		if c.base == nil {
			return false, errors.New("cannot look up the target branch")
		}
		branch, err := c.base(repo, p.Issue.Number)
		if err != nil {
			return false, err
		}
		if branch == "" {
			return false, fmt.Errorf("no target branch for %s#%d", repo, p.Issue.Number)
		}
		return branch == base, nil
	case "push":
		return p.Ref == "refs/heads/"+base || ghclient.IsQueueRef(p.Ref), nil // pushed knows whose queue it is
	case "check_run", "check_suite":
		check := p.CheckRun
		if event == "check_suite" {
			check = p.CheckSuite
		}
		if check == nil {
			return false, nil
		}
		if len(check.PullRequests) == 0 {
			branch := check.HeadBranch
			if branch == "" && event == "check_run" {
				branch = check.Suite.HeadBranch
			}
			return branch == base, nil
		}
		check.PullRequests = slices.DeleteFunc(check.PullRequests, func(pr checkPull) bool {
			return pr.Number <= 0 || pr.Base.Ref != base
		})
		return len(check.PullRequests) > 0, nil
	}
	return false, nil
}

// Receive records one event and wakes what it belongs to.
func (c *channel) Receive(event, guid string, body []byte, at time.Time) (bool, error) {
	var p eventPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return false, fmt.Errorf("%w: invalid json payload", errBadEvent)
	}
	repo := strings.ToLower(p.Repository.FullName)
	base, ok := c.repos[repo]
	if !ok {
		return false, nil
	}
	if base != "" {
		if keep, err := c.onBranch(&p, event, repo, base); err != nil || !keep {
			return false, err
		}
	}
	if event == "push" && c.pushed != nil {
		if err := c.pushed(repo, p.Ref, p.After, p.Sender.Login); err != nil {
			return false, err
		}
	}
	if event == "workflow_run" || event == "workflow_job" || event == "push" && ghclient.IsQueueRef(p.Ref) {
		return false, nil // checks and pull requests say the same
	}
	if r, s := p.CheckRun, p.CheckSuite; repo == c.runIn && (r != nil && r.Suite.HeadBranch == ghclient.RunCode || s != nil && s.HeadBranch == ghclient.RunCode) {
		return false, nil // a review ran code there and read the result itself
	}
	numbers, f := p.facts(event, guid, at)
	if p.CheckRun != nil && f.Kind == "ci-failed" && c.why != nil {
		why, err := c.why(repo, p.CheckRun.ID)
		if err != nil {
			return false, err
		}
		f.Text = strings.TrimSpace(f.Text + "\n" + why)
	}
	if len(numbers) == 0 {
		numbers = []int{0}
	}
	for _, n := range numbers {
		// If one fails, the whole delivery is tried again; the ID keeps the others from repeating.
		if _, err := c.add(ledger.Matter{Repo: repo, Number: n}, f, event == "push" && base == "" && p.Ref != "refs/heads/"+p.Repository.DefaultBranch); err != nil {
			return false, err
		}
	}
	return true, nil
}

// closes finds the issues that a pull request says it closes, in the words GitHub knows: #2,
// owner/repo#2 or the address of the issue.
var closes = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?\s+(?:(?:https://github\.com/)?([\w.-]+/[\w.-]+)(?:#|/issues/)|#)(\d+)\b`)

// tell lets the issues that a pull request closes know of it, once. Otherwise whoever looks after
// one learns only by chance that somebody is on it.
func (c *channel) tell(m ledger.Matter, f ledger.Fact, quiet bool) error {
	if c.repos[m.Repo] != "" || f.Kind != "opened" && f.Kind != "edited" || !strings.HasSuffix(f.Link, fmt.Sprintf("/pull/%d", m.Number)) {
		return nil
	}
	title, body, _ := strings.Cut(f.Text, "\n")
	issues := map[int]bool{}
	for _, found := range closes.FindAllStringSubmatch(body, -1) {
		n, _ := strconv.Atoi(found[2])
		if found[1] != "" && !strings.EqualFold(found[1], m.Repo) || n == m.Number || issues[n] {
			continue
		}
		if issues[n] = true; len(issues) > 10 {
			break
		}
		issue := ledger.Matter{Repo: m.Repo, Number: n}
		if known, err := c.latest(issue, "opened"); err != nil {
			return err
		} else if known.ID == "" {
			continue
		}
		if _, err := c.add(issue, ledger.Fact{ID: fmt.Sprintf("closed-by-%d", m.Number), Kind: "pull-request-linked", By: f.By, At: f.At, Link: f.Link, Text: fmt.Sprintf("#%d says that it closes this: %s", m.Number, title)}, quiet); err != nil {
			return err
		}
	}
	return nil
}

func (c *channel) add(m ledger.Matter, f ledger.Fact, quiet bool) (bool, error) {
	if err := c.tell(m, f, quiet); err != nil { // first: once the fact is there, a second try stops at it
		return false, err
	}
	f.Source = "github"
	if f.Kind == "review-edited" {
		// Old words can come back and count again, so a version is known by what it follows.
		last, err := c.version(m, f.ID)
		if err != nil {
			return false, err
		}
		_, before, _ := strings.Cut(last.Text, "\n")
		if _, now, _ := strings.Cut(ledger.HideSecrets(f.Text), "\n"); last.ID != "" && now == before { // whether it still counts is no new word
			return false, c.rouse(m, false)
		}
		f.ID += fmt.Sprintf("-%x", sha256.Sum256([]byte(last.ID+"\n"+f.Text)))[:9]
	}
	// An issue Looper opened gets somebody to look after it, like any other, and somebody learns
	// how a merge it started went.
	f.Quiet = quiet || c.self != "" && f.By == c.self && !slices.Contains([]string{"opened", "merged", "pull-request.dequeued"}, f.Kind)
	isNew, err := c.ledger.Add(m, f)
	if err != nil || f.Quiet {
		return isNew, err
	}
	return isNew, c.rouse(m, isNew)
}

// rouse wakes a matter that has something new, or that could not be woken before.
func (c *channel) rouse(m ledger.Matter, isNew bool) error {
	if c.wake == nil {
		return nil
	}
	if _, asleep := c.asleep.LoadAndDelete(m); !isNew && !asleep {
		return nil
	}
	err := c.wake(m)
	if err != nil {
		c.asleep.Store(m, true)
	}
	return err
}

const (
	catchUpEvery = 24 * time.Hour
	caughtUp     = "caught-up"
)

type changeSource interface {
	Pulls(ctx context.Context, slug, base string, page int) ([]json.RawMessage, int, error)
	Comments(ctx context.Context, slug string, number int, each func(string, json.RawMessage) error) error
	Changed(ctx context.Context, slug string, since time.Time, each func(what string, raw json.RawMessage) error) error
	Reviews(ctx context.Context, slug string, number int, each func(raw json.RawMessage) error) error
}

// CatchUp reads what changed since the last time, in case an event was missed. The first time it
// reads the whole history; what happened before the boundary then wakes nobody.
func (c *channel) CatchUp(ctx context.Context, source changeSource, repo string, boundary time.Time) error {
	home, start := ledger.Matter{Repo: repo}, time.Now().UTC()
	last, err := c.latest(home, caughtUp)
	if err != nil {
		return err
	}
	since := time.Time{}
	if last.ID != "" {
		since = last.At.Add(-time.Hour)
	}
	added, err := c.changes(ctx, source, home, since, func(f ledger.Fact) bool { return last.ID == "" && f.At.Before(boundary) })
	if err != nil {
		return err
	}
	fmt.Printf("[events] %s: caught up, %d facts were missing\n", repo, added)
	_, err = c.ledger.Add(home, ledger.Fact{ID: fmt.Sprintf("%s-%d", caughtUp, start.Unix()), Kind: caughtUp, Source: "github", By: "looper", At: start, Quiet: true, Text: fmt.Sprintf("%d facts were missing", added)})
	return err
}

// Hear reads what was said lately, before a step that rests on nobody objecting. Events can be late.
func (c *channel) Hear(ctx context.Context, source changeSource, m ledger.Matter, since time.Time) error {
	if _, err := c.changes(ctx, source, m, since, func(ledger.Fact) bool { return false }); err != nil {
		return err
	}
	return c.reviews(ctx, source, m, since, func(ledger.Fact) bool { return false })
}

// reviews records what the reviews of a pull request say, which GitHub does not list for a whole repository.
func (c *channel) reviews(ctx context.Context, source changeSource, m ledger.Matter, since time.Time, quiet func(ledger.Fact) bool) error {
	return source.Reviews(ctx, m.Repo, m.Number, func(raw json.RawMessage) error {
		var it eventItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return err
		}
		f := it.review(false)
		known, err := c.version(m, f.ID)
		if err != nil || known.ID == "" && it.SubmittedAt.Before(since) {
			return err
		}
		if known.ID != "" {
			f = it.review(true)
		}
		_, err = c.add(m, f, quiet(f))
		return err
	})
}

// changes records what changed in a repository since then, with the reviews of open pull requests,
// and says how much of the rest was new.
func (c *channel) changes(ctx context.Context, source changeSource, target ledger.Matter, since time.Time, quiet func(ledger.Fact) bool) (added int, err error) {
	repo := target.Repo
	record := func(m ledger.Matter, facts []ledger.Fact) error {
		for _, f := range facts {
			isNew, err := c.add(m, f, quiet(f))
			if err != nil {
				return err
			}
			if isNew {
				added++
			}
		}
		return nil
	}
	one := func(number int, what string, raw json.RawMessage) error {
		var it eventItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return err
		}
		m, facts := ledger.Matter{Repo: repo, Number: it.Number}, []ledger.Fact{}
		if what == "issue" {
			if facts, err = c.missed(m, &it); err != nil {
				return err
			}
		} else {
			m.Number = number
			if number == 0 {
				url := it.IssueURL
				if what == "line_comment" {
					url = it.PullURL
				}
				if m.Number, err = strconv.Atoi(url[strings.LastIndex(url, "/")+1:]); err != nil {
					return fmt.Errorf("comment %d belongs to %q: %w", it.ID, url, err)
				}
			}
			kind := strings.ReplaceAll(what, "_", "-")
			first := it.comment(kind, false)
			known, err := c.version(m, first.ID)
			if err != nil {
				return err
			}
			// The time also moves without an edit, when a draft of a review is submitted.
			if edited := it.UpdatedAt.After(it.CreatedAt); !edited || known.Text != ledger.HideSecrets(first.Text) {
				facts = append(facts, it.comment(kind, edited))
			}
		}
		if err := record(m, facts); err != nil {
			return err
		}
		if it.PullRequest != nil && it.State == "open" {
			return c.reviews(ctx, source, m, since, quiet)
		}
		return nil
	}
	comments := func(n int) error {
		return source.Comments(ctx, repo, n, func(what string, raw json.RawMessage) error { return one(n, what, raw) })
	}
	if base := c.repos[repo]; base == "" {
		err = source.Changed(ctx, repo, since, func(what string, raw json.RawMessage) error { return one(0, what, raw) })
	} else if target.Number != 0 { // Hear only needs this pull request.
		err = comments(target.Number)
	} else {
		for page := 1; page > 0; {
			items, next, err := source.Pulls(ctx, repo, base, page)
			if err != nil {
				return added, err
			}
			for _, raw := range items {
				var pr eventItem
				if err := json.Unmarshal(raw, &pr); err != nil {
					return added, err
				}
				if pr.UpdatedAt.Before(since) {
					return added, nil
				}
				if pr.Number <= 0 || pr.Base.Ref != base {
					continue
				}
				m := ledger.Matter{Repo: repo, Number: pr.Number}
				facts, err := c.missed(m, &pr)
				if err != nil {
					return added, err
				}
				if err := record(m, facts); err != nil {
					return added, err
				}
				if err := comments(pr.Number); err != nil {
					return added, err
				}
				if err := c.reviews(ctx, source, m, time.Time{}, quiet); err != nil {
					return added, err
				}
			}
			page = next
		}
	}
	return added, err
}

// missed compares an issue or pull request with what the ledger says about it.
func (c *channel) missed(m ledger.Matter, it *eventItem) (out []ledger.Fact, err error) {
	words, err := c.latest(m, "opened", "edited")
	if err != nil {
		return nil, err
	}
	state, err := c.latest(m, "closed", "merged", "reopened")
	if err != nil {
		return nil, err
	}
	changed := func(kind, text string) ledger.Fact {
		return ledger.Fact{ID: fmt.Sprintf("%s-%d", kind, it.UpdatedAt.Unix()), Kind: kind, At: it.UpdatedAt, Link: it.Link, Text: text}
	}
	// An edit that brought a pull request here can arrive before its opening.
	if c.repos[m.Repo] != "" && words.Kind == "edited" {
		if known, err := c.ledger.Has(m, "opened"); err != nil {
			return nil, err
		} else if !known {
			words = ledger.Fact{}
		}
	}
	if now := it.opened(); words.ID == "" {
		out = append(out, now)
	} else if ledger.HideSecrets(now.Text) != words.Text {
		out = append(out, changed("edited", now.Text))
	}
	if it.State == "closed" {
		out = append(out, it.ended())
	} else if state.Kind == "closed" {
		out = append(out, changed("reopened", it.Title))
	}
	return out, nil
}

// version is the last version of a comment or review that the ledger knows, if any.
func (c *channel) version(m ledger.Matter, id string) (ledger.Fact, error) {
	entries, err := c.ledger.Entries(m)
	if err != nil {
		return ledger.Fact{}, err
	}
	for _, e := range slices.Backward(entries) {
		if e.ID == id || strings.HasPrefix(e.ID, id+"-") {
			return c.ledger.Read(m, e)
		}
	}
	return ledger.Fact{}, nil
}

// latest returns a matter's newest fact of these kinds, or an empty one.
func (c *channel) latest(m ledger.Matter, kinds ...string) (ledger.Fact, error) {
	entries, err := c.ledger.Entries(m)
	if err != nil {
		return ledger.Fact{}, err
	}
	for _, e := range slices.Backward(entries) {
		if slices.Contains(kinds, e.Kind) {
			return c.ledger.Read(m, e)
		}
	}
	return ledger.Fact{}, nil
}

const (
	// deliveryOverlap re-reads recent deliveries in case GitHub lists one late.
	deliveryOverlap = 2 * time.Minute
	// deliveryRetention is how far back GitHub keeps deliveries.
	deliveryRetention = 72 * time.Hour
)

type deliverySource interface {
	ListDeliveriesSince(ctx context.Context, since time.Time) ([]ghclient.Delivery, error)
	DeliveryPayload(ctx context.Context, id int64) (json.RawMessage, error)
}

// deliveryPuller reads events GitHub recorded for the App. It needs no public URL, and
// after downtime it resumes from the saved cursor.
type deliveryPuller struct {
	source     deliverySource
	channel    *channel
	repoIDs    map[int64]bool
	cursorPath string

	cursor time.Time
	seen   map[int64]time.Time
}

func newDeliveryPuller(source deliverySource, ch *channel, repoIDs map[int64]bool, cursorPath string, now time.Time) (*deliveryPuller, error) {
	p := &deliveryPuller{source: source, channel: ch, repoIDs: repoIDs, cursorPath: cursorPath, seen: map[int64]time.Time{}}
	raw, err := os.ReadFile(cursorPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// First run starts from now instead of replaying old events.
		p.cursor = now.Add(deliveryOverlap)
		return p, p.saveCursor(p.cursor)
	case err != nil:
		return nil, fmt.Errorf("read delivery cursor: %w", err)
	}
	if p.cursor, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw))); err != nil {
		return nil, fmt.Errorf("parse delivery cursor %s: %w", cursorPath, err)
	}
	return p, nil
}

func (p *deliveryPuller) saveCursor(t time.Time) error {
	if err := os.MkdirAll(filepath.Dir(p.cursorPath), 0o755); err != nil {
		return err
	}
	tmp := p.cursorPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(t.UTC().Format(time.RFC3339Nano)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p.cursorPath)
}

// Poll records new deliveries oldest first. On a retryable error it stops without moving
// the cursor past the failed delivery, so the next poll picks it up again.
func (p *deliveryPuller) Poll(ctx context.Context, now time.Time) (accepted int, err error) {
	since := p.cursor.Add(-deliveryOverlap)
	if oldest := now.Add(-deliveryRetention); since.Before(oldest) {
		since = oldest
	}
	deliveries, err := p.source.ListDeliveriesSince(ctx, since)
	if err != nil {
		return 0, err
	}

	next := p.cursor
	for _, d := range deliveries {
		if _, dup := p.seen[d.ID]; !dup {
			if p.repoIDs[d.RepoID] {
				var outcome bool
				body, ferr := p.source.DeliveryPayload(ctx, d.ID)
				if ferr == nil {
					outcome, ferr = p.channel.Receive(d.Event, d.GUID, body, d.DeliveredAt)
				}
				if ferr != nil && !errors.Is(ferr, errBadEvent) && !errors.Is(ferr, ghclient.ErrNoPayload) {
					err = fmt.Errorf("delivery %s: %w", d.GUID, ferr)
					break
				}
				if ferr != nil {
					fmt.Printf("[events] skipped delivery %s: %v\n", d.GUID, ferr)
				} else if outcome {
					accepted++
					fmt.Printf("[events] %s.%s delivery=%s recorded %s after GitHub had it\n",
						d.Event, d.Action, d.GUID, now.Sub(d.DeliveredAt).Round(time.Second))
				}
			}
			p.seen[d.ID] = d.DeliveredAt
		}
		if d.DeliveredAt.After(next) {
			next = d.DeliveredAt
		}
	}
	for id, at := range p.seen {
		if at.Before(next.Add(-2 * deliveryOverlap)) {
			delete(p.seen, id)
		}
	}
	if next.After(p.cursor) {
		if serr := p.saveCursor(next); serr != nil {
			return accepted, errors.Join(err, serr)
		}
		p.cursor = next
	}
	return accepted, err
}

// Run polls until ctx ends. Errors are logged and retried on the next tick.
func (p *deliveryPuller) Run(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if _, err := p.Poll(ctx, time.Now()); err != nil && ctx.Err() == nil {
			p.channel.report(fmt.Errorf("reading GitHub events, will retry: %w", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
