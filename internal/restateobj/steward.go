package restateobj

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	HeadSHA    string    `json:"headSha,omitempty"` // review results: the commit the review was asked for
	Sender     string    `json:"sender,omitempty"`
	Text       string    `json:"text,omitempty"`
	At         time.Time `json:"at"`
}

// Step is one action the model chose.
type Step struct {
	Action       string   `json:"action"`
	Number       int      `json:"number"` // 0 means the whole repo
	Why          string   `json:"why"`
	Instructions string   `json:"instructions"`
	Labels       []string `json:"labels,omitempty"`  // for label; a leading "-" removes
	Outcome      string   `json:"outcome,omitempty"` // set by code: what became of the step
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
	Posted  int              `json:"posted"` // public comments and label changes today
}

// reviewFinished is the event name for a review result coming back from ItemLedger.
const reviewFinished = "review_finished"

// DecideInput is everything the model sees.
type DecideInput struct {
	Repo     string                 `json:"repo"`
	You      string                 `json:"you,omitempty"`     // the account your comments appear under
	Acts     []string               `json:"actionsThatHappen"` // other actions are only recorded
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
	stewardRetry      = 10 * time.Minute
	stewardJournal    = 20
	stewardRecent     = 5
	stewardDailyCap   = 150
	stewardPostCap    = 30 // stops two bots answering each other forever
	minCheck          = 30 * time.Minute
	maxCheck          = 24 * time.Hour
)

// publicSteps are visible to everyone on GitHub.
var publicSteps = []string{"reply", "ask_human", "label"}

// Steward is a Virtual Object keyed by owner/repo. The model decides what the repo needs;
// this code only batches events, limits cost, checks targets, and starts allowed work.
type Steward struct {
	Snapshot   func(ctx context.Context, owner, repo string) (*ghclient.RepoSnapshot, error)
	Permission func(ctx context.Context, owner, repo, login string) (string, error)
	Decide     DecideFn
	Login      string // the account Looper posts as
	// Act carries out a public step and says what happened. key identifies the step, so a
	// retry can tell it was already done. CanAct says where that is allowed; nil means nowhere.
	Act         func(ctx context.Context, owner, repo, key string, step Step) (string, error)
	CanAct      func(repo string) bool
	Manages     func(repo string) bool // false stops the timers of a repo no longer configured; nil means all
	Dir         string                 // journal files for humans
	Batch       time.Duration          // how long to gather events before deciding; 0 means 20s
	Retry       time.Duration          // wait after a failure; 0 means 10m
	LimitBucket string
	PolicyHash  string      // a new review policy makes old commits reviewable again
	Limit       *AcquireReq // shared model quota; nil means none
}

func (*Steward) ServiceName() string { return "Steward" }

type wake struct {
	Turn int `json:"turn"`
}

func canRetryReview(status string) bool {
	return status == "failed" || status == "rate_limited" || status == "stale"
}

// appendSignal keeps everything except old CI signals beyond the limit: the snapshot shows
// current check results anyway, while comments and review results exist only as signals.
func appendSignal(pending []Signal, sig Signal) []Signal {
	pending = append(pending, sig)
	for i := 0; len(pending) > stewardMaxPending && i < len(pending); {
		if strings.HasPrefix(pending[i].Event, "check_") {
			pending = append(pending[:i], pending[i+1:]...)
		} else {
			i++
		}
	}
	return pending
}

// reviewID names what a review covers: a commit, read under one version of the policy.
func (s *Steward) reviewID(head string) string { return head + "@" + s.PolicyHash }

// OnEvent records a signal and makes sure a decision follows shortly.
func (s *Steward) OnEvent(ctx restate.ObjectContext, sig Signal) error {
	st, err := restate.Get[StewardState](ctx, stewardStateKey)
	if err != nil {
		return err
	}
	// The commit must match: a late result for an old commit says nothing about the new one.
	if sig.Event == reviewFinished && canRetryReview(sig.Action) && st.Reviews[sig.Number] == s.reviewID(sig.HeadSHA) {
		delete(st.Reviews, sig.Number)
	}
	st.Pending = appendSignal(st.Pending, sig)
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
	if s.Manages != nil {
		managed, err := restate.Run(ctx, func(restate.RunContext) (bool, error) { return s.Manages(repoKey), nil }, restate.WithName("managed"))
		if err != nil {
			return err
		}
		if !managed {
			// Keep the memory: once configured again, the next event resumes it.
			st.Turn++
			st.Queued = false
			restate.Set(ctx, stewardStateKey, st)
			return nil
		}
	}
	// next ends this turn. With hold, new events wait for that wake-up instead of causing an earlier one.
	next := func(delay time.Duration, hold bool) {
		st.Turn++
		st.Queued = hold
		restate.ObjectSend(ctx, s.ServiceName(), repoKey, "Think").Send(wake{st.Turn}, restate.WithDelay(delay))
		restate.Set(ctx, stewardStateKey, st)
	}

	now, err := restate.Run(ctx, func(restate.RunContext) (time.Time, error) { return time.Now().UTC(), nil }, restate.WithName("now"))
	if err != nil {
		return err
	}
	if day := now.Format(time.DateOnly); day != st.Day {
		st.Day, st.Today, st.Posted = day, 0, 0
	}
	if st.Today >= stewardDailyCap {
		next(time.Hour, true)
		return nil
	}
	retry := s.Retry
	if retry <= 0 {
		retry = stewardRetry
	}
	if s.Limit != nil {
		// The same quota as reviews, so all repos together stay within one budget.
		got, err := restate.Object[AcquireResp](ctx, "RateLimiter", s.LimitBucket, "Acquire").Request(*s.Limit)
		if err != nil {
			return err
		}
		if !got.Allowed {
			next(retry, true)
			return nil
		}
	}

	recent := slices.Clone(st.Journal)
	if len(recent) > stewardRecent {
		recent = recent[len(recent)-stewardRecent:]
	}
	for i := range recent {
		recent[i].Signals = nil // the decision and memory already say what mattered
	}
	acts := []string{"review_pr"}
	if s.CanAct != nil && s.CanAct(repoKey) {
		acts = append(acts, publicSteps...)
	}
	batch := st.Pending[:min(len(st.Pending), stewardMaxPending)]
	in, err := restate.Run(ctx, func(rc restate.RunContext) (DecideInput, error) {
		snap, err := s.Snapshot(rc, owner, repo)
		if err != nil {
			return DecideInput{}, err
		}
		return DecideInput{Repo: repoKey, You: s.Login, Acts: acts, Signals: batch, Snapshot: snap, People: s.people(rc, owner, repo, batch, snap), Memory: st.Memory, Recent: recent}, nil
	}, restate.WithName("snapshot"), restate.WithMaxRetryAttempts(3))
	if err != nil {
		next(retry, true) // the signals stay pending
		return nil
	}
	st.Today++
	rec, err := restate.Run(ctx, func(rc restate.RunContext) (DecisionRecord, error) {
		d, tokens, err := s.Decide(rc, in)
		return DecisionRecord{At: now, Signals: batch, Decision: d, Tokens: tokens}, err
	}, restate.WithName("decide"), restate.WithMaxRetryAttempts(1)) // one paid call per count
	if err != nil {
		next(retry, true)
		return nil
	}

	open := map[int]string{} // number -> head commit, empty for an issue
	for _, i := range in.Snapshot.OpenIssues {
		open[i.Number] = ""
	}
	for _, p := range in.Snapshot.OpenPRs {
		open[p.Number] = p.HeadSHA
	}
	for i := range rec.Decision.Steps {
		step := &rec.Decision.Steps[i]
		step.Outcome = judge(*step, open, st.Reviews[step.Number] == s.reviewID(open[step.Number]))
		if step.Outcome == "proposed" && step.Number != 0 && slices.Contains(publicSteps, step.Action) && slices.Contains(in.Acts, step.Action) {
			if st.Posted >= stewardPostCap {
				step.Outcome = "not done: daily limit for public actions reached"
				continue
			}
			st.Posted++
			key := fmt.Sprintf("%d-%d-%s", st.Turn, step.Number, step.Action)
			outcome, err := restate.Run(ctx, func(rc restate.RunContext) (string, error) {
				if s.CanAct == nil || !s.CanAct(repoKey) { // withdrawn since the decision
					return "not done: public actions were turned off", nil
				}
				return s.Act(rc, owner, repo, key, *step)
			}, restate.WithName("act"), restate.WithMaxRetryAttempts(3))
			if err != nil {
				outcome = "failed: " + err.Error()
			}
			step.Outcome = outcome
		}
		if step.Outcome != "started" {
			continue
		}
		restate.ObjectSend(ctx, "ItemLedger", BuildEntityKey(owner, repo, step.Number), "Review").Send(GitHubEvent{
			DeliveryID: fmt.Sprintf("steward-%d-%d", st.Turn, i), EventType: "steward", Action: "review",
			Owner: owner, Repo: repo, PRNumber: step.Number, HeadSHA: open[step.Number], Instructions: step.Instructions,
		})
		if st.Reviews == nil {
			st.Reviews = map[int]string{}
		}
		st.Reviews[step.Number] = s.reviewID(open[step.Number])
	}
	st.Memory = rec.Decision.Memory
	st.Journal = append(st.Journal, rec)
	if n := len(st.Journal); n > stewardJournal {
		st.Journal = st.Journal[n-stewardJournal:]
	}
	st.Pending = st.Pending[len(batch):]
	turn := st.Turn
	if _, err := restate.Run(ctx, func(restate.RunContext) (restate.Void, error) {
		return restate.Void{}, writeJournal(s.Dir, repoKey, turn, rec)
	}, restate.WithName("journal"), restate.WithMaxRetryAttempts(3)); err != nil {
		fmt.Fprintf(os.Stderr, "[steward] journal write failed: %v\n", err)
	}
	if len(st.Pending) > 0 {
		next(time.Second, true)
	} else {
		next(checkDelay(rec.Decision.NextCheckMinutes), false)
	}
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
		for _, c := range append(slices.Clone(p.Comments), p.Conversation...) {
			add(c.Author)
		}
	}
	for _, i := range snap.OpenIssues {
		for _, c := range i.Recent {
			add(c.Author)
		}
	}
	return out
}

// judge is the hard boundary: steps need an open target, and one commit is reviewed once.
func judge(step Step, open map[int]string, reviewed bool) string {
	head, exists := open[step.Number]
	switch {
	case step.Number != 0 && !exists:
		return "rejected: not an open item"
	case step.Action != "review_pr":
		return "proposed"
	case head == "":
		return "rejected: not a pull request"
	case reviewed:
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
