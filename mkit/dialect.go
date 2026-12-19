package mkit

import (
	"fmt"
	"strings"
	"sync"
)

// Dialect defines the vendor-specific SQL contract implemented for each
// supported database engine.
//
// Vendor implementations translate vendor-neutral [Changelog] operations into
// executable upward SQL and infer corresponding downward (rollback) SQL using
// the schema state prior to the changelog.
type Dialect interface {
	// Name returns the canonical dialect identifier (for example, "postgres").
	Name() string
	// QuoteIdent quotes a SQL identifier (table, column, constraint, or index
	// name) using the vendor's quoting syntax.
	QuoteIdent(ident string) string
	// Placeholder returns the vendor's bind-parameter placeholder for the
	// 1-based parameter position index (for example, "$1" on PostgreSQL or "?"
	// on SQLite/MySQL).
	Placeholder(index int) string
	// ColumnTypeSQL returns the vendor-specific SQL type expression for col.
	ColumnTypeSQL(col *Column) (string, error)
	// CreateMigrationsTableSQL returns the idempotent DDL statement that creates
	// the migration tracking table if it does not already exist.
	CreateMigrationsTableSQL(tableName string) string
	// RenderUp translates an upward Changelog into vendor-specific SQL
	// statements given the schema state prior to applying cl.
	RenderUp(cl *Changelog, prev *Schema) ([]string, error)
	// RenderDown infers and renders the reverse (rollback) SQL statements for
	// an upward Changelog given the schema state prior to applying cl.
	RenderDown(cl *Changelog, prev *Schema) ([]string, error)
}

var (
	dialectMu       sync.RWMutex
	dialectRegistry = map[string]Dialect{
		"postgres":   Postgres(),
		"postgresql": Postgres(),
	}
)

// RegisterDialect registers a custom or third-party [Dialect] under its
// normalized lowercase [Dialect.Name] so it can be resolved via [DialectByName].
func RegisterDialect(d Dialect) error {
	if d == nil {
		return fmt.Errorf("%w: dialect must not be nil", ErrUnknownDialect)
	}
	name := strings.ToLower(strings.TrimSpace(d.Name()))
	if name == "" {
		return fmt.Errorf("%w: dialect name must not be empty", ErrUnknownDialect)
	}
	dialectMu.Lock()
	defer dialectMu.Unlock()
	dialectRegistry[name] = d
	return nil
}

// DialectByName resolves a registered [Dialect] by name (case-insensitive).
// Built-in names include "postgres" (alias "postgresql").
func DialectByName(name string) (Dialect, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	dialectMu.RLock()
	d, ok := dialectRegistry[key]
	dialectMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownDialect, name)
	}
	return d, nil
}
