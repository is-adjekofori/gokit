package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
	_ "github.com/mattn/go-sqlite3"
)

func setupSampleProject(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	goDirective := "go 1.26.0"
	if rootMod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod")); err == nil {
		for line := range strings.SplitSeq(string(rootMod), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "go ") {
				goDirective = trimmed
				break
			}
		}
	}

	projDir := t.TempDir()
	goMod := "module example.com/sampleapp\n\n" + goDirective + "\n\n" +
		"require (\n" +
		"\tgithub.com/is-adjekofori/gokit v0.0.0\n" +
		"\tgithub.com/mattn/go-sqlite3 v1.14.53\n" +
		")\n\n" +
		"require gopkg.in/yaml.v3 v3.0.1 // indirect\n\n" +
		"replace github.com/is-adjekofori/gokit => " + repoRoot + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	// Copy go.sum from gokit so transitive dependencies resolve offline.
	gokitSum, err := os.ReadFile(filepath.Join(repoRoot, "go.sum"))
	if err != nil {
		t.Fatalf("read gokit go.sum: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "go.sum"), gokitSum, 0o644); err != nil {
		t.Fatalf("write go.sum: %v", err)
	}

	domainDir := filepath.Join(projDir, "internal", "domain")
	if err := os.MkdirAll(domainDir, 0o755); err != nil {
		t.Fatalf("mkdir domain: %v", err)
	}

	userSrc := `package domain

import mig "github.com/is-adjekofori/gokit/mkit"

type User struct {
	ID    int64
	Email string
	Bio   string
}

func (User) Migrate(t *mig.TableBuilder) {
	t.TableName("users")
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.StringColumn("email").NotNull().Unique().MaxLen(255)
	t.StringColumn("bio")
}

// unexportedModel should emit a warning and be skipped cleanly.
type unexportedModel struct{}

func (unexportedModel) Migrate(t *mig.TableBuilder) {
	t.TableName("ignored")
	t.Int64Column("id").PrimaryKey()
}
`
	jobSrc := `package domain

import "github.com/is-adjekofori/gokit/mkit"

type Job struct {
	ID       int64
	ClientID int64
	Title    string
}

func (*Job) Migrate(t *mkit.TableBuilder) {
	t.TableName("jobs")
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.Int64Column("client_id").NotNull().Index().References("users", "id").OnDelete(mkit.Cascade)
	t.StringColumn("title").NotNull()
}
`
	if err := os.WriteFile(filepath.Join(domainDir, "user.go"), []byte(userSrc), 0o644); err != nil {
		t.Fatalf("write user.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(domainDir, "job.go"), []byte(jobSrc), 0o644); err != nil {
		t.Fatalf("write job.go: %v", err)
	}

	// Add a minimal custom SQLite provider package inside the sample project so we can
	// test custom --provider-import harness execution end-to-end against a real SQLite file database.
	sqliteDir := filepath.Join(projDir, "internal", "sqliteprovider")
	if err := os.MkdirAll(sqliteDir, 0o755); err != nil {
		t.Fatalf("mkdir sqliteprovider: %v", err)
	}
	sqliteProviderSrc := `package sqliteprovider

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
	_ "github.com/mattn/go-sqlite3"
)

const trackingTable = "mkit_migrations"

func init() {
	_ = mkit.RegisterDialect(dialect{})
	_ = mkit.RegisterProvider("sqlite", openProvider)
}

func openProvider(ctx context.Context, dsn string) (mkit.Provider, func() error, error) {
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	return &provider{db: db}, db.Close, nil
}

type dialect struct{}

func (dialect) Name() string        { return "sqlite" }
func (dialect) quoteIdent(s string) string { return ` + "`\"` + strings.ReplaceAll(s, `\"`, `\"\"`) + `\"`" + ` }

func (dialect) columnTypeSQL(col *mkit.Column) (string, error) {
	switch col.Type {
	case mkit.TypeInt, mkit.TypeInt64, mkit.TypeBool:
		return "INTEGER", nil
	case mkit.TypeFloat64, mkit.TypeDecimal:
		return "REAL", nil
	default:
		return "TEXT", nil
	}
}

func (d dialect) RenderUp(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	steps, err := mkit.StepChangelog(cl, prev)
	if err != nil {
		return nil, err
	}
	var stmts []string
	for _, s := range steps {
		op := s.Operation
		switch op.Type {
		case mkit.OpCreateTable:
			var parts []string
			for _, col := range op.TableDef.Columns {
				tSQL, _ := d.columnTypeSQL(col)
				line := d.quoteIdent(col.Name) + " " + tSQL
				if col.PrimaryKey && len(op.TableDef.PrimaryKey) == 1 {
					line += " PRIMARY KEY"
					if col.AutoIncrement {
						line += " AUTOINCREMENT"
					}
				} else if col.NotNull {
					line += " NOT NULL"
				}
				parts = append(parts, line)
			}
			stmts = append(stmts, fmt.Sprintf("CREATE TABLE %s (%s);", d.quoteIdent(op.TableDef.Name), strings.Join(parts, ", ")))
		case mkit.OpAddColumn:
			tSQL, _ := d.columnTypeSQL(op.Column)
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s;", d.quoteIdent(op.Table), d.quoteIdent(op.Column.Name), tSQL))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s;", d.quoteIdent(op.Table), d.quoteIdent(op.From), d.quoteIdent(op.To)))
		case mkit.OpCreateIndex:
			cols := make([]string, len(op.Index.Columns))
			for i, c := range op.Index.Columns {
				cols[i] = d.quoteIdent(c)
			}
			stmts = append(stmts, fmt.Sprintf("CREATE INDEX %s ON %s (%s);", d.quoteIdent(op.Index.Name), d.quoteIdent(op.Table), strings.Join(cols, ", ")))
		}
	}
	return stmts, nil
}

func (d dialect) RenderDown(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	steps, err := mkit.StepChangelog(cl, prev)
	if err != nil {
		return nil, err
	}
	var stmts []string
	for i := len(steps) - 1; i >= 0; i-- {
		op := steps[i].Operation
		switch op.Type {
		case mkit.OpCreateTable:
			stmts = append(stmts, fmt.Sprintf("DROP TABLE %s;", d.quoteIdent(op.TableDef.Name)))
		case mkit.OpAddColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", d.quoteIdent(op.Table), d.quoteIdent(op.Column.Name)))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s;", d.quoteIdent(op.Table), d.quoteIdent(op.To), d.quoteIdent(op.From)))
		case mkit.OpCreateIndex:
			stmts = append(stmts, fmt.Sprintf("DROP INDEX %s;", d.quoteIdent(op.Index.Name)))
		}
	}
	return stmts, nil
}

type provider struct {
	dialect
	db *sql.DB
}

func (p *provider) LoadApplied(ctx context.Context) ([]mkit.AppliedRecord, error) {
	var exists bool
	if err := p.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?);", trackingTable).Scan(&exists); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if !exists {
		return nil, nil
	}
	rows, err := p.db.QueryContext(ctx, "SELECT \"version\", \"name\", \"checksum\", \"applied_at\" FROM \"mkit_migrations\" ORDER BY \"version\" ASC;")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	defer rows.Close()
	var out []mkit.AppliedRecord
	for rows.Next() {
		var rec mkit.AppliedRecord
		var ts string
		if err := rows.Scan(&rec.Version, &rec.Name, &rec.Checksum, &ts); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			rec.AppliedAt = t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *provider) ApplyUp(ctx context.Context, cl *mkit.Changelog, prev *mkit.Schema, rec mkit.AppliedRecord) ([]string, error) {
	stmts, err := p.RenderUp(cl, prev)
	if err != nil {
		return nil, err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?);", trackingTable).Scan(&exists); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE \"mkit_migrations\" (\"version\" TEXT PRIMARY KEY, \"name\" TEXT NOT NULL, \"checksum\" TEXT NOT NULL, \"applied_at\" TEXT NOT NULL);"); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO \"mkit_migrations\" (\"version\", \"name\", \"checksum\", \"applied_at\") VALUES (?, ?, ?, ?);", rec.Version, rec.Name, rec.Checksum, rec.AppliedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	return stmts, nil
}

func (p *provider) ApplyDown(ctx context.Context, cl *mkit.Changelog, prev *mkit.Schema, version string) ([]string, error) {
	stmts, err := p.RenderDown(cl, prev)
	if err != nil {
		return nil, err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM \"mkit_migrations\" WHERE \"version\" = ?;", version); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	return stmts, nil
}
`
	if err := os.WriteFile(filepath.Join(sqliteDir, "sqlite.go"), []byte(sqliteProviderSrc), 0o644); err != nil {
		t.Fatalf("write sqlite.go: %v", err)
	}

	return projDir
}

func TestCLI_EndToEndWorkflowWithDSNInferenceAndDBCommands(t *testing.T) {
	projDir := setupSampleProject(t)

	// 1. mkit init with custom migrations directory and NO silent default dialect.
	var stdout, stderr bytes.Buffer
	if err := run([]string{"init", "--dir", "./db/changelogs", "--pkg", "./internal/domain/..."}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit init failed: %v\nstderr: %s", err, stderr.String())
	}
	cfgBytes, err := os.ReadFile(filepath.Join(projDir, "mkit.config.yml"))
	if err != nil {
		t.Fatalf("read mkit.config.yml: %v", err)
	}
	if strings.Contains(string(cfgBytes), "dialect:") {
		t.Fatalf("mkit init should not write a silent default dialect:\n%s", string(cfgBytes))
	}

	// 2. mkit inspect discovers User and Job, warns on unexportedModel.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"inspect"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit inspect failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "example.com/sampleapp/internal/domain.User") ||
		!strings.Contains(stdout.String(), "example.com/sampleapp/internal/domain.Job") ||
		!strings.Contains(stdout.String(), "name: users") {
		t.Fatalf("unexpected inspect output:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "unexported model") {
		t.Errorf("expected unexported model warning on stderr, got: %s", stderr.String())
	}

	// 3. mkit generate initial_schema writes ONLY YAML changelog to custom dir (no dialect needed).
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"generate", "initial_schema"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit generate init failed: %v\nstderr: %s", err, stderr.String())
	}
	mig1Path := filepath.Join(projDir, "db", "changelogs", "0001_initial_schema.yml")
	if _, err := os.Stat(mig1Path); err != nil {
		t.Fatalf("expected 0001_initial_schema.yml: %v", err)
	}

	// 4. Re-running generate with no changes prints "No schema changes detected."
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"generate", "noop"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit generate noop failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "No schema changes detected.") {
		t.Fatalf("expected no-changes message, got: %s", stdout.String())
	}

	// 5. Modify User model: rename bio -> about and add phone; interactive prompt selects [1] "about".
	userV2Src := `package domain

import mig "github.com/is-adjekofori/gokit/mkit"

type User struct {
	ID    int64
	Email string
	About string
	Phone string
}

func (User) Migrate(t *mig.TableBuilder) {
	t.TableName("users")
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.StringColumn("email").NotNull().Unique().MaxLen(255)
	t.StringColumn("about").NotNull()
	t.StringColumn("phone").MaxLen(32)
}
`
	if err := os.WriteFile(filepath.Join(projDir, "internal", "domain", "user.go"), []byte(userV2Src), 0o644); err != nil {
		t.Fatalf("update user.go: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"generate", "rename_bio"}, projDir, strings.NewReader("1\n"), &stdout, &stderr); err != nil {
		t.Fatalf("mkit generate rename_bio failed: %v\nstderr: %s", err, stderr.String())
	}

	// 6. mkit preview without --dialect or --dsn MUST fail (zero silent default).
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "0002"}, projDir, strings.NewReader(""), &stdout, &stderr); !errors.Is(err, mkit.ErrUnknownDialect) {
		t.Fatalf("expected ErrUnknownDialect when preview has no dialect or DSN, got %v", err)
	}

	// 6b. mkit preview without a version argument MUST fail.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "--dialect", "postgres"}, projDir, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatalf("expected error when preview has no version argument; stdout=%s", stdout.String())
	}

	// 6c. mkit preview for a non-existent version MUST fail with ErrMissingChangelog.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "9999", "--dialect", "postgres"}, projDir, strings.NewReader(""), &stdout, &stderr); !errors.Is(err, mkit.ErrMissingChangelog) {
		t.Fatalf("expected ErrMissingChangelog for preview 9999, got %v", err)
	}

	// 7. mkit preview with explicit --dialect postgres prints UP SQL only by default.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "0002", "--dialect", "postgres"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit preview with --dialect postgres failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "-- [UP] 0002_rename_bio.yml (postgres)") ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" RENAME COLUMN "bio" TO "about";`) ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" ADD COLUMN "phone" VARCHAR(32);`) {
		t.Fatalf("unexpected preview UP output:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "-- [DOWN]") {
		t.Fatalf("preview without --down should not include DOWN SQL:\n%s", stdout.String())
	}

	// 8. mkit preview --down with explicit --dialect postgres includes BOTH UP and DOWN SQL.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "0002", "--down", "--dialect", "postgres"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit preview --down failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "-- [UP] 0002_rename_bio.yml (postgres)") ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" ADD COLUMN "phone" VARCHAR(32);`) ||
		!strings.Contains(stdout.String(), "-- [DOWN] 0002_rename_bio.yml (postgres)") ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" DROP COLUMN "phone";`) ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" RENAME COLUMN "about" TO "bio";`) {
		t.Fatalf("unexpected preview --down output:\n%s", stdout.String())
	}

	// 9. End-to-end mkit up, status, and down against a real SQLite DB file via
	// --provider-import (zero --driver-import needed!), inferring "sqlite" from the .db DSN!
	dbPath := filepath.Join(projDir, "app.db")
	t.Setenv("TEST_SAMPLE_DSN", dbPath)

	dbFlagsArgs := []string{
		"--dsn-env", "TEST_SAMPLE_DSN",
		"--provider-import", "example.com/sampleapp/internal/sqliteprovider",
	}

	// mkit up applies 0001 and 0002.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"up"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit up failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Applied 0001_initial_schema") ||
		!strings.Contains(stdout.String(), "Applied 0002_rename_bio") {
		t.Fatalf("unexpected mkit up output:\n%s", stdout.String())
	}

	// Verify real SQLite DB has both applied tables and renamed "about" + added "phone" columns.
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`INSERT INTO "users" ("email", "about", "phone") VALUES ('hi@test.com', 'bio text', '555');`); err != nil {
		t.Fatalf("insert into migrated sqlite DB failed: %v", err)
	}

	// mkit status shows both migrations as applied.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"status"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit status failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "0001") || !strings.Contains(stdout.String(), "0002") ||
		strings.Count(stdout.String(), "applied") < 2 {
		t.Fatalf("unexpected mkit status output:\n%s", stdout.String())
	}

	// mkit down (default 1 step) rolls back 0002_rename_bio only (renames about -> bio, drops phone).
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"down"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit down failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Rolled back 0002_rename_bio") {
		t.Fatalf("unexpected mkit down output:\n%s", stdout.String())
	}
	var bio string
	if err := db.QueryRow(`SELECT "bio" FROM "users" WHERE "email" = 'hi@test.com';`).Scan(&bio); err != nil {
		t.Fatalf("query rolled-back bio column failed: %v", err)
	}
	if bio != "bio text" {
		t.Fatalf("rolled-back bio = %q, want 'bio text'", bio)
	}
}

func TestCLI_InitDefaultPackagesIsCWD(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if err := run([]string{"init"}, dir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit init failed: %v\nstderr: %s", err, stderr.String())
	}
	cfg, err := loadConfig(dir, "", false)
	if err != nil {
		t.Fatalf("loadConfig failed: %v", err)
	}
	if len(cfg.Packages) != 1 || cfg.Packages[0] != "." {
		t.Fatalf("default Packages = %v, want [\".\"]", cfg.Packages)
	}
}

func TestCLI_CheckOfflineAndDB(t *testing.T) {
	projDir := setupSampleProject(t)

	var stdout, stderr bytes.Buffer
	if err := run([]string{"init", "--dir", "./migrations", "--pkg", "./internal/domain/..."}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit init: %v\nstderr: %s", err, stderr.String())
	}

	// 1. Before generating any changelogs, offline `mkit check` must fail with drift.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"check"}, projDir, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatalf("expected mkit check to fail before generate; stdout=%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), `table "users" exists in models`) {
		t.Fatalf("unexpected drift output before generate:\n%s", stderr.String())
	}

	// 2. Generate initial changelog -> offline `mkit check` now passes!
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"generate", "init"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit generate init: %v\nstderr: %s", err, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"check"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("expected mkit check to pass after generate: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "OK: models match 1 changelog(s)") {
		t.Fatalf("unexpected check OK output:\n%s", stdout.String())
	}

	// 3. `mkit check --db` fails before `mkit up` (pending migration).
	dbPath := filepath.Join(projDir, "check.db")
	t.Setenv("TEST_CHECK_DSN", dbPath)
	dbFlagsArgs := []string{
		"--dsn-env", "TEST_CHECK_DSN",
		"--provider-import", "example.com/sampleapp/internal/sqliteprovider",
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"check", "--db"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatalf("expected mkit check --db to fail when migration is pending; stdout=%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "pending migrations (1): 0001_init") {
		t.Fatalf("expected pending migrations report, got:\n%s", stderr.String())
	}

	// 4. Apply migrations -> `mkit check --db` passes!
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"up"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit up: %v\nstderr: %s", err, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"check", "--db"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("expected mkit check --db to pass after up: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "OK: database, changelogs, and 2 model(s) are in sync.") {
		t.Fatalf("unexpected check --db OK output:\n%s", stdout.String())
	}

	// 5. Edit User model without generating a changelog:
	// both offline `mkit check --verbose` and `mkit check --db` must catch the drift!
	userPath := filepath.Join(projDir, "internal", "domain", "user.go")
	origUser, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatalf("read user.go: %v", err)
	}
	editedUser := strings.Replace(string(origUser), `t.StringColumn("bio")`, "t.StringColumn(\"bio\")\n\tt.StringColumn(\"phone\").MaxLen(32)", 1)
	if err := os.WriteFile(userPath, []byte(editedUser), 0o644); err != nil {
		t.Fatalf("edit user.go: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"check", "--verbose"}, projDir, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatal("expected mkit check --verbose to fail on model edit")
	}
	if !strings.Contains(stderr.String(), `column "phone" (string(32)) exists in models`) ||
		!strings.Contains(stderr.String(), "type: add_column") {
		t.Fatalf("unexpected verbose check output:\n%s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"check", "--db"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatal("expected mkit check --db to fail on model drift")
	}
	if !strings.Contains(stderr.String(), `column "phone"`) {
		t.Fatalf("expected phone drift in check --db output:\n%s", stderr.String())
	}

	// 6. Restore user.go and hand-edit applied 0001_init.yml (max_len: 255 -> 120):
	// offline check catches drift; --db check catches BOTH checksum mismatch AND model drift!
	if err := os.WriteFile(userPath, origUser, 0o644); err != nil {
		t.Fatalf("restore user.go: %v", err)
	}
	migPath := filepath.Join(projDir, "migrations", "0001_init.yml")
	migBytes, err := os.ReadFile(migPath)
	if err != nil {
		t.Fatalf("read 0001_init.yml: %v", err)
	}
	if err := os.WriteFile(migPath, []byte(strings.Replace(string(migBytes), "max_len: 255", "max_len: 120", 1)), 0o644); err != nil {
		t.Fatalf("tamper 0001_init.yml: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"check"}, projDir, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatal("expected offline mkit check to catch hand-edited YAML drift")
	}
	if !strings.Contains(stderr.String(), "max_len: 120 -> 255") {
		t.Fatalf("expected max_len: 120 -> 255 in offline check:\n%s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"check", "--db"}, dbFlagsArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatal("expected mkit check --db to catch checksum mismatch + drift")
	}
	if !strings.Contains(stderr.String(), "checksum mismatches (1): 0001_init") ||
		!strings.Contains(stderr.String(), "max_len: 120 -> 255") {
		t.Fatalf("expected both checksum mismatch and model drift in check --db:\n%s", stderr.String())
	}
}

func TestCLI_BundledPostgresDirectResolution(t *testing.T) {
	if !slices.Contains(sql.Drivers(), "pgx") {
		t.Fatalf("expected bundled pgx driver in sql.Drivers(), got %v", sql.Drivers())
	}
	if !mkit.HasProvider("postgres") || !mkit.HasProvider("postgresql") {
		t.Fatal("expected bundled postgres provider registered in cmd/mkit")
	}

	// Directory with NO go.mod at all — built-in postgres resolves directly in-process!
	standaloneDir := t.TempDir()
	plan, err := resolveDBExecution(standaloneDir, "up", 0, dbFlags{
		dsn: "postgres://user:pass@localhost:5432/app?sslmode=disable",
	})
	if err != nil {
		t.Fatalf("resolveDBExecution(postgres direct): %v", err)
	}
	if plan.UseHarness {
		t.Fatal("expected UseHarness=false for built-in postgres without custom provider_import")
	}
	if plan.Direct.DialectName != "postgres" {
		t.Fatalf("got dialect=%q, want postgres", plan.Direct.DialectName)
	}

	// Unregistered provider without --provider-import fails clearly.
	if _, err := resolveDBExecution(standaloneDir, "up", 0, dbFlags{
		dsn:     "mysql://user:pass@localhost:3306/app",
		dialect: "mysql",
	}); err == nil || !strings.Contains(err.Error(), "not built into cmd/mkit") {
		t.Fatalf("expected clear error for unregistered provider, got %v", err)
	}

	// Passing an explicit --provider-import switches to the custom harness fallback.
	projDir := setupSampleProject(t)
	plan, err = resolveDBExecution(projDir, "up", 0, dbFlags{
		dsn:            filepath.Join(projDir, "app.db"),
		providerImport: "example.com/sampleapp/internal/sqliteprovider",
	})
	if err != nil {
		t.Fatalf("resolveDBExecution(custom provider_import): %v", err)
	}
	if !plan.UseHarness || plan.Harness.DialectName != "sqlite" || plan.Harness.ProviderImport != "example.com/sampleapp/internal/sqliteprovider" {
		t.Fatalf("unexpected custom harness plan: %+v", plan)
	}
}

// directSQLiteTestDialect & directSQLiteTestProvider exercise cmd/mkit's direct
// (no-harness) in-process up/down/status and check --db paths against SQLite.
type directSQLiteTestDialect struct{}

func (directSQLiteTestDialect) Name() string               { return "sqlite_direct_test" }
func (directSQLiteTestDialect) quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (directSQLiteTestDialect) columnTypeSQL(col *mkit.Column) (string, error) {
	switch col.Type {
	case mkit.TypeInt, mkit.TypeInt64, mkit.TypeBool:
		return "INTEGER", nil
	case mkit.TypeFloat64, mkit.TypeDecimal:
		return "REAL", nil
	default:
		return "TEXT", nil
	}
}

func (d directSQLiteTestDialect) RenderUp(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	steps, err := mkit.StepChangelog(cl, prev)
	if err != nil {
		return nil, err
	}
	var stmts []string
	for _, s := range steps {
		op := s.Operation
		switch op.Type {
		case mkit.OpCreateTable:
			var parts []string
			for _, col := range op.TableDef.Columns {
				tSQL, _ := d.columnTypeSQL(col)
				line := d.quoteIdent(col.Name) + " " + tSQL
				if col.PrimaryKey && len(op.TableDef.PrimaryKey) == 1 {
					line += " PRIMARY KEY"
					if col.AutoIncrement {
						line += " AUTOINCREMENT"
					}
				} else if col.NotNull {
					line += " NOT NULL"
				}
				parts = append(parts, line)
			}
			stmts = append(stmts, fmt.Sprintf("CREATE TABLE %s (%s);", d.quoteIdent(op.TableDef.Name), strings.Join(parts, ", ")))
		case mkit.OpCreateIndex:
			cols := make([]string, len(op.Index.Columns))
			for i, c := range op.Index.Columns {
				cols[i] = d.quoteIdent(c)
			}
			stmts = append(stmts, fmt.Sprintf("CREATE INDEX %s ON %s (%s);", d.quoteIdent(op.Index.Name), d.quoteIdent(op.Table), strings.Join(cols, ", ")))
		}
	}
	return stmts, nil
}

func (d directSQLiteTestDialect) RenderDown(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	steps, err := mkit.StepChangelog(cl, prev)
	if err != nil {
		return nil, err
	}
	var stmts []string
	for i := len(steps) - 1; i >= 0; i-- {
		op := steps[i].Operation
		switch op.Type {
		case mkit.OpCreateTable:
			stmts = append(stmts, fmt.Sprintf("DROP TABLE %s;", d.quoteIdent(op.TableDef.Name)))
		case mkit.OpCreateIndex:
			stmts = append(stmts, fmt.Sprintf("DROP INDEX %s;", d.quoteIdent(op.Index.Name)))
		}
	}
	return stmts, nil
}

type directSQLiteTestProvider struct {
	directSQLiteTestDialect
	db *sql.DB
}

func (p *directSQLiteTestProvider) LoadApplied(ctx context.Context) ([]mkit.AppliedRecord, error) {
	var exists bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'mkit_migrations');`).Scan(&exists); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if !exists {
		return nil, nil
	}
	rows, err := p.db.QueryContext(ctx, `SELECT "version", "name", "checksum", "applied_at" FROM "mkit_migrations" ORDER BY "version" ASC;`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	defer rows.Close()
	var out []mkit.AppliedRecord
	for rows.Next() {
		var rec mkit.AppliedRecord
		var ts string
		if err := rows.Scan(&rec.Version, &rec.Name, &rec.Checksum, &ts); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			rec.AppliedAt = t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *directSQLiteTestProvider) ApplyUp(ctx context.Context, cl *mkit.Changelog, prev *mkit.Schema, rec mkit.AppliedRecord) ([]string, error) {
	stmts, err := p.RenderUp(cl, prev)
	if err != nil {
		return nil, err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'mkit_migrations');`).Scan(&exists); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE "mkit_migrations" ("version" TEXT PRIMARY KEY, "name" TEXT NOT NULL, "checksum" TEXT NOT NULL, "applied_at" TEXT NOT NULL);`); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO "mkit_migrations" ("version", "name", "checksum", "applied_at") VALUES (?, ?, ?, ?);`,
		rec.Version, rec.Name, rec.Checksum, rec.AppliedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	return stmts, nil
}

func (p *directSQLiteTestProvider) ApplyDown(ctx context.Context, cl *mkit.Changelog, prev *mkit.Schema, version string) ([]string, error) {
	stmts, err := p.RenderDown(cl, prev)
	if err != nil {
		return nil, err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM "mkit_migrations" WHERE "version" = ?;`, version); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %v", mkit.ErrMigrationFailed, err)
	}
	return stmts, nil
}

func TestCLI_DirectInProcessUpDownStatusAndCheckDB(t *testing.T) {
	_ = mkit.RegisterDialect(directSQLiteTestDialect{})
	_ = mkit.RegisterProvider("sqlite_direct_test", func(ctx context.Context, dsn string) (mkit.Provider, func() error, error) {
		db, err := sql.Open("sqlite3", dsn)
		if err != nil {
			return nil, nil, err
		}
		if err := db.PingContext(ctx); err != nil {
			_ = db.Close()
			return nil, nil, err
		}
		return &directSQLiteTestProvider{db: db}, db.Close, nil
	})

	// 1. Generate changelogs in a Go project, then run direct up/status/down from
	//    a completely standalone directory with NO go.mod (like a Docker image!).
	projDir := setupSampleProject(t)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"init", "--dir", "./migrations", "--pkg", "./internal/domain/..."}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("init: %v\nstderr: %s", err, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"generate", "init"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("generate: %v\nstderr: %s", err, stderr.String())
	}

	// Copy generated YAML into a non-Go container-like directory (zero go.mod!).
	containerDir := t.TempDir()
	migDir := filepath.Join(containerDir, "migrations")
	if err := os.MkdirAll(migDir, 0o755); err != nil {
		t.Fatalf("mkdir migrations: %v", err)
	}
	migRaw, err := os.ReadFile(filepath.Join(projDir, "migrations", "0001_init.yml"))
	if err != nil {
		t.Fatalf("read 0001_init.yml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(migDir, "0001_init.yml"), migRaw, 0o644); err != nil {
		t.Fatalf("copy 0001_init.yml: %v", err)
	}

	dbPath := filepath.Join(containerDir, "prod.db")
	directArgs := []string{"--dialect", "sqlite_direct_test", "--dsn", dbPath}

	// Direct status on a fresh DB reports pending and MUST NOT create mkit_migrations.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"status"}, directArgs...), containerDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("direct mkit status (fresh DB) failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "0001") || !strings.Contains(stdout.String(), "pending") {
		t.Fatalf("unexpected direct status output on fresh DB:\n%s", stdout.String())
	}
	// Direct down on a fresh DB fails with ErrNoAppliedMigrations and MUST NOT create mkit_migrations.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"down"}, directArgs...), containerDir, strings.NewReader(""), &stdout, &stderr); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("direct mkit down (fresh DB) = %v, want ErrNoAppliedMigrations", err)
	}
	freshDB, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open fresh sqlite DB: %v", err)
	}
	var hasTracking bool
	if err := freshDB.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'mkit_migrations');`).Scan(&hasTracking); err != nil {
		_ = freshDB.Close()
		t.Fatalf("query sqlite_master: %v", err)
	}
	_ = freshDB.Close()
	if hasTracking {
		t.Fatal("status and down must not create mkit_migrations on a fresh database")
	}

	// Direct up (no --driver-import, no go.mod!).
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"up"}, directArgs...), containerDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("direct mkit up failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Applied 0001_init") {
		t.Fatalf("unexpected direct up output:\n%s", stdout.String())
	}

	// Direct status.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"status"}, directArgs...), containerDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("direct mkit status failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "0001") || !strings.Contains(stdout.String(), "applied") {
		t.Fatalf("unexpected direct status output:\n%s", stdout.String())
	}

	// Direct down.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"down"}, directArgs...), containerDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("direct mkit down failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Rolled back 0001_init") {
		t.Fatalf("unexpected direct down output:\n%s", stdout.String())
	}

	// Direct down again when tracking table is empty fails identically with ErrNoAppliedMigrations.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"down"}, directArgs...), containerDir, strings.NewReader(""), &stdout, &stderr); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("second direct mkit down = %v, want ErrNoAppliedMigrations", err)
	}

	// 2. Direct `mkit check --db` against projDir with NO --driver-import / --dialect-import!
	projDB := filepath.Join(projDir, "direct_check.db")
	projDirectArgs := []string{"--dialect", "sqlite_direct_test", "--dsn", projDB}

	// Before up -> pending migration caught.
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"check", "--db"}, projDirectArgs...), projDir, strings.NewReader(""), &stdout, &stderr); !errors.Is(err, mkit.ErrNotSynced) {
		t.Fatalf("expected ErrNotSynced before up, got %v (stderr=%s)", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "pending migrations (1): 0001_init") {
		t.Fatalf("unexpected direct check --db output before up:\n%s", stderr.String())
	}

	// Apply directly, then check --db passes!
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"up"}, projDirectArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("direct up in projDir: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"check", "--db"}, projDirectArgs...), projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("expected direct check --db to pass after up: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "OK: database, changelogs, and 2 model(s) are in sync.") {
		t.Fatalf("unexpected direct check --db OK output:\n%s", stdout.String())
	}

	// Edit model without generating -> direct check --db --verbose catches drift + prints YAML!
	userPath := filepath.Join(projDir, "internal", "domain", "user.go")
	origUser, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatalf("read user.go: %v", err)
	}
	if err := os.WriteFile(userPath, []byte(strings.Replace(string(origUser), `t.StringColumn("bio")`, "t.StringColumn(\"bio\")\n\tt.StringColumn(\"nickname\")", 1)), 0o644); err != nil {
		t.Fatalf("edit user.go: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run(append([]string{"check", "--db", "--verbose"}, projDirectArgs...), projDir, strings.NewReader(""), &stdout, &stderr); !errors.Is(err, mkit.ErrNotSynced) {
		t.Fatalf("expected ErrNotSynced on model drift, got %v", err)
	}
	if !strings.Contains(stderr.String(), `column "nickname"`) || !strings.Contains(stderr.String(), "type: add_column") {
		t.Fatalf("unexpected direct check --db --verbose output:\n%s", stderr.String())
	}
}
