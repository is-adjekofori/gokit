# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed
- **Breaking:** Renamed the email delivery package from `mkit` to `mailkit` (`github.com/is-adjekofori/gokit/mailkit`) to free `mkit` for the migration kit.

### Added
- `mkit`: Vendor-agnostic declarative SQL migration toolkit (`Migrator`, fluent `*TableBuilder` / `*ColumnBuilder` / `*ForeignKeyBuilder`, `Collect`, upward-only editable YAML `Changelog` storage, defensive `RenameResolver` + `Diff`, `Apply`/`Replay`/`StepChangelog`, pluggable `Dialect` registry with `InferDialectFromDSN` / `DialectFromDSN`, offline `Preview` / `PreviewDir` rendering both UP and inferred DOWN SQL for a version, offline schema drift detection via `CheckDrift`/`CheckDriftDir`/`DriftReport`, and an on-the-fly `*sql.DB` `Runner` with canonical `MigrationsTableSchema` tracking rendered lazily on `Up`, strictly read-only `Status`/`CheckSync`/`CheckDBSync`, unified `ErrNoAppliedMigrations` on `Down`, plus `RunnerConfig.Models`, `Register`, and structured `*SyncError`).
- `mkit/postgres`: PostgreSQL `Dialect` subpackage (`postgres.New()` with `init()` registration under `"postgres"` / `"postgresql"`) rendering upward DDL and inferring downward (rollback) DDL.
- `cmd/mkit`: Interactive CLI (`init`, `generate`/`gen`/`diff`, `preview <version> [--down]`, `inspect`, `check` with optional `--db` and `--verbose`, `up`, `down`, `status`) with configurable YAML changelog directories, explicit or DSN-inferred dialect resolution, direct in-process DB execution via bundled pure-Go `pgx/v5/stdlib` for PostgreSQL (zero `driver_import` or Go toolchain needed), and optional project-driver harness fallback for custom drivers/dialects.

## [0.2.1] - 2026-12-16

### Fixed
- `hkit`: `DomainError2HTTPResponse` now passes the original `err` (rather than the unwrapped `*ekit.DomainError`) to response helpers so wrapped error context is preserved in logs while still surfacing safe user-facing details.

## [0.2.0] - 2026-12-04

### Added
- `dkit`: Driver-agnostic `database/sql` connection pool helper (`Open`, `DatabaseConfig`, `DefaultPingTimeout`) with startup ping verification, optional `InitQueries`, and convenience SQLite PRAGMA constants (`SQLiteForeignKeysOn`, `SQLiteJournalModeWAL`).
- `fkit`: Added `SetNullDefault()` on field types (including `ToOneReference`) to default unset fields to `NULL` without overwriting explicitly set values.

## [0.1.0] - 2026-11-30

### Added
- `ckit`: Cache interface (`Cacher`) with Redis (`NewRedisCache`) and in-memory mock (`NewMockCache`) implementations.
- `ekit`: Structured domain errors (`DomainError`, `ErrorD`, `Is`, `MergeErrors`) separating internal log context from user-facing details.
- `fkit`: Three-state typed fields (`unset` / `null` / `set`) for strings, numbers, booleans, enums, passwords, datetimes, and entity references.
- `hkit`: HTTP JSON read/write helpers (`HttpReadWriter`) and automatic `ekit.DomainError` to HTTP status mapping.
- `lkit`: Thin `log/slog` wrapper (`Logger` interface) with context-aware fields (`WithFields`).
- `mkit`: Email delivery (`Mailer` interface) with SMTP (`NewSMTPMailer`), development log (`NewLogMailer`), and template support.
- `rkit`: `sqlx` repository CRUD utilities, composable SQL `Filter` builder, joins, and optional `ckit` cache integration.
- `skit`: Typed environment variable getters (`GetStr`, `GetInt`, `GetBool`, `GetDuration`, `GetList`) with fallback defaults.
- `vkit`: Input validator collecting `fkit` field validation errors into structured `ekit` errors.

[Unreleased]: https://github.com/is-adjekofori/gokit/compare/v0.2.1...HEAD
[0.2.1]: https://github.com/is-adjekofori/gokit/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/is-adjekofori/gokit/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/is-adjekofori/gokit/releases/tag/v0.1.0
