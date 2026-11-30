// Package skit provides typed environment variable getters with fallback
// defaults for application configuration.
package skit

import (
	"os"
	"strconv"
	"time"
)

// GetStr returns the value of the environment variable named by key, or
// fallback if the variable is unset or empty.
func GetStr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// GetInt parses the environment variable named by key as a base-10 integer.
// It returns fallback if the variable is unset, empty, or not a valid integer.
func GetInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

// GetBool parses the environment variable named by key as a boolean using
// [strconv.ParseBool]. It returns fallback if the variable is unset, empty,
// or not a valid boolean.
func GetBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

// GetDuration parses the environment variable named by key as a Go duration
// string (for example, "30s", "5m", "1h") using [time.ParseDuration].
// It returns fallback if the variable is unset, empty, or invalid.
func GetDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

// GetList is reserved for parsing list-valued environment variables.
// It is not yet implemented and currently returns nil.
func GetList(key string, fallback []string) []string {
	return nil
}
