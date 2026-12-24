package mkit_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/is-adjekofori/gokit/mkit"
	_ "github.com/mattn/go-sqlite3"
)

// sqliteTestDialect is a minimal test-only mkit.Dialect backed by SQLite so
// Runner tests can exercise real *sql.DB transactions, DDL, and rollbacks
// without requiring an external PostgreSQL server.
type sqliteTestDialect struct{}

func (sqliteTestDialect) Name() string        { return "sqlite_test" }
func (sqliteTestDialect) QuoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func (sqliteTestDialect) Placeholder(int) string     { return "?" }

func (sqliteTestDialect) ColumnTypeSQL(col *mkit.Column) (string, error) {
	switch col.Type {
	case mkit.TypeInt, mkit.TypeInt64, mkit.TypeBool:
		return "INTEGER", nil
	case mkit.TypeFloat64, mkit.TypeDecimal:
		return "REAL", nil
	case mkit.TypeBytes:
		return "BLOB", nil
	case mkit.TypeCustom:
		return col.RawType, nil
	default:
		return "TEXT", nil
	}
}

func (d sqliteTestDialect) TableExistsQuery(tableName string) (string, []any) {
	return `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?);`, []any{tableName}
}

func (d sqliteTestDialect) RenderUp(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	var stmts []string
	for _, op := range cl.Operations {
		switch op.Type {
		case mkit.OpCreateTable:
			var parts []string
			for _, col := range op.TableDef.Columns {
				tSQL, err := d.ColumnTypeSQL(col)
				if err != nil {
					return nil, err
				}
				line := d.QuoteIdent(col.Name) + " " + tSQL
				if col.PrimaryKey && len(op.TableDef.PrimaryKey) == 1 {
					line += " PRIMARY KEY"
					if col.AutoIncrement {
						line += " AUTOINCREMENT"
					}
				} else if col.NotNull {
					line += " NOT NULL"
				}
				if col.Default != "" {
					line += " DEFAULT " + col.Default
				}
				parts = append(parts, line)
			}
			stmts = append(stmts, fmt.Sprintf("CREATE TABLE %s (%s);", d.QuoteIdent(op.TableDef.Name), strings.Join(parts, ", ")))
		case mkit.OpDropTable:
			stmts = append(stmts, fmt.Sprintf("DROP TABLE %s;", d.QuoteIdent(op.Table)))
		case mkit.OpRenameTable:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME TO %s;", d.QuoteIdent(op.From), d.QuoteIdent(op.To)))
		case mkit.OpAddColumn:
			tSQL, _ := d.ColumnTypeSQL(op.Column)
			line := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", d.QuoteIdent(op.Table), d.QuoteIdent(op.Column.Name), tSQL)
			if op.Column.Default != "" {
				line += " DEFAULT " + op.Column.Default
			}
			stmts = append(stmts, line+";")
		case mkit.OpDropColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.ColumnName)))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.From), d.QuoteIdent(op.To)))
		case mkit.OpCreateIndex:
			kind := "INDEX"
			if op.Index.Unique {
				kind = "UNIQUE INDEX"
			}
			cols := make([]string, len(op.Index.Columns))
			for i, c := range op.Index.Columns {
				cols[i] = d.QuoteIdent(c)
			}
			stmts = append(stmts, fmt.Sprintf("CREATE %s %s ON %s (%s);", kind, d.QuoteIdent(op.Index.Name), d.QuoteIdent(op.Table), strings.Join(cols, ", ")))
		case mkit.OpDropIndex:
			stmts = append(stmts, fmt.Sprintf("DROP INDEX %s;", d.QuoteIdent(op.Name)))
		}
	}
	return stmts, nil
}

func (d sqliteTestDialect) RenderDown(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	// Step forward to capture before-state for each operation, then reverse.
	state := prev
	type pair struct {
		before *mkit.Schema
		op     mkit.Operation
	}
	var pairs []pair
	for _, op := range cl.Operations {
		pairs = append(pairs, pair{before: state, op: op})
		var err error
		state, err = mkit.Apply(state, &mkit.Changelog{Version: 1, Operations: []mkit.Operation{op}})
		if err != nil {
			return nil, err
		}
	}

	var stmts []string
	for i := len(pairs) - 1; i >= 0; i-- {
		op := pairs[i].op
		switch op.Type {
		case mkit.OpCreateTable:
			stmts = append(stmts, fmt.Sprintf("DROP TABLE %s;", d.QuoteIdent(op.TableDef.Name)))
		case mkit.OpDropTable:
			beforeTbl := pairs[i].before.Table(op.Table)
			sub, err := d.RenderUp(&mkit.Changelog{Version: 1, Operations: []mkit.Operation{{Type: mkit.OpCreateTable, Table: beforeTbl.Name, TableDef: beforeTbl}}}, nil)
			if err != nil {
				return nil, err
			}
			stmts = append(stmts, sub...)
		case mkit.OpRenameTable:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME TO %s;", d.QuoteIdent(op.To), d.QuoteIdent(op.From)))
		case mkit.OpAddColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.Column.Name)))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.To), d.QuoteIdent(op.From)))
		case mkit.OpCreateIndex:
			stmts = append(stmts, fmt.Sprintf("DROP INDEX %s;", d.QuoteIdent(op.Index.Name)))
		case mkit.OpDropIndex:
			for _, ix := range pairs[i].before.Table(op.Table).Indexes {
				if ix.Name == op.Name {
					sub, _ := d.RenderUp(&mkit.Changelog{Version: 1, Operations: []mkit.Operation{{Type: mkit.OpCreateIndex, Table: op.Table, Index: ix}}}, nil)
					stmts = append(stmts, sub...)
				}
			}
		}
	}
	return stmts, nil
}

func openTestSQLite(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite3: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestNewRunner_Validation(t *testing.T) {
	db := openTestSQLite(t)
	if _, err := mkit.NewRunner(mkit.RunnerConfig{FS: fstest.MapFS{}, Dialect: sqliteTestDialect{}}); err == nil {
		t.Fatal("expected error for nil DB")
	}
	if _, err := mkit.NewRunner(mkit.RunnerConfig{DB: db, Dialect: sqliteTestDialect{}}); err == nil {
		t.Fatal("expected error for nil FS")
	}
	if _, err := mkit.NewRunner(mkit.RunnerConfig{DB: db, FS: fstest.MapFS{}}); err == nil {
		t.Fatal("expected error for nil Dialect")
	}
}

func TestRunner_UpDownStatusPreviewAndChecksumGuard(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t)
	dir := t.TempDir()

	// Generate 3 sequential YAML changelogs via mkit.Generate.
	v1 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull()
		t.StringColumn("bio")
	})
	v2 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().Index()
		t.StringColumn("about")
	})
	v3 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().Index()
		t.StringColumn("about")
		t.StringColumn("phone").Default("'unknown'")
	})

	if _, err := mkit.Generate(dir, "init", []mkit.Migrator{v1}, nil, mkit.GenerateOptions{}); err != nil {
		t.Fatalf("Generate v1: %v", err)
	}
	if _, err := mkit.Generate(dir, "rename_bio", []mkit.Migrator{v2}, &stubResolver{
		columnRenames: map[string]map[string]string{"users": {"bio": "about"}},
	}, mkit.GenerateOptions{}); err != nil {
		t.Fatalf("Generate v2: %v", err)
	}
	if _, err := mkit.Generate(dir, "add_phone", []mkit.Migrator{v3}, nil, mkit.GenerateOptions{}); err != nil {
		t.Fatalf("Generate v3: %v", err)
	}

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: sqliteTestDialect{},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 1. Offline Preview shows both UP and inferred DOWN SQL for a version without mutating DB.
	preview, err := runner.Preview("0002")
	if err != nil {
		t.Fatalf("Preview(0002) failed: %v", err)
	}
	if preview.Version != "0002" || preview.Name != "rename_bio" || len(preview.Up) == 0 || len(preview.Down) == 0 {
		t.Fatalf("unexpected Preview(0002): %+v", preview)
	}
	if !strings.Contains(strings.Join(preview.Up, "\n"), `RENAME COLUMN "bio" TO "about"`) ||
		!strings.Contains(strings.Join(preview.Down, "\n"), `RENAME COLUMN "about" TO "bio"`) {
		t.Fatalf("Preview(0002) missing expected rename SQL: up=%v down=%v", preview.Up, preview.Down)
	}

	// 2. UpN(1) applies only 0001_init.
	applied1, err := runner.UpN(ctx, 1)
	if err != nil || len(applied1) != 1 || applied1[0].Version != "0001" {
		t.Fatalf("UpN(1) = (%+v, %v)", applied1, err)
	}
	if _, err := db.Exec(`INSERT INTO "users" ("email", "bio") VALUES ('a@b.com', 'hello');`); err != nil {
		t.Fatalf("insert into v1 users failed: %v", err)
	}

	// Status should show 1 applied + 2 pending.
	statuses, err := runner.Status(ctx)
	if err != nil || len(statuses) != 3 {
		t.Fatalf("Status = (%+v, %v)", statuses, err)
	}
	if statuses[0].State != mkit.StateApplied || statuses[1].State != mkit.StatePending || statuses[2].State != mkit.StatePending {
		t.Fatalf("unexpected states: %+v", statuses)
	}

	// 3. Up applies remaining 0002 & 0003 on the fly, preserving the existing row across bio -> about rename!
	appliedRest, err := runner.Up(ctx)
	if err != nil || len(appliedRest) != 2 {
		t.Fatalf("Up = (%+v, %v), want 2", appliedRest, err)
	}
	var about, phone string
	if err := db.QueryRow(`SELECT "about", "phone" FROM "users" WHERE "email" = 'a@b.com';`).Scan(&about, &phone); err != nil {
		t.Fatalf("query migrated row failed: %v", err)
	}
	if about != "hello" || phone != "unknown" {
		t.Fatalf("got about=%q phone=%q, want hello / unknown", about, phone)
	}

	// Re-running Up is a clean no-op.
	again, err := runner.Up(ctx)
	if err != nil || len(again) != 0 {
		t.Fatalf("second Up = (%+v, %v), want empty", again, err)
	}

	// 4. Down(2) rolls back 0003 (drops phone) and 0002 (renames about -> bio, drops index).
	rolled, err := runner.Down(ctx, 2)
	if err != nil || len(rolled) != 2 {
		t.Fatalf("Down(2) = (%+v, %v), want 2", rolled, err)
	}
	var bio string
	if err := db.QueryRow(`SELECT "bio" FROM "users" WHERE "email" = 'a@b.com';`).Scan(&bio); err != nil {
		t.Fatalf("query rolled-back bio column failed: %v", err)
	}
	if bio != "hello" {
		t.Fatalf("rolled back bio = %q, want hello", bio)
	}

	// 6. Modifying an already-applied YAML triggers ErrChecksumMismatch and Status flag.
	mig1Path := filepath.Join(dir, "0001_init.yml")
	origBytes, err := os.ReadFile(mig1Path)
	if err != nil {
		t.Fatalf("read 0001: %v", err)
	}
	if err := os.WriteFile(mig1Path, append(origBytes, []byte("# tampered\n")...), 0o644); err != nil {
		t.Fatalf("tamper 0001: %v", err)
	}
	if _, err := runner.Up(ctx); !errors.Is(err, mkit.ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	statuses, err = runner.Status(ctx)
	if err != nil || statuses[0].State != mkit.StateChecksumMismatch {
		t.Fatalf("expected StateChecksumMismatch in Status, got %+v, %v", statuses, err)
	}

	// 7. Deleting an applied YAML triggers ErrMissingChangelog and StateMissingFile.
	if err := os.Remove(mig1Path); err != nil {
		t.Fatalf("remove 0001: %v", err)
	}
	if _, err := runner.Up(ctx); !errors.Is(err, mkit.ErrMissingChangelog) {
		t.Fatalf("expected ErrMissingChangelog, got %v", err)
	}
	statuses, err = runner.Status(ctx)
	if err != nil || statuses[0].State != mkit.StateMissingFile {
		t.Fatalf("expected StateMissingFile in Status, got %+v, %v", statuses, err)
	}
}

func TestRunner_TransactionRollbackOnSQLFailureAndMapFS(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t)

	// Embed-style fstest.MapFS with a broken second statement (invalid custom SQL syntax)
	// inside migration 0001 so we can verify atomic tx rollback.
	badCL := &mkit.Changelog{
		Version: mkit.ChangelogVersion,
		Name:    "broken",
		Operations: []mkit.Operation{
			{
				Type:  mkit.OpCreateTable,
				Table: "good_first",
				TableDef: &mkit.Table{
					Name:    "good_first",
					Columns: []*mkit.Column{{Name: "id", Type: mkit.TypeInt64, PrimaryKey: true, NotNull: true}},
				},
			},
			{
				Type:  mkit.OpCreateTable,
				Table: "broken_second",
				TableDef: &mkit.Table{
					Name: "broken_second",
					Columns: []*mkit.Column{{
						Name:    "bad",
						Type:    mkit.TypeCustom,
						RawType: "TEXT SYNTAX ERROR ((",
					}},
				},
			},
		},
	}
	raw, err := mkit.MarshalChangelog(badCL)
	if err != nil {
		t.Fatalf("MarshalChangelog: %v", err)
	}

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:        db,
		FS:        fstest.MapFS{"0001_broken.yml": {Data: raw}},
		Dialect:   sqliteTestDialect{},
		TableName: "custom_tracking",
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	if _, err := runner.Up(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("expected ErrMigrationFailed, got %v", err)
	}

	// Verify transaction rolled back atomically: neither good_first nor custom_tracking was left behind.
	var trackingExists bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'custom_tracking');`).Scan(&trackingExists); err != nil {
		t.Fatalf("check custom_tracking existence: %v", err)
	}
	if trackingExists {
		t.Fatal("expected custom_tracking creation to roll back when first migration fails")
	}
	if _, err := db.Exec(`SELECT 1 FROM "good_first";`); err == nil {
		t.Fatal("expected good_first to be rolled back on migration failure")
	}
}

func sqliteTableExists(t *testing.T, db *sql.DB, tableName string) bool {
	t.Helper()
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?);`, tableName).Scan(&exists); err != nil {
		t.Fatalf("check table %q existence: %v", tableName, err)
	}
	return exists
}

func TestRunner_LazyTrackingTableAndReadOnlyStatusDown(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t)
	dir := t.TempDir()

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: sqliteTestDialect{},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 1. Fresh DB with 0 migration files: Status, CheckDBSync, Up, and Down MUST NOT create mkit_migrations.
	statuses, err := runner.Status(ctx)
	if err != nil || len(statuses) != 0 {
		t.Fatalf("Status(empty dir) = (%+v, %v), want empty", statuses, err)
	}
	if err := runner.CheckDBSync(ctx); err != nil {
		t.Fatalf("CheckDBSync(empty dir) = %v, want nil", err)
	}
	applied, err := runner.Up(ctx)
	if err != nil || len(applied) != 0 {
		t.Fatalf("Up(empty dir) = (%+v, %v), want empty", applied, err)
	}
	if _, err := runner.Down(ctx, 1); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("Down(fresh DB) = %v, want ErrNoAppliedMigrations", err)
	}
	if sqliteTableExists(t, db, mkit.DefaultMigrationsTable) {
		t.Fatal("mkit_migrations must not be created before a pending migration is applied")
	}

	// 2. Add a migration file: Status and Down are STILL read-only (no table created).
	v1 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull()
	})
	if _, err := mkit.Generate(dir, "init", []mkit.Migrator{v1}, nil, mkit.GenerateOptions{}); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	statuses, err = runner.Status(ctx)
	if err != nil || len(statuses) != 1 || statuses[0].State != mkit.StatePending {
		t.Fatalf("Status(fresh DB with 1 file) = (%+v, %v), want 1 pending", statuses, err)
	}
	if _, err := runner.Down(ctx, 1); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("Down(fresh DB with pending file) = %v, want ErrNoAppliedMigrations", err)
	}
	if sqliteTableExists(t, db, mkit.DefaultMigrationsTable) {
		t.Fatal("Status and Down must not create mkit_migrations")
	}

	// 3. Up lazily creates mkit_migrations and applies 0001.
	applied, err = runner.Up(ctx)
	if err != nil || len(applied) != 1 {
		t.Fatalf("Up = (%+v, %v), want 1", applied, err)
	}
	if !sqliteTableExists(t, db, mkit.DefaultMigrationsTable) {
		t.Fatal("expected Up to lazily create mkit_migrations")
	}

	// 4. Roll back the only applied migration -> tracking table now exists with 0 rows.
	//    A second Down must behave identically to a missing tracking table (ErrNoAppliedMigrations).
	if _, err := runner.Down(ctx, 1); err != nil {
		t.Fatalf("Down(1) = %v, want nil", err)
	}
	if _, err := runner.Down(ctx, 1); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("Down(empty tracking table) = %v, want ErrNoAppliedMigrations", err)
	}
}

// sqliteStrictQuoteDialect uses backtick identifier quoting so SQLite raises a
// real "no such column" error instead of falling back to string literals under
// SQLite's legacy DQS_DML double-quote behavior.
type sqliteStrictQuoteDialect struct {
	sqliteTestDialect
}

func (sqliteStrictQuoteDialect) QuoteIdent(s string) string {
	return "`" + strings.ReplaceAll(s, "`", "``") + "`"
}

func TestRunner_ExistingCorruptTrackingTableAndDBErrorsAreNotMasked(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t)

	// 1. Pre-create a table with the tracking table's name but incompatible columns.
	if _, err := db.Exec(`CREATE TABLE "mkit_migrations" ("wrong_col" TEXT);`); err != nil {
		t.Fatalf("create corrupt tracking table: %v", err)
	}

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      fstest.MapFS{},
		Dialect: sqliteStrictQuoteDialect{},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	if _, err := runner.Status(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("Status(corrupt table) = %v, want ErrMigrationFailed", err)
	}
	if err := runner.CheckDBSync(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("CheckDBSync(corrupt table) = %v, want ErrMigrationFailed", err)
	}

	// 2. Closed DB / connectivity failure on TableExistsQuery must also surface
	//    as ErrMigrationFailed rather than being mistaken for "table does not exist".
	_ = db.Close()
	if _, err := runner.Status(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("Status(closed DB) = %v, want ErrMigrationFailed", err)
	}
	if err := runner.CheckDBSync(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("CheckDBSync(closed DB) = %v, want ErrMigrationFailed", err)
	}
}
