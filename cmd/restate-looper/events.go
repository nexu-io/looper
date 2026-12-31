package main

import (
	"cmp"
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
	self   string                                        // our own account; its actions are recorded but wake nobody
	repos  map[string]string                             // lowercase owner/repo -> the one branch we look after there; empty means all
	base   func(repo string, number int) (string, error) // the branch a pull request goes into
	runIn  string                                        // lowercase owner/repo where reviews run code, on a branch of its own
	wake   func(ledger.Matter) error
	pushed func(repo, ref, sha, by string) error          // told about every push
	why    func(repo string, check int64) (string, error) // what GitHub says about a failed check
	// what GitHub has on an issue, its comments first
	issue  func(repo string, number int, each func(what string, raw json.RawMessage) error) error
	asleep sync.Map // matters that could not be woken, until an event is delivered again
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
	PullRequests []eventItem `json:"pull_requests"`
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

// number is that of the issue or pull request, which a comment says only in an address.
func (it *eventItem) number() (int, error) {
	if it.Number != 0 {
		return it.Number, nil
	}
	url := cmp.Or(it.IssueURL, it.PullURL)
	n, err := strconv.Atoi(url[strings.LastIndex(url, "/")+1:])
	if err != nil {
		return 0, fmt.Errorf("comment %d belongs to %q: %w", it.ID, url, err)
	}
	return n, nil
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

// into says whether an event is about this branch, a pull request into it or an issue, and takes the other
// pull requests out of a check they share.
func (c *channel) into(base, repo string, p *eventPayload) (bool, error) {
	check := cmp.Or(p.CheckRun, p.CheckSuite)
	switch {
	case p.PullRequest != nil:
		return p.PullRequest.Base.Ref == base, nil
	case p.Issue != nil && p.Issue.PullRequest != nil: // a comment, which does not say it
		now, err := c.base(repo, p.Issue.Number)
		return now == base, err
	case p.Issue != nil: // it belongs to no branch
		return true, nil
	case check != nil && len(check.PullRequests) > 0:
		check.PullRequests = slices.DeleteFunc(check.PullRequests, func(pr eventItem) bool { return pr.Base.Ref != base })
		return len(check.PullRequests) > 0, nil
	case check != nil:
		return cmp.Or(check.HeadBranch, check.Suite.HeadBranch) == base, nil
	}
	return p.Ref == "refs/heads/"+base || ghclient.IsQueueRef(p.Ref), nil // pushed knows whose queue it is
}

// Receive records one event and wakes what it belongs to. It reports false for what we do not look
// after.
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
		if ok, err := c.into(base, repo, &p); err != nil || !ok {
			return false, err
		}
	}
	if event == "push" && c.pushed != nil {
		if err := c.pushed(repo, p.Ref, p.After, p.Sender.Login); err != nil {
			return false, err
		}
	}
	if event == "push" && ghclient.IsQueueRef(p.Ref) {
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
	issue := base != "" && p.Issue != nil && p.Issue.PullRequest == nil
	if issue && f.Kind == "opened" { // past keeps that itself, after what was said since
		numbers = nil
	} else if issue {
		// The past may have kept as old what is only delivered now.
		if known, err := c.version(ledger.Matter{Repo: repo, Number: p.Issue.Number}, f.ID); err != nil {
			return false, err
		} else if known.ID == f.ID && known.Quiet && f.By != c.self {
			f.ID += "-heard"
		}
	}
	for _, n := range numbers {
		// If one fails, the whole delivery is tried again; the ID keeps the others from repeating.
		if _, err := c.add(ledger.Matter{Repo: repo, Number: n}, f, event == "push" && p.Ref != "refs/heads/"+cmp.Or(base, p.Repository.DefaultBranch)); err != nil {
			return false, err
		}
	}
	if issue {
		if err := c.past(ledger.Matter{Repo: repo, Number: p.Issue.Number}, f.At); err != nil {
			return false, err
		}
	}
	return true, nil
}

// past records what was said on an issue before we first hear of it, as the first catch-up for a branch
// leaves the issues out. What the next catch-up would read, or came since at if there was none, is news.
// That it was opened is kept after the comments and the event that brought us here: without it something may
// be missing, and the loop waits.
func (c *channel) past(m ledger.Matter, at time.Time) error {
	if known, err := c.latest(m, "opened"); err != nil || known.ID != "" {
		return err
	}
	if last, _, err := c.caughtUpAt(m.Repo); err != nil {
		return err
	} else if !last.IsZero() {
		at = last.Add(-catchUpOverlap)
	}
	silent := &channel{ledger: c.ledger, repos: c.repos, self: c.self}
	_, err := silent.changes(context.Background(), nil, m.Repo, at, func(f ledger.Fact) bool { return f.At.Before(at) }, func(each func(string, json.RawMessage) error) error {
		return c.issue(m.Repo, m.Number, each)
	})
	if err != nil {
		return err
	}
	return c.rouse(m, true) // whether or not there is news, which may have been kept before a restart
}

func issuesOf(ctx context.Context, client *ghclient.Client) func(string, int, func(string, json.RawMessage) error) error {
	return func(repo string, number int, each func(string, json.RawMessage) error) error {
		err := client.Issue(ctx, repo, number, each)
		if ghclient.Final(err) { // without its past nobody may judge it, and asking again would hold up every other event
			err = fmt.Errorf("%w: %w", errBadEvent, err)
		}
		return err
	}
}

// closes finds the issues that a pull request says it closes, in the words GitHub knows: #2,
// owner/repo#2 or the address of the issue.
var closes = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?\s+(?:(?:https://github\.com/)?([\w.-]+/[\w.-]+)(?:#|/issues/)|#)(\d+)\b`)

// unread is what GitHub does not read that in: comments, blocks of code, and code in a line.
var unread = regexp.MustCompile("(?ms)<!--.*?(?:-->|\\z)|^[ >]*`{3,}[^`\n]*\n.*?(?:^[ >]*`{3,}|\\z)|^[ >]*~{3,}.*?(?:^[ >]*~{3,}|\\z)|`+[^`\n]+`+")

// tell lets the issues that a pull request closes know of it, once. Otherwise whoever looks after
// one learns only by chance that somebody is on it.
func (c *channel) tell(m ledger.Matter, f ledger.Fact, quiet bool) error {
	if f.Kind != "opened" && f.Kind != "edited" || !strings.HasSuffix(f.Link, fmt.Sprintf("/pull/%d", m.Number)) {
		return nil
	}
	title, body, _ := strings.Cut(f.Text, "\n")
	issues := map[int]bool{}
	for _, found := range closes.FindAllStringSubmatch(unread.ReplaceAllString(body, "."), -1) {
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
		} else if known.ID == "" || strings.HasSuffix(known.Link, fmt.Sprintf("/pull/%d", n)) {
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
	catchUpEvery   = 24 * time.Hour
	catchUpOverlap = time.Hour
	caughtUp       = "caught-up"
)

type changeSource interface {
	Changed(ctx context.Context, slug string, since time.Time, each func(what string, raw json.RawMessage) error) error
	Said(ctx context.Context, slug string, number int, each func(what string, raw json.RawMessage) error) error
	Reviews(ctx context.Context, slug string, number int, each func(raw json.RawMessage) error) error
}

// caughtUpAt is when CatchUp was last done for the branch we look after now, or zero. The fact it left
// ends with scope.
func (c *channel) caughtUpAt(repo string) (at time.Time, scope string, err error) {
	scope = " facts were missing"
	if base := c.repos[repo]; base != "" {
		// Its name could look like a secret, which the ledger would not keep.
		scope += fmt.Sprintf(" into branch %x", sha256.Sum256([]byte(base)))[:21]
	}
	last, err := c.latest(ledger.Matter{Repo: repo}, caughtUp)
	if strings.HasSuffix(last.Text, scope) {
		at = last.At
	}
	return at, scope, err
}

// CatchUp reads what changed since the last time, in case an event was missed. The first time, and when
// it was last done for another branch, it reads the whole history; what happened before the boundary then
// wakes nobody.
func (c *channel) CatchUp(ctx context.Context, source changeSource, repo string, boundary time.Time) error {
	home, start := ledger.Matter{Repo: repo}, time.Now().UTC()
	since, scope, err := c.caughtUpAt(repo)
	if err != nil {
		return err
	}
	whole := since.IsZero()
	if !whole {
		since = since.Add(-catchUpOverlap)
	}
	added, err := c.changes(ctx, source, repo, since, func(f ledger.Fact) bool { return whole && f.At.Before(boundary) }, func(each func(string, json.RawMessage) error) error {
		return source.Changed(ctx, repo, since, func(what string, raw json.RawMessage) error {
			var it eventItem
			if err := json.Unmarshal(raw, &it); err != nil {
				return err
			}
			if c.repos[repo] != "" && ghclient.OnIssue(repo, it.Link) {
				n, err := it.number()
				if err != nil {
					return err
				}
				if err := c.past(ledger.Matter{Repo: repo, Number: n}, since); err != nil {
					return err
				}
			}
			return each(what, raw)
		})
	})
	if err != nil {
		return err
	}
	fmt.Printf("[events] %s: caught up, %d facts were missing\n", repo, added)
	_, err = c.ledger.Add(home, ledger.Fact{ID: fmt.Sprintf("%s-%d", caughtUp, start.UnixNano()), Kind: caughtUp, Source: "github", By: "looper", At: start, Quiet: true, Text: fmt.Sprint(added, scope)})
	return err
}

// Hear reads what was said lately about one pull request, before a step that rests on nobody objecting.
// Events can be late. The reviews come last, as most objections are there and the lists can be long.
func (c *channel) Hear(ctx context.Context, source changeSource, m ledger.Matter, since time.Time) error {
	_, err := c.changes(ctx, source, m.Repo, since, func(ledger.Fact) bool { return false }, func(each func(string, json.RawMessage) error) error {
		return source.Said(ctx, m.Repo, m.Number, each)
	})
	return err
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

// changes records what read passes on of a repository, with the reviews of open pull requests since
// then, and says how much of the rest was new.
func (c *channel) changes(ctx context.Context, source changeSource, repo string, since time.Time, quiet func(ledger.Fact) bool, read func(each func(string, json.RawMessage) error) error) (added int, err error) {
	err = read(func(what string, raw json.RawMessage) error {
		var it eventItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return err
		}
		n, err := it.number()
		if err != nil {
			return err
		}
		m, facts := ledger.Matter{Repo: repo, Number: n}, []ledger.Fact{}
		if what == "issue" {
			if facts, err = c.missed(m, &it); err != nil {
				return err
			}
		} else {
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
		for _, f := range facts {
			isNew, err := c.add(m, f, quiet(f))
			if err != nil {
				return err
			}
			if isNew {
				added++
			}
		}
		if (it.PullRequest != nil || it.Base.Ref != "") && it.State == "open" {
			since := since
			if c.repos[repo] != "" { // people may have objected before it moved to our branch
				since = time.Time{}
			}
			return c.reviews(ctx, source, m, since, quiet)
		}
		return nil
	})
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
	first, err := c.latest(m, "opened")
	if err != nil {
		return nil, err
	}
	issue := it.PullRequest == nil && it.Base.Ref == ""
	if now := it.opened(); words.ID == "" || issue && first.ID == "" { // an edit can be heard first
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
	// deliveriesAtOnce is how many events are read at the same time.
	deliveriesAtOnce = 8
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
	read   map[int64]payload // read ahead, not recorded yet
}

type payload struct {
	body json.RawMessage
	err  error
}

func newDeliveryPuller(source deliverySource, ch *channel, repoIDs map[int64]bool, cursorPath string, now time.Time) (*deliveryPuller, error) {
	p := &deliveryPuller{source: source, channel: ch, repoIDs: repoIDs, cursorPath: cursorPath, seen: map[int64]time.Time{}, read: map[int64]payload{}}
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

// news says whether an event is worth reading, which costs a call each. Checks say what runs and jobs
// do, and nobody waits for a check to begin.
func news(d ghclient.Delivery) bool {
	switch d.Event {
	case "workflow_run", "workflow_job":
		return false
	case "check_run", "check_suite":
		return d.Action == "completed"
	}
	return true
}

// payload is the body of the first of ds. It reads the next few along with it and keeps what came of
// each, so that reading ahead costs no more calls than reading one by one.
func (p *deliveryPuller) payload(ctx context.Context, ds []ghclient.Delivery) (json.RawMessage, error) {
	if _, ok := p.read[ds[0].ID]; !ok {
		var ahead []int64
		next := deliveriesAtOnce
		for _, d := range ds {
			if _, dup := p.seen[d.ID]; dup || !p.repoIDs[d.RepoID] || !news(d) {
				continue
			}
			if _, ok := p.read[d.ID]; !ok {
				ahead = append(ahead, d.ID)
			}
			if next--; next == 0 {
				break
			}
		}
		got := make([]payload, len(ahead))
		var wg sync.WaitGroup
		for i, id := range ahead {
			wg.Go(func() { got[i].body, got[i].err = p.source.DeliveryPayload(ctx, id) })
		}
		wg.Wait()
		for i, id := range ahead {
			p.read[id] = got[i]
		}
	}
	return p.read[ds[0].ID].body, p.read[ds[0].ID].err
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

	for i, d := range deliveries {
		if _, dup := p.seen[d.ID]; !dup {
			if p.repoIDs[d.RepoID] && news(d) {
				var outcome bool
				body, ferr := p.payload(ctx, deliveries[i:])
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
						d.Event, d.Action, d.GUID, time.Since(d.DeliveredAt).Round(time.Second))
				}
			}
			p.seen[d.ID] = d.DeliveredAt
			delete(p.read, d.ID)
		}
		if d.DeliveredAt.After(p.cursor) { // at once, or a restart would read a long backlog from its beginning
			if serr := p.saveCursor(d.DeliveredAt); serr != nil {
				return accepted, serr
			}
			p.cursor = d.DeliveredAt
		}
	}
	for id, got := range p.read {
		if got.err != nil && !errors.Is(got.err, ghclient.ErrNoPayload) {
			delete(p.read, id) // the next poll asks again
		}
	}
	for id, at := range p.seen {
		if at.Before(p.cursor.Add(-2 * deliveryOverlap)) {
			delete(p.seen, id)
		}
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
