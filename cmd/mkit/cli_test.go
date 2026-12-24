package main

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

	// Add a minimal custom SQLite dialect package inside the sample project so we can
	// also test mkit up / status / down end-to-end against a real SQLite file database.
	sqliteDir := filepath.Join(projDir, "internal", "sqlitedialect")
	if err := os.MkdirAll(sqliteDir, 0o755); err != nil {
		t.Fatalf("mkdir sqlitedialect: %v", err)
	}
	sqliteDialectSrc := `package sqlitedialect

import (
	"fmt"
	"strings"

	"github.com/is-adjekofori/gokit/mkit"
)

func init() {
	_ = mkit.RegisterDialect(dialect{})
}

type dialect struct{}

func (dialect) Name() string        { return "sqlite" }
func (dialect) QuoteIdent(s string) string { return ` + "`\"` + strings.ReplaceAll(s, `\"`, `\"\"`) + `\"`" + ` }
func (dialect) Placeholder(int) string     { return "?" }

func (dialect) ColumnTypeSQL(col *mkit.Column) (string, error) {
	switch col.Type {
	case mkit.TypeInt, mkit.TypeInt64, mkit.TypeBool:
		return "INTEGER", nil
	case mkit.TypeFloat64, mkit.TypeDecimal:
		return "REAL", nil
	default:
		return "TEXT", nil
	}
}

func (d dialect) CreateMigrationsTableSQL(tableName string) string {
	return fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (\"version\" TEXT PRIMARY KEY, \"name\" TEXT NOT NULL, \"checksum\" TEXT NOT NULL, \"applied_at\" TEXT NOT NULL);", d.QuoteIdent(tableName))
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
				tSQL, _ := d.ColumnTypeSQL(col)
				line := d.QuoteIdent(col.Name) + " " + tSQL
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
			stmts = append(stmts, fmt.Sprintf("CREATE TABLE %s (%s);", d.QuoteIdent(op.TableDef.Name), strings.Join(parts, ", ")))
		case mkit.OpAddColumn:
			tSQL, _ := d.ColumnTypeSQL(op.Column)
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.Column.Name), tSQL))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.From), d.QuoteIdent(op.To)))
		case mkit.OpCreateIndex:
			cols := make([]string, len(op.Index.Columns))
			for i, c := range op.Index.Columns {
				cols[i] = d.QuoteIdent(c)
			}
			stmts = append(stmts, fmt.Sprintf("CREATE INDEX %s ON %s (%s);", d.QuoteIdent(op.Index.Name), d.QuoteIdent(op.Table), strings.Join(cols, ", ")))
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
			stmts = append(stmts, fmt.Sprintf("DROP TABLE %s;", d.QuoteIdent(op.TableDef.Name)))
		case mkit.OpAddColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.Column.Name)))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s;", d.QuoteIdent(op.Table), d.QuoteIdent(op.To), d.QuoteIdent(op.From)))
		case mkit.OpCreateIndex:
			stmts = append(stmts, fmt.Sprintf("DROP INDEX %s;", d.QuoteIdent(op.Index.Name)))
		}
	}
	return stmts, nil
}
`
	if err := os.WriteFile(filepath.Join(sqliteDir, "sqlite.go"), []byte(sqliteDialectSrc), 0o644); err != nil {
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

	// 7. mkit preview infers postgres from --dsn postgres://...
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "0002", "--dsn", "postgres://user:pass@localhost:5432/app"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit preview with postgres DSN failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), `ALTER TABLE "users" RENAME COLUMN "bio" TO "about";`) ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" ADD COLUMN "phone" VARCHAR(32);`) {
		t.Fatalf("unexpected preview UP output:\n%s", stdout.String())
	}

	// 8. mkit preview --down with explicit --dialect postgres.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "0002", "--down", "--dialect", "postgres"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit preview --down failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), `ALTER TABLE "users" DROP COLUMN "phone";`) ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" RENAME COLUMN "about" TO "bio";`) {
		t.Fatalf("unexpected preview DOWN output:\n%s", stdout.String())
	}

	// 9. End-to-end mkit up, status, and down against a real SQLite DB file,
	// inferring dialect ("sqlite") from the .db DSN and driver ("sqlite3") from driver_import!
	dbPath := filepath.Join(projDir, "app.db")
	t.Setenv("TEST_SAMPLE_DSN", dbPath)

	dbFlagsArgs := []string{
		"--dsn-env", "TEST_SAMPLE_DSN",
		"--driver-import", "github.com/mattn/go-sqlite3",
		"--dialect-import", "example.com/sampleapp/internal/sqlitedialect",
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
		"--driver-import", "github.com/mattn/go-sqlite3",
		"--dialect-import", "example.com/sampleapp/internal/sqlitedialect",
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
