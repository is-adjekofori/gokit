# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.3.0] - 2026-12-25

### Changed
- **Breaking:** Renamed the email delivery package from `mkit` to `mailkit` (`github.com/is-adjekofori/gokit/mailkit`) to free `mkit` for the migration kit.

### Added
- `mkit`: Vendor-agnostic, SQL-free declarative migration toolkit (`Migrator`, fluent `*TableBuilder` / `*ColumnBuilder` / `*ForeignKeyBuilder`, `Collect`, upward-only editable YAML `Changelog` storage, defensive `RenameResolver` + `Diff`, `Apply`/`Replay`/`StepChangelog`, stateless offline `Dialect` + `DialectByName`/`InferDialectFromDSN`/`DialectFromDSN`, live `Provider` contract + `RegisterProvider`/`OpenProvider`, offline `Preview`/`PreviewDir`, offline drift detection via `CheckDrift`/`CheckDriftDir`/`DriftReport`, and `Runner` with `RunnerConfig.Models`, `Register`, `CheckSync`, `CheckDBSync`, `ErrNoAppliedMigrations`, and structured `*SyncError`).
- `mkit/postgres`: PostgreSQL `Dialect` (`postgres.New()` with `init()` registration under `"postgres"` / `"postgresql"`) and SQL-driver-free `Provider` (`postgres.NewProvider(db)`) owning live transactional execution, read-only `LoadApplied`, and lazy atomic `mkit_migrations` table bootstrap.
- `cmd/mkit`: Interactive CLI (`init`, `generate`/`gen`/`diff`, `preview <version> [--down]`, `inspect`, `check` with optional `--db` and `--verbose`, `up`, `down`, `status`) with configurable YAML changelog directories, explicit or DSN-inferred dialect resolution, direct in-process PostgreSQL execution via bundled pure-Go `pgx/v5/stdlib`, and optional `--provider-import` harness fallback for custom third-party providers.
- `mwkit`: Zero-external-dependency `net/http` middleware toolkit (`Middlewares` container via `New(log, rw)`, `Middleware` type alias, `Chain`, `Compose`, `RequestID` + `RequestIDFromContext`, `Logger`, `Recover`, and spec-compliant `CORS`) integrated with `lkit` and `hkit`.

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

[Unreleased]: https://github.com/is-adjekofori/gokit/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/is-adjekofori/gokit/compare/v0.2.1...v0.3.0
[0.2.1]: https://github.com/is-adjekofori/gokit/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/is-adjekofori/gokit/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/is-adjekofori/gokit/releases/tag/v0.1.0
