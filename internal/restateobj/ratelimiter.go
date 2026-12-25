package restateobj

import (
	"math"
	"time"

	restate "github.com/restatedev/sdk-go"
)

const rateLimiterStateKey = "bucket"

// AcquireReq specifies a token-bucket acquisition request against a RateLimiter Virtual Object.
// Keyed by Restate object key (e.g., "github-write:nexu-io/looper", "llm-budget:global", "llm-global").
type AcquireReq struct {
	Tokens        float64 `json:"tokens"`
	Capacity      float64 `json:"capacity"`
	RefillPerHour float64 `json:"refillPerHour"`
	MaxWaitMs     int64   `json:"maxWaitMs"`
}

// AcquireResp is returned by RateLimiter.Acquire.
type AcquireResp struct {
	Allowed      bool    `json:"allowed"`
	Remaining    float64 `json:"remaining"`
	RetryAfterMs int64   `json:"retryAfterMs"`
	WaitedMs     int64   `json:"waitedMs,omitempty"`
	Bucket       string  `json:"bucket"`
}

// BucketState is the durable token-bucket state persisted in Restate per bucket key.
type BucketState struct {
	Bucket        string  `json:"bucket"`
	Tokens        float64 `json:"tokens"`
	Capacity      float64 `json:"capacity"`
	RefillPerHour float64 `json:"refillPerHour"`
	LastRefillMs  int64   `json:"lastRefillMs"`
	TotalAllowed  int64   `json:"totalAllowed"`
	TotalDenied   int64   `json:"totalDenied"`
}

// RateLimiter is a Restate Virtual Object providing exact, serialized, durable
// token-bucket rate limiting and budget enforcement with zero external Redis.
type RateLimiter struct {
	nowFn func() time.Time
}

// NewRateLimiter creates a RateLimiter Virtual Object.
func NewRateLimiter() *RateLimiter {
	return &RateLimiter{nowFn: time.Now}
}

// ServiceName pins the Restate Virtual Object name.
func (*RateLimiter) ServiceName() string {
	return "RateLimiter"
}

func (r *RateLimiter) now() time.Time {
	if r != nil && r.nowFn != nil {
		return r.nowFn()
	}
	return time.Now()
}

// Acquire checks and consumes tokens from the keyed bucket, optionally waiting
// via durable restate.Sleep up to req.MaxWaitMs if the bucket will refill in time.
func (r *RateLimiter) Acquire(ctx restate.ObjectContext, req AcquireReq) (AcquireResp, error) {
	bucket := restate.Key(ctx)
	if req.Tokens <= 0 {
		return AcquireResp{}, restate.TerminalErrorf("invalid rate limit request: tokens must be > 0 (got %v)", req.Tokens)
	}
	if req.Capacity <= 0 {
		return AcquireResp{}, restate.TerminalErrorf("invalid rate limit request: capacity must be > 0 (got %v)", req.Capacity)
	}
	if req.RefillPerHour < 0 {
		return AcquireResp{}, restate.TerminalErrorf("invalid rate limit request: refillPerHour must be >= 0 (got %v)", req.RefillPerHour)
	}

	nowMs, err := restate.Run(ctx, func(ctx restate.RunContext) (int64, error) {
		return r.now().UnixMilli(), nil
	}, restate.WithName("clock-now"))
	if err != nil {
		return AcquireResp{}, err
	}

	statePtr, err := restate.Get[*BucketState](ctx, rateLimiterStateKey)
	if err != nil {
		return AcquireResp{}, err
	}

	next, allowed, retryAfterMs := EvaluateTokenBucket(bucket, statePtr, req, nowMs)
	if allowed {
		restate.Set(ctx, rateLimiterStateKey, next)
		return AcquireResp{
			Allowed:      true,
			Remaining:    next.Tokens,
			RetryAfterMs: 0,
			Bucket:       bucket,
		}, nil
	}

	// Optional durable wait via restate.Sleep when caller allows waiting and
	// the bucket will accumulate enough tokens within MaxWaitMs.
	if req.MaxWaitMs > 0 && retryAfterMs > 0 && retryAfterMs <= req.MaxWaitMs {
		if err := restate.Sleep(ctx, time.Duration(retryAfterMs)*time.Millisecond, restate.WithName("ratelimit-wait")); err != nil {
			return AcquireResp{}, err
		}
		afterMs, err := restate.Run(ctx, func(ctx restate.RunContext) (int64, error) {
			return r.now().UnixMilli(), nil
		}, restate.WithName("clock-after-sleep"))
		if err != nil {
			return AcquireResp{}, err
		}
		if afterMs < nowMs+retryAfterMs {
			afterMs = nowMs + retryAfterMs
		}
		// Re-evaluate against the pre-denial refilled bucket state (without counting a denial).
		midState := next
		midState.TotalDenied = 0
		if statePtr != nil {
			midState.TotalDenied = statePtr.TotalDenied
		}
		afterNext, afterAllowed, afterRetry := EvaluateTokenBucket(bucket, &midState, req, afterMs)
		restate.Set(ctx, rateLimiterStateKey, afterNext)
		return AcquireResp{
			Allowed:      afterAllowed,
			Remaining:    afterNext.Tokens,
			RetryAfterMs: afterRetry,
			WaitedMs:     retryAfterMs,
			Bucket:       bucket,
		}, nil
	}

	restate.Set(ctx, rateLimiterStateKey, next)
	return AcquireResp{
		Allowed:      false,
		Remaining:    next.Tokens,
		RetryAfterMs: retryAfterMs,
		Bucket:       bucket,
	}, nil
}

// GetBucket returns the current durable bucket state via concurrent shared read.
func (r *RateLimiter) GetBucket(ctx restate.ObjectSharedContext) (BucketState, error) {
	statePtr, err := restate.Get[*BucketState](ctx, rateLimiterStateKey)
	if err != nil {
		return BucketState{}, err
	}
	if statePtr == nil {
		return BucketState{Bucket: restate.Key(ctx)}, nil
	}
	return *statePtr, nil
}

// Reset clears a bucket's durable state back to empty/uninitialized.
func (r *RateLimiter) Reset(ctx restate.ObjectContext) (BucketState, error) {
	restate.Clear(ctx, rateLimiterStateKey)
	return BucketState{Bucket: restate.Key(ctx)}, nil
}

// EvaluateTokenBucket performs pure deterministic token-bucket refill and admission math.
// When state is nil, the bucket starts full at req.Capacity.
func EvaluateTokenBucket(bucket string, state *BucketState, req AcquireReq, nowMs int64) (next BucketState, allowed bool, retryAfterMs int64) {
	const msPerHour = 3_600_000.0

	if state == nil {
		next = BucketState{
			Bucket:        bucket,
			Tokens:        req.Capacity,
			Capacity:      req.Capacity,
			RefillPerHour: req.RefillPerHour,
			LastRefillMs:  nowMs,
		}
	} else {
		next = *state
		next.Bucket = bucket
		next.Capacity = req.Capacity
		next.RefillPerHour = req.RefillPerHour
		elapsedMs := nowMs - next.LastRefillMs
		if elapsedMs > 0 && req.RefillPerHour > 0 {
			added := (float64(elapsedMs) / msPerHour) * req.RefillPerHour
			next.Tokens = math.Min(req.Capacity, next.Tokens+added)
			next.LastRefillMs = nowMs
		} else if next.Tokens > req.Capacity {
			next.Tokens = req.Capacity
		}
		if next.LastRefillMs == 0 {
			next.LastRefillMs = nowMs
		}
	}

	// Small floating-point epsilon avoids false denials right after an exact sleep boundary.
	const eps = 1e-9
	if next.Tokens+eps >= req.Tokens {
		next.Tokens -= req.Tokens
		if next.Tokens < 0 {
			next.Tokens = 0
		}
		next.TotalAllowed++
		return next, true, 0
	}

	next.TotalDenied++
	if req.RefillPerHour <= 0 || req.Tokens > req.Capacity {
		return next, false, -1
	}
	deficit := req.Tokens - next.Tokens
	msPerToken := msPerHour / req.RefillPerHour
	retryAfterMs = int64(math.Ceil(deficit * msPerToken))
	if retryAfterMs < 1 {
		retryAfterMs = 1
	}
	return next, false, retryAfterMs
}
