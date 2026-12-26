package restateobj

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	restate "github.com/restatedev/sdk-go"
	"github.com/restatedev/sdk-go/server"

	ghclient "restate-looper/internal/github"
)

// Signal is one thing that happened in a repo, in a form the model can read.
type Signal struct {
	DeliveryID string    `json:"deliveryId"`
	Event      string    `json:"event"`
	Action     string    `json:"action,omitempty"`
	Kind       string    `json:"kind,omitempty"` // CI results: ci_progress, ci_passed or ci_failed
	Number     int       `json:"number,omitempty"`
	HeadSHA    string    `json:"headSha,omitempty"` // review results: the commit the review was asked for
	Sender     string    `json:"sender,omitempty"`
	Text       string    `json:"text,omitempty"`
	At         time.Time `json:"at"`
}

// Step is one action the model chose.
type Step struct {
	Action       string   `json:"action"`
	Number       int      `json:"number,omitempty"` // 0 means the whole repo
	Why          string   `json:"why"`
	Instructions string   `json:"instructions"`
	Labels       []string `json:"labels,omitempty"`  // for label; a leading "-" removes
	Outcome      string   `json:"outcome,omitempty"` // set by code: what became of the step
}

// Report asks the repository for a decision a pull request cannot take alone.
type Report struct {
	DecisionWanted string   `json:"decisionWanted"`
	Facts          string   `json:"facts"`
	Sources        []string `json:"sources"`
}

// Decision is the model's full answer for one wake-up.
type Decision struct {
	Assessment       string   `json:"assessment"`
	Steps            []Step   `json:"steps"`
	WaitingFor       []string `json:"waitingFor"` // CI results worth waking up for; everything else always wakes
	NextCheckMinutes int      `json:"nextCheckMinutes"`
	Memory           string   `json:"memory"`
	Focus            string   `json:"focus,omitempty"`  // repository only: what its pull requests should know
	Report           *Report  `json:"report,omitempty"` // pull request only
}

// DecisionRecord is one journal entry.
type DecisionRecord struct {
	At        time.Time `json:"at"`
	Signals   []Signal  `json:"signals"`
	Decision  Decision  `json:"decision"`
	Tokens    int64     `json:"tokens"`
	BriefTurn int       `json:"briefTurn,omitempty"` // which repository decision the brief came from
}

// Followed is the latest a pull request told its repository. It costs no model call.
type Followed struct {
	Assessment string    `json:"assessment"`
	WaitingFor []string  `json:"waitingFor,omitempty"`
	At         time.Time `json:"at"`
}

// Brief is what a pull request reads about its repository each time it wakes up.
type Brief struct {
	Goals string `json:"goals"`
	Focus string `json:"focus"`
	Turn  int    `json:"turn"`
}

// MatterState is everything Looper itself knows about one matter. GitHub owns the rest.
type MatterState struct {
	Pending    []Signal         `json:"pending"`
	Turn       int              `json:"turn"`   // increments per decision; outdated timers are ignored
	Queued     bool             `json:"queued"` // a decision for the current turn is already scheduled soon
	WaitingFor []string         `json:"waitingFor,omitempty"`
	Memory     string           `json:"memory"`
	Journal    []DecisionRecord `json:"journal"`
	Day        string           `json:"day"`
	Today      int              `json:"today"`

	Focus    string           `json:"focus,omitempty"`    // repository only
	Followed map[int]Followed `json:"followed,omitempty"` // repository only, by pull request

	Ended  bool        `json:"ended,omitempty"`
	Review ReviewState `json:"review,omitzero"`
}

// View is everything the model sees for one decision.
type View struct {
	Repo        string                 `json:"repo"`
	You         string                 `json:"you,omitempty"`     // the account your comments appear under
	Acts        []string               `json:"actionsThatHappen"` // other actions are only recorded
	Signals     []Signal               `json:"newSignals"`
	Repository  *ghclient.RepoSnapshot `json:"repository,omitempty"`
	Followed    map[int]Followed       `json:"followedPullRequests,omitempty"`
	PullRequest *ghclient.PRView       `json:"pullRequest,omitempty"`
	Brief       *Brief                 `json:"repositoryBrief,omitempty"`
	People      map[string]string      `json:"people"` // login -> repo permission (admin, write, read, none)
	Memory      string                 `json:"memory"`
	Recent      []DecisionRecord       `json:"recentDecisions"`
}

// DecideFn asks the model what to do.
type DecideFn func(ctx context.Context, in View) (Decision, int64, error)

const (
	stateKey      = "state"
	defaultBatch  = 20 * time.Second // lets a burst of events become one decision
	maxPending    = 100
	defaultRetry  = 10 * time.Minute
	journalLength = 20
	recentLength  = 5
	dailyCap      = 150
	publicCap     = 30 // comments and label changes per repo and day; stops two bots answering each other forever
	minCheck      = 30 * time.Minute
	maxCheck      = 24 * time.Hour
)

// publicSteps are visible to everyone on GitHub.
var publicSteps = []string{"reply", "ask_human", "label"}

// Matter is something Looper looks after: a repository, which never ends, or one pull
// request in it. Both run the same loop: wake up, look, let the model decide, act, wait.
// They differ in what they see and which steps they may take. This code only batches
// events, limits cost, checks targets, and carries out allowed steps.
//
// A repository is the Virtual Object Steward/owner/repo, a pull request Matter/owner/repo#n.
type Matter struct {
	Repository  func(ctx context.Context, owner, repo string) (*ghclient.RepoSnapshot, error)
	PullRequest func(ctx context.Context, owner, repo string, number int) (*ghclient.PRView, error)
	Permission  func(ctx context.Context, owner, repo, login string) (string, error)
	Decide      DecideFn
	Reviewer    Reviewer
	Login       string // the account Looper posts as
	// Act carries out a public step and says what happened. key identifies the step, so a
	// retry can tell it was already done. CanAct says where that is allowed; nil means nowhere.
	Act         func(ctx context.Context, owner, repo, key string, step Step) (string, error)
	CanAct      func(repo string) bool
	Manages     func(repo string) bool // false stops the timers of a repo no longer configured; nil means all
	Dir         string                 // journal files for humans
	Batch       time.Duration          // how long to gather events before deciding; 0 means 20s
	Retry       time.Duration          // wait after a failure; 0 means 10m
	LimitBucket string
	Limit       *AcquireReq // shared model quota; nil means none

	pull bool // this instance serves pull requests
}

const (
	repoService = "Steward" // kept from before pull requests had their own matter, with its state
	pullService = "Matter"
)

func (m *Matter) ServiceName() string {
	if m.pull {
		return pullService
	}
	return repoService
}

// BindMatters registers the repository and pull request services with their shared limiter.
func BindMatters(srv *server.Restate, m Matter, limiter *RateLimiter) {
	srv.Bind(restate.Reflect(limiter, restate.WithIdempotencyRetention(24*time.Hour)))
	for _, pull := range []bool{false, true} {
		one := m
		one.pull = pull
		srv.Bind(restate.Reflect(&one,
			// Longer than a checkout plus the 15m review limit; otherwise Restate stops a slow
			// review and pays for it again.
			restate.WithInactivityTimeout(30*time.Minute),
			restate.WithAbortTimeout(2*time.Minute),
			restate.WithIdempotencyRetention(96*time.Hour), // longer than GitHub keeps deliveries
		))
	}
}

// PullKey names a pull request's matter.
func PullKey(repo string, number int) string { return fmt.Sprintf("%s#%d", repo, number) }

type wake struct {
	Turn int `json:"turn"`
}

// wakes says whether a signal is worth a decision now. Only CI results can be waited out.
func (st *MatterState) wakes(sig Signal) bool {
	return st.Turn == 0 || !strings.HasPrefix(sig.Kind, "ci_") || slices.Contains(st.WaitingFor, sig.Kind)
}

// soon schedules a decision unless one is already on its way.
func (m *Matter) soon(ctx restate.ObjectContext, st *MatterState, delay time.Duration) {
	if !st.Queued {
		st.Queued = true
		restate.ObjectSend(ctx, m.ServiceName(), restate.Key(ctx), "Think").Send(wake{st.Turn}, restate.WithDelay(delay))
	}
}

func (m *Matter) batch() time.Duration {
	if m.Batch > 0 {
		return m.Batch
	}
	return defaultBatch
}

// appendSignal keeps everything except old CI signals beyond the limit: the snapshot shows
// current check results anyway, while comments and review results exist only as signals.
func appendSignal(pending []Signal, sig Signal) []Signal {
	pending = append(pending, sig)
	for i := 0; len(pending) > maxPending && i < len(pending); {
		if strings.HasPrefix(pending[i].Event, "check_") {
			pending = append(pending[:i], pending[i+1:]...)
		} else {
			i++
		}
	}
	return pending
}

// OnEvent records a signal and makes sure a decision follows if it is worth one.
func (m *Matter) OnEvent(ctx restate.ObjectContext, sig Signal) error {
	st, err := restate.Get[MatterState](ctx, stateKey)
	if err != nil {
		return err
	}
	m.record(ctx, &st, sig)
	restate.Set(ctx, stateKey, st)
	return nil
}

func (m *Matter) record(ctx restate.ObjectContext, st *MatterState, sig Signal) {
	st.Pending = appendSignal(st.Pending, sig)
	if st.wakes(sig) {
		m.soon(ctx, st, m.batch())
	}
}

// PullUpdate is what a pull request tells its repository after each decision.
type PullUpdate struct {
	Number int      `json:"number"`
	Latest Followed `json:"latest"`
	Ended  bool     `json:"ended,omitempty"`
	Signal *Signal  `json:"signal,omitempty"` // only this wakes the repository
}

// OnPullRequest keeps a pull request's latest state where the repository can see it.
func (m *Matter) OnPullRequest(ctx restate.ObjectContext, up PullUpdate) error {
	st, err := restate.Get[MatterState](ctx, stateKey)
	if err != nil {
		return err
	}
	if up.Ended {
		delete(st.Followed, up.Number)
	} else {
		if st.Followed == nil {
			st.Followed = map[int]Followed{}
		}
		st.Followed[up.Number] = up.Latest
	}
	if up.Signal != nil {
		m.record(ctx, &st, *up.Signal)
	}
	restate.Set(ctx, stateKey, st)
	return nil
}

// Think takes one decision. Timers left over from earlier turns do nothing.
func (m *Matter) Think(ctx restate.ObjectContext, w wake) error {
	st, err := restate.Get[MatterState](ctx, stateKey)
	if err != nil {
		return err
	}
	if w.Turn != st.Turn {
		return nil
	}
	key := restate.Key(ctx)
	repoKey, owner, repo, number, err := m.parse(key)
	if err != nil {
		return err
	}
	// rest ends this turn without a timer: the next event starts the matter again.
	rest := func() {
		st.Turn++
		st.Queued = false
		restate.Set(ctx, stateKey, st)
	}
	// next ends this turn. With hold, new events wait for that wake-up instead of causing an earlier one.
	next := func(delay time.Duration, hold bool) {
		st.Turn++
		st.Queued = hold
		restate.ObjectSend(ctx, m.ServiceName(), key, "Think").Send(wake{st.Turn}, restate.WithDelay(delay))
		restate.Set(ctx, stateKey, st)
	}
	if m.Manages != nil {
		managed, err := restate.Run(ctx, func(restate.RunContext) (bool, error) { return m.Manages(repoKey), nil }, restate.WithName("managed"))
		if err != nil {
			return err
		}
		if !managed { // keep the memory for when it is configured again
			rest()
			return nil
		}
	}
	now, err := restate.Run(ctx, func(restate.RunContext) (time.Time, error) { return time.Now().UTC(), nil }, restate.WithName("now"))
	if err != nil {
		return err
	}
	if day := now.Format(time.DateOnly); day != st.Day {
		st.Day, st.Today = day, 0
	}
	if st.Today >= dailyCap {
		next(time.Hour, true)
		return nil
	}
	retry := m.Retry
	if retry <= 0 {
		retry = defaultRetry
	}

	view := View{Repo: repoKey, You: m.Login, Memory: st.Memory, Recent: slices.Clone(st.Journal[max(0, len(st.Journal)-recentLength):])}
	for i := range view.Recent {
		view.Recent[i].Signals = nil // the decision and memory already say what mattered
	}
	view.Signals = st.Pending[:min(len(st.Pending), maxPending)]
	batch := view.Signals
	if m.pull {
		brief, err := restate.Object[Brief](ctx, repoService, repoKey, "Brief").Request(restate.Void{})
		if err != nil {
			return err
		}
		view.Brief = &brief
	} else {
		view.Followed = st.Followed
	}
	view, err = restate.Run(ctx, func(rc restate.RunContext) (View, error) { return m.look(rc, view, owner, repo, number) },
		restate.WithName("look"), restate.WithMaxRetryAttempts(3))
	if err != nil {
		next(retry, true) // the signals stay pending
		return nil
	}
	tellRepo := func(up PullUpdate) {
		up.Number = number
		restate.ObjectSend(ctx, repoService, repoKey, "OnPullRequest").Send(up)
	}
	if m.pull && view.PullRequest.State != "open" {
		// Nothing left to do here. What the ending, or words written after it, mean for other
		// work is the repository's call.
		if !st.Ended {
			st.Ended = true
			tellRepo(PullUpdate{Ended: true, Signal: endSignal(view.PullRequest, &st, now)})
		}
		for _, sig := range st.Pending {
			if sig.spoken() {
				restate.ObjectSend(ctx, repoService, repoKey, "OnEvent").Send(sig)
			}
		}
		st.Pending = nil
		rest()
		return nil
	}
	st.Ended = false

	if m.Limit != nil {
		// The same quota as reviews, so all repos together stay within one budget.
		got, err := restate.Object[AcquireResp](ctx, "RateLimiter", m.LimitBucket, "Acquire").Request(*m.Limit)
		if err != nil {
			return err
		}
		if !got.Allowed {
			next(retry, true)
			return nil
		}
	}
	st.Today++
	rec, err := restate.Run(ctx, func(rc restate.RunContext) (DecisionRecord, error) {
		d, tokens, err := m.Decide(rc, view)
		rec := DecisionRecord{At: now, Signals: batch, Decision: d, Tokens: tokens}
		if view.Brief != nil {
			rec.BriefTurn = view.Brief.Turn
		}
		return rec, err
	}, restate.WithName("decide"), restate.WithMaxRetryAttempts(1)) // one paid call per count
	if err != nil {
		next(retry, true)
		return nil
	}

	for i := range rec.Decision.Steps {
		step := &rec.Decision.Steps[i]
		if m.pull {
			step.Number = number
		}
		if step.Outcome = m.judge(*step, view, st.Review); step.Outcome != "allowed" {
			continue
		}
		switch step.Action {
		case "review":
			head := view.PullRequest.HeadSHA
			st.Review.Asked = m.Reviewer.id(head)
			restate.ObjectSend(ctx, m.ServiceName(), key, "Review").Send(ReviewOrder{HeadSHA: head, Instructions: step.Instructions})
			step.Outcome = "started"
		case "follow":
			restate.ObjectSend(ctx, pullService, PullKey(repoKey, step.Number), "OnEvent").Send(Signal{
				DeliveryID: fmt.Sprintf("follow-%d-%d", st.Turn, i), Event: "repository_note", Number: step.Number, Sender: "looper", Text: step.Instructions, At: now,
			})
			step.Outcome = "started"
		default:
			step.Outcome, err = m.actInPublic(ctx, repoKey, owner, repo, fmt.Sprintf("%d-%d-%s", st.Turn, step.Number, step.Action), *step)
			if err != nil {
				return err
			}
		}
	}
	d := rec.Decision
	st.Memory, st.WaitingFor = d.Memory, d.WaitingFor
	if !m.pull {
		st.Focus = d.Focus
	}
	st.Journal = append(st.Journal, rec)
	st.Journal = st.Journal[max(0, len(st.Journal)-journalLength):]
	st.Pending = st.Pending[len(batch):]
	turn := st.Turn
	if _, err := restate.Run(ctx, func(restate.RunContext) (restate.Void, error) {
		return restate.Void{}, writeJournal(m.Dir, key, turn, rec)
	}, restate.WithName("journal"), restate.WithMaxRetryAttempts(3)); err != nil {
		fmt.Fprintf(os.Stderr, "[matter] journal write failed: %v\n", err)
	}
	if m.pull {
		up := PullUpdate{Latest: Followed{Assessment: d.Assessment, WaitingFor: d.WaitingFor, At: now}}
		if d.Report != nil {
			raw, err := json.Marshal(d.Report)
			if err != nil {
				return err
			}
			up.Signal = &Signal{DeliveryID: fmt.Sprintf("report-%s-%d", key, turn), Event: "pull_request_report", Number: number, Sender: "looper", Text: string(raw), At: now}
		}
		tellRepo(up)
	}
	if len(st.Pending) > 0 {
		next(time.Second, true)
	} else {
		next(checkDelay(d.NextCheckMinutes), false)
	}
	return nil
}

func (m *Matter) parse(key string) (repoKey, owner, repo string, number int, err restate.TerminalError) {
	repoKey, n, isPull := strings.Cut(key, "#")
	owner, repo, ok := strings.Cut(repoKey, "/")
	if isPull {
		var notNumber error
		number, notNumber = strconv.Atoi(n)
		ok = ok && notNumber == nil
	}
	if !ok || isPull != m.pull {
		return "", "", "", 0, restate.TerminalErrorf("bad %s key %q", m.ServiceName(), key)
	}
	return repoKey, owner, repo, number, nil
}

// look gathers the facts for one decision.
func (m *Matter) look(ctx context.Context, v View, owner, repo string, number int) (View, error) {
	var logins []string
	talk := func(cs []ghclient.CommentSummary) {
		for _, c := range cs {
			logins = append(logins, c.Author)
		}
	}
	for _, sig := range v.Signals {
		if sig.Sender != "looper" {
			logins = append(logins, sig.Sender)
		}
	}
	if m.pull {
		pr, err := m.PullRequest(ctx, owner, repo, number)
		if err != nil {
			return v, err
		}
		v.PullRequest, v.Brief.Goals = pr, pr.Goals
		v.Acts = []string{"review"}
		logins = append(logins, pr.Author)
		talk(pr.Comments)
		talk(pr.Conversation)
	} else {
		snap, err := m.Repository(ctx, owner, repo)
		if err != nil {
			return v, err
		}
		v.Repository = snap
		v.Acts = []string{"follow"}
		for i := range snap.OpenPRs {
			p := &snap.OpenPRs[i]
			logins = append(logins, p.Author)
			if _, ok := v.Followed[p.Number]; ok { // its own matter reads the details
				p.Body, p.Comments, p.Conversation = "", nil, nil
			}
			talk(p.Comments)
			talk(p.Conversation)
		}
		for _, i := range snap.OpenIssues {
			talk(i.Recent)
		}
	}
	if m.CanAct != nil && m.CanAct(v.Repo) {
		v.Acts = append(v.Acts, publicSteps...)
	}
	v.People = map[string]string{}
	for _, login := range logins {
		if _, done := v.People[login]; done || login == "" || m.Permission == nil {
			continue
		}
		perm, err := m.Permission(ctx, owner, repo, login)
		if err != nil {
			perm = "unknown"
		}
		v.People[login] = perm
	}
	return v, nil
}

// spoken is true for words a person wrote, as opposed to things that happened.
func (s Signal) spoken() bool {
	return strings.HasSuffix(s.Event, "_comment") || s.Event == "pull_request_review"
}

// endSignal tells the repository that a pull request is over, with what may depend on it.
func endSignal(pr *ghclient.PRView, st *MatterState, now time.Time) *Signal {
	text := fmt.Sprintf("%q into %s is %s.", pr.Title, pr.Base, pr.State)
	for _, n := range pr.Neighbours {
		if n.OnTopOfThis {
			text += fmt.Sprintf(" #%d is built on its branch.", n.Number)
		}
	}
	if len(st.Journal) > 0 {
		text += " Last assessment: " + st.Journal[len(st.Journal)-1].Decision.Assessment
	}
	if r := st.Review.Last; r != nil {
		text += fmt.Sprintf(" Last review, at %s: %s, decider %s.", st.Review.LastSHA, r.Verdict, r.Decider)
	}
	return &Signal{DeliveryID: fmt.Sprintf("end-%d-%d", pr.Number, st.Turn), Event: "pull_request_ended", Action: pr.State, Number: pr.Number, Sender: "looper", Text: text, At: now}
}

// judge is the hard boundary: every open pull request has one owner, its own matter, and
// one commit is reviewed once. "allowed" means the step is carried out.
func (m *Matter) judge(step Step, v View, review ReviewState) string {
	possible := slices.Contains(v.Acts, step.Action)
	if m.pull {
		if step.Action == "review" && review.covers(m.Reviewer.id(v.PullRequest.HeadSHA)) {
			return "skipped: this commit was already sent for review"
		}
	} else {
		pull := slices.ContainsFunc(v.Repository.OpenPRs, func(p ghclient.PRState) bool { return p.Number == step.Number })
		issue := slices.ContainsFunc(v.Repository.OpenIssues, func(i ghclient.IssueSummary) bool { return i.Number == step.Number })
		switch {
		case step.Number != 0 && !pull && !issue:
			return "rejected: not an open item"
		case step.Action == "follow" && !pull:
			return "rejected: not a pull request"
		case step.Action != "follow" && pull:
			return "rejected: pull requests handle their own steps; use follow"
		}
		possible = possible && step.Number != 0
	}
	if !possible {
		return "proposed"
	}
	return "allowed"
}

// actInPublic carries out a step everyone on GitHub can see.
func (m *Matter) actInPublic(ctx restate.ObjectContext, repoKey, owner, repo, key string, step Step) (string, restate.TerminalError) {
	// Asked now, because a decision can start before midnight and act after it.
	day, err := restate.Run(ctx, func(restate.RunContext) (string, error) { return time.Now().UTC().Format(time.DateOnly), nil }, restate.WithName("today"))
	if err != nil {
		return "", err
	}
	// One bucket per repository and day, however many matters there are. It never refills.
	got, err := restate.Object[AcquireResp](ctx, "RateLimiter", "public:"+repoKey+":"+day, "Acquire").Request(AcquireReq{Tokens: 1, Capacity: publicCap})
	if err != nil {
		return "", err
	}
	if !got.Allowed {
		return "not done: daily limit for public actions reached", nil
	}
	outcome, err := restate.Run(ctx, func(rc restate.RunContext) (string, error) {
		if m.CanAct == nil || !m.CanAct(repoKey) { // withdrawn since the decision
			return "not done: public actions were turned off", nil
		}
		return m.Act(rc, owner, repo, key, step)
	}, restate.WithName("act"), restate.WithMaxRetryAttempts(3))
	if err != nil {
		return "failed: " + err.Error(), nil
	}
	return outcome, nil
}

// GetState returns the matter's memory and recent decisions.
func (m *Matter) GetState(ctx restate.ObjectSharedContext) (MatterState, error) {
	return restate.Get[MatterState](ctx, stateKey)
}

// Brief is shared, so a pull request can read it while the repository is thinking.
func (m *Matter) Brief(ctx restate.ObjectSharedContext) (Brief, error) {
	st, err := restate.Get[MatterState](ctx, stateKey)
	return Brief{Focus: st.Focus, Turn: st.Turn}, err
}

func checkDelay(minutes int) time.Duration {
	return min(max(time.Duration(minutes)*time.Minute, minCheck), maxCheck)
}

func writeJournal(dir, key string, turn int, rec DecisionRecord) error {
	dir = filepath.Join(dir, strings.NewReplacer("/", "__", "#", "/pr-").Replace(key))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, fmt.Sprintf("%06d.json", turn)), raw, 0o644)
}
