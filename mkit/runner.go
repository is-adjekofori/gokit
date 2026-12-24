package mkit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
)

// DefaultMigrationsTable is the default database table name used by [Runner]
// to record applied migration versions and checksums.
const DefaultMigrationsTable = "mkit_migrations"

// MigrationsTableSchema returns the canonical [*Table] definition for mkit's
// migration tracking table. If tableName is empty, [DefaultMigrationsTable] is
// used. [Runner] renders this table through [Dialect.RenderUp] lazily when
// applying the first pending migration to a fresh database so mkit remains the
// single source of truth for the tracking table's columns and types across all
// dialects.
func MigrationsTableSchema(tableName string) *Table {
	name := strings.TrimSpace(tableName)
	if name == "" {
		name = DefaultMigrationsTable
	}
	tb := &TableBuilder{}
	tb.TableName(name)
	tb.StringColumn("version").MaxLen(255).PrimaryKey().NotNull()
	tb.StringColumn("name").MaxLen(255).NotNull()
	tb.StringColumn("checksum").MaxLen(128).NotNull()
	tb.DateTimeColumn("applied_at").NotNull()
	tbl, err := tb.build()
	if err != nil {
		panic(fmt.Sprintf("mkit: invalid canonical migrations table schema: %v", err))
	}
	return tbl
}

// RunnerConfig configures a [Runner] that applies and rolls back YAML
// changelogs by generating vendor-specific SQL on the fly.
type RunnerConfig struct {
	// DB is the target database connection pool (for example, opened via dkit.Open).
	DB *sql.DB
	// FS provides the numbered YAML changelog files (for example, os.DirFS or an embed.FS).
	FS fs.FS
	// Dialect renders upward and inferred downward SQL (required; for example,
	// postgres.New() from github.com/is-adjekofori/gokit/mkit/postgres).
	Dialect Dialect
	// TableName overrides the version-tracking table name. Defaults to [DefaultMigrationsTable].
	TableName string
	// Models is an optional initial list of domain models implementing [Migrator]
	// used by [Runner.CheckSync]. Additional models may be registered later via
	// [Runner.Register].
	Models []Migrator
}

// MigrationState describes the status of a migration reported by [Runner.Status].
type MigrationState string

const (
	StateApplied          MigrationState = "applied"
	StatePending          MigrationState = "pending"
	StateChecksumMismatch MigrationState = "checksum_mismatch"
	StateMissingFile      MigrationState = "missing_file"
)

// AppliedMigration describes a migration that was applied by [Runner.Up] /
// [Runner.UpN] or rolled back by [Runner.Down].
type AppliedMigration struct {
	Version    string
	Name       string
	Checksum   string
	Statements []string
}

// MigrationStatus describes a migration's state in [Runner.Status].
type MigrationStatus struct {
	Version   string
	Name      string
	State     MigrationState
	AppliedAt *time.Time
}

// Runner executes YAML changelogs against a [sql.DB] by rendering upward and
// inferred downward SQL on the fly via a [Dialect], tracking applied versions
// and SHA-256 checksums in a database table.
type Runner struct {
	db        *sql.DB
	fsys      fs.FS
	dialect   Dialect
	tableName string
	models    []Migrator
}

// NewRunner validates cfg and returns a ready-to-use [Runner].
func NewRunner(cfg RunnerConfig) (*Runner, error) {
	if cfg.DB == nil {
		return nil, errors.New("mkit: nil database handle")
	}
	if cfg.FS == nil {
		return nil, errors.New("mkit: nil changelog filesystem")
	}
	if cfg.Dialect == nil {
		return nil, errors.New("mkit: nil dialect (pass an explicit Dialect such as postgres.New())")
	}
	tableName := strings.TrimSpace(cfg.TableName)
	if tableName == "" {
		tableName = DefaultMigrationsTable
	}
	return &Runner{
		db:        cfg.DB,
		fsys:      cfg.FS,
		dialect:   cfg.Dialect,
		tableName: tableName,
		models:    slices.Clone(cfg.Models),
	}, nil
}

// Register appends one or more domain models implementing [Migrator] to the
// runner for schema drift checks performed by [Runner.CheckSync]. It returns r
// so calls can be chained during application setup.
func (r *Runner) Register(models ...Migrator) *Runner {
	r.models = append(r.models, models...)
	return r
}

// Up applies all pending YAML changelogs in version order. Each migration's
// SQL is generated on the fly via [Dialect.RenderUp] and executed together
// with its tracking-table insert inside a single database transaction.
func (r *Runner) Up(ctx context.Context) ([]AppliedMigration, error) {
	return r.up(ctx, -1)
}

// UpN applies at most steps pending YAML changelogs in version order.
func (r *Runner) UpN(ctx context.Context, steps int) ([]AppliedMigration, error) {
	if steps <= 0 {
		return nil, fmt.Errorf("%w: steps must be greater than 0", ErrInvalidOperation)
	}
	return r.up(ctx, steps)
}

func (r *Runner) up(ctx context.Context, limit int) ([]AppliedMigration, error) {
	files, appliedCount, tableExists, err := r.loadVerifiedHistory(ctx)
	if err != nil {
		return nil, err
	}
	if appliedCount >= len(files) {
		return nil, nil
	}

	// Reconstruct the schema state after all currently-applied migrations.
	schema := &Schema{Version: SchemaVersion}
	for i := range appliedCount {
		schema, err = Apply(schema, files[i].Changelog)
		if err != nil {
			return nil, fmt.Errorf("mkit: replay applied version %q (%s): %w", files[i].Version, files[i].Name, err)
		}
	}

	var applied []AppliedMigration
	for i := appliedCount; i < len(files); i++ {
		if limit > 0 && len(applied) >= limit {
			break
		}
		f := files[i]

		var bootstrapStmts []string
		if !tableExists {
			bootstrapStmts, err = r.renderCreateTrackingTable()
			if err != nil {
				return applied, fmt.Errorf("mkit: render tracking table %q: %w", r.tableName, err)
			}
		}

		stmts, err := r.dialect.RenderUp(f.Changelog, schema)
		if err != nil {
			return applied, fmt.Errorf("mkit: render up %s (%s): %w", f.Version, f.Name, err)
		}
		nextSchema, err := Apply(schema, f.Changelog)
		if err != nil {
			return applied, fmt.Errorf("mkit: validate %s (%s): %w", f.Version, f.Name, err)
		}

		if err := r.execUpTx(ctx, f, bootstrapStmts, stmts); err != nil {
			return applied, err
		}

		tableExists = true
		schema = nextSchema
		applied = append(applied, AppliedMigration{
			Version:    f.Version,
			Name:       f.Name,
			Checksum:   f.Checksum,
			Statements: stmts,
		})
	}

	return applied, nil
}

// Down rolls back the last steps applied migrations in reverse order. For each
// migration, downward SQL is inferred on the fly via [Dialect.RenderDown] using
// the schema state immediately preceding that migration, and executed together
// with the tracking-table delete inside a single database transaction.
//
// If no migrations have been applied (whether the tracking table does not yet
// exist or contains zero rows), Down returns [ErrNoAppliedMigrations] without
// mutating the database.
func (r *Runner) Down(ctx context.Context, steps int) ([]AppliedMigration, error) {
	if steps <= 0 {
		return nil, fmt.Errorf("%w: steps must be greater than 0", ErrInvalidOperation)
	}

	files, appliedCount, _, err := r.loadVerifiedHistory(ctx)
	if err != nil {
		return nil, err
	}
	if appliedCount == 0 {
		return nil, fmt.Errorf("%w: nothing to roll back", ErrNoAppliedMigrations)
	}

	// Replay applied migrations while capturing the schema state before each step.
	prevSchemas := make([]*Schema, appliedCount)
	schema := &Schema{Version: SchemaVersion}
	for i := range appliedCount {
		prevSchemas[i] = cloneSchema(schema)
		schema, err = Apply(schema, files[i].Changelog)
		if err != nil {
			return nil, fmt.Errorf("mkit: replay applied version %q (%s): %w", files[i].Version, files[i].Name, err)
		}
	}

	count := min(steps, appliedCount)
	var rolledBack []AppliedMigration
	for i := appliedCount - 1; i >= appliedCount-count; i-- {
		f := files[i]
		stmts, err := r.dialect.RenderDown(f.Changelog, prevSchemas[i])
		if err != nil {
			return rolledBack, fmt.Errorf("mkit: render down %s (%s): %w", f.Version, f.Name, err)
		}
		if err := r.execDownTx(ctx, f, stmts); err != nil {
			return rolledBack, err
		}
		rolledBack = append(rolledBack, AppliedMigration{
			Version:    f.Version,
			Name:       f.Name,
			Checksum:   f.Checksum,
			Statements: stmts,
		})
	}

	return rolledBack, nil
}

// Status returns the current status of every changelog file in FS and any
// recorded rows in the database tracking table (including checksum mismatches
// and missing files).
//
// Status is strictly read-only: if the tracking table does not yet exist, it is
// not created and all changelog files in FS are reported as [StatePending].
func (r *Runner) Status(ctx context.Context) ([]MigrationStatus, error) {
	files, err := LoadChangelogs(r.fsys)
	if err != nil {
		return nil, err
	}
	appliedRows, _, err := r.loadAppliedRowsIfExists(ctx)
	if err != nil {
		return nil, err
	}

	appliedByVer := make(map[string]appliedRow, len(appliedRows))
	for _, row := range appliedRows {
		appliedByVer[row.version] = row
	}

	statuses := make([]MigrationStatus, 0, len(files)+len(appliedRows))
	seenFiles := make(map[string]struct{}, len(files))

	for _, f := range files {
		seenFiles[f.Version] = struct{}{}
		row, ok := appliedByVer[f.Version]
		if !ok {
			statuses = append(statuses, MigrationStatus{
				Version: f.Version,
				Name:    f.Name,
				State:   StatePending,
			})
			continue
		}
		t := row.appliedAt
		state := StateApplied
		if row.checksum != f.Checksum {
			state = StateChecksumMismatch
		}
		statuses = append(statuses, MigrationStatus{
			Version:   f.Version,
			Name:      f.Name,
			State:     state,
			AppliedAt: &t,
		})
	}

	for _, row := range appliedRows {
		if _, ok := seenFiles[row.version]; ok {
			continue
		}
		t := row.appliedAt
		statuses = append(statuses, MigrationStatus{
			Version:   row.version,
			Name:      row.name,
			State:     StateMissingFile,
			AppliedAt: &t,
		})
	}

	slices.SortFunc(statuses, func(a, b MigrationStatus) int {
		return compareVersions(a.Version, b.Version)
	})
	return statuses, nil
}

// Preview renders both the upward and inferred downward SQL statements for the
// given changelog version from the runner's changelog filesystem using its
// configured [Dialect]. Preview is completely offline and never queries or
// mutates the database. Returns an error wrapping [ErrMissingChangelog] if
// version does not exist.
func (r *Runner) Preview(version string) (*MigrationPreview, error) {
	return Preview(r.fsys, r.dialect, version)
}

// ---------- internal DB & verification helpers ----------

type appliedRow struct {
	version   string
	name      string
	checksum  string
	appliedAt time.Time
}

func (r *Runner) renderCreateTrackingTable() ([]string, error) {
	tbl := MigrationsTableSchema(r.tableName)
	cl := &Changelog{
		Version: ChangelogVersion,
		Operations: []Operation{{
			Type:     OpCreateTable,
			Table:    tbl.Name,
			TableDef: tbl,
		}},
	}
	stmts, err := r.dialect.RenderUp(cl, &Schema{Version: SchemaVersion})
	if err != nil {
		return nil, err
	}
	if len(stmts) == 0 {
		return nil, fmt.Errorf("%w: dialect %q produced no SQL for tracking table %q", ErrMigrationFailed, r.dialect.Name(), r.tableName)
	}
	return stmts, nil
}

func (r *Runner) loadAppliedRowsIfExists(ctx context.Context) ([]appliedRow, bool, error) {
	query, args := r.dialect.TableExistsQuery(r.tableName)
	var exists bool
	if err := r.db.QueryRowContext(ctx, query, args...).Scan(&exists); err != nil {
		return nil, false, fmt.Errorf("%w: check tracking table %q: %v", ErrMigrationFailed, r.tableName, err)
	}
	if !exists {
		return nil, false, nil
	}
	rows, err := r.loadAppliedRows(ctx)
	if err != nil {
		return nil, true, err
	}
	return rows, true, nil
}

func (r *Runner) loadAppliedRows(ctx context.Context) ([]appliedRow, error) {
	tblQ := r.dialect.QuoteIdent(r.tableName)
	query := fmt.Sprintf("SELECT %s, %s, %s, %s FROM %s ORDER BY %s ASC",
		r.dialect.QuoteIdent("version"),
		r.dialect.QuoteIdent("name"),
		r.dialect.QuoteIdent("checksum"),
		r.dialect.QuoteIdent("applied_at"),
		tblQ,
		r.dialect.QuoteIdent("version"),
	)

	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("%w: query tracking table %q: %v", ErrMigrationFailed, r.tableName, err)
	}
	defer rows.Close()

	var out []appliedRow
	for rows.Next() {
		var row appliedRow
		var rawTime any
		if err := rows.Scan(&row.version, &row.name, &row.checksum, &rawTime); err != nil {
			return nil, fmt.Errorf("%w: scan tracking row: %v", ErrMigrationFailed, err)
		}
		t, err := parseAppliedTime(rawTime)
		if err != nil {
			return nil, fmt.Errorf("%w: parse applied_at for version %q: %v", ErrMigrationFailed, row.version, err)
		}
		row.appliedAt = t
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: iterate tracking rows: %v", ErrMigrationFailed, err)
	}

	slices.SortFunc(out, func(a, b appliedRow) int {
		return compareVersions(a.version, b.version)
	})
	return out, nil
}

func (r *Runner) loadVerifiedHistory(ctx context.Context) (files []*ChangelogFile, appliedCount int, tableExists bool, err error) {
	files, err = LoadChangelogs(r.fsys)
	if err != nil {
		return nil, 0, false, err
	}
	appliedRows, tableExists, err := r.loadAppliedRowsIfExists(ctx)
	if err != nil {
		return nil, 0, tableExists, err
	}

	filesByVer := make(map[string]*ChangelogFile, len(files))
	for _, f := range files {
		filesByVer[f.Version] = f
	}

	appliedByVer := make(map[string]appliedRow, len(appliedRows))
	for _, row := range appliedRows {
		f, ok := filesByVer[row.version]
		if !ok {
			return nil, 0, tableExists, fmt.Errorf("%w: applied version %q (%s) is not present in changelog filesystem", ErrMissingChangelog, row.version, row.name)
		}
		if f.Checksum != row.checksum {
			return nil, 0, tableExists, fmt.Errorf("%w: version %q (%s) changed after being applied", ErrChecksumMismatch, row.version, row.name)
		}
		appliedByVer[row.version] = row
	}

	// Ensure applied migrations form a clean contiguous prefix of files so
	// state replay matches the database history without gaps.
	sawPending := false
	for _, f := range files {
		if _, applied := appliedByVer[f.Version]; applied {
			if sawPending {
				return nil, 0, tableExists, fmt.Errorf("%w: out-of-order migration history: applied version %q appears after a pending migration", ErrMigrationFailed, f.Version)
			}
			appliedCount++
		} else {
			sawPending = true
		}
	}

	return files, appliedCount, tableExists, nil
}

func (r *Runner) execUpTx(ctx context.Context, f *ChangelogFile, bootstrapStmts, stmts []string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: begin tx for %s (%s): %v", ErrMigrationFailed, f.Version, f.Name, err)
	}
	defer func() { _ = tx.Rollback() }()

	for i, stmt := range bootstrapStmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%w: create tracking table %q statement #%d: %v\nSQL:\n%s", ErrMigrationFailed, r.tableName, i+1, err, stmt)
		}
	}

	for i, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%w: apply %s (%s) statement #%d: %v\nSQL:\n%s", ErrMigrationFailed, f.Version, f.Name, i+1, err, stmt)
		}
	}

	insertSQL := fmt.Sprintf("INSERT INTO %s (%s, %s, %s, %s) VALUES (%s, %s, %s, %s)",
		r.dialect.QuoteIdent(r.tableName),
		r.dialect.QuoteIdent("version"),
		r.dialect.QuoteIdent("name"),
		r.dialect.QuoteIdent("checksum"),
		r.dialect.QuoteIdent("applied_at"),
		r.dialect.Placeholder(1),
		r.dialect.Placeholder(2),
		r.dialect.Placeholder(3),
		r.dialect.Placeholder(4),
	)
	if _, err := tx.ExecContext(ctx, insertSQL, f.Version, f.Name, f.Checksum, time.Now().UTC()); err != nil {
		return fmt.Errorf("%w: record version %s (%s): %v", ErrMigrationFailed, f.Version, f.Name, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit %s (%s): %v", ErrMigrationFailed, f.Version, f.Name, err)
	}
	return nil
}

func (r *Runner) execDownTx(ctx context.Context, f *ChangelogFile, stmts []string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: begin rollback tx for %s (%s): %v", ErrMigrationFailed, f.Version, f.Name, err)
	}
	defer func() { _ = tx.Rollback() }()

	for i, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%w: rollback %s (%s) statement #%d: %v\nSQL:\n%s", ErrMigrationFailed, f.Version, f.Name, i+1, err, stmt)
		}
	}

	deleteSQL := fmt.Sprintf("DELETE FROM %s WHERE %s = %s",
		r.dialect.QuoteIdent(r.tableName),
		r.dialect.QuoteIdent("version"),
		r.dialect.Placeholder(1),
	)
	if _, err := tx.ExecContext(ctx, deleteSQL, f.Version); err != nil {
		return fmt.Errorf("%w: delete tracking row for %s (%s): %v", ErrMigrationFailed, f.Version, f.Name, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit rollback %s (%s): %v", ErrMigrationFailed, f.Version, f.Name, err)
	}
	return nil
}

var appliedTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999+00:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
}

func parseAppliedTime(src any) (time.Time, error) {
	switch v := src.(type) {
	case nil:
		return time.Time{}, nil
	case time.Time:
		return v, nil
	case []byte:
		return parseTimeString(string(v))
	case string:
		return parseTimeString(v)
	default:
		return time.Time{}, fmt.Errorf("unsupported timestamp type %T", src)
	}
}

func parseTimeString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range appliedTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", s)
}
