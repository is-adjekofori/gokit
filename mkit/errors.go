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

	// ErrUnknownProvider is returned by [RegisterProvider] or [OpenProvider]
	// when no provider is registered under the requested name.
	ErrUnknownProvider = errors.New("mkit: unknown provider")

	// ErrChecksumMismatch is returned by [Runner] when an already-applied YAML
	// changelog file differs from the SHA-256 checksum recorded by the
	// [Provider].
	ErrChecksumMismatch = errors.New("mkit: changelog checksum mismatch")

	// ErrMissingChangelog is returned when a requested changelog version does
	// not exist in the changelog filesystem (for example, during [Preview]), or
	// when a migration version recorded by the [Provider] is missing from the
	// configured changelog filesystem.
	ErrMissingChangelog = errors.New("mkit: missing changelog file")

	// ErrNoAppliedMigrations is returned by [Runner.Down] when no migrations
	// have been applied according to the [Provider].
	ErrNoAppliedMigrations = errors.New("mkit: no applied migrations")

	// ErrMigrationFailed is returned when executing a migration or querying
	// applied migration history via a [Provider] fails.
	ErrMigrationFailed = errors.New("mkit: migration failed")

	// ErrNotSynced is wrapped by [*SyncError] when [Runner.CheckSync] or
	// [Runner.CheckDBSync] detects any discrepancy across the [Provider]
	// history, stored YAML changelogs, or registered Go models.
	ErrNotSynced = errors.New("mkit: schema and migrations are not synced")

	// ErrPendingMigrations is wrapped by [*SyncError] when one or more stored
	// YAML changelogs have not yet been applied to the database.
	ErrPendingMigrations = errors.New("mkit: pending unapplied migrations")

	// ErrSchemaDrift is returned by [DriftReport.Err] and wrapped by [*SyncError]
	// when registered Go [Migrator] models differ from the schema replayed from
	// stored YAML changelogs.
	ErrSchemaDrift = errors.New("mkit: schema drift detected between changelogs and models")
)
