package store

import (
	"context"
	"sync"
)

type accessCacheContextKey struct{}

type accessCache struct {
	mu      sync.Mutex
	entries map[int64]accessEntry
}

type accessEntry struct {
	ids     []int64
	shares  map[int64]string
	parents map[int64]int64
}

// WithAccessCache gives all store calls in one request a shared, request-scoped
// collection-access cache. It is deliberately not reused across requests, so
// permission changes are visible immediately.
func WithAccessCache(ctx context.Context) context.Context {
	if ctx.Value(accessCacheContextKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, accessCacheContextKey{}, &accessCache{entries: map[int64]accessEntry{}})
}

func cacheFrom(ctx context.Context) *accessCache {
	c, _ := ctx.Value(accessCacheContextKey{}).(*accessCache)
	return c
}

func (c *accessCache) get(userID int64) (accessEntry, bool) {
	if c == nil {
		return accessEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[userID]
	return e, ok
}

func (c *accessCache) put(userID int64, e accessEntry) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries[userID] = e
	c.mu.Unlock()
}

func (c *accessCache) delete(userIDs ...int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	for _, userID := range userIDs {
		delete(c.entries, userID)
	}
	c.mu.Unlock()
}

// invalidateAccessCache drops cached collection access for users affected by a
// mutation. The cache is request-scoped, but a single request can read access,
// mutate, then read again (creating a child after validating its parent).
func invalidateAccessCache(ctx context.Context, userIDs ...int64) {
	cacheFrom(ctx).delete(userIDs...)
}
