// This utility is a thin wrapper over go-redis that implements [Cacher].
//
// Callers depend on the lkit.Logger interface, so the backend can change later
// without touching call sites. Fields stored on a context with WithFields
// (a request ID, for example) are added to every log line written with that
// context.

package ckit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"math/rand"
	"time"

	"github.com/redis/go-redis/v9"
)

type RedisConfig struct {
	Addr     string
	Password string
	DB       int
	TTL      int
}

type redisCache struct {
	client *redis.Client
	ttl    time.Duration
}

func NewRedisCache(cfg *RedisConfig) (Cacher, error) {
	if cfg == nil {
		return nil, errors.New("cache: nil redis config")
	}

	client := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close() // don't leak the connection pool
		return nil, fmt.Errorf("cache: ping redis at %s: %w", cfg.Addr, err)
	}

	return &redisCache{client: client, ttl: time.Duration(cfg.TTL) * time.Minute}, nil
}

func (c *redisCache) Set(ctx context.Context, key string, value any) error {
	return c.SetWithTTL(ctx, key, value, c.ttl)
}

func (c *redisCache) SetWithTTL(ctx context.Context, key string, value any, ttl time.Duration) error {
	data, err := json.Marshal(value)
	if err != nil {
		return ekit.ErrorD("cache: unable to marshal value", ekit.ErrInternal, err)
	}

	// jitter so many keys don't expire at the same moment
	ttl = ttl + time.Duration(rand.Int63n(int64(time.Minute)))

	if err := c.client.Set(ctx, key, data, ttl).Err(); err != nil {
		return ekit.ErrorD(fmt.Sprintf("cache: set %q", key), ekit.ErrInternal, err)
	}
	return nil
}

// Get fills value, which must be a pointer.
func (c *redisCache) Get(ctx context.Context, key string, value any) error {
	data, err := c.client.Get(ctx, key).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return ekit.ErrorD(fmt.Sprintf("cache: get %q: key not found", key), ekit.ErrNotFound, err)
		}
		return ekit.ErrorD(fmt.Sprintf("cache: get %q:", key), ekit.ErrInternal, err)
	}

	if err := json.Unmarshal(data, value); err != nil {
		return ekit.ErrorD(fmt.Sprintf("cache: get %q: unable to unmarshal value", key), ekit.ErrInternal, err)
	}
	return nil
}

// Delete removes a key. Deleting a key that doesn't exist is not an error.
func (c *redisCache) Delete(ctx context.Context, key string) error {
	if err := c.client.Del(ctx, key).Err(); err != nil {
		return ekit.ErrorD(fmt.Sprintf("cache: delete %q", key), ekit.ErrInternal, err)
	}
	return nil
}
