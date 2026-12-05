package webhookforward

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexu-io/looper/internal/bootstrap"
	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/fixer"
	"github.com/nexu-io/looper/internal/reviewer"
	"github.com/nexu-io/looper/internal/storage"
)

const (
	defaultQueueCapacity     = 128
	defaultMaxConcurrent     = 4
	defaultDeliveryTTL       = time.Hour
	defaultRetryDelay        = 2 * time.Second
	defaultRecentOutcomeSize = 64

	// Use at most four retries. The default delays are 2, 4, 8 and 16 seconds.
	maxDiscoveryAttempts = 5
)

// ErrQueueFull means the sender can retry once pending discovery drains.
var ErrQueueFull = errors.New("webhook forward queue is full")

type Lane string

const (
	LanePlanner  Lane = "planner"
	LaneWorker   Lane = "worker"
	LaneReviewer Lane = "reviewer"
	LaneFixer    Lane = "fixer"
	// LaneShepherd wakes a worker loop that is shepherding its own impl PR to
	// merge (looper:auto) so a re-review / failing CI / conflict / merge is
	// picked up event-driven rather than on the 60s poll. Multiple events for the
	// same PR coalesce into one work item (CI check bursts fold to one wake).
	LaneShepherd Lane = "shepherd"
)

type DeliveryRequest struct {
	DeliveryID string
	EventType  string
	Payload    []byte
	// Repository is supplied by authenticated tunnel ingress, never by a
	// delivery's JSON. Nil retains the legacy GitHub forwarding boundary.
	Repository *config.RepositoryIdentity
}

// ProjectDiscovery carries one coalesced native delivery into the scheduler's
// captured configuration, so a queued event cannot switch hosting instances.
type ProjectDiscovery struct {
	ProjectID     string
	Repo          string
	RepositoryKey string
	ObjectType    string
	Number        int64
	Branch        string
	Lanes         []Lane
}

type ForwardResult struct {
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	WorkItems int    `json:"workItems"`
}

// ErrAdmissionRefused is returned when AllowExecute refuses at Forward accept
// time. HTTP and tunnel callers must map this to 503 SERVICE_UNAVAILABLE, not
// 400 validation failure — temporary admission closed is not an invalid delivery.
var ErrAdmissionRefused = errors.New("webhook forward admission refused")

type Outcome struct {
	At         string   `json:"at"`
	ProjectID  string   `json:"projectId"`
	Repo       string   `json:"repo"`
	ObjectType string   `json:"objectType"`
	Number     int64    `json:"number"`
	Lanes      []string `json:"lanes"`
	Status     string   `json:"status"`
	Attempts   int      `json:"attempts"`
	Error      string   `json:"error,omitempty"`
	EventType  string   `json:"eventType,omitempty"`
	Action     string   `json:"action,omitempty"`
	DeliveryID string   `json:"deliveryId,omitempty"`
}

type Stats struct {
	DeliveriesReceived  int64     `json:"deliveriesReceived"`
	DeliveriesDeduped   int64     `json:"deliveriesDeduped"`
	DeliveriesIgnored   int64     `json:"deliveriesIgnored"`
	DeliveriesAccepted  int64     `json:"deliveriesAccepted"`
	QueueCapacity       int       `json:"queueCapacity"`
	QueueEnqueued       int64     `json:"queueEnqueued"`
	QueueCoalesced      int64     `json:"queueCoalesced"`
	QueueRejected       int64     `json:"queueRejected"`
	ExecutionsStarted   int64     `json:"executionsStarted"`
	ExecutionsRetried   int64     `json:"executionsRetried"`
	ExecutionsSucceeded int64     `json:"executionsSucceeded"`
	ExecutionsFailed    int64     `json:"executionsFailed"`
	InFlight            int       `json:"inFlight"`
	Queued              int       `json:"queued"`
	KnownCoalescedKeys  int       `json:"knownCoalescedKeys"`
	RecentOutcomes      []Outcome `json:"recentOutcomes"`
}

type Forwarder interface {
	Forward(context.Context, DeliveryRequest) (ForwardResult, error)
	Stats() Stats
	// CancelExecute aborts in-flight discovery without waiting for workers to
	// exit. BeginShutdown / Runtime.Stop should call this so process exit can
	// abort discovery promptly. MarkDegraded must NOT call this: Forward may
	// already have returned accepted/202 for in-memory queue entries, and
	// sticky degrade leaves the daemon up with no GitHub retry for that
	// delivery.
	CancelExecute()
	Close()
}

type TargetedReviewer interface {
	DiscoverPullRequest(context.Context, reviewer.TargetedDiscoveryInput) (reviewer.DiscoveryResult, error)
}

type TargetedFixer interface {
	DiscoverPullRequest(context.Context, fixer.TargetedDiscoveryInput) (fixer.DiscoveryResult, error)
	DiscoverPullRequestsForBaseBranchUpdate(context.Context, fixer.BaseBranchDiscoveryInput) (fixer.DiscoveryResult, error)
}

// TargetedShepherd reconciles the worker loop shepherding a specific PR promptly
// on a webhook event. A no-op when no loop is shepherding that PR.
type TargetedShepherd interface {
	ReconcilePullRequest(ctx context.Context, projectID, repo string, prNumber int64) error
}

type ConfigSource interface {
	Snapshot() config.Config
}

type Options struct {
	Repos              *storage.Repositories
	Config             config.Config
	ConfigSource       ConfigSource
	Reviewer           TargetedReviewer
	Fixer              TargetedFixer
	Shepherd           TargetedShepherd
	DiscoverProject    func(context.Context, ProjectDiscovery) error
	Logger             bootstrap.Logger
	Now                func() time.Time
	QueueCapacity      int
	MaxConcurrent      int
	DeliveryTTL        time.Duration
	RetryDelay         time.Duration
	RecentOutcomeLimit int
	// AllowExecute, when set, is checked at Forward accept time only (#580).
	// Accept-time refuse prevents in-memory discovery enqueue while admission is
	// closed (HTTP/tunnel map ErrAdmissionRefused to 503 so GitHub can retry).
	// Worker discovery does not recheck AllowExecute: once Forward returns
	// accepted/202 the delivery is committed and must reach CreateOrGetActiveByDedupe
	// even if admission later degrades. BeginShutdown aborts via CancelExecute
	// (execCtx). Nil means ungated (tests).
	AllowExecute func() error
	// AllowExecuteWhile, when set, runs the accept-time enqueue + delivery
	// bookkeeping critical section only while admission remains held (wire to
	// Admission.WithAllowWork). Holding the same mutex as MarkDegraded/
	// BeginShutdown makes check+enqueue+record atomic so Forward cannot return
	// 202 while admission is already closed. When nil, Accept falls back to a
	// point-in-time AllowExecute recheck then enqueue (tests).
	AllowExecuteWhile func(fn func()) error
}

type deliveryRecord struct {
	expiresAt time.Time
}

type workKey struct {
	ProjectID     string
	Repo          string
	ObjectType    string
	Number        int64
	Branch        string
	RepositoryKey string
}

type workMetadata struct {
	EventType  string
	Action     string
	DeliveryID string
}

type workItem struct {
	key      workKey
	lanes    map[Lane]struct{}
	metadata workMetadata
	running  bool
	enqueued bool
}

type routedDelivery struct {
	repository *config.RepositoryIdentity
	repo       string
	objectType string
	branch     string
	numbers    []int64
	action     string
	lanes      map[Lane]struct{}
}

type pushEnvelope struct {
	Ref        string `json:"ref"`
	Deleted    bool   `json:"deleted"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

type pullRequestEnvelope struct {
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	PullRequest struct {
		Number int64 `json:"number"`
	} `json:"pull_request"`
}

type issueCommentEnvelope struct {
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Issue struct {
		Number      int64 `json:"number"`
		PullRequest *struct {
			URL string `json:"url"`
		} `json:"pull_request"`
	} `json:"issue"`
}

type pullRequestRef struct {
	Number int64 `json:"number"`
}

type checkRunEnvelope struct {
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	CheckRun struct {
		Conclusion   string           `json:"conclusion"`
		PullRequests []pullRequestRef `json:"pull_requests"`
		CheckSuite   struct {
			PullRequests []pullRequestRef `json:"pull_requests"`
		} `json:"check_suite"`
	} `json:"check_run"`
}

type forwarder struct {
	repos              *storage.Repositories
	cfg                config.Config
	configSource       ConfigSource
	reviewer           TargetedReviewer
	fixer              TargetedFixer
	shepherd           TargetedShepherd
	discoverProject    func(context.Context, ProjectDiscovery) error
	logger             bootstrap.Logger
	now                func() time.Time
	queueCapacity      int
	maxConcurrent      int
	deliveryTTL        time.Duration
	retryDelay         time.Duration
	recentOutcomeLimit int
	allowExecute       func() error
	allowExecuteWhile  func(fn func()) error
	// execCtx is canceled by CancelExecute / Close so process-exit shutdown can
	// abort in-flight discovery. Sticky MarkDegraded must not cancel this —
	// accepted deliveries still need to complete under a live daemon.
	execCtx    context.Context
	execCancel context.CancelFunc

	mu              sync.Mutex
	cond            *sync.Cond
	closed          bool
	workersDone     sync.WaitGroup
	queue           []workKey
	works           map[string]*workItem
	deliveries      map[string]deliveryRecord
	stats           Stats
	recentOutcomes  []Outcome
	currentInFlight int
}

func New(options Options) Forwarder {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	queueCapacity := options.QueueCapacity
	if queueCapacity <= 0 {
		queueCapacity = defaultQueueCapacity
	}
	maxConcurrent := options.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMaxConcurrent
	}
	deliveryTTL := options.DeliveryTTL
	if deliveryTTL <= 0 {
		deliveryTTL = defaultDeliveryTTL
	}
	retryDelay := options.RetryDelay
	if retryDelay <= 0 {
		retryDelay = defaultRetryDelay
	}
	recentOutcomeLimit := options.RecentOutcomeLimit
	if recentOutcomeLimit <= 0 {
		recentOutcomeLimit = defaultRecentOutcomeSize
	}
	execCtx, execCancel := context.WithCancel(context.Background())
	f := &forwarder{
		repos:              options.Repos,
		cfg:                options.Config,
		configSource:       options.ConfigSource,
		reviewer:           options.Reviewer,
		fixer:              options.Fixer,
		shepherd:           options.Shepherd,
		discoverProject:    options.DiscoverProject,
		logger:             options.Logger,
		now:                now,
		queueCapacity:      queueCapacity,
		maxConcurrent:      maxConcurrent,
		deliveryTTL:        deliveryTTL,
		retryDelay:         retryDelay,
		recentOutcomeLimit: recentOutcomeLimit,
		allowExecute:       options.AllowExecute,
		allowExecuteWhile:  options.AllowExecuteWhile,
		execCtx:            execCtx,
		execCancel:         execCancel,
		works:              map[string]*workItem{},
		deliveries:         map[string]deliveryRecord{},
	}
	f.cond = sync.NewCond(&f.mu)
	for i := 0; i < f.maxConcurrent; i++ {
		f.workersDone.Add(1)
		go f.worker()
	}
	return f
}

func (f *forwarder) Forward(ctx context.Context, request DeliveryRequest) (ForwardResult, error) {
	if f.repos == nil || f.repos.Projects == nil {
		return ForwardResult{}, fmt.Errorf("webhook forwarder repositories are not configured")
	}
	// Refuse new discovery enqueue while admission is closed. HTTP and tunnel
	// listeners also project AllowMutations, but Forward is the shared enqueue
	// boundary for both paths (#580). Wrap as ErrAdmissionRefused so post-gate
	// callers map temporary refusal to 503 rather than 400 validation.
	if f.allowExecute != nil {
		if err := f.allowExecute(); err != nil {
			return ForwardResult{}, fmt.Errorf("%w: %w", ErrAdmissionRefused, err)
		}
	}
	now := f.now().UTC()
	deliveryID := strings.TrimSpace(request.DeliveryID)
	eventType := strings.TrimSpace(request.EventType)
	if deliveryID == "" {
		return ForwardResult{}, fmt.Errorf("webhook delivery header is required")
	}
	if eventType == "" {
		return ForwardResult{}, fmt.Errorf("webhook event header is required")
	}
	route := routeDelivery
	if request.Repository != nil && request.Repository.Kind == config.ProviderKindForgejo {
		route = routeForgejoDelivery
	}
	routed, ok, err := route(eventType, request.Payload)
	if err != nil {
		return ForwardResult{}, err
	}
	if request.Repository != nil {
		identity := *request.Repository
		if ok && !strings.EqualFold(identity.Repo, routed.repo) {
			return ForwardResult{}, errors.New("webhook repository mismatch")
		}
		routed.repository = &identity
	}
	deliveryKey := deliveryID
	if routed.repository != nil {
		deliveryKey = routed.repository.Key() + "\x00" + deliveryID
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return ForwardResult{}, fmt.Errorf("webhook forwarder is closed")
	}
	f.stats.DeliveriesReceived++
	f.pruneExpiredDeliveriesLocked(now)
	if _, exists := f.deliveries[deliveryKey]; exists {
		f.stats.DeliveriesDeduped++
		return ForwardResult{Status: "duplicate", Reason: "delivery_deduped", WorkItems: 0}, nil
	}
	if !ok {
		f.deliveries[deliveryKey] = deliveryRecord{expiresAt: now.Add(f.deliveryTTL)}
		f.stats.DeliveriesIgnored++
		return ForwardResult{Status: "ignored", Reason: "unsupported_event", WorkItems: 0}, nil
	}
	projects, projectErr := f.repos.Projects.List(ctx)
	if projectErr != nil {
		return ForwardResult{}, projectErr
	}
	// Accept-time enqueue + delivery bookkeeping must be atomic with admission.
	// allowExecute only holds the Admission mutex while reading state, and
	// MarkDegraded does not take f.mu — so a point-in-time recheck under f.mu
	// still races before the delivery is recorded. Prefer AllowExecuteWhile
	// (Admission.WithAllowWork) so check+enqueue+record share the admission
	// mutex; MarkDegraded blocks until the accepted-delivery outcome is written.
	// After this section returns accepted/202, worker discovery must still run
	// even if admission later degrades (no GitHub retry for 202). Fall back to
	// point-in-time AllowExecute for ungated tests.
	meta := workMetadata{EventType: eventType, Action: routed.action, DeliveryID: deliveryID}
	var result ForwardResult
	var enqueueErr error
	recordAcceptedLocked := func(workItems int) {
		f.deliveries[deliveryKey] = deliveryRecord{expiresAt: now.Add(f.deliveryTTL)}
		if workItems == 0 {
			f.stats.DeliveriesIgnored++
			result = ForwardResult{Status: "ignored", Reason: "no_matching_projects", WorkItems: 0}
			return
		}
		f.stats.DeliveriesAccepted++
		result = ForwardResult{Status: "accepted", WorkItems: workItems}
	}
	if f.allowExecuteWhile != nil {
		if err := f.allowExecuteWhile(func() {
			workItems, err := f.enqueueLocked(projects, routed, meta)
			enqueueErr = err
			if enqueueErr != nil {
				return
			}
			recordAcceptedLocked(workItems)
		}); err != nil {
			return ForwardResult{}, fmt.Errorf("%w: %w", ErrAdmissionRefused, err)
		}
	} else {
		if f.allowExecute != nil {
			if err := f.allowExecute(); err != nil {
				return ForwardResult{}, fmt.Errorf("%w: %w", ErrAdmissionRefused, err)
			}
		}
		workItems, err := f.enqueueLocked(projects, routed, meta)
		enqueueErr = err
		if enqueueErr == nil {
			recordAcceptedLocked(workItems)
		}
	}
	if enqueueErr != nil {
		return ForwardResult{}, enqueueErr
	}
	return result, nil
}

func (f *forwarder) Stats() Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	stats := f.stats
	stats.QueueCapacity = f.queueCapacity
	stats.InFlight = f.currentInFlight
	stats.Queued = len(f.queue)
	stats.KnownCoalescedKeys = len(f.works)
	stats.RecentOutcomes = append([]Outcome(nil), f.recentOutcomes...)
	return stats
}

// CancelExecute aborts in-flight worker discovery without waiting for drain.
// Runtime.BeginShutdown / Runtime.Stop call this for process-exit promptness.
// Runtime.MarkDegraded must not call this: accepted/202 deliveries still need
// discovery under a live daemon (GitHub will not retry). Safe to call multiple
// times; Close also cancels.
func (f *forwarder) CancelExecute() {
	if f == nil || f.execCancel == nil {
		return
	}
	f.execCancel()
}

func (f *forwarder) Close() {
	f.CancelExecute()
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	f.cond.Broadcast()
	f.mu.Unlock()
	f.workersDone.Wait()
}

func (f *forwarder) enqueueLocked(projects []storage.ProjectRecord, routed routedDelivery, metadata workMetadata) (int, error) {
	type candidate struct {
		key   workKey
		lanes map[Lane]struct{}
	}
	candidates := make([]candidate, 0, len(projects))
	newQueueEntries := 0
	matched := 0
	cfg := f.cfg
	if f.configSource != nil {
		cfg = f.configSource.Snapshot()
	}
	for _, project := range projects {
		if project.Archived {
			continue
		}
		repo := repoFromProjectMetadata(project.MetadataJSON)
		configured, configuredOK := configuredProjectByID(cfg, project.ID)
		repositoryKey := ""
		if routed.repository != nil {
			if !configuredOK {
				continue
			}
			identity, resolved := config.ProjectRepositoryIdentity(cfg, configured)
			if !resolved || identity.Key() != routed.repository.Key() || config.ProjectWebhookMode(cfg, configured) != config.WebhookModeTunnel {
				continue
			}
			repo = identity.Repo
			repositoryKey = identity.Key()
		} else if configuredOK && config.ResolvedProjectProviderKind(cfg, configured) == config.ProviderKindForgejo {
			continue
		}
		if !strings.EqualFold(repo, routed.repo) {
			continue
		}
		lanes := enabledLanesForProject(cfg, project.ID, routed.lanes)
		if len(lanes) == 0 {
			continue
		}
		if routed.objectType == "base_branch" || routed.objectType == "repository" {
			matched++
			key := workKey{ProjectID: project.ID, Repo: repo, ObjectType: routed.objectType, Branch: routed.branch, RepositoryKey: repositoryKey}
			candidates = append(candidates, candidate{key: key, lanes: lanes})
			itemKey := workKeyString(key)
			item, exists := f.works[itemKey]
			if exists && (item.running || item.enqueued) {
				continue
			}
			newQueueEntries++
			continue
		}
		for _, number := range routed.numbers {
			if number <= 0 {
				continue
			}
			matched++
			key := workKey{ProjectID: project.ID, Repo: repo, ObjectType: routed.objectType, Number: number, RepositoryKey: repositoryKey}
			candidates = append(candidates, candidate{key: key, lanes: lanes})
			itemKey := workKeyString(key)
			item, exists := f.works[itemKey]
			if exists && (item.running || item.enqueued) {
				continue
			}
			newQueueEntries++
		}
	}
	if newQueueEntries > f.queueCapacity-len(f.queue) {
		f.stats.QueueRejected++
		return 0, ErrQueueFull
	}
	for _, candidate := range candidates {
		itemKey := workKeyString(candidate.key)
		item, exists := f.works[itemKey]
		if !exists {
			item = &workItem{key: candidate.key, lanes: map[Lane]struct{}{}, metadata: metadata}
			f.works[itemKey] = item
		}
		for lane := range candidate.lanes {
			item.lanes[lane] = struct{}{}
		}
		item.metadata = metadata
		if item.running || item.enqueued {
			f.stats.QueueCoalesced++
			continue
		}
		item.enqueued = true
		f.queue = append(f.queue, candidate.key)
		f.stats.QueueEnqueued++
		f.cond.Signal()
	}
	return matched, nil
}

func configuredProjectByID(cfg config.Config, projectID string) (config.ProjectRefConfig, bool) {
	for _, project := range cfg.Projects {
		if project.ID == projectID {
			return project, true
		}
	}
	return config.ProjectRefConfig{}, false
}

func (f *forwarder) worker() {
	defer f.workersDone.Done()
	for {
		key, item, ok := f.nextWork()
		if !ok {
			return
		}
		// Use the cancelable exec context so BeginShutdown/Stop can abort
		// discovery on process exit. MarkDegraded must not cancel execCtx.
		outcome := f.executeWithRetry(f.execCtx, key, item)
		f.finishWork(key, outcome)
	}
}

func (f *forwarder) nextWork() (workKey, workItem, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enqueuePendingLocked()
	for len(f.queue) == 0 && !f.closed {
		f.cond.Wait()
		f.enqueuePendingLocked()
	}
	if f.closed && len(f.queue) == 0 {
		return workKey{}, workItem{}, false
	}
	key := f.queue[0]
	f.queue = f.queue[1:]
	f.enqueuePendingLocked()
	itemKey := workKeyString(key)
	item := f.works[itemKey]
	if item == nil {
		return workKey{}, workItem{}, true
	}
	lanes := copyLanes(item.lanes)
	metadata := item.metadata
	item.lanes = map[Lane]struct{}{}
	item.running = true
	item.enqueued = false
	f.currentInFlight++
	f.stats.ExecutionsStarted++
	return key, workItem{key: key, lanes: lanes, metadata: metadata}, true
}

func (f *forwarder) finishWork(key workKey, outcome Outcome) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.currentInFlight > 0 {
		f.currentInFlight--
	}
	itemKey := workKeyString(key)
	item := f.works[itemKey]
	if item != nil {
		item.running = false
		if len(item.lanes) == 0 {
			delete(f.works, itemKey)
		} else if !item.enqueued {
			if len(f.queue) < f.queueCapacity {
				item.enqueued = true
				f.queue = append(f.queue, key)
				f.stats.QueueEnqueued++
				f.cond.Signal()
			}
		}
	}
	switch outcome.Status {
	case "succeeded":
		f.stats.ExecutionsSucceeded++
	case "failed":
		f.stats.ExecutionsFailed++
	}
	f.appendOutcomeLocked(outcome)
	if f.logger != nil {
		fields := map[string]any{"projectId": outcome.ProjectID, "repo": outcome.Repo, "objectType": outcome.ObjectType, "number": outcome.Number, "lanes": outcome.Lanes, "status": outcome.Status, "attempts": outcome.Attempts}
		if outcome.Error != "" {
			fields["error"] = outcome.Error
		}
		f.logger.Info("webhook targeted discovery completed", fields)
	}
}

func (f *forwarder) executeWithRetry(ctx context.Context, key workKey, item workItem) Outcome {
	lanes := sortedLaneStrings(item.lanes)
	outcome := Outcome{At: f.now().UTC().Format(time.RFC3339Nano), ProjectID: key.ProjectID, Repo: key.Repo, ObjectType: key.ObjectType, Number: key.Number, Lanes: lanes, EventType: item.metadata.EventType, Action: item.metadata.Action, DeliveryID: item.metadata.DeliveryID}
	delay := f.retryDelay
	for attempt := 1; ; attempt++ {
		outcome.Attempts = attempt
		err := f.executeOnce(ctx, key, item)
		if err == nil {
			outcome.Status = "succeeded"
			return outcome
		}
		if attempt < maxDiscoveryAttempts && isTransient(err) {
			f.mu.Lock()
			f.stats.ExecutionsRetried++
			f.mu.Unlock()
			select {
			case <-ctx.Done():
				outcome.Status = "failed"
				outcome.Error = ctx.Err().Error()
				return outcome
			case <-time.After(delay):
			}
			delay *= 2
			continue
		}
		outcome.Status = "failed"
		outcome.Error = err.Error()
		return outcome
	}
}

func (f *forwarder) executeOnce(ctx context.Context, key workKey, item workItem) error {
	// Admission was already checked at Forward accept time. Do not recheck
	// AllowExecute here: dropping queued work after accepted/202 loses the
	// delivery (in-memory dedupe only; GitHub will not retry). Process-exit
	// shutdown aborts via canceled execCtx from CancelExecute.
	if err := ctx.Err(); err != nil {
		return err
	}
	if key.RepositoryKey != "" {
		stored, err := f.repos.Projects.GetByID(ctx, key.ProjectID)
		if err != nil {
			return err
		}
		if stored == nil || stored.Archived {
			return nil
		}
		if len(item.lanes) == 0 {
			return nil
		}
		if f.discoverProject == nil {
			return errors.New("project webhook discovery is not configured")
		}
		lanes := make([]Lane, 0, len(item.lanes))
		for _, lane := range sortedLaneStrings(item.lanes) {
			lanes = append(lanes, Lane(lane))
		}
		return f.discoverProject(ctx, ProjectDiscovery{ProjectID: key.ProjectID, Repo: key.Repo, RepositoryKey: key.RepositoryKey, ObjectType: key.ObjectType, Number: key.Number, Branch: key.Branch, Lanes: lanes})
	}
	if _, ok := item.lanes[LaneReviewer]; ok {
		if f.reviewer == nil {
			return fmt.Errorf("reviewer targeted discovery is not configured")
		}
		if _, err := f.reviewer.DiscoverPullRequest(ctx, reviewer.TargetedDiscoveryInput{ProjectID: key.ProjectID, Repo: key.Repo, PRNumber: key.Number}); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := item.lanes[LaneFixer]; ok {
		if f.fixer == nil {
			return fmt.Errorf("fixer targeted discovery is not configured")
		}
		if key.ObjectType == "base_branch" {
			_, err := f.fixer.DiscoverPullRequestsForBaseBranchUpdate(ctx, fixer.BaseBranchDiscoveryInput{ProjectID: key.ProjectID, Repo: key.Repo, BaseRefName: key.Branch})
			return err
		}
		if _, err := f.fixer.DiscoverPullRequest(ctx, fixer.TargetedDiscoveryInput{ProjectID: key.ProjectID, Repo: key.Repo, PRNumber: key.Number}); err != nil {
			return err
		}
	}
	if _, ok := item.lanes[LaneShepherd]; ok && f.shepherd != nil && key.Number > 0 {
		if err := f.shepherd.ReconcilePullRequest(ctx, key.ProjectID, key.Repo, key.Number); err != nil {
			return err
		}
	}
	return nil
}

func (f *forwarder) pruneExpiredDeliveriesLocked(now time.Time) {
	for key, record := range f.deliveries {
		if !record.expiresAt.After(now) {
			delete(f.deliveries, key)
		}
	}
}

func (f *forwarder) appendOutcomeLocked(outcome Outcome) {
	f.recentOutcomes = append(f.recentOutcomes, outcome)
	if len(f.recentOutcomes) > f.recentOutcomeLimit {
		f.recentOutcomes = append([]Outcome(nil), f.recentOutcomes[len(f.recentOutcomes)-f.recentOutcomeLimit:]...)
	}
}

func (f *forwarder) enqueuePendingLocked() {
	if len(f.queue) >= f.queueCapacity {
		return
	}
	added := 0
	for _, item := range f.works {
		if item == nil || item.running || item.enqueued || len(item.lanes) == 0 {
			continue
		}
		item.enqueued = true
		f.queue = append(f.queue, item.key)
		f.stats.QueueEnqueued++
		added++
		if len(f.queue) >= f.queueCapacity {
			break
		}
	}
	if added > 0 {
		f.cond.Signal()
	}
}

func routeDelivery(eventType string, payload []byte) (routedDelivery, bool, error) {
	switch strings.TrimSpace(eventType) {
	case "pull_request":
		var envelope pullRequestEnvelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return routedDelivery{}, false, fmt.Errorf("decode pull_request webhook: %w", err)
		}
		lanes := map[Lane]struct{}{}
		switch strings.TrimSpace(envelope.Action) {
		case "review_requested":
			lanes[LaneReviewer] = struct{}{}
		case "labeled", "unlabeled":
			lanes[LaneFixer] = struct{}{}
		case "opened", "reopened", "ready_for_review", "synchronize":
			lanes[LaneReviewer] = struct{}{}
			lanes[LaneFixer] = struct{}{}
			lanes[LaneShepherd] = struct{}{}
		case "closed":
			// a merge/close terminates a shepherding loop
			lanes[LaneShepherd] = struct{}{}
		default:
			return routedDelivery{}, false, nil
		}
		if strings.TrimSpace(envelope.Repository.FullName) == "" || envelope.PullRequest.Number <= 0 {
			return routedDelivery{}, false, errors.New("pull_request webhook missing repository or number")
		}
		return routedDelivery{repo: strings.TrimSpace(envelope.Repository.FullName), objectType: "pull_request", numbers: []int64{envelope.PullRequest.Number}, action: strings.TrimSpace(envelope.Action), lanes: lanes}, true, nil
	case "issue_comment":
		var envelope issueCommentEnvelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return routedDelivery{}, false, fmt.Errorf("decode issue_comment webhook: %w", err)
		}
		if strings.TrimSpace(envelope.Repository.FullName) == "" || envelope.Issue.Number <= 0 {
			return routedDelivery{}, false, errors.New("issue_comment webhook missing repository or number")
		}
		return routedDelivery{}, false, nil
	case "pull_request_review":
		var envelope pullRequestEnvelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return routedDelivery{}, false, fmt.Errorf("decode %s webhook: %w", eventType, err)
		}
		if strings.TrimSpace(envelope.Repository.FullName) == "" || envelope.PullRequest.Number <= 0 {
			return routedDelivery{}, false, fmt.Errorf("%s webhook missing repository or number", eventType)
		}
		return routedDelivery{repo: strings.TrimSpace(envelope.Repository.FullName), objectType: "pull_request", numbers: []int64{envelope.PullRequest.Number}, action: strings.TrimSpace(envelope.Action), lanes: map[Lane]struct{}{LaneFixer: {}, LaneShepherd: {}}}, true, nil
	case "pull_request_review_comment":
		var envelope pullRequestEnvelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return routedDelivery{}, false, fmt.Errorf("decode %s webhook: %w", eventType, err)
		}
		if strings.TrimSpace(envelope.Repository.FullName) == "" || envelope.PullRequest.Number <= 0 {
			return routedDelivery{}, false, fmt.Errorf("%s webhook missing repository or number", eventType)
		}
		return routedDelivery{repo: strings.TrimSpace(envelope.Repository.FullName), objectType: "pull_request", numbers: []int64{envelope.PullRequest.Number}, action: strings.TrimSpace(envelope.Action), lanes: map[Lane]struct{}{LaneReviewer: {}, LaneFixer: {}}}, true, nil
	case "pull_request_review_thread":
		var envelope pullRequestEnvelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return routedDelivery{}, false, fmt.Errorf("decode %s webhook: %w", eventType, err)
		}
		if strings.TrimSpace(envelope.Action) != "resolved" {
			return routedDelivery{}, false, nil
		}
		if strings.TrimSpace(envelope.Repository.FullName) == "" || envelope.PullRequest.Number <= 0 {
			return routedDelivery{}, false, fmt.Errorf("%s webhook missing repository or number", eventType)
		}
		return routedDelivery{repo: strings.TrimSpace(envelope.Repository.FullName), objectType: "pull_request", numbers: []int64{envelope.PullRequest.Number}, action: strings.TrimSpace(envelope.Action), lanes: map[Lane]struct{}{LaneReviewer: {}, LaneFixer: {}}}, true, nil
	case "push":
		var envelope pushEnvelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return routedDelivery{}, false, fmt.Errorf("decode push webhook: %w", err)
		}
		if envelope.Deleted {
			return routedDelivery{}, false, nil
		}
		if strings.TrimSpace(envelope.Repository.FullName) == "" {
			return routedDelivery{}, false, errors.New("push webhook missing repository")
		}
		branch := strings.TrimPrefix(strings.TrimSpace(envelope.Ref), "refs/heads/")
		if branch == "" || branch == strings.TrimSpace(envelope.Ref) {
			return routedDelivery{}, false, nil
		}
		return routedDelivery{repo: strings.TrimSpace(envelope.Repository.FullName), objectType: "base_branch", branch: branch, action: "push", lanes: map[Lane]struct{}{LaneFixer: {}}}, true, nil
	case "check_run":
		var envelope checkRunEnvelope
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return routedDelivery{}, false, fmt.Errorf("decode check_run webhook: %w", err)
		}
		if strings.TrimSpace(envelope.Action) != "completed" || !isFailingCheckConclusion(envelope.CheckRun.Conclusion) {
			return routedDelivery{}, false, nil
		}
		numbers := pullRequestNumbers(envelope.CheckRun.PullRequests)
		if len(numbers) == 0 {
			numbers = pullRequestNumbers(envelope.CheckRun.CheckSuite.PullRequests)
		}
		if strings.TrimSpace(envelope.Repository.FullName) == "" {
			return routedDelivery{}, false, errors.New("check_run webhook missing repository")
		}
		if len(numbers) == 0 {
			return routedDelivery{}, false, nil
		}
		return routedDelivery{repo: strings.TrimSpace(envelope.Repository.FullName), objectType: "pull_request", numbers: numbers, action: strings.TrimSpace(envelope.Action), lanes: map[Lane]struct{}{LaneFixer: {}, LaneShepherd: {}}}, true, nil
	default:
		return routedDelivery{}, false, nil
	}
}

func pullRequestNumbers(items []pullRequestRef) []int64 {
	seen := make(map[int64]struct{}, len(items))
	numbers := make([]int64, 0, len(items))
	for _, item := range items {
		if item.Number <= 0 {
			continue
		}
		if _, ok := seen[item.Number]; ok {
			continue
		}
		seen[item.Number] = struct{}{}
		numbers = append(numbers, item.Number)
	}
	return numbers
}

func isFailingCheckConclusion(conclusion string) bool {
	switch strings.ToUpper(strings.TrimSpace(conclusion)) {
	case "FAILURE", "FAILED", "ERROR", "TIMED_OUT", "ACTION_REQUIRED":
		return true
	default:
		return false
	}
}

func enabledLanesForProject(cfg config.Config, projectID string, lanes map[Lane]struct{}) map[Lane]struct{} {
	roles := config.ProjectRoleConfigs(cfg, projectID)
	result := map[Lane]struct{}{}
	if _, ok := lanes[LanePlanner]; ok && roles.Planner.AutoDiscovery {
		result[LanePlanner] = struct{}{}
	}
	if _, ok := lanes[LaneWorker]; ok && roles.Worker.AutoDiscovery {
		result[LaneWorker] = struct{}{}
	}
	if _, ok := lanes[LaneReviewer]; ok && roles.Reviewer.Discovery.AutoDiscovery {
		result[LaneReviewer] = struct{}{}
	}
	if _, ok := lanes[LaneFixer]; ok && roles.Fixer.AutoDiscovery {
		result[LaneFixer] = struct{}{}
	}
	// Shepherd is not a discovery role (it is gated per-loop by the durable
	// marker + LOOPER_WORKER_SHEPHERD); always let the lane through — the targeted
	// reconcile is a cheap no-op when no loop is shepherding this PR.
	if _, ok := lanes[LaneShepherd]; ok {
		result[LaneShepherd] = struct{}{}
	}
	return result
}

func repoFromProjectMetadata(metadataJSON *string) string {
	if metadataJSON == nil || strings.TrimSpace(*metadataJSON) == "" {
		return ""
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(*metadataJSON), &payload); err != nil {
		return ""
	}
	value, _ := payload["repo"].(string)
	return strings.TrimSpace(value)
}

func workKeyString(key workKey) string {
	return fmt.Sprintf("%s|%s|%s|%d|%s|%s", key.ProjectID, strings.ToLower(key.Repo), key.ObjectType, key.Number, key.Branch, key.RepositoryKey)
}

func copyLanes(lanes map[Lane]struct{}) map[Lane]struct{} {
	result := make(map[Lane]struct{}, len(lanes))
	for lane := range lanes {
		result[lane] = struct{}{}
	}
	return result
}

func sortedLaneStrings(lanes map[Lane]struct{}) []string {
	items := make([]string, 0, len(lanes))
	for lane := range lanes {
		items = append(items, string(lane))
	}
	sort.Strings(items)
	return items
}

func isTransient(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	type temporary interface{ Temporary() bool }
	var temp temporary
	if errors.As(err, &temp) && temp.Temporary() {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "timeout") || strings.Contains(message, "tempor") || strings.Contains(message, "rate limit") || strings.Contains(message, "retry after")
}
