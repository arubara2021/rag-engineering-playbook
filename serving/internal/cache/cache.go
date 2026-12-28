// Package cache provides a bounded in-memory TTL cache for verified answers.
package cache

import (
	"sync"
	"time"

	"ragplatform/internal/contracts"
)

type entry struct {
	value     contracts.VerifiedGenerationResponse
	expiresAt time.Time
}

type Cache struct {
	mu         sync.Mutex
	entries    map[string]entry
	maxEntries int
	ttl        time.Duration
	hits       int64
	misses     int64
}

func New(ttl time.Duration, maxEntries int) *Cache {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if maxEntries <= 0 {
		maxEntries = 2048
	}
	return &Cache{
		entries:    make(map[string]entry, 64),
		maxEntries: maxEntries,
		ttl:        ttl,
	}
}

func (c *Cache) Get(key string) (contracts.VerifiedGenerationResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.entries[key]
	if !ok {
		c.misses++
		return contracts.VerifiedGenerationResponse{}, false
	}
	if time.Now().After(item.expiresAt) {
		delete(c.entries, key)
		c.misses++
		return contracts.VerifiedGenerationResponse{}, false
	}
	c.hits++
	return item.value, true
}

func (c *Cache) Set(key string, value contracts.VerifiedGenerationResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if len(c.entries) >= c.maxEntries {
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
	}
	if len(c.entries) >= c.maxEntries {
		var oldestKey string
		var oldestExpiry time.Time
		for k, v := range c.entries {
			if oldestKey == "" || v.expiresAt.Before(oldestExpiry) {
				oldestKey, oldestExpiry = k, v.expiresAt
			}
		}
		delete(c.entries, oldestKey)
	}
	c.entries[key] = entry{value: value, expiresAt: now.Add(c.ttl)}
}

func (c *Cache) Stats() (hits, misses int64, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses, len(c.entries)
}
