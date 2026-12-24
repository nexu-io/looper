package runtime

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexu-io/looper/internal/forge"
	"github.com/nexu-io/looper/internal/hostingidentity"
)

const (
	// Forgejo's issue.updated_unix column has 1-second granularity. Require at
	// least 2 seconds between updated_at and fetch start before caching across
	// ticks so a second mutation within the same wall-clock second can never be
	// masked by an identical updated_at timestamp.
	forgejoUpdatedAtStabilityWindow = 2 * time.Second

	// Cross-tick TTLs are safety nets for rare in-place Forgejo mutations that
	// do not bump issue.updated_unix or head SHA (new commits/reviews/comments
	// invalidate immediately via UpdatedAt/HeadSHA/Reviewers fingerprints, and
	// Looper writes/webhooks invalidate explicitly). Sized above the 5m webhook
	// fallback poll interval (and 5-10m multi-repo tick spacing) so unchanged
	// PRs reuse cached sub-resources across consecutive ticks.
	forgejoReviewSummariesTTL            = 15 * time.Minute
	forgejoFullReviewsNoCommentsTTL      = 15 * time.Minute
	forgejoFullReviewsWithCommentsTTL    = 10 * time.Minute
	forgejoIssueCommentsEmptyTTL         = 15 * time.Minute
	forgejoIssueCommentsNonEmptyTTL      = 10 * time.Minute
	forgejoCommitChecksTerminalTTL       = 10 * time.Minute
	forgejoCommitChecksEmptyMinPRIdleAge = 5 * time.Minute
	maxForgejoPollCacheEntries           = 2048
)

type forgejoDiscoveryContextKey struct{}

type forgejoRepoScope struct {
	identity string
	baseURL  string
	repo     string
}

type forgejoPRCacheKey struct {
	identity string
	baseURL  string
	repo     string
	number   int64
}

type forgejoCheckCacheKey struct {
	identity string
	baseURL  string
	repo     string
	headSHA  string
}

type forgejoCachedReviewEntry struct {
	fingerprint string
	items       []forge.PullRequestReview
	expiresAt   time.Time
	lastUsedAt  time.Time
}

type forgejoCachedReviewCommentsEntry struct {
	fingerprint string
	items       []forge.PullRequestReviewComment
	expiresAt   time.Time
	lastUsedAt  time.Time
}

type forgejoCachedCommentsEntry struct {
	fingerprint string
	items       []forge.Comment
	expiresAt   time.Time
	lastUsedAt  time.Time
}

type forgejoCachedChecksEntry struct {
	items      []forge.CommitCheck
	expiresAt  time.Time
	lastUsedAt time.Time
}

// forgejoPollCache holds bounded cross-tick discovery state for periodic
// Forgejo polling. Execution, publish, manual API, and targeted webhook
// deliveries do not attach a discovery tick snapshot and therefore always read
// live state from Forgejo.
type forgejoPollCache struct {
	mu              sync.Mutex
	now             func() time.Time
	maxEntries      int
	reviewSummaries map[forgejoPRCacheKey]forgejoCachedReviewEntry
	fullReviews     map[forgejoPRCacheKey]forgejoCachedReviewEntry
	reviewComments  map[forgejoPRCacheKey]forgejoCachedReviewCommentsEntry
	issueComments   map[forgejoPRCacheKey]forgejoCachedCommentsEntry
	commitChecks    map[forgejoCheckCacheKey]forgejoCachedChecksEntry
}

func newForgejoPollCache(now func() time.Time) *forgejoPollCache {
	if now == nil {
		now = time.Now
	}
	return &forgejoPollCache{
		now:             now,
		maxEntries:      maxForgejoPollCacheEntries,
		reviewSummaries: make(map[forgejoPRCacheKey]forgejoCachedReviewEntry),
		fullReviews:     make(map[forgejoPRCacheKey]forgejoCachedReviewEntry),
		reviewComments:  make(map[forgejoPRCacheKey]forgejoCachedReviewCommentsEntry),
		issueComments:   make(map[forgejoPRCacheKey]forgejoCachedCommentsEntry),
		commitChecks:    make(map[forgejoCheckCacheKey]forgejoCachedChecksEntry),
	}
}

func (c *forgejoPollCache) cap() int {
	if c == nil || c.maxEntries <= 0 {
		return maxForgejoPollCacheEntries
	}
	return c.maxEntries
}

func (c *forgejoPollCache) currentTime() time.Time {
	if c == nil || c.now == nil {
		return time.Now()
	}
	return c.now()
}

// InvalidatePR drops cached cross-tick entries for a pull request (used after
// Looper writes to a PR or when a targeted webhook event arrives).
func (c *forgejoPollCache) InvalidatePR(repo string, prNumber int64) {
	if c == nil || prNumber <= 0 {
		return
	}
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.reviewSummaries {
		if k.number == prNumber && (repo == "" || strings.EqualFold(k.repo, repo)) {
			delete(c.reviewSummaries, k)
		}
	}
	for k := range c.fullReviews {
		if k.number == prNumber && (repo == "" || strings.EqualFold(k.repo, repo)) {
			delete(c.fullReviews, k)
		}
	}
	for k := range c.reviewComments {
		if k.number == prNumber && (repo == "" || strings.EqualFold(k.repo, repo)) {
			delete(c.reviewComments, k)
		}
	}
	for k := range c.issueComments {
		if k.number == prNumber && (repo == "" || strings.EqualFold(k.repo, repo)) {
			delete(c.issueComments, k)
		}
	}
	if repo != "" {
		for k := range c.commitChecks {
			if strings.EqualFold(k.repo, repo) {
				delete(c.commitChecks, k)
			}
		}
	}
}

// InvalidateRepo drops cached cross-tick entries for an entire repository.
func (c *forgejoPollCache) InvalidateRepo(repo string) {
	if c == nil {
		return
	}
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.reviewSummaries {
		if strings.EqualFold(k.repo, repo) {
			delete(c.reviewSummaries, k)
		}
	}
	for k := range c.fullReviews {
		if strings.EqualFold(k.repo, repo) {
			delete(c.fullReviews, k)
		}
	}
	for k := range c.reviewComments {
		if strings.EqualFold(k.repo, repo) {
			delete(c.reviewComments, k)
		}
	}
	for k := range c.issueComments {
		if strings.EqualFold(k.repo, repo) {
			delete(c.issueComments, k)
		}
	}
	for k := range c.commitChecks {
		if strings.EqualFold(k.repo, repo) {
			delete(c.commitChecks, k)
		}
	}
}

// pruneForgejoPollCacheMap enforces the per-map entry cap without wiping hot
// entries: overwrites return immediately, expired entries are removed first,
// and only if the map is still full is a bounded batch of least-recently-used
// (tie-broken by earliest-expiring) entries evicted.
func pruneForgejoPollCacheMap[K comparable, V any](
	entries map[K]V,
	incomingKey K,
	now time.Time,
	maxEntries int,
	expiresAt func(V) time.Time,
	lastUsedAt func(V) time.Time,
) {
	if maxEntries <= 0 {
		maxEntries = maxForgejoPollCacheEntries
	}
	if _, exists := entries[incomingKey]; exists || len(entries) < maxEntries {
		return
	}
	for k, v := range entries {
		if !now.Before(expiresAt(v)) {
			delete(entries, k)
		}
	}
	if len(entries) < maxEntries {
		return
	}
	evictBatch := maxEntries / 8
	if evictBatch < 1 {
		evictBatch = 1
	}
	targetLen := maxEntries - evictBatch
	if targetLen < 0 {
		targetLen = 0
	}
	toEvict := len(entries) - targetLen
	if toEvict <= 0 {
		return
	}
	type candidate struct {
		key        K
		lastUsedAt time.Time
		expiresAt  time.Time
	}
	candidates := make([]candidate, 0, len(entries))
	for k, v := range entries {
		candidates = append(candidates, candidate{
			key:        k,
			lastUsedAt: lastUsedAt(v),
			expiresAt:  expiresAt(v),
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].lastUsedAt.Equal(candidates[j].lastUsedAt) {
			return candidates[i].lastUsedAt.Before(candidates[j].lastUsedAt)
		}
		return candidates[i].expiresAt.Before(candidates[j].expiresAt)
	})
	if toEvict > len(candidates) {
		toEvict = len(candidates)
	}
	for i := 0; i < toEvict; i++ {
		delete(entries, candidates[i].key)
	}
}

type forgejoTickOpenPRs struct {
	items        []forge.PullRequest
	byNumber     map[int64]forge.PullRequest
	fetchedLimit int
	allFetched   bool
}

// forgejoTickSnapshot deduplicates Forgejo reads across planner, reviewer,
// fixer, and worker discovery lanes within a single scheduler tick, and
// optionally consults a long-lived forgejoPollCache for unchanged PR sub-resources.
type forgejoTickSnapshot struct {
	poll *forgejoPollCache
	now  func() time.Time

	mu              sync.Mutex
	openPRs         map[forgejoRepoScope]*forgejoTickOpenPRs
	pulls           map[forgejoPRCacheKey]forge.PullRequest
	reviewSummaries map[forgejoPRCacheKey][]forge.PullRequestReview
	fullReviews     map[forgejoPRCacheKey][]forge.PullRequestReview
	reviewComments  map[forgejoPRCacheKey][]forge.PullRequestReviewComment
	issueComments   map[forgejoPRCacheKey][]forge.Comment
	commitChecks    map[forgejoCheckCacheKey][]forge.CommitCheck
}

func newForgejoTickSnapshot(poll *forgejoPollCache, now func() time.Time) *forgejoTickSnapshot {
	if now == nil {
		if poll != nil && poll.now != nil {
			now = poll.now
		} else {
			now = time.Now
		}
	}
	return &forgejoTickSnapshot{
		poll:            poll,
		now:             now,
		openPRs:         make(map[forgejoRepoScope]*forgejoTickOpenPRs),
		pulls:           make(map[forgejoPRCacheKey]forge.PullRequest),
		reviewSummaries: make(map[forgejoPRCacheKey][]forge.PullRequestReview),
		fullReviews:     make(map[forgejoPRCacheKey][]forge.PullRequestReview),
		reviewComments:  make(map[forgejoPRCacheKey][]forge.PullRequestReviewComment),
		issueComments:   make(map[forgejoPRCacheKey][]forge.Comment),
		commitChecks:    make(map[forgejoCheckCacheKey][]forge.CommitCheck),
	}
}

func withForgejoTickSnapshot(ctx context.Context, snapshot *forgejoTickSnapshot) context.Context {
	if snapshot == nil {
		return ctx
	}
	return context.WithValue(ctx, forgejoDiscoveryContextKey{}, snapshot)
}

func forgejoTickSnapshotFromContext(ctx context.Context) *forgejoTickSnapshot {
	if ctx == nil {
		return nil
	}
	snapshot, _ := ctx.Value(forgejoDiscoveryContextKey{}).(*forgejoTickSnapshot)
	return snapshot
}

func forgejoDiscoveryIdentityKey(ctx context.Context) string {
	if session, ok := hostingidentity.FromContext(ctx); ok && session != nil {
		return "session:" + session.CacheKey()
	}
	return "legacy"
}

func forgejoScopeForClient(ctx context.Context, client *forge.ForgejoClient) forgejoRepoScope {
	ref := client.Repository()
	return forgejoRepoScope{
		identity: forgejoDiscoveryIdentityKey(ctx),
		baseURL:  ref.BaseURL,
		repo:     ref.Repo,
	}
}

func forgejoPRKeyForClient(ctx context.Context, client *forge.ForgejoClient, prNumber int64) forgejoPRCacheKey {
	scope := forgejoScopeForClient(ctx, client)
	return forgejoPRCacheKey{
		identity: scope.identity,
		baseURL:  scope.baseURL,
		repo:     scope.repo,
		number:   prNumber,
	}
}

func forgejoCheckKeyForClient(ctx context.Context, client *forge.ForgejoClient, headSHA string) forgejoCheckCacheKey {
	scope := forgejoScopeForClient(ctx, client)
	return forgejoCheckCacheKey{
		identity: scope.identity,
		baseURL:  scope.baseURL,
		repo:     scope.repo,
		headSHA:  strings.TrimSpace(headSHA),
	}
}

func forgejoListOpenPullRequests(ctx context.Context, client *forge.ForgejoClient, input forge.ListPullRequestsInput) ([]forge.PullRequest, error) {
	snapshot := forgejoTickSnapshotFromContext(ctx)
	state := strings.TrimSpace(input.State)
	if snapshot == nil || (state != "" && !strings.EqualFold(state, "open")) {
		return client.ListOpenPullRequests(ctx, input)
	}
	needAll := input.Limit <= 0 || len(input.Labels) > 0
	allPRs, err := snapshot.ensureOpenPullRequests(ctx, client, input.Limit, needAll)
	if err != nil {
		return nil, err
	}
	return filterForgejoPullRequests(allPRs, input.Labels, input.Limit), nil
}

func forgejoListReviewRequestedPullRequests(ctx context.Context, client *forge.ForgejoClient, reviewer string, limit int) ([]forge.PullRequest, error) {
	snapshot := forgejoTickSnapshotFromContext(ctx)
	if snapshot == nil {
		return client.ListReviewRequestedPullRequests(ctx, reviewer, limit)
	}
	reviewer = strings.TrimSpace(reviewer)
	if reviewer == "" {
		return client.ListReviewRequestedPullRequests(ctx, reviewer, limit)
	}
	if err := client.CheckReviewRequestCapability(ctx); err != nil {
		return nil, err
	}
	allPRs, err := snapshot.ensureOpenPullRequests(ctx, client, 0, true)
	if err != nil {
		return nil, err
	}
	result := make([]forge.PullRequest, 0)
	for _, pr := range allPRs {
		for _, user := range pr.Reviewers {
			if strings.EqualFold(strings.TrimSpace(user.Login), reviewer) {
				result = append(result, cloneForgejoPullRequest(pr))
				break
			}
		}
		if limit > 0 && len(result) >= limit {
			break
		}
	}
	return result, nil
}

func (s *forgejoTickSnapshot) ensureOpenPullRequests(ctx context.Context, client *forge.ForgejoClient, limit int, needAll bool) ([]forge.PullRequest, error) {
	scope := forgejoScopeForClient(ctx, client)
	s.mu.Lock()
	if existing, ok := s.openPRs[scope]; ok {
		satisfied := existing.allFetched || (!needAll && limit > 0 && existing.fetchedLimit >= limit)
		if satisfied {
			items := cloneForgejoPullRequests(existing.items)
			s.mu.Unlock()
			return items, nil
		}
	}
	s.mu.Unlock()

	fetchLimit := limit
	if needAll {
		fetchLimit = 0
	}
	fetched, err := client.ListOpenPullRequests(ctx, forge.ListPullRequestsInput{State: "open", Limit: fetchLimit})
	if err != nil {
		return nil, err
	}
	allFetched := fetchLimit == 0 || len(fetched) < fetchLimit
	byNumber := make(map[int64]forge.PullRequest, len(fetched))
	for _, pr := range fetched {
		byNumber[pr.Number] = cloneForgejoPullRequest(pr)
	}
	entry := &forgejoTickOpenPRs{
		items:        cloneForgejoPullRequests(fetched),
		byNumber:     byNumber,
		fetchedLimit: fetchLimit,
		allFetched:   allFetched,
	}
	s.mu.Lock()
	s.openPRs[scope] = entry
	s.mu.Unlock()
	return cloneForgejoPullRequests(fetched), nil
}

func forgejoViewPullRequest(ctx context.Context, client *forge.ForgejoClient, prNumber int64) (forge.PullRequest, error) {
	snapshot := forgejoTickSnapshotFromContext(ctx)
	if snapshot == nil {
		return client.ViewPullRequest(ctx, prNumber)
	}
	if cached, ok := snapshot.lookupPullRequest(ctx, client, prNumber); ok {
		return cached, nil
	}
	pr, err := client.ViewPullRequest(ctx, prNumber)
	if err != nil {
		return forge.PullRequest{}, err
	}
	key := forgejoPRKeyForClient(ctx, client, prNumber)
	snapshot.mu.Lock()
	snapshot.pulls[key] = cloneForgejoPullRequest(pr)
	snapshot.mu.Unlock()
	return cloneForgejoPullRequest(pr), nil
}

func (s *forgejoTickSnapshot) lookupPullRequest(ctx context.Context, client *forge.ForgejoClient, prNumber int64) (forge.PullRequest, bool) {
	if s == nil {
		return forge.PullRequest{}, false
	}
	scope := forgejoScopeForClient(ctx, client)
	key := forgejoPRKeyForClient(ctx, client, prNumber)
	s.mu.Lock()
	defer s.mu.Unlock()
	if pr, ok := s.pulls[key]; ok {
		return cloneForgejoPullRequest(pr), true
	}
	if open, ok := s.openPRs[scope]; ok {
		if pr, found := open.byNumber[prNumber]; found {
			return cloneForgejoPullRequest(pr), true
		}
	}
	return forge.PullRequest{}, false
}

func forgejoListPullRequestReviews(ctx context.Context, client *forge.ForgejoClient, pr forge.PullRequest, includeComments bool) ([]forge.PullRequestReview, error) {
	snapshot := forgejoTickSnapshotFromContext(ctx)
	if snapshot == nil {
		if includeComments {
			return client.ListPullRequestReviews(ctx, pr.Number)
		}
		return client.ListPullRequestReviewSummaries(ctx, pr.Number)
	}
	if err := client.CheckNativeReviewCapabilities(ctx, includeComments); err != nil {
		return nil, err
	}
	key := forgejoPRKeyForClient(ctx, client, pr.Number)

	// 1. Check within-tick cache first (fullReviews satisfies both modes).
	snapshot.mu.Lock()
	if items, ok := snapshot.fullReviews[key]; ok {
		cloned := cloneForgejoPullRequestReviews(items)
		snapshot.mu.Unlock()
		return cloned, nil
	}
	if !includeComments {
		if items, ok := snapshot.reviewSummaries[key]; ok {
			cloned := cloneForgejoPullRequestReviews(items)
			snapshot.mu.Unlock()
			return cloned, nil
		}
	}
	snapshot.mu.Unlock()

	// 2. Check cross-tick poll cache when PR updated_at fingerprint is eligible.
	fp, fpValid := forgejoPRReviewFingerprint(pr)
	if snapshot.poll != nil && fpValid {
		now := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		if entry, ok := snapshot.poll.fullReviews[key]; ok && entry.fingerprint == fp && now.Before(entry.expiresAt) {
			entry.lastUsedAt = now
			snapshot.poll.fullReviews[key] = entry
			cloned := cloneForgejoPullRequestReviews(entry.items)
			snapshot.poll.mu.Unlock()
			snapshot.mu.Lock()
			snapshot.fullReviews[key] = cloneForgejoPullRequestReviews(cloned)
			snapshot.mu.Unlock()
			return cloned, nil
		}
		if !includeComments {
			if entry, ok := snapshot.poll.reviewSummaries[key]; ok && entry.fingerprint == fp && now.Before(entry.expiresAt) {
				entry.lastUsedAt = now
				snapshot.poll.reviewSummaries[key] = entry
				cloned := cloneForgejoPullRequestReviews(entry.items)
				snapshot.poll.mu.Unlock()
				snapshot.mu.Lock()
				snapshot.reviewSummaries[key] = cloneForgejoPullRequestReviews(cloned)
				snapshot.mu.Unlock()
				return cloned, nil
			}
		}
		snapshot.poll.mu.Unlock()
	}

	// 3. Cache miss: fetch live from Forgejo.
	fetchStarted := snapshot.now()
	var (
		reviews []forge.PullRequestReview
		err     error
	)
	if includeComments {
		reviews, err = client.ListPullRequestReviews(ctx, pr.Number)
	} else {
		reviews, err = client.ListPullRequestReviewSummaries(ctx, pr.Number)
	}
	if err != nil {
		return nil, err
	}

	snapshot.mu.Lock()
	if includeComments {
		snapshot.fullReviews[key] = cloneForgejoPullRequestReviews(reviews)
	} else {
		snapshot.reviewSummaries[key] = cloneForgejoPullRequestReviews(reviews)
	}
	snapshot.mu.Unlock()

	if snapshot.poll != nil && fpValid && forgejoUpdatedAtStableForCrossTickCache(pr.UpdatedAt, fetchStarted) {
		ttl := forgejoReviewSummariesTTL
		if includeComments {
			if forgejoReviewsHaveInlineComments(reviews) {
				ttl = forgejoFullReviewsWithCommentsTTL
			} else {
				ttl = forgejoFullReviewsNoCommentsTTL
			}
		}
		storeNow := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		entry := forgejoCachedReviewEntry{
			fingerprint: fp,
			items:       cloneForgejoPullRequestReviews(reviews),
			expiresAt:   storeNow.Add(ttl),
			lastUsedAt:  storeNow,
		}
		reviewExpires := func(v forgejoCachedReviewEntry) time.Time { return v.expiresAt }
		reviewLastUsed := func(v forgejoCachedReviewEntry) time.Time { return v.lastUsedAt }
		if includeComments {
			pruneForgejoPollCacheMap(snapshot.poll.fullReviews, key, storeNow, snapshot.poll.cap(), reviewExpires, reviewLastUsed)
			snapshot.poll.fullReviews[key] = entry
		} else {
			pruneForgejoPollCacheMap(snapshot.poll.reviewSummaries, key, storeNow, snapshot.poll.cap(), reviewExpires, reviewLastUsed)
			snapshot.poll.reviewSummaries[key] = entry
		}
		snapshot.poll.mu.Unlock()
	}

	return cloneForgejoPullRequestReviews(reviews), nil
}

func forgejoListPullRequestReviewComments(ctx context.Context, client *forge.ForgejoClient, prNumber int64) ([]forge.PullRequestReviewComment, error) {
	snapshot := forgejoTickSnapshotFromContext(ctx)
	if snapshot == nil {
		return client.ListPullRequestReviewComments(ctx, prNumber)
	}
	key := forgejoPRKeyForClient(ctx, client, prNumber)

	// 1. Check within-tick caches (fullReviews or reviewComments).
	snapshot.mu.Lock()
	if items, ok := snapshot.fullReviews[key]; ok {
		comments := flattenForgejoReviewComments(items)
		snapshot.mu.Unlock()
		return comments, nil
	}
	if items, ok := snapshot.reviewComments[key]; ok {
		cloned := cloneForgejoReviewComments(items)
		snapshot.mu.Unlock()
		return cloned, nil
	}
	snapshot.mu.Unlock()

	// 2. Check cross-tick caches when the PR was already fetched in this tick.
	pr, hasPR := snapshot.lookupPullRequest(ctx, client, prNumber)
	fp, fpValid := "", false
	if hasPR {
		fp, fpValid = forgejoPRReviewFingerprint(pr)
	}
	if snapshot.poll != nil && fpValid {
		now := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		if entry, ok := snapshot.poll.fullReviews[key]; ok && entry.fingerprint == fp && now.Before(entry.expiresAt) {
			entry.lastUsedAt = now
			snapshot.poll.fullReviews[key] = entry
			clonedReviews := cloneForgejoPullRequestReviews(entry.items)
			snapshot.poll.mu.Unlock()
			snapshot.mu.Lock()
			snapshot.fullReviews[key] = cloneForgejoPullRequestReviews(clonedReviews)
			snapshot.mu.Unlock()
			return flattenForgejoReviewComments(clonedReviews), nil
		}
		if entry, ok := snapshot.poll.reviewComments[key]; ok && entry.fingerprint == fp && now.Before(entry.expiresAt) {
			entry.lastUsedAt = now
			snapshot.poll.reviewComments[key] = entry
			cloned := cloneForgejoReviewComments(entry.items)
			snapshot.poll.mu.Unlock()
			snapshot.mu.Lock()
			snapshot.reviewComments[key] = cloneForgejoReviewComments(cloned)
			snapshot.mu.Unlock()
			return cloned, nil
		}
		snapshot.poll.mu.Unlock()
	}

	// 3. Cache miss: fetch live review comments.
	fetchStarted := snapshot.now()
	comments, err := client.ListPullRequestReviewComments(ctx, prNumber)
	if err != nil {
		return nil, err
	}

	snapshot.mu.Lock()
	snapshot.reviewComments[key] = cloneForgejoReviewComments(comments)
	snapshot.mu.Unlock()

	if snapshot.poll != nil && fpValid && forgejoUpdatedAtStableForCrossTickCache(pr.UpdatedAt, fetchStarted) {
		ttl := forgejoFullReviewsNoCommentsTTL
		if len(comments) > 0 {
			ttl = forgejoFullReviewsWithCommentsTTL
		}
		storeNow := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		pruneForgejoPollCacheMap(
			snapshot.poll.reviewComments,
			key,
			storeNow,
			snapshot.poll.cap(),
			func(v forgejoCachedReviewCommentsEntry) time.Time { return v.expiresAt },
			func(v forgejoCachedReviewCommentsEntry) time.Time { return v.lastUsedAt },
		)
		snapshot.poll.reviewComments[key] = forgejoCachedReviewCommentsEntry{
			fingerprint: fp,
			items:       cloneForgejoReviewComments(comments),
			expiresAt:   storeNow.Add(ttl),
			lastUsedAt:  storeNow,
		}
		snapshot.poll.mu.Unlock()
	}

	return cloneForgejoReviewComments(comments), nil
}

func forgejoListIssueComments(ctx context.Context, client *forge.ForgejoClient, pr forge.PullRequest) ([]forge.Comment, error) {
	snapshot := forgejoTickSnapshotFromContext(ctx)
	if snapshot == nil {
		return client.ListIssueComments(ctx, pr.Number)
	}
	key := forgejoPRKeyForClient(ctx, client, pr.Number)

	snapshot.mu.Lock()
	if items, ok := snapshot.issueComments[key]; ok {
		cloned := cloneForgejoComments(items)
		snapshot.mu.Unlock()
		return cloned, nil
	}
	snapshot.mu.Unlock()

	fp, fpValid := forgejoPRCommentFingerprint(pr)
	if snapshot.poll != nil && fpValid {
		now := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		if entry, ok := snapshot.poll.issueComments[key]; ok && entry.fingerprint == fp && now.Before(entry.expiresAt) {
			entry.lastUsedAt = now
			snapshot.poll.issueComments[key] = entry
			cloned := cloneForgejoComments(entry.items)
			snapshot.poll.mu.Unlock()
			snapshot.mu.Lock()
			snapshot.issueComments[key] = cloneForgejoComments(cloned)
			snapshot.mu.Unlock()
			return cloned, nil
		}
		snapshot.poll.mu.Unlock()
	}

	fetchStarted := snapshot.now()
	comments, err := client.ListIssueComments(ctx, pr.Number)
	if err != nil {
		return nil, err
	}

	snapshot.mu.Lock()
	snapshot.issueComments[key] = cloneForgejoComments(comments)
	snapshot.mu.Unlock()

	if snapshot.poll != nil && fpValid && forgejoUpdatedAtStableForCrossTickCache(pr.UpdatedAt, fetchStarted) {
		ttl := forgejoIssueCommentsEmptyTTL
		if len(comments) > 0 {
			ttl = forgejoIssueCommentsNonEmptyTTL
		}
		storeNow := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		pruneForgejoPollCacheMap(
			snapshot.poll.issueComments,
			key,
			storeNow,
			snapshot.poll.cap(),
			func(v forgejoCachedCommentsEntry) time.Time { return v.expiresAt },
			func(v forgejoCachedCommentsEntry) time.Time { return v.lastUsedAt },
		)
		snapshot.poll.issueComments[key] = forgejoCachedCommentsEntry{
			fingerprint: fp,
			items:       cloneForgejoComments(comments),
			expiresAt:   storeNow.Add(ttl),
			lastUsedAt:  storeNow,
		}
		snapshot.poll.mu.Unlock()
	}

	return cloneForgejoComments(comments), nil
}

func forgejoListCommitChecks(ctx context.Context, client *forge.ForgejoClient, pr forge.PullRequest) ([]forge.CommitCheck, error) {
	sha := strings.TrimSpace(pr.Head.SHA)
	if sha == "" {
		return nil, nil
	}
	snapshot := forgejoTickSnapshotFromContext(ctx)
	if snapshot == nil {
		return client.ListCommitChecks(ctx, sha)
	}
	key := forgejoCheckKeyForClient(ctx, client, sha)

	snapshot.mu.Lock()
	if items, ok := snapshot.commitChecks[key]; ok {
		cloned := cloneForgejoCommitChecks(items)
		snapshot.mu.Unlock()
		return cloned, nil
	}
	snapshot.mu.Unlock()

	if snapshot.poll != nil {
		now := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		if entry, ok := snapshot.poll.commitChecks[key]; ok && now.Before(entry.expiresAt) {
			entry.lastUsedAt = now
			snapshot.poll.commitChecks[key] = entry
			cloned := cloneForgejoCommitChecks(entry.items)
			snapshot.poll.mu.Unlock()
			snapshot.mu.Lock()
			snapshot.commitChecks[key] = cloneForgejoCommitChecks(cloned)
			snapshot.mu.Unlock()
			return cloned, nil
		}
		snapshot.poll.mu.Unlock()
	}

	fetchStarted := snapshot.now()
	checks, err := client.ListCommitChecks(ctx, sha)
	if err != nil {
		return nil, err
	}

	snapshot.mu.Lock()
	snapshot.commitChecks[key] = cloneForgejoCommitChecks(checks)
	snapshot.mu.Unlock()

	if snapshot.poll != nil && forgejoCommitChecksCacheableAcrossTicks(checks, pr.UpdatedAt, fetchStarted) {
		storeNow := snapshot.poll.currentTime()
		snapshot.poll.mu.Lock()
		pruneForgejoPollCacheMap(
			snapshot.poll.commitChecks,
			key,
			storeNow,
			snapshot.poll.cap(),
			func(v forgejoCachedChecksEntry) time.Time { return v.expiresAt },
			func(v forgejoCachedChecksEntry) time.Time { return v.lastUsedAt },
		)
		snapshot.poll.commitChecks[key] = forgejoCachedChecksEntry{
			items:      cloneForgejoCommitChecks(checks),
			expiresAt:  storeNow.Add(forgejoCommitChecksTerminalTTL),
			lastUsedAt: storeNow,
		}
		snapshot.poll.mu.Unlock()
	}

	return cloneForgejoCommitChecks(checks), nil
}

func forgejoPRCommentFingerprint(pr forge.PullRequest) (string, bool) {
	updatedAt := strings.TrimSpace(pr.UpdatedAt)
	if updatedAt == "" {
		return "", false
	}
	return updatedAt + "|" + strings.TrimSpace(pr.Head.SHA), true
}

func forgejoPRReviewFingerprint(pr forge.PullRequest) (string, bool) {
	updatedAt := strings.TrimSpace(pr.UpdatedAt)
	if updatedAt == "" {
		return "", false
	}
	reviewers := make([]string, 0, len(pr.Reviewers))
	for _, r := range pr.Reviewers {
		if login := strings.ToLower(strings.TrimSpace(r.Login)); login != "" {
			reviewers = append(reviewers, login)
		}
	}
	sort.Strings(reviewers)
	return updatedAt + "|" + strings.TrimSpace(pr.Head.SHA) + "|" + strings.Join(reviewers, ","), true
}

func parseForgejoTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed, true
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed, true
	}
	return time.Time{}, false
}

func forgejoUpdatedAtStableForCrossTickCache(updatedAtRaw string, fetchStarted time.Time) bool {
	updatedAt, ok := parseForgejoTimestamp(updatedAtRaw)
	if !ok {
		return false
	}
	return fetchStarted.Sub(updatedAt) >= forgejoUpdatedAtStabilityWindow
}

func forgejoReviewsHaveInlineComments(reviews []forge.PullRequestReview) bool {
	for _, review := range reviews {
		if len(review.Comments) > 0 {
			return true
		}
	}
	return false
}

func forgejoCommitCheckIsTerminal(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "SUCCESS", "FAILURE", "ERROR", "CANCELLED", "CANCELED", "SKIPPED", "WARNING":
		return true
	default:
		return false
	}
}

func forgejoCommitChecksCacheableAcrossTicks(checks []forge.CommitCheck, prUpdatedAtRaw string, fetchStarted time.Time) bool {
	if len(checks) == 0 {
		updatedAt, ok := parseForgejoTimestamp(prUpdatedAtRaw)
		if !ok {
			return false
		}
		return fetchStarted.Sub(updatedAt) >= forgejoCommitChecksEmptyMinPRIdleAge
	}
	for _, check := range checks {
		if !forgejoCommitCheckIsTerminal(check.State) {
			return false
		}
	}
	return true
}

func filterForgejoPullRequests(pulls []forge.PullRequest, requiredLabels []string, limit int) []forge.PullRequest {
	result := make([]forge.PullRequest, 0, len(pulls))
	for _, pull := range pulls {
		if !forgejoPullHasAllLabels(pull.Labels, requiredLabels) {
			continue
		}
		result = append(result, cloneForgejoPullRequest(pull))
		if limit > 0 && len(result) >= limit {
			break
		}
	}
	return result
}

func forgejoPullHasAllLabels(labels []forge.Label, required []string) bool {
	if len(required) == 0 {
		return true
	}
	present := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		if name := strings.ToLower(strings.TrimSpace(label.Name)); name != "" {
			present[name] = struct{}{}
		}
	}
	for _, req := range required {
		name := strings.ToLower(strings.TrimSpace(req))
		if name == "" {
			continue
		}
		if _, ok := present[name]; !ok {
			return false
		}
	}
	return true
}

func flattenForgejoReviewComments(reviews []forge.PullRequestReview) []forge.PullRequestReviewComment {
	out := make([]forge.PullRequestReviewComment, 0)
	for _, review := range reviews {
		for _, comment := range review.Comments {
			out = append(out, cloneForgejoReviewComment(comment))
		}
	}
	return out
}

func cloneForgejoPullRequest(pr forge.PullRequest) forge.PullRequest {
	cloned := pr
	if pr.Labels != nil {
		cloned.Labels = append([]forge.Label(nil), pr.Labels...)
	}
	if pr.Assignees != nil {
		cloned.Assignees = append([]forge.Identity(nil), pr.Assignees...)
	}
	if pr.Reviewers != nil {
		cloned.Reviewers = append([]forge.Identity(nil), pr.Reviewers...)
	}
	if pr.Mergeable != nil {
		v := *pr.Mergeable
		cloned.Mergeable = &v
	}
	return cloned
}

func cloneForgejoPullRequests(pulls []forge.PullRequest) []forge.PullRequest {
	if pulls == nil {
		return nil
	}
	out := make([]forge.PullRequest, len(pulls))
	for i, pr := range pulls {
		out[i] = cloneForgejoPullRequest(pr)
	}
	return out
}

func cloneForgejoReviewComment(comment forge.PullRequestReviewComment) forge.PullRequestReviewComment {
	cloned := comment
	if comment.Resolver.Value != nil {
		v := *comment.Resolver.Value
		cloned.Resolver.Value = &v
	}
	return cloned
}

func cloneForgejoReviewComments(comments []forge.PullRequestReviewComment) []forge.PullRequestReviewComment {
	if comments == nil {
		return nil
	}
	out := make([]forge.PullRequestReviewComment, len(comments))
	for i, comment := range comments {
		out[i] = cloneForgejoReviewComment(comment)
	}
	return out
}

func cloneForgejoPullRequestReviews(reviews []forge.PullRequestReview) []forge.PullRequestReview {
	if reviews == nil {
		return nil
	}
	out := make([]forge.PullRequestReview, len(reviews))
	for i, review := range reviews {
		cloned := review
		if review.Comments != nil {
			cloned.Comments = make([]forge.PullRequestReviewComment, len(review.Comments))
			for j, comment := range review.Comments {
				cloned.Comments[j] = cloneForgejoReviewComment(comment)
			}
		}
		out[i] = cloned
	}
	return out
}

func cloneForgejoComments(comments []forge.Comment) []forge.Comment {
	if comments == nil {
		return nil
	}
	return append([]forge.Comment(nil), comments...)
}

func cloneForgejoCommitChecks(checks []forge.CommitCheck) []forge.CommitCheck {
	if checks == nil {
		return nil
	}
	return append([]forge.CommitCheck(nil), checks...)
}
