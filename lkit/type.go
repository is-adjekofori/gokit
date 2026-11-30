package lkit

import (
	"context"
	"io"
)

// Logger is the logging interface used across the app.
// args are slog-style key/value pairs: log.Info(ctx, "user created", "user_id", id).
type Logger interface {
	Debug(ctx context.Context, msg string, args ...any)
	Info(ctx context.Context, msg string, args ...any)
	Warn(ctx context.Context, msg string, args ...any)
	Error(ctx context.Context, msg string, args ...any)
	// With returns a Logger that adds args to every line it writes.
	// Use it for fixed fields such as a component name.
	With(args ...any) Logger
}

// LogConfig controls how [New] builds a [Logger].
type LogConfig struct {
	Level  string    // "debug", "info", "warn", "error". Defaults to info.
	Format string    // "text" or "json". Defaults to text.
	Output io.Writer // Defaults to os.Stderr.
}
