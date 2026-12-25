package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
)

const migrationsTable = "mkit_migrations"

// Provider implements [mkit.Provider] for PostgreSQL over any standard-library
// [*sql.DB] connection pool (for example, opened via pgx/v5/stdlib, lib/pq, or
// dkit.Open).
//
// Provider embeds the PostgreSQL [mkit.Dialect], keeps applied migration
// history in an internal "mkit_migrations" table, runs read-only checks without
// mutating the database, and lazily creates the tracking table inside the first
// pending migration's transaction.
type Provider struct {
	dialect
	db *sql.DB
}

// NewProvider validates db and returns a ready-to-use PostgreSQL [Provider].
func NewProvider(db *sql.DB) (*Provider, error) {
	if db == nil {
		return nil, errors.New("mkit/postgres: nil database handle")
	}
	return &Provider{db: db}, nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func tableExists(ctx context.Context, q queryRower, tableName string) (bool, error) {
	const query = `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1);`
	var exists bool
	if err := q.QueryRowContext(ctx, query, tableName).Scan(&exists); err != nil {
		return false, fmt.Errorf("%w: check tracking table %q: %v", mkit.ErrMigrationFailed, tableName, err)
	}
	return exists, nil
}

type migrationsTableMigrator struct{}

func (migrationsTableMigrator) Migrate(t *mkit.TableBuilder) {
	t.TableName(migrationsTable)
	t.StringColumn("version").MaxLen(255).PrimaryKey().NotNull()
	t.StringColumn("name").MaxLen(255).NotNull()
	t.StringColumn("checksum").MaxLen(128).NotNull()
	t.DateTimeColumn("applied_at").NotNull()
}

func (p *Provider) renderCreateTrackingTable() ([]string, error) {
	schema, err := mkit.Collect(migrationsTableMigrator{})
	if err != nil {
		return nil, fmt.Errorf("%w: build tracking table schema: %v", mkit.ErrMigrationFailed, err)
	}
	tbl := schema.Tables[0]
	cl := &mkit.Changelog{
		Version: mkit.ChangelogVersion,
		Operations: []mkit.Operation{{
			Type:     mkit.OpCreateTable,
			Table:    tbl.Name,
			TableDef: tbl,
		}},
	}
	return p.RenderUp(cl, &mkit.Schema{Version: mkit.SchemaVersion})
}

// LoadApplied returns all previously applied migration records from PostgreSQL.
// It is strictly read-only: if the internal tracking table does not yet exist,
// LoadApplied returns (nil, nil) without creating it.
func (p *Provider) LoadApplied(ctx context.Context) ([]mkit.AppliedRecord, error) {
	exists, err := tableExists(ctx, p.db, migrationsTable)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}

	query := fmt.Sprintf(
		"SELECT %s, %s, %s, %s FROM %s ORDER BY %s ASC",
		p.quoteIdent("version"),
		p.quoteIdent("name"),
		p.quoteIdent("checksum"),
		p.quoteIdent("applied_at"),
		p.quoteIdent(migrationsTable),
		p.quoteIdent("version"),
	)

	rows, err := p.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("%w: query tracking table %q: %v", mkit.ErrMigrationFailed, migrationsTable, err)
	}
	defer rows.Close()

	var out []mkit.AppliedRecord
	for rows.Next() {
		var rec mkit.AppliedRecord
		var rawTime any
		if err := rows.Scan(&rec.Version, &rec.Name, &rec.Checksum, &rawTime); err != nil {
			return nil, fmt.Errorf("%w: scan tracking row: %v", mkit.ErrMigrationFailed, err)
		}
		t, err := parseAppliedTime(rawTime)
		if err != nil {
			return nil, fmt.Errorf("%w: parse applied_at for version %q: %v", mkit.ErrMigrationFailed, rec.Version, err)
		}
		rec.AppliedAt = t
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: iterate tracking rows: %v", mkit.ErrMigrationFailed, err)
	}
	return out, nil
}

// ApplyUp renders and executes the upward SQL for cl (relative to prev) and
// persists record inside a single PostgreSQL transaction, lazily creating the
// internal tracking table within that transaction if it does not yet exist.
func (p *Provider) ApplyUp(ctx context.Context, cl *mkit.Changelog, prev *mkit.Schema, record mkit.AppliedRecord) ([]string, error) {
	stmts, err := p.RenderUp(cl, prev)
	if err != nil {
		return nil, fmt.Errorf("mkit/postgres: render up %s (%s): %w", record.Version, record.Name, err)
	}

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: begin tx for %s (%s): %v", mkit.ErrMigrationFailed, record.Version, record.Name, err)
	}
	defer func() { _ = tx.Rollback() }()

	exists, err := tableExists(ctx, tx, migrationsTable)
	if err != nil {
		return nil, err
	}
	if !exists {
		bootstrapStmts, err := p.renderCreateTrackingTable()
		if err != nil {
			return nil, err
		}
		for i, stmt := range bootstrapStmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return nil, fmt.Errorf("%w: create tracking table %q statement #%d: %v\nSQL:\n%s", mkit.ErrMigrationFailed, migrationsTable, i+1, err, stmt)
			}
		}
	}

	for i, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("%w: apply %s (%s) statement #%d: %v\nSQL:\n%s", mkit.ErrMigrationFailed, record.Version, record.Name, i+1, err, stmt)
		}
	}

	appliedAt := record.AppliedAt
	if appliedAt.IsZero() {
		appliedAt = time.Now().UTC()
	}

	insertSQL := fmt.Sprintf(
		"INSERT INTO %s (%s, %s, %s, %s) VALUES ($1, $2, $3, $4)",
		p.quoteIdent(migrationsTable),
		p.quoteIdent("version"),
		p.quoteIdent("name"),
		p.quoteIdent("checksum"),
		p.quoteIdent("applied_at"),
	)
	if _, err := tx.ExecContext(ctx, insertSQL, record.Version, record.Name, record.Checksum, appliedAt); err != nil {
		return nil, fmt.Errorf("%w: record version %s (%s): %v", mkit.ErrMigrationFailed, record.Version, record.Name, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: commit %s (%s): %v", mkit.ErrMigrationFailed, record.Version, record.Name, err)
	}
	return stmts, nil
}

// ApplyDown infers and executes the downward (rollback) SQL for cl (relative to
// prev) and deletes the tracking row for version inside a single PostgreSQL
// transaction.
func (p *Provider) ApplyDown(ctx context.Context, cl *mkit.Changelog, prev *mkit.Schema, version string) ([]string, error) {
	stmts, err := p.RenderDown(cl, prev)
	if err != nil {
		return nil, fmt.Errorf("mkit/postgres: render down %s: %w", version, err)
	}

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: begin rollback tx for %s: %v", mkit.ErrMigrationFailed, version, err)
	}
	defer func() { _ = tx.Rollback() }()

	for i, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("%w: rollback %s statement #%d: %v\nSQL:\n%s", mkit.ErrMigrationFailed, version, i+1, err, stmt)
		}
	}

	deleteSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE %s = $1",
		p.quoteIdent(migrationsTable),
		p.quoteIdent("version"),
	)
	if _, err := tx.ExecContext(ctx, deleteSQL, version); err != nil {
		return nil, fmt.Errorf("%w: delete tracking row for %s: %v", mkit.ErrMigrationFailed, version, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: commit rollback %s: %v", mkit.ErrMigrationFailed, version, err)
	}
	return stmts, nil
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
