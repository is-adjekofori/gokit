package mkit

import "errors"

var (
	// ErrInvalidSchema is returned when one or more models declare an invalid or
	// inconsistent table schema (for example: a missing table name, duplicate
	// table or column names, invalid column options, unknown foreign-key targets,
	// or circular table dependencies).
	ErrInvalidSchema = errors.New("mkit: invalid schema")

	// ErrNoChanges is returned by [Diff] when the previous and next schemas are
	// identical and no migration operations are needed.
	ErrNoChanges = errors.New("mkit: no schema changes")

	// ErrInvalidOperation is returned by [Apply], [Replay], or a [Dialect] when
	// a changelog operation is malformed or cannot be applied to the current
	// schema state (for example, a typo introduced when hand-editing a YAML
	// changelog).
	ErrInvalidOperation = errors.New("mkit: invalid operation")

	// ErrUnknownDialect is returned by [DialectByName] when no dialect is
	// registered under the requested name.
	ErrUnknownDialect = errors.New("mkit: unknown dialect")

	// ErrChecksumMismatch is returned by [Runner] when an already-applied YAML
	// changelog file differs from the SHA-256 checksum recorded in the database
	// tracking table.
	ErrChecksumMismatch = errors.New("mkit: changelog checksum mismatch")

	// ErrMissingChangelog is returned by [Runner] when a migration version
	// recorded in the database tracking table is missing from the configured
	// changelog filesystem.
	ErrMissingChangelog = errors.New("mkit: missing changelog file")

	// ErrMigrationFailed is returned by [Runner] when executing generated SQL
	// against the database fails.
	ErrMigrationFailed = errors.New("mkit: migration failed")
)
