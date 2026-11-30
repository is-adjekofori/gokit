package ckit

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"sync"
	"time"
)

type mockCache struct {
	mu         sync.RWMutex
	store      map[string][]byte
	setCalls   []string
	delCalls   []string
	getCalls   []string
	failGetErr error
	failSetErr error
	failDelErr error
}

// NewMockCache returns an in-memory, concurrency-safe [Cacher] for unit tests.
// It records get/set/delete calls and supports injecting simulated errors.
func NewMockCache() *mockCache {
	return &mockCache{
		store: make(map[string][]byte),
	}
}

func (c *mockCache) Set(ctx context.Context, key string, value any) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.setCalls = append(c.setCalls, key)
	if c.failSetErr != nil {
		return c.failSetErr
	}

	bytes, err := json.Marshal(value)
	if err != nil {
		return err
	}
	c.store[key] = bytes
	return nil
}

func (c *mockCache) SetWithTTL(ctx context.Context, key string, value any, ttl time.Duration) error {
	return c.Set(ctx, key, value)
}

var _ Cacher = (*mockCache)(nil)

func (c *mockCache) Get(ctx context.Context, key string, value any) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.getCalls = append(c.getCalls, key)
	if c.failGetErr != nil {
		return c.failGetErr
	}

	bytes, ok := c.store[key]
	if !ok {
		return ekit.ErrorD(fmt.Sprintf("mock cache: get %s: key not found", key), ekit.ErrNotFound, nil)
	}
	return json.Unmarshal(bytes, value)
}

func (c *mockCache) Delete(ctx context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.delCalls = append(c.delCalls, key)
	if c.failDelErr != nil {
		return c.failDelErr
	}

	delete(c.store, key)
	return nil
}

func (c *mockCache) HasKey(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.store[key]
	return ok
}

func (c *mockCache) ResetCalls() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setCalls = nil
	c.delCalls = nil
	c.getCalls = nil
}

func (c *mockCache) WasRetrieved(key string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()

	for _, dk := range c.getCalls {
		if dk == key {
			return true
		}
	}
	return false
}

func (c *mockCache) WasSet(key string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()

	for _, dk := range c.setCalls {
		if dk == key {
			return true
		}
	}
	return false
}

func (c *mockCache) WasDeleted(key string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()

	for _, dk := range c.delCalls {
		if dk == key {
			return true
		}
	}
	return false
}

// Adds a simulated error that returns on cache.Get to
// test store behaviour on failed get operations
func (c *mockCache) SetGetError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failGetErr = err
}

// Adds a simulated error that returns on cache.Set to
// test store behaviour on failed set operations
func (c *mockCache) SetSetError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failSetErr = err
}
