package mkit

import (
	"fmt"
	"strings"
	"sync"
)

// Dialect defines the vendor-specific SQL contract implemented for each
// supported database engine.
//
// Vendor implementations live in dedicated subpackages (for example,
// github.com/is-adjekofori/gokit/mkit/postgres) and translate vendor-neutral
// [Changelog] operations into executable upward SQL while inferring downward
// (rollback) SQL from the prior schema state.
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
	// TableExistsQuery returns a read-only SQL query and bind arguments that
	// yields a single boolean row (or 0/1 integer) indicating whether tableName
	// exists in the current database/schema.
	TableExistsQuery(tableName string) (query string, args []any)
	// RenderUp translates an upward Changelog into vendor-specific SQL
	// statements given the schema state prior to applying cl.
	RenderUp(cl *Changelog, prev *Schema) ([]string, error)
	// RenderDown infers and renders the reverse (rollback) SQL statements for
	// an upward Changelog given the schema state prior to applying cl.
	RenderDown(cl *Changelog, prev *Schema) ([]string, error)
}

var (
	dialectMu       sync.RWMutex
	dialectRegistry = map[string]Dialect{}
)

// RegisterDialect registers a [Dialect] under its normalized lowercase
// [Dialect.Name] plus any optional aliases (for example, "postgresql") so it
// can be resolved via [DialectByName] or [DialectFromDSN].
func RegisterDialect(d Dialect, aliases ...string) error {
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
	for _, alias := range aliases {
		if key := strings.ToLower(strings.TrimSpace(alias)); key != "" {
			dialectRegistry[key] = d
		}
	}
	return nil
}

// DialectByName resolves a registered [Dialect] by name (case-insensitive).
// Dialect subpackages (such as mkit/postgres) register themselves in init when
// imported.
func DialectByName(name string) (Dialect, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, fmt.Errorf("%w: dialect name is required", ErrUnknownDialect)
	}
	dialectMu.RLock()
	d, ok := dialectRegistry[key]
	dialectMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q (is the dialect package imported?)", ErrUnknownDialect, name)
	}
	return d, nil
}

// InferDialectFromDSN inspects an explicit DSN cue (such as a URL scheme or
// SQLite file path) and returns the canonical dialect name ("postgres",
// "sqlite", or "mysql"). It never falls back to a silent default and never
// includes the raw DSN in error messages.
func InferDialectFromDSN(dsn string) (string, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty DSN (specify an explicit dialect or DSN)", ErrUnknownDialect)
	}
	lower := strings.ToLower(trimmed)

	switch {
	case strings.HasPrefix(lower, "postgres://"), strings.HasPrefix(lower, "postgresql://"):
		return "postgres", nil
	case strings.HasPrefix(lower, "sqlite://"), strings.HasPrefix(lower, "sqlite3://"),
		strings.HasPrefix(lower, "file:"), lower == ":memory:":
		return "sqlite", nil
	case strings.HasPrefix(lower, "mysql://"),
		strings.Contains(lower, "@tcp("), strings.Contains(lower, "@unix("):
		return "mysql", nil
	}

	// Check SQLite file extensions ignoring optional query parameters (e.g. app.db?_fk=1).
	pathPart, _, _ := strings.Cut(lower, "?")
	if strings.HasSuffix(pathPart, ".db") || strings.HasSuffix(pathPart, ".sqlite") || strings.HasSuffix(pathPart, ".sqlite3") {
		return "sqlite", nil
	}

	return "", fmt.Errorf("%w: cannot infer dialect from DSN (specify an explicit dialect)", ErrUnknownDialect)
}

// DialectFromDSN infers the dialect name from dsn via [InferDialectFromDSN]
// and resolves the registered [Dialect] via [DialectByName].
func DialectFromDSN(dsn string) (Dialect, error) {
	name, err := InferDialectFromDSN(dsn)
	if err != nil {
		return nil, err
	}
	return DialectByName(name)
}
