// Package ckit defines a cache abstraction ([Cacher]) along with a Redis
// implementation ([NewRedisCache]) and an in-memory mock ([NewMockCache])
// for tests.
package ckit

import (
	"context"
	"time"
)

// Cacher is the key-value cache interface used across applications.
// Implementations serialize values (typically as JSON) and return an
// [ekit.ErrNotFound] domain error on cache misses.
type Cacher interface {
	// Set stores value under key using the cache's default TTL.
	Set(ctx context.Context, key string, value any) error
	// SetWithTTL stores value under key with an explicit expiration duration.
	SetWithTTL(ctx context.Context, key string, value any, ttl time.Duration) error
	// Get retrieves the entry for key and decodes it into value, which must be a pointer.
	Get(ctx context.Context, key string, value any) error
	// Delete removes key from the cache. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
}
