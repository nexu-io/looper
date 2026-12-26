package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

type forwardOutcome int

const (
	forwardAccepted forwardOutcome = iota
	forwardIgnored                 // from a repo we do not look after, or caused by ourselves
)

// errBadEvent marks events that can never succeed, so callers must not retry them.
var errBadEvent = errors.New("bad event")

// eventForwarder hands GitHub events to Restate. Webhook push and delivery pull share it,
// and both use the delivery GUID as the idempotency key, so an event seen twice runs once.
type eventForwarder struct {
	ingress string
	self    string          // our own account; its actions are not news to us
	repos   map[string]bool // lowercase owner/repo; empty accepts every repo
	client  *http.Client
}

func newEventForwarder(ingress string) *eventForwarder {
	return &eventForwarder{
		ingress: strings.TrimRight(ingress, "/"),
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

type eventPayload struct {
	Action string `json:"action"`
	Sender struct {
		Login string `json:"login"`
	} `json:"sender"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Issue       *eventItem `json:"issue"`
	PullRequest *eventItem `json:"pull_request"`
	Comment     *eventItem `json:"comment"`
	Review      *eventItem `json:"review"`
	CheckRun    *checkItem `json:"check_run"`
	CheckSuite  *checkItem `json:"check_suite"`
}

type eventItem struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
	// Set on an issue event when the issue is really a pull request.
	PullRequest *struct{} `json:"pull_request"`
}

type checkItem struct {
	Name         string `json:"name"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	PullRequests []struct {
		Number int `json:"number"`
	} `json:"pull_requests"`
}

const signalTextLimit = 3000

// toSignal keeps what a reader needs to understand the event. It does not judge importance.
func toSignal(event, guid string, p eventPayload, at time.Time) restateobj.Signal {
	sig := restateobj.Signal{DeliveryID: guid, Event: event, Action: p.Action, Sender: p.Sender.Login, At: at.UTC()}
	for _, it := range []*eventItem{p.PullRequest, p.Issue} {
		if it != nil {
			sig.Number, sig.Text = it.Number, it.Title
		}
	}
	// The newest words matter most: a comment or review replaces the item title.
	for _, it := range []*eventItem{p.Review, p.Comment} {
		if it != nil {
			sig.Text = strings.TrimSpace(it.State + " " + it.Body)
		}
	}
	for _, c := range []*checkItem{p.CheckRun, p.CheckSuite} {
		if c != nil {
			sig.Text = strings.TrimSpace(strings.Join([]string{c.Name, c.Status, c.Conclusion}, " "))
			sig.Kind = ciKind(event, c)
			if len(c.PullRequests) > 0 {
				sig.Number = c.PullRequests[0].Number
			}
		}
	}
	if r := []rune(sig.Text); len(r) > signalTextLimit {
		sig.Text = string(r[:signalTextLimit]) + " …[truncated]"
	}
	return sig
}

func (c *checkItem) pulls() (out []int) {
	for _, p := range c.PullRequests {
		out = append(out, p.Number)
	}
	return out
}

// ciKind sorts CI events into progress and results. A suite passes once; its runs pass one by one.
func ciKind(event string, c *checkItem) string {
	switch {
	case c.Status != "completed":
		return "ci_progress"
	case !slices.Contains([]string{"success", "neutral", "skipped"}, c.Conclusion):
		return "ci_failed"
	case event == "check_suite":
		return "ci_passed"
	default:
		return "ci_progress"
	}
}

// address returns the signal once for each Restate object that looks after it: every pull
// request concerned, or else the repository.
func address(repo string, p eventPayload, sig restateobj.Signal) map[string]restateobj.Signal {
	var pulls []int
	switch {
	case p.PullRequest != nil, p.Issue != nil && p.Issue.PullRequest != nil:
		pulls = []int{sig.Number}
	case p.CheckRun != nil:
		pulls = p.CheckRun.pulls()
	case p.CheckSuite != nil:
		pulls = p.CheckSuite.pulls()
	}
	if len(pulls) == 0 {
		return map[string]restateobj.Signal{"Steward/" + url.PathEscape(repo): sig}
	}
	to := map[string]restateobj.Signal{}
	for _, n := range pulls {
		sig.Number = n
		to["Matter/"+url.PathEscape(restateobj.PullKey(repo, n))] = sig
	}
	return to
}

// Forward queues the event for the matter it belongs to (/send returns at once, well inside
// GitHub's 10s webhook timeout). The model, not this code, decides what matters.
func (f *eventForwarder) Forward(ctx context.Context, event, guid string, body []byte, at time.Time) (forwardOutcome, error) {
	var p eventPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return 0, fmt.Errorf("%w: invalid json payload", errBadEvent)
	}
	repo := strings.ToLower(p.Repository.FullName)
	if repo == "" || (len(f.repos) > 0 && !f.repos[repo]) {
		return forwardIgnored, nil
	}
	if f.self != "" && p.Sender.Login == f.self {
		return forwardIgnored, nil
	}
	for object, sig := range address(repo, p, toSignal(event, guid, p, at)) {
		// If one fails, the whole delivery is tried again; the GUID keeps the others from repeating.
		if err := f.send(ctx, object, sig); err != nil {
			return 0, err
		}
	}
	return forwardAccepted, nil
}

func (f *eventForwarder) send(ctx context.Context, object string, sig restateobj.Signal) error {
	raw, err := json.Marshal(sig)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/%s/OnEvent/send", f.ingress, object), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("idempotency-key", sig.DeliveryID)
	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("restate ingress: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("restate ingress returned %d: %s", resp.StatusCode, msg)
	}
	return nil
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
	forwarder  *eventForwarder
	repoIDs    map[int64]bool
	cursorPath string

	cursor time.Time
	seen   map[int64]time.Time
}

func newDeliveryPuller(source deliverySource, fwd *eventForwarder, repoIDs map[int64]bool, cursorPath string, now time.Time) (*deliveryPuller, error) {
	p := &deliveryPuller{source: source, forwarder: fwd, repoIDs: repoIDs, cursorPath: cursorPath, seen: map[int64]time.Time{}}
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

// Poll forwards new deliveries oldest first. On a retryable error it stops without moving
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
				var outcome forwardOutcome
				body, ferr := p.source.DeliveryPayload(ctx, d.ID)
				if ferr == nil {
					outcome, ferr = p.forwarder.Forward(ctx, d.Event, d.GUID, body, d.DeliveredAt)
				}
				if ferr != nil && !errors.Is(ferr, errBadEvent) && !errors.Is(ferr, ghclient.ErrNoPayload) {
					err = fmt.Errorf("delivery %s: %w", d.GUID, ferr)
					break
				}
				if ferr != nil {
					fmt.Printf("[events] skipped delivery %s: %v\n", d.GUID, ferr)
				} else if outcome == forwardAccepted {
					accepted++
					fmt.Printf("[events] %s.%s delivery=%s queued %s after GitHub recorded it\n",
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
			fmt.Fprintf(os.Stderr, "[events] poll failed, will retry: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
