// Package dkit provides driver-agnostic [database/sql] connection pool setup
// with startup ping verification and optional initialization queries.
//
// dkit does not register any SQL drivers itself so callers stay in control of
// their dependencies (and avoid unwanted CGO requirements). Blank-import your
// chosen driver in main before calling [Open]:
//
//	import (
//		_ "github.com/jackc/pgx/v5/stdlib" // registers "pgx"
//		"github.com/is-adjekofori/gokit/dkit"
//	)
package dkit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// DefaultPingTimeout is the startup ping timeout used by [Open] when
// [DatabaseConfig.PingTimeout] is zero or negative.
const DefaultPingTimeout = 5 * time.Second

// Convenience SQLite PRAGMA statements for use with [DatabaseConfig.InitQueries].
const (
	// SQLiteForeignKeysOn enables SQLite foreign key enforcement.
	//
	// Note: SQLite enforces foreign_keys per connection, not per database file.
	// When using a connection pool with MaxOpenConns > 1, prefer enabling it in
	// your driver's DSN query parameters (or set MaxOpenConns to 1).
	SQLiteForeignKeysOn = "PRAGMA foreign_keys = ON;"

	// SQLiteJournalModeWAL switches a SQLite database to Write-Ahead Logging
	// mode for better concurrent read/write performance.
	SQLiteJournalModeWAL = "PRAGMA journal_mode = WAL;"
)

// DatabaseConfig holds connection, pool, and startup settings for [Open].
type DatabaseConfig struct {
	Driver          string        // Registered database/sql driver name (e.g. "pgx", "sqlite3", "sqlite").
	DSN             string        // Data source name / connection string.
	MaxOpenConns    int           // Maximum number of open connections to the database (0 = unlimited).
	MaxIdleConns    int           // Maximum number of idle connections in the pool.
	ConnMaxLifetime time.Duration // Maximum amount of time a connection may be reused.
	PingTimeout     time.Duration // Startup ping timeout; defaults to [DefaultPingTimeout] if <= 0.
	InitQueries     []string      // Optional SQL statements executed once after the initial ping succeeds.
}

// Open opens a [sql.DB] connection pool using cfg, configures its pool limits,
// verifies connectivity with a ping, and runs any [DatabaseConfig.InitQueries].
// If any step fails, the connection pool is closed before returning the error.
func Open(cfg *DatabaseConfig) (*sql.DB, error) {
	if cfg == nil {
		return nil, errors.New("dkit: nil database config")
	}
	if cfg.Driver == "" {
		return nil, errors.New("dkit: driver name is required")
	}
	if cfg.DSN == "" {
		return nil, errors.New("dkit: dsn is required")
	}

	db, err := sql.Open(cfg.Driver, cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("dkit: open %q: %w", cfg.Driver, err)
	}

	db.SetMaxOpenConns(cfg.MaxOpenConns)
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	db.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	timeout := cfg.PingTimeout
	if timeout <= 0 {
		timeout = DefaultPingTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("dkit: ping %q: %w", cfg.Driver, err)
	}

	for _, query := range cfg.InitQueries {
		if query == "" {
			continue
		}
		if _, err := db.ExecContext(ctx, query); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("dkit: init query %q: %w", query, err)
		}
	}

	return db, nil
}
