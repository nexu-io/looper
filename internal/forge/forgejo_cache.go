package forge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultForgejoOpenAPICacheTTL       = time.Hour
	defaultForgejoOpenAPIUnsupportedTTL = 5 * time.Minute
	defaultForgejoUserCacheTTL          = 5 * time.Minute
	maxForgejoCacheEntries              = 256
)

// forgejoOpenAPIPaths stores only path -> lowercase HTTP method existence from
// /swagger.v1.json so cached entries drop the ~870KB OpenAPI schema payload.
type forgejoOpenAPIPaths map[string]map[string]struct{}

type forgejoCachedCapabilities struct {
	paths       forgejoOpenAPIPaths
	unsupported bool
	version     string
	expiresAt   time.Time
}

type forgejoCapabilityInflight struct {
	done chan struct{}
	res  forgejoCachedCapabilities
	ok   bool
	err  error
}

type forgejoCapabilityCache struct {
	mu       sync.Mutex
	entries  map[string]forgejoCachedCapabilities
	inflight map[string]*forgejoCapabilityInflight
}

type forgejoCachedUser struct {
	identity  Identity
	expiresAt time.Time
}

type forgejoUserInflight struct {
	done     chan struct{}
	identity Identity
	err      error
}

type forgejoUserCache struct {
	mu       sync.Mutex
	entries  map[string]forgejoCachedUser
	inflight map[string]*forgejoUserInflight
}

var (
	forgejoCacheNowMu          sync.RWMutex
	forgejoCacheNowFn          = time.Now
	defaultForgejoCapCache     = newForgejoCapabilityCache()
	defaultForgejoIdentityPool = newForgejoUserCache()
)

func forgejoCacheNow() time.Time {
	forgejoCacheNowMu.RLock()
	fn := forgejoCacheNowFn
	forgejoCacheNowMu.RUnlock()
	return fn()
}

func newForgejoCapabilityCache() *forgejoCapabilityCache {
	return &forgejoCapabilityCache{
		entries:  make(map[string]forgejoCachedCapabilities),
		inflight: make(map[string]*forgejoCapabilityInflight),
	}
}

func newForgejoUserCache() *forgejoUserCache {
	return &forgejoUserCache{
		entries:  make(map[string]forgejoCachedUser),
		inflight: make(map[string]*forgejoUserInflight),
	}
}

// resetForgejoCachesForTest clears process-wide Forgejo capability and user
// caches. Intended only for deterministic tests within package forge.
func resetForgejoCachesForTest() {
	defaultForgejoCapCache.reset()
	defaultForgejoIdentityPool.reset()
}

func (c *forgejoCapabilityCache) reset() {
	c.mu.Lock()
	c.entries = make(map[string]forgejoCachedCapabilities)
	c.inflight = make(map[string]*forgejoCapabilityInflight)
	c.mu.Unlock()
}

func (c *forgejoUserCache) reset() {
	c.mu.Lock()
	c.entries = make(map[string]forgejoCachedUser)
	c.inflight = make(map[string]*forgejoUserInflight)
	c.mu.Unlock()
}

func normalizeForgejoCacheBaseURL(baseURL *url.URL) string {
	if baseURL == nil {
		return ""
	}
	host := strings.ToLower(baseURL.Hostname())
	port := normalizeHTTPPort(baseURL.Scheme, baseURL.Port())
	if port != "" {
		host = host + ":" + port
	}
	return strings.ToLower(baseURL.Scheme) + "://" + host + strings.TrimRight(baseURL.EscapedPath(), "/")
}

func forgejoCapabilityCacheKey(baseURL *url.URL, teaLogin string, teaRunner TeaCommandRunner) string {
	normalized := normalizeForgejoCacheBaseURL(baseURL)
	if teaLogin = strings.TrimSpace(teaLogin); teaLogin != "" {
		runnerScope := "default"
		if teaRunner != nil {
			runnerScope = fmt.Sprintf("%T:%p", teaRunner, teaRunner)
		}
		return "tea|" + normalized + "|" + teaLogin + "|" + runnerScope
	}
	return "http|" + normalized
}

func forgejoUserCacheKey(baseURL *url.URL, token string, teaLogin string, teaRunner TeaCommandRunner) string {
	normalized := normalizeForgejoCacheBaseURL(baseURL)
	if teaLogin = strings.TrimSpace(teaLogin); teaLogin != "" {
		runnerScope := "default"
		if teaRunner != nil {
			runnerScope = fmt.Sprintf("%T:%p", teaRunner, teaRunner)
		}
		return "tea|" + normalized + "|" + teaLogin + "|" + runnerScope
	}
	sum := sha256.Sum256([]byte(token))
	return "token|" + normalized + "|" + hex.EncodeToString(sum[:])
}

func (c *forgejoCapabilityCache) get(key string, observedVersion string, now time.Time) (forgejoCachedCapabilities, bool) {
	observedVersion = strings.TrimSpace(observedVersion)
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return forgejoCachedCapabilities{}, false
	}
	// If the caller observed a live Forgejo version that differs from the
	// cached entry's version, force a fresh OpenAPI fetch immediately.
	if observedVersion != "" && entry.version != "" && entry.version != observedVersion {
		delete(c.entries, key)
		return forgejoCachedCapabilities{}, false
	}
	if now.Before(entry.expiresAt) {
		if observedVersion != "" && entry.version == "" {
			entry.version = observedVersion
			c.entries[key] = entry
		}
		return entry, true
	}
	// If the TTL expired but a live /api/v1/version probe confirms the exact
	// same server version, renew the cached capability map without re-downloading
	// the ~870KB /swagger.v1.json document.
	if observedVersion != "" && entry.version != "" && entry.version == observedVersion {
		ttl := defaultForgejoOpenAPICacheTTL
		if entry.unsupported {
			ttl = defaultForgejoOpenAPIUnsupportedTTL
		}
		entry.expiresAt = now.Add(ttl)
		c.entries[key] = entry
		return entry, true
	}
	delete(c.entries, key)
	return forgejoCachedCapabilities{}, false
}

func (c *forgejoCapabilityCache) put(key string, entry forgejoCachedCapabilities, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxForgejoCacheEntries {
		for k, existing := range c.entries {
			if !now.Before(existing.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxForgejoCacheEntries {
			c.entries = make(map[string]forgejoCachedCapabilities)
		}
	}
	c.entries[key] = entry
}

// getOrLoad returns cached Forgejo OpenAPI capabilities for key or coalesces
// concurrent probes via singleflight. Transient errors are never cached.
func (c *forgejoCapabilityCache) getOrLoad(ctx context.Context, key string, observedVersion string, loader func(context.Context) (forgejoCachedCapabilities, bool, error)) (forgejoCachedCapabilities, bool, error) {
	if err := ctx.Err(); err != nil {
		return forgejoCachedCapabilities{}, false, err
	}
	for {
		now := forgejoCacheNow()
		if entry, ok := c.get(key, observedVersion, now); ok {
			return entry, true, nil
		}

		c.mu.Lock()
		if entry, ok := c.entries[key]; ok {
			// Re-check under lock (fast path if populated between check and lock).
			if observedVersion == "" || entry.version == "" || entry.version == observedVersion {
				if now.Before(entry.expiresAt) {
					c.mu.Unlock()
					return entry, true, nil
				}
			}
		}
		if call, ok := c.inflight[key]; ok {
			c.mu.Unlock()
			select {
			case <-call.done:
				// If the leader failed due to its own context cancellation while
				// our context is still active, retry cleanly instead of failing.
				if call.err != nil && (errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) && ctx.Err() == nil {
					continue
				}
				return call.res, call.ok, call.err
			case <-ctx.Done():
				return forgejoCachedCapabilities{}, false, ctx.Err()
			}
		}
		call := &forgejoCapabilityInflight{done: make(chan struct{})}
		c.inflight[key] = call
		c.mu.Unlock()

		res, cacheable, err := loader(ctx)
		if err == nil && cacheable {
			finishNow := forgejoCacheNow()
			if res.version == "" {
				res.version = strings.TrimSpace(observedVersion)
			}
			if res.expiresAt.IsZero() {
				ttl := defaultForgejoOpenAPICacheTTL
				if res.unsupported {
					ttl = defaultForgejoOpenAPIUnsupportedTTL
				}
				res.expiresAt = finishNow.Add(ttl)
			}
			c.put(key, res, finishNow)
		}

		c.mu.Lock()
		call.res = res
		call.ok = cacheable
		call.err = err
		delete(c.inflight, key)
		close(call.done)
		c.mu.Unlock()
		return res, cacheable, err
	}
}

func (c *forgejoUserCache) get(key string, now time.Time) (Identity, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return Identity{}, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return Identity{}, false
	}
	return entry.identity, true
}

func (c *forgejoUserCache) put(key string, identity Identity, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxForgejoCacheEntries {
		for k, existing := range c.entries {
			if !now.Before(existing.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxForgejoCacheEntries {
			c.entries = make(map[string]forgejoCachedUser)
		}
	}
	c.entries[key] = forgejoCachedUser{
		identity:  identity,
		expiresAt: now.Add(defaultForgejoUserCacheTTL),
	}
}

func (c *forgejoUserCache) invalidate(key string) {
	if key == "" {
		return
	}
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

func (c *forgejoUserCache) getOrLoad(ctx context.Context, key string, loader func(context.Context) (Identity, error)) (Identity, error) {
	if err := ctx.Err(); err != nil {
		return Identity{}, err
	}
	for {
		now := forgejoCacheNow()
		if identity, ok := c.get(key, now); ok {
			return identity, nil
		}

		c.mu.Lock()
		if entry, ok := c.entries[key]; ok && now.Before(entry.expiresAt) {
			c.mu.Unlock()
			return entry.identity, nil
		}
		if call, ok := c.inflight[key]; ok {
			c.mu.Unlock()
			select {
			case <-call.done:
				if call.err != nil && (errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) && ctx.Err() == nil {
					continue
				}
				return call.identity, call.err
			case <-ctx.Done():
				return Identity{}, ctx.Err()
			}
		}
		call := &forgejoUserInflight{done: make(chan struct{})}
		c.inflight[key] = call
		c.mu.Unlock()

		identity, err := loader(ctx)
		if err == nil && strings.TrimSpace(identity.Login) != "" {
			c.put(key, identity, forgejoCacheNow())
		}

		c.mu.Lock()
		call.identity = identity
		call.err = err
		delete(c.inflight, key)
		close(call.done)
		c.mu.Unlock()
		return identity, err
	}
}

func decodeForgejoOpenAPIPaths(body []byte) forgejoOpenAPIPaths {
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if json.Unmarshal(bytes.TrimSpace(body), &document) != nil || document.Paths == nil {
		return nil
	}
	compact := make(forgejoOpenAPIPaths, len(document.Paths))
	for path, methods := range document.Paths {
		if len(methods) == 0 {
			compact[path] = nil
			continue
		}
		methodSet := make(map[string]struct{}, len(methods))
		for method := range methods {
			methodSet[strings.ToLower(method)] = struct{}{}
		}
		compact[path] = methodSet
	}
	return compact
}
