package restateobj

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	restate "github.com/restatedev/sdk-go"

	ghclient "restate-looper/internal/github"
)

// Signal is one thing that happened in a repo, in a form the model can read.
type Signal struct {
	DeliveryID string    `json:"deliveryId"`
	Event      string    `json:"event"`
	Action     string    `json:"action,omitempty"`
	Number     int       `json:"number,omitempty"`
	Sender     string    `json:"sender,omitempty"`
	Text       string    `json:"text,omitempty"`
	At         time.Time `json:"at"`
}

// Step is one action the model chose.
type Step struct {
	Action       string `json:"action"`
	Number       int    `json:"number"` // 0 means the whole repo
	Why          string `json:"why"`
	Instructions string `json:"instructions"`
	Outcome      string `json:"outcome,omitempty"` // set by code: started, proposed, or rejected
}

// Decision is the model's full answer for one wake-up.
type Decision struct {
	Assessment       string `json:"assessment"`
	Steps            []Step `json:"steps"`
	NextCheckMinutes int    `json:"nextCheckMinutes"`
	Memory           string `json:"memory"`
}

// DecisionRecord is one journal entry.
type DecisionRecord struct {
	At       time.Time `json:"at"`
	Signals  []Signal  `json:"signals"`
	Decision Decision  `json:"decision"`
	Tokens   int64     `json:"tokens"`
}

// StewardState is durable per-repo state.
type StewardState struct {
	Pending []Signal         `json:"pending"`
	Turn    int              `json:"turn"`   // increments per decision; outdated timers are ignored
	Queued  bool             `json:"queued"` // a decision for the current turn is already scheduled soon
	Memory  string           `json:"memory"`
	Journal []DecisionRecord `json:"journal"`
	Reviews map[int]string   `json:"reviews"` // PR -> head commit already sent for review
	Day     string           `json:"day"`
	Today   int              `json:"today"`
}

// reviewFinished is the event name for a review result coming back from ItemLedger.
const reviewFinished = "review_finished"

// DecideInput is everything the model sees.
type DecideInput struct {
	Repo     string                 `json:"repo"`
	Signals  []Signal               `json:"newSignals"`
	Snapshot *ghclient.RepoSnapshot `json:"repository"`
	People   map[string]string      `json:"people"` // login -> repo permission (admin, write, read, none)
	Memory   string                 `json:"memory"`
	Recent   []DecisionRecord       `json:"recentDecisions"`
}

// DecideFn asks the model what to do.
type DecideFn func(ctx context.Context, in DecideInput) (Decision, int64, error)

const (
	stewardStateKey   = "state"
	stewardBatch      = 20 * time.Second // lets a burst of events become one decision
	stewardMaxPending = 100
	stewardJournal    = 20
	stewardRecent     = 5
	stewardDailyCap   = 150
	minCheck          = 30 * time.Minute
	maxCheck          = 24 * time.Hour
)

// Steward is a Virtual Object keyed by owner/repo. The model decides what the repo needs;
// this code only batches events, limits cost, checks targets, and starts allowed work.
type Steward struct {
	Snapshot   func(ctx context.Context, owner, repo string) (*ghclient.RepoSnapshot, error)
	Permission func(ctx context.Context, owner, repo, login string) (string, error)
	Decide     DecideFn
	Dir        string        // journal files for humans
	Batch      time.Duration // how long to gather events before deciding; 0 means 20s
}

func (*Steward) ServiceName() string { return "Steward" }

type wake struct {
	Turn int `json:"turn"`
}

// OnEvent records a signal and makes sure a decision follows shortly.
func (s *Steward) OnEvent(ctx restate.ObjectContext, sig Signal) error {
	st, err := restate.Get[StewardState](ctx, stewardStateKey)
	if err != nil {
		return err
	}
	if sig.Event == reviewFinished && (sig.Action == "failed" || sig.Action == "rate_limited") {
		delete(st.Reviews, sig.Number) // may be tried again
	}
	st.Pending = append(st.Pending, sig)
	if n := len(st.Pending); n > stewardMaxPending {
		st.Pending = st.Pending[n-stewardMaxPending:]
	}
	if !st.Queued {
		batch := s.Batch
		if batch <= 0 {
			batch = stewardBatch
		}
		st.Queued = true
		restate.ObjectSend(ctx, s.ServiceName(), restate.Key(ctx), "Think").Send(wake{st.Turn}, restate.WithDelay(batch))
	}
	restate.Set(ctx, stewardStateKey, st)
	return nil
}

type thought struct {
	Record DecisionRecord `json:"record"`
	Open   map[int]string `json:"open"` // number -> head commit, empty for an issue
}

// Think takes one decision. Timers left over from earlier turns do nothing.
func (s *Steward) Think(ctx restate.ObjectContext, w wake) error {
	st, err := restate.Get[StewardState](ctx, stewardStateKey)
	if err != nil {
		return err
	}
	if w.Turn != st.Turn {
		return nil
	}
	repoKey := restate.Key(ctx)
	owner, repo, ok := strings.Cut(repoKey, "/")
	if !ok {
		return restate.TerminalErrorf("bad steward key %q", repoKey)
	}
	next := func(delay time.Duration) {
		st.Turn++
		st.Queued = false
		restate.ObjectSend(ctx, s.ServiceName(), repoKey, "Think").Send(wake{st.Turn}, restate.WithDelay(delay))
		restate.Set(ctx, stewardStateKey, st)
	}

	now, err := restate.Run(ctx, func(restate.RunContext) (time.Time, error) { return time.Now().UTC(), nil }, restate.WithName("now"))
	if err != nil {
		return err
	}
	if day := now.Format(time.DateOnly); day != st.Day {
		st.Day, st.Today = day, 0
	}
	if st.Today >= stewardDailyCap {
		next(time.Hour)
		return nil
	}
	st.Today++

	recent := st.Journal
	if len(recent) > stewardRecent {
		recent = recent[len(recent)-stewardRecent:]
	}
	t, err := restate.Run(ctx, func(rc restate.RunContext) (thought, error) {
		snap, err := s.Snapshot(rc, owner, repo)
		if err != nil {
			return thought{}, err
		}
		d, tokens, err := s.Decide(rc, DecideInput{Repo: repoKey, Signals: st.Pending, Snapshot: snap, People: s.people(rc, owner, repo, st.Pending, snap), Memory: st.Memory, Recent: recent})
		if err != nil {
			return thought{}, err
		}
		open := map[int]string{}
		for _, i := range snap.OpenIssues {
			open[i.Number] = ""
		}
		for _, p := range snap.OpenPRs {
			open[p.Number] = p.HeadSHA
		}
		return thought{Record: DecisionRecord{At: now, Signals: st.Pending, Decision: d, Tokens: tokens}, Open: open}, nil
	}, restate.WithName("think"), restate.WithMaxRetryAttempts(3))
	if err != nil {
		// Keep the signals and try again later rather than losing them.
		next(10 * time.Minute)
		return nil
	}

	rec := t.Record
	for i := range rec.Decision.Steps {
		step := &rec.Decision.Steps[i]
		step.Outcome = judge(*step, t.Open, st.Reviews)
		if step.Outcome != "started" {
			continue
		}
		restate.ObjectSend(ctx, "ItemLedger", BuildEntityKey(owner, repo, step.Number), "Review").Send(GitHubEvent{
			DeliveryID: fmt.Sprintf("steward-%d-%d", st.Turn, i), EventType: "steward", Action: "review",
			Owner: owner, Repo: repo, PRNumber: step.Number, Instructions: step.Instructions,
		})
		if st.Reviews == nil {
			st.Reviews = map[int]string{}
		}
		st.Reviews[step.Number] = t.Open[step.Number]
	}
	st.Memory = rec.Decision.Memory
	st.Journal = append(st.Journal, rec)
	if n := len(st.Journal); n > stewardJournal {
		st.Journal = st.Journal[n-stewardJournal:]
	}
	st.Pending = nil
	turn := st.Turn
	if _, err := restate.Run(ctx, func(restate.RunContext) (restate.Void, error) {
		return restate.Void{}, writeJournal(s.Dir, repoKey, turn, rec)
	}, restate.WithName("journal"), restate.WithMaxRetryAttempts(3)); err != nil {
		fmt.Fprintf(os.Stderr, "[steward] journal write failed: %v\n", err)
	}
	next(checkDelay(rec.Decision.NextCheckMinutes))
	return nil
}

// GetState returns the repo's memory and recent decisions.
func (s *Steward) GetState(ctx restate.ObjectSharedContext) (StewardState, error) {
	return restate.Get[StewardState](ctx, stewardStateKey)
}

// people looks up who can speak for the project. Unknown users are listed as "unknown".
func (s *Steward) people(ctx context.Context, owner, repo string, sigs []Signal, snap *ghclient.RepoSnapshot) map[string]string {
	out := map[string]string{}
	add := func(login string) {
		if _, done := out[login]; done || login == "" || s.Permission == nil {
			return
		}
		perm, err := s.Permission(ctx, owner, repo, login)
		if err != nil {
			perm = "unknown"
		}
		out[login] = perm
	}
	for _, sig := range sigs {
		if sig.Event != reviewFinished {
			add(sig.Sender)
		}
	}
	for _, p := range snap.OpenPRs {
		add(p.Author)
		for _, c := range p.Comments {
			add(c.Author)
		}
	}
	return out
}

// judge is the hard boundary: the model proposes, only read-only reviews start by themselves,
// and one commit is reviewed once.
func judge(step Step, open, reviews map[int]string) string {
	head, exists := open[step.Number]
	switch {
	case step.Number != 0 && !exists:
		return "rejected: not an open item"
	case step.Action != "review_pr":
		return "proposed"
	case head == "":
		return "rejected: not a pull request"
	case reviews[step.Number] == head:
		return "skipped: this commit was already sent for review"
	default:
		return "started"
	}
}

func checkDelay(minutes int) time.Duration {
	return min(max(time.Duration(minutes)*time.Minute, minCheck), maxCheck)
}

func writeJournal(dir, repo string, turn int, rec DecisionRecord) error {
	dir = filepath.Join(dir, strings.ReplaceAll(repo, "/", "__"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, fmt.Sprintf("%06d.json", turn)), raw, 0o644)
}
