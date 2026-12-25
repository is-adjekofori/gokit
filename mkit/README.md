# mkit (Migration Kit)

`mkit` is a declarative, vendor-agnostic SQL schema and migration toolkit for Go domain models.

Instead of hand-writing imperative migration scripts or maintaining a full ORM, each domain model describes only its **current** database table state in Go. `mkit` diffs your models against versioned, human-editable YAML changelogs, prompts interactively to disambiguate renames from drops, and renders/applies vendor SQL on the fly.

## How It Works

1. **Declare current state in Go** — Models implement `mkit.Migrator` (`Migrate(t *mkit.TableBuilder)`). Never write `Drop` or `Rename` steps in Go code.
2. **Generate upward YAML changelogs** — `mkit generate <name>` replays existing YAML changelogs to reconstruct the previous schema, diffs it against your models, asks interactively about potential table/column renames, and writes the next numbered `.yml` changelog.
3. **Review, edit, and preview offline** — Changelogs are readable, editable YAML files containing upward operations only. Use `mkit preview <version> [--down]` to inspect the rendered upward SQL and inferred rollback SQL without connecting to a database.
4. **Apply and verify on the fly** — Apply pending migrations or check for drift using the `mkit` CLI or by embedding `mkit.Runner` in your application. All SQL rendering, transactions, and migration-history tracking are completely isolated behind vendor `mkit.Provider` implementations.

### Package Layout

| Package                                                      | Responsibility                                                                                                                                                             |
| ------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `github.com/is-adjekofori/gokit/mkit`                        | Core schema builder, diff/replay engine, YAML store, drift detection, `Runner`, `Dialect`, and `Provider` contracts. Contains **zero** SQL or `database/sql` dependencies. |
| [`github.com/is-adjekofori/gokit/mkit/postgres`](./postgres) | PostgreSQL `Dialect` (offline SQL renderer) and SQL-driver-free `Provider` over standard `*sql.DB`.                                                                        |
| `github.com/is-adjekofori/gokit/cmd/mkit`                    | Developer CLI with built-in PostgreSQL execution (via bundled pure-Go `pgx/v5/stdlib`) and optional custom `--provider-import` support.                                    |

---

## Installation

Add `gokit` to your Go module:

```bash
go get github.com/is-adjekofori/gokit
```

Install the `mkit` CLI:

```bash
go install github.com/is-adjekofori/gokit/cmd/mkit@latest
```

---

## Quick Start

### 1. Initialize your project

Run `mkit init` at your repository root to create `mkit.config.yml` and your migrations directory:

```bash
mkit init --pkg ./internal/models --dsn-env DATABASE_URL
```

This creates `./migrations` and a starter `mkit.config.yml`:

```yaml
# mkit configuration — https://github.com/is-adjekofori/gokit
migrations_dir: ./migrations
numbering: sequential
packages:
  - ./internal/models
dsn_env: DATABASE_URL
```

### 2. Implement `mkit.Migrator` on your models

Define `Migrate(t *mkit.TableBuilder)` on any exported struct in a non-`main` package:

```go
package models

import (
	"time"

	"github.com/is-adjekofori/gokit/mkit"
)

type User struct {
	ID        int64
	Email     string
	Role      string
	CreatedAt time.Time
}

func (User) Migrate(t *mkit.TableBuilder) {
	t.TableName("users")
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.StringColumn("email").MaxLen(255).NotNull().Unique()
	t.EnumColumn("role", "member", "admin").NotNull().Default("'member'")
	t.DateTimeColumn("created_at").NotNull().Default("now()")
}

type Post struct {
	ID        int64
	UserID    int64
	Title     string
	Published bool
	CreatedAt time.Time
}

func (Post) Migrate(t *mkit.TableBuilder) {
	t.TableName("posts")
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.Int64Column("user_id").NotNull().
		References("users", "id").
		OnDelete(mkit.Cascade)
	t.StringColumn("title").MaxLen(200).NotNull()
	t.BoolColumn("published").NotNull().Default("false")
	t.DateTimeColumn("created_at").NotNull().Default("now()")

	t.Index("", "user_id", "published")
}
```

**Model discovery rules for the CLI:**

- The model must be an **exported struct** (`User`, not `user`).
- It must live in an importable **non-`main`** package inside your Go module.
- Both value receivers (`func (User) Migrate(...)`) and pointer receivers (`func (*User) Migrate(...)`) are discovered.
- Columns are **nullable by default** unless `.NotNull()` or `.PrimaryKey()` is called.

### 3. Inspect and generate your first changelog

Verify that `mkit` discovers your models and see the collected schema:

```bash
mkit inspect
```

Generate the first YAML changelog:

```bash
mkit generate initial_schema
# Created changelog: 0001_initial_schema.yml (3 operations)
```

This writes `migrations/0001_initial_schema.yml`:

```yaml
# Generated by mkit — upward-only declarative schema changelog.
# ...
version: 1
name: initial_schema
operations:
  - type: create_table
    table: users
    table_def:
      name: users
      columns:
        - name: id
          type: int64
          primary_key: true
          auto_increment: true
          not_null: true
        # ...
  - type: create_table
    table: posts
    table_def:
      # ...
  - type: create_index
    table: posts
    index:
      name: idx_posts_user_id_published
      columns:
        - user_id
        - published
```

### 4. Preview SQL offline

Inspect the exact SQL that will run for a specific version — no database connection required:

```bash
# Show UP SQL
mkit preview 0001 --dialect postgres

# Show both UP and inferred DOWN (rollback) SQL
mkit preview 0001 --dialect postgres --down
```

_(If you set `dialect: postgres` in `mkit.config.yml`, you can omit `--dialect postgres`.)_

### 5. Apply, check status, and roll back

Point `DATABASE_URL` (or pass `--dsn`) at your PostgreSQL database:

```bash
export DATABASE_URL="postgres://postgres:postgres@localhost:5432/myapp?sslmode=disable"

mkit status     # shows 0001_initial_schema as pending (read-only)
mkit up         # applies all pending changelogs in order
mkit status     # shows 0001_initial_schema as applied
mkit down       # rolls back the most recent migration (default: 1 step)
```

Because `cmd/mkit` bundles the pure-Go `pgx/v5/stdlib` driver, PostgreSQL `up`, `down`, `status`, and `check --db` work out of the box without any driver configuration.

---

## Declaring Schemas (`TableBuilder` API)

### Column Types

All column methods on `*mkit.TableBuilder` return a `*mkit.ColumnBuilder` for fluent chaining.

| Builder Method               | Canonical Type | PostgreSQL SQL        | Notes                                                                |
| ---------------------------- | -------------- | --------------------- | -------------------------------------------------------------------- |
| `StringColumn(name)`         | `string`       | `TEXT` / `VARCHAR(n)` | Use `.MaxLen(n)` for `VARCHAR(n)`                                    |
| `IntColumn(name)`            | `int`          | `INTEGER`             | Supports `.AutoIncrement()`                                          |
| `Int64Column(name)`          | `int64`        | `BIGINT`              | Supports `.AutoIncrement()`                                          |
| `Float64Column(name)`        | `float64`      | `DOUBLE PRECISION`    |                                                                      |
| `DecimalColumn(name, p, s)`  | `decimal`      | `NUMERIC(p, s)`       | Requires `p > 0`, `0 <= s <= p`                                      |
| `BoolColumn(name)`           | `bool`         | `BOOLEAN`             |                                                                      |
| `DateTimeColumn(name)`       | `datetime`     | `TIMESTAMPTZ`         | Timezone-aware timestamp                                             |
| `DateColumn(name)`           | `date`         | `DATE`                | Calendar date                                                        |
| `BytesColumn(name)`          | `bytes`        | `BYTEA`               | Binary data                                                          |
| `UUIDColumn(name)`           | `uuid`         | `UUID`                |                                                                      |
| `JSONColumn(name)`           | `json`         | `JSONB`               |                                                                      |
| `EnumColumn(name, vals...)`  | `enum`         | `TEXT` + `CHECK`      | Editable inside transactions; requires ≥ 1 unique value              |
| `CustomColumn(name, rawSQL)` | `custom`       | `<rawSQL>` verbatim   | Escape hatch for vendor-specific types (e.g. `INET`, `VECTOR(1536)`) |

### Column Modifiers (`*ColumnBuilder`)

```go
t.StringColumn("slug").
	MaxLen(120).
	NotNull().
	Unique().
	Index().
	Default("'untitled'").
	Check("char_length(slug) > 0")
```

- `.PrimaryKey()` — Marks the column as the table's primary key and implies `.NotNull()`.
- `.AutoIncrement()` — Identity/auto-increment column (`IntColumn` or `Int64Column` only). On PostgreSQL this renders `GENERATED BY DEFAULT AS IDENTITY` and cannot be combined with `.Default(...)`.
- `.NotNull()` — Marks the column `NOT NULL` (columns are nullable by default).
- `.Unique()` — Adds a single-column `UNIQUE` constraint (`uq_<table>_<col>`).
- `.Index()` — Adds a single-column non-unique index (`idx_<table>_<col>`).
- `.Default(expr)` — Raw SQL `DEFAULT` expression. String literals must include SQL single quotes (e.g. `"'active'"`), while SQL functions/keywords do not (e.g. `"now()"`, `"true"`, `"0"`).
- `.MaxLen(n)` — Maximum character length for `StringColumn` (`n > 0`).
- `.Check(expr)` — Column-level SQL `CHECK` expression.
- `.References(refTable, refColumn)` — Adds a foreign key from this column and returns a `*mkit.ForeignKeyBuilder`.

### Foreign Keys (`*ForeignKeyBuilder`)

Declare foreign keys inline via `.References(...)` or at the table level via `t.ForeignKey(column, refTable, refColumn)`:

```go
t.Int64Column("author_id").
	References("users", "id").
	OnDelete(mkit.SetNull).
	OnUpdate(mkit.Cascade).
	ConstraintName("fk_posts_author")
```

Available referential actions: `mkit.NoAction`, `mkit.Restrict`, `mkit.Cascade`, `mkit.SetNull`, `mkit.SetDefault`.

### Table-Level Constraints & Indexes

Passing an empty name (`""`) generates a deterministic default name:

```go
func (Membership) Migrate(t *mkit.TableBuilder) {
	t.TableName("memberships")
	t.Int64Column("org_id").NotNull().References("orgs", "id").OnDelete(mkit.Cascade)
	t.Int64Column("user_id").NotNull().References("users", "id").OnDelete(mkit.Cascade)
	t.IntColumn("seat_number").NotNull()
	t.StringColumn("invite_code").MaxLen(64)

	t.PrimaryKey("org_id", "user_id")                                 // composite PK (marks columns NOT NULL)
	t.Unique("", "org_id", "seat_number")                             // default: uq_memberships_org_id_seat_number
	t.Check("", "seat_number > 0")                                    // default: chk_memberships_1
	t.Index("", "user_id")                                            // default: idx_memberships_user_id
	t.UniqueIndex("uidx_memberships_invite", "org_id", "invite_code") // default if empty: uidx_<table>_<cols>
}
```

**Schema validation (`mkit.Collect`) guarantees:**

- Every foreign key references a registered table and existing column.
- Tables are topologically sorted (parents before children); self-referencing FKs are allowed, while multi-table FK cycles return `ErrInvalidSchema`.
- Column-level `.PrimaryKey()` and table-level `t.PrimaryKey(...)` cannot be mixed on the same table.
- Index names are unique across the entire schema.

---

## Evolving Schemas, Renames, and Editing YAML

### Interactive Rename Detection

Because Go models only declare their current state, removing column `full_name` and adding `display_name` is inherently ambiguous (was it a rename or a drop + add?).

Whenever `mkit generate` sees both removed and newly added table or column names, it asks interactively:

```text
Table "users": column "full_name" is no longer present, and new columns were found.
Was column "full_name" dropped or renamed?
  [0] Dropped (DROP COLUMN "full_name")
  [1] Renamed to "display_name"
Choice [0]: 1
```

In non-interactive scripts or CI, pass `--no-prompt` to skip prompts and treat unmatched removals as drops.

### Rules for Editing YAML Changelogs

Generated YAML files include a reminder header with these rules:

- **Before applying:** You may review and hand-edit the YAML file (for example, adjusting a default or constraint). `mkit` decodes YAML with strict field checking (`KnownFields`), so typos are caught immediately on load or replay.
- **After applying:** **Do not edit** a changelog that has already been applied to a database. `mkit` stores a SHA-256 checksum of each file's bytes and fails with `ErrChecksumMismatch` if an applied file is modified. Instead, update your Go model and run `mkit generate <name>` to create a new migration.
- **Keep models and changelogs aligned:** If a pre-apply edit changes the resulting schema, make the matching change in your Go `Migrator` model. Otherwise `mkit check` / `Runner.CheckSync` will report drift, and the next `mkit generate` will emit corrective operations.

### Numbering Styles

- `sequential` _(default)_ — `0001_init.yml`, `0002_add_posts.yml`. Clean and compact for solo projects and small teams.
- `timestamp` — `20261225033000_init.yml` (UTC `YYYYMMDDHHMMSS`). Helpful on larger teams to avoid version collisions across parallel feature branches.

Configure via `numbering: timestamp` in `mkit.config.yml` or `--numbering timestamp` on `mkit init` / `mkit generate`.

---

## Configuration (`mkit.config.yml`)

All fields are optional; CLI flags always override values from `mkit.config.yml`. Unknown YAML keys are rejected to catch typos early.

```yaml
# Explicit dialect/provider name (e.g. "postgres").
# Required for offline "mkit preview"; optional for DB commands when inferable from DSN.
dialect: postgres

# Optional Go import path for a third-party mkit.Provider package.
# Omit for built-in PostgreSQL support.
# provider_import: github.com/acme/mkit-sqlite

# Directory storing numbered YAML changelogs (default: ./migrations).
migrations_dir: ./migrations

# File prefix style: "sequential" (default) or "timestamp".
numbering: sequential

# Go package patterns scanned for exported mkit.Migrator structs (default: ["."]).
packages:
  - ./internal/models
  - ./internal/billing/models

# Environment variable holding the database DSN (overridable via --dsn).
dsn_env: DATABASE_URL
```

### Dialect Resolution

`mkit` never silently falls back to a default database engine. For database commands (`up`, `down`, `status`, `check --db`), the dialect/provider is resolved in this order:

1. `--dialect` CLI flag
2. `dialect` in `mkit.config.yml`
3. Inferred from `--dsn` / `dsn_env`:
   - `postgres://`, `postgresql://` → `postgres`
   - `sqlite://`, `sqlite3://`, `file:`, `:memory:`, `*.db`, `*.sqlite`, `*.sqlite3` → `sqlite`
   - `mysql://`, `@tcp(`, `@unix(` → `mysql`

Raw DSNs are never printed in error messages or written to temporary harness files (they are passed strictly via environment variables when a custom provider harness is used).

---

## CLI Reference (`cmd/mkit`)

| Command                  | Purpose                                                                          | Touches DB?      | Runs Go models? |
| ------------------------ | -------------------------------------------------------------------------------- | ---------------- | --------------- |
| `mkit init`              | Create `mkit.config.yml` and migrations directory                                | No               | No              |
| `mkit inspect`           | List discovered `Migrator` models and print collected schema YAML                | No               | Yes             |
| `mkit generate <name>`   | Diff models against changelogs and write next YAML file (aliases: `gen`, `diff`) | No               | Yes             |
| `mkit preview <version>` | Print rendered UP SQL (`--down` also prints inferred DOWN SQL)                   | No               | No              |
| `mkit check`             | Verify Go models match stored YAML changelogs (non-zero exit on drift)           | Only with `--db` | Yes             |
| `mkit up`                | Apply pending YAML changelogs (`--steps N` to limit)                             | Yes              | No              |
| `mkit down [steps]`      | Roll back last `N` applied migrations (default `1`)                              | Yes              | No              |
| `mkit status`            | Print `VERSION / NAME / STATE / APPLIED AT` table                                | Yes (read-only)  | No              |

### Common CLI Workflows

```bash
# Preview what a new migration would contain without writing a file
mkit generate add_user_bio --dry-run

# CI check: fail if Go models drifted from YAML changelogs (no DB required)
mkit check --verbose

# Full sync check against a live database (DB <-> Changelogs AND Changelogs <-> Models)
mkit check --db --dsn "$DATABASE_URL"

# Apply only the next 1 pending migration
mkit up --steps 1

# Roll back the last 2 migrations
mkit down 2

# Use a non-default config file or migrations directory
mkit status --config ./configs/mkit.yml --dir ./db/migrations
```

### Read-Only Safety & Lazy Tracking Table

- `mkit status`, `mkit check --db`, `mkit down`, and `mkit up` (when 0 migrations are pending) are strictly read-only and **never** create a tracking table in an empty database.
- `mkit status` on a fresh database simply reports all YAML changelogs as `pending`.
- `mkit down` when 0 migrations are applied fails with `ErrNoAppliedMigrations`.
- The PostgreSQL provider lazily creates its internal `"mkit_migrations"` table inside the **same transaction** as the first pending migration applied by `up`.

---

## Programmatic Go API

You can embed YAML changelogs directly in your application binary with `//go:embed` and run migrations or startup integrity checks via `mkit.Runner`.

### Running Migrations & Startup Sync Checks

```go
package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"log"

	"github.com/is-adjekofori/gokit/mkit"
	"github.com/is-adjekofori/gokit/mkit/postgres"
	_ "github.com/jackc/pgx/v5/stdlib"

	"myapp/internal/models"
)

//go:embed migrations/*.yml
var migrationsFS embed.FS

func main() {
	ctx := context.Background()

	db, err := sql.Open("pgx", "postgres://postgres:postgres@localhost:5432/myapp?sslmode=disable")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// 1. Wrap your *sql.DB in the PostgreSQL provider (driver-agnostic).
	provider, err := postgres.NewProvider(db)
	if err != nil {
		log.Fatal(err)
	}

	// 2. Point Runner at the embedded migrations directory.
	migFS, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		log.Fatal(err)
	}

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		Provider: provider,
		FS:       migFS,
		Models: []mkit.Migrator{
			models.User{},
			models.Post{},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	// You can also register additional models later:
	// runner.Register(models.Comment{})

	// 3. Apply all pending migrations (or use runner.UpN(ctx, 1) / runner.Down(ctx, 1)).
	applied, err := runner.Up(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range applied {
		log.Printf("applied %s_%s (%d statements)", m.Version, m.Name, len(m.Statements))
	}

	// 4. Verify DB, YAML changelogs, and Go models are all in sync.
	//    Use runner.CheckDBSync(ctx) if you only want to verify DB <-> changelogs.
	if err := runner.CheckSync(ctx); err != nil {
		var syncErr *mkit.SyncError
		if errors.As(err, &syncErr) {
			log.Printf("pending=%d drift=%v", len(syncErr.Pending), syncErr.Drift.HasDrift())
		}
		if errors.Is(err, mkit.ErrPendingMigrations) {
			log.Fatal("database has unapplied migrations")
		}
		log.Fatal(err)
	}
}
```

### Offline Drift Test in `go test`

Catch ungenerated model changes or out-of-sync hand-edited YAML files right inside `go test ./...` — no database needed:

```go
package models_test

import (
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
	"myapp/internal/models"
)

func TestMigrationsInSync(t *testing.T) {
	report, err := mkit.CheckDriftDir("../../migrations",
		models.User{},
		models.Post{},
	)
	if err != nil {
		t.Fatalf("check schema drift: %v", err)
	}
	if err := report.Err(); err != nil {
		t.Fatalf("models drifted from YAML changelogs:\n%v", err)
	}
}
```

### Offline SQL Preview & Low-Level Primitives

- `mkit.Preview(migFS, postgres.New(), "0001")` / `mkit.PreviewDir("./migrations", postgres.New(), "0001")` / `runner.Preview("0001")` — Returns `*mkit.MigrationPreview` containing both `.Up` and `.Down` SQL slices without opening a DB connection.
- `mkit.Collect(models...)` — Validates and normalizes `Migrator` models into a `*mkit.Schema`.
- `mkit.Diff(prev, next, resolver)` — Produces an upward `*mkit.Changelog` (pass `mkit.NewPromptResolver(os.Stdin, os.Stdout)` for interactive rename resolution or `nil` for non-interactive drops).
- `mkit.Apply(base, cl)` / `mkit.Replay(changelogs...)` — Applies changelogs in memory to validate or reconstruct schema state.
- `mkit.Generate(dir, name, models, resolver, opts)` — Programmatic equivalent of `mkit generate`.

---

## Extending `mkit`: Custom Dialects & Providers

`mkit` separates database integration into two clean interfaces:

- **`mkit.Dialect`** (offline, stateless):

  ```go
  type Dialect interface {
      Name() string
      RenderUp(cl *Changelog, prev *Schema) ([]string, error)
      RenderDown(cl *Changelog, prev *Schema) ([]string, error)
  }
  ```

  Register a dialect with `mkit.RegisterDialect(d, aliases...)` so `mkit.DialectByName` and `mkit.DialectFromDSN` can resolve it.

- **`mkit.Provider`** (live execution + applied history persistence):
  ```go
  type Provider interface {
      Dialect
      LoadApplied(ctx context.Context) ([]AppliedRecord, error)
      ApplyUp(ctx context.Context, cl *Changelog, prev *Schema, record AppliedRecord) ([]string, error)
      ApplyDown(ctx context.Context, cl *Changelog, prev *Schema, version string) ([]string, error)
  }
  ```
  Providers completely own connections, transactions, and how/where applied migration records are stored. Core `mkit` never constructs SQL or touches `database/sql`.

To use a custom third-party provider with the `mkit` CLI:

1. Register a `mkit.ProviderConstructor` inside your provider package's `init()`:
   ```go
   func init() {
       _ = mkit.RegisterProvider("sqlite", openSQLiteProvider, "sqlite3")
   }
   ```
2. Pass `--provider-import` (or set `provider_import` in `mkit.config.yml`):
   ```bash
   mkit up --provider-import github.com/acme/mkit-sqlite --dsn ./app.db
   ```
   When `provider_import` is set, `cmd/mkit` runs an ephemeral harness inside your Go module that blank-imports your provider package and opens it via `mkit.OpenProvider`.

---

## Error Reference

All exported errors can be checked with `errors.Is`:

| Error Sentinel           | When It Occurs                                                                                                                                                                    |
| ------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ErrInvalidSchema`       | Invalid `Migrator` declaration (missing table name, duplicate columns/indexes, unknown FK target, circular FK dependency) or `Runner.CheckSync` called with no registered models. |
| `ErrNoChanges`           | `Diff` or `Generate` found no schema differences between existing changelogs and models.                                                                                          |
| `ErrInvalidOperation`    | Malformed YAML changelog, invalid hand-edited operation during `Apply`/`Replay`, invalid step count (`<= 0`), or unsupported column/operation option.                             |
| `ErrUnknownDialect`      | Dialect name not registered or cannot be inferred from the DSN.                                                                                                                   |
| `ErrUnknownProvider`     | Provider name not registered when calling `OpenProvider`.                                                                                                                         |
| `ErrChecksumMismatch`    | An already-applied YAML changelog was modified on disk after execution.                                                                                                           |
| `ErrMissingChangelog`    | Requested version does not exist in `Preview`, or a version recorded in the DB is missing from the changelog filesystem.                                                          |
| `ErrNoAppliedMigrations` | `Runner.Down` called when zero migrations have been applied.                                                                                                                      |
| `ErrMigrationFailed`     | Provider failed while executing DDL, committing a transaction, querying history, or detected out-of-order applied history.                                                        |
| `ErrNotSynced`           | Always wrapped by `*SyncError` returned from `Runner.CheckSync` / `Runner.CheckDBSync`.                                                                                           |
| `ErrPendingMigrations`   | Wrapped by `*SyncError` when unapplied YAML changelogs exist.                                                                                                                     |
| `ErrSchemaDrift`         | Returned by `DriftReport.Err()` and wrapped by `*SyncError` when Go models differ from replayed YAML changelogs.                                                                  |
