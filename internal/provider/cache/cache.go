// Package cache keeps the pages of a provider for a short time, so that
// repeated calls do not each reach the Cloud Run API.
package cache

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
)

// maxPages bounds the memory: page tokens come from the callers.
const maxPages = 64

// Cache is a provider.Provider that keeps the answers of ListServices.
type Cache struct {
	next provider.Provider
	ttl  time.Duration
	now  func() time.Time

	mu      sync.Mutex
	entries map[provider.Page]*entry
}

// entry is one page. The holder of lock owns every field but users, which
// Cache.mu protects.
type entry struct {
	lock      chan struct{}
	users     int
	services  []provider.Service
	nextToken string
	expires   time.Time
}

// New returns next with its pages kept for ttl. The clock is now.
func New(next provider.Provider, ttl time.Duration, now func() time.Time) *Cache {
	return &Cache{next: next, ttl: ttl, now: now, entries: map[provider.Page]*entry{}}
}

// Name identifies the wrapped implementation.
func (c *Cache) Name() string { return c.next.Name() }

// GetService is not cached.
func (c *Cache) GetService(ctx context.Context, name string) (provider.Service, error) {
	return c.next.GetService(ctx, name)
}

// ListServices returns a kept page, or asks for it once for all the callers
// that wait for the same page. Errors are not kept: when a call fails, the next
// waiting caller tries again with its own deadline.
func (c *Cache) ListServices(ctx context.Context, page provider.Page) ([]provider.Service, string, error) {
	e := c.acquire(page)
	if e == nil {
		return c.next.ListServices(ctx, page)
	}
	defer c.release(e)

	select {
	case e.lock <- struct{}{}:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	defer func() { <-e.lock }()

	if c.now().Before(e.expires) {
		return slices.Clone(e.services), e.nextToken, nil
	}
	services, nextToken, err := c.next.ListServices(ctx, page)
	if err != nil {
		return nil, "", err
	}
	e.services, e.nextToken = slices.Clone(services), nextToken
	e.expires = c.now().Add(c.ttl)
	return services, nextToken, nil
}

// acquire returns the entry of the page and counts the caller as a user, or
// nil when every kept page is in use.
func (c *Cache) acquire(page provider.Page) *entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[page]
	if !ok {
		if len(c.entries) >= maxPages && !c.dropOldest() {
			return nil
		}
		e = &entry{lock: make(chan struct{}, 1)}
		c.entries[page] = e
	}
	e.users++
	return e
}

func (c *Cache) release(e *entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e.users--
}

// dropOldest removes the entry without users that expires first; a failed call
// left a zero time. Without users, the lock is free and the fields are safe to
// read under c.mu.
func (c *Cache) dropOldest() bool {
	var oldest provider.Page
	found := false
	for page, e := range c.entries {
		if e.users == 0 && (!found || e.expires.Before(c.entries[oldest].expires)) {
			oldest, found = page, true
		}
	}
	if found {
		delete(c.entries, oldest)
	}
	return found
}
