package mkit_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/is-adjekofori/gokit/mkit"
)

// memProvider is a pure in-memory mkit.Provider with zero SQL/database/sql
// dependency, verifying that core mkit orchestrates migrations purely via
// Go/mkit domain types.
type memProvider struct {
	records     []mkit.AppliedRecord
	schema      *mkit.Schema
	applyUpHits int
	applyDnHits int
	loadErr     error
	failVersion string
}

func newMemProvider() *memProvider {
	return &memProvider{schema: &mkit.Schema{Version: mkit.SchemaVersion}}
}

func (p *memProvider) Name() string { return "memory_test" }

func (p *memProvider) RenderUp(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	steps, err := mkit.StepChangelog(cl, prev)
	if err != nil {
		return nil, err
	}
	var stmts []string
	for _, s := range steps {
		op := s.Operation
		switch op.Type {
		case mkit.OpCreateTable:
			stmts = append(stmts, fmt.Sprintf("CREATE TABLE %q", op.TableDef.Name))
		case mkit.OpDropTable:
			stmts = append(stmts, fmt.Sprintf("DROP TABLE %q", op.Table))
		case mkit.OpRenameTable:
			stmts = append(stmts, fmt.Sprintf("RENAME TABLE %q TO %q", op.From, op.To))
		case mkit.OpAddColumn:
			stmts = append(stmts, fmt.Sprintf("ADD COLUMN %q.%q", op.Table, op.Column.Name))
		case mkit.OpDropColumn:
			stmts = append(stmts, fmt.Sprintf("DROP COLUMN %q.%q", op.Table, op.ColumnName))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("RENAME COLUMN %q.%q TO %q", op.Table, op.From, op.To))
		case mkit.OpCreateIndex:
			stmts = append(stmts, fmt.Sprintf("CREATE INDEX %q ON %q", op.Index.Name, op.Table))
		case mkit.OpDropIndex:
			stmts = append(stmts, fmt.Sprintf("DROP INDEX %q", op.Name))
		default:
			stmts = append(stmts, string(op.Type))
		}
	}
	return stmts, nil
}

func (p *memProvider) RenderDown(cl *mkit.Changelog, prev *mkit.Schema) ([]string, error) {
	steps, err := mkit.StepChangelog(cl, prev)
	if err != nil {
		return nil, err
	}
	var stmts []string
	for i := len(steps) - 1; i >= 0; i-- {
		op := steps[i].Operation
		switch op.Type {
		case mkit.OpCreateTable:
			stmts = append(stmts, fmt.Sprintf("DROP TABLE %q", op.TableDef.Name))
		case mkit.OpDropTable:
			stmts = append(stmts, fmt.Sprintf("CREATE TABLE %q", op.Table))
		case mkit.OpRenameTable:
			stmts = append(stmts, fmt.Sprintf("RENAME TABLE %q TO %q", op.To, op.From))
		case mkit.OpAddColumn:
			stmts = append(stmts, fmt.Sprintf("DROP COLUMN %q.%q", op.Table, op.Column.Name))
		case mkit.OpDropColumn:
			stmts = append(stmts, fmt.Sprintf("ADD COLUMN %q.%q", op.Table, op.ColumnName))
		case mkit.OpRenameColumn:
			stmts = append(stmts, fmt.Sprintf("RENAME COLUMN %q.%q TO %q", op.Table, op.To, op.From))
		case mkit.OpCreateIndex:
			stmts = append(stmts, fmt.Sprintf("DROP INDEX %q", op.Index.Name))
		case mkit.OpDropIndex:
			stmts = append(stmts, fmt.Sprintf("CREATE INDEX %q ON %q", op.Name, op.Table))
		default:
			stmts = append(stmts, "UNDO "+string(op.Type))
		}
	}
	return stmts, nil
}

func (p *memProvider) LoadApplied(context.Context) ([]mkit.AppliedRecord, error) {
	if p.loadErr != nil {
		return nil, p.loadErr
	}
	return slices.Clone(p.records), nil
}

func (p *memProvider) ApplyUp(_ context.Context, cl *mkit.Changelog, prev *mkit.Schema, record mkit.AppliedRecord) ([]string, error) {
	p.applyUpHits++
	if p.failVersion != "" && record.Version == p.failVersion {
		return nil, fmt.Errorf("%w: simulated execution failure on %s", mkit.ErrMigrationFailed, record.Version)
	}
	stmts, err := p.RenderUp(cl, prev)
	if err != nil {
		return nil, err
	}
	next, err := mkit.Apply(prev, cl)
	if err != nil {
		return nil, err
	}
	p.schema = next
	p.records = append(p.records, record)
	return stmts, nil
}

func (p *memProvider) ApplyDown(_ context.Context, cl *mkit.Changelog, prev *mkit.Schema, version string) ([]string, error) {
	p.applyDnHits++
	stmts, err := p.RenderDown(cl, prev)
	if err != nil {
		return nil, err
	}
	p.schema = prev
	p.records = slices.DeleteFunc(p.records, func(r mkit.AppliedRecord) bool {
		return r.Version == version
	})
	return stmts, nil
}

func TestNewRunner_Validation(t *testing.T) {
	if _, err := mkit.NewRunner(mkit.RunnerConfig{FS: fstest.MapFS{}}); err == nil {
		t.Fatal("expected error for nil Provider")
	}
	if _, err := mkit.NewRunner(mkit.RunnerConfig{Provider: newMemProvider()}); err == nil {
		t.Fatal("expected error for nil FS")
	}
}

func TestRunner_UpDownStatusPreviewAndChecksumGuard(t *testing.T) {
	ctx := context.Background()
	prov := newMemProvider()
	dir := t.TempDir()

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
		Provider: prov,
		FS:       os.DirFS(dir),
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 1. Offline Preview renders both UP and DOWN without calling provider DB methods.
	preview, err := runner.Preview("0002")
	if err != nil {
		t.Fatalf("Preview(0002) failed: %v", err)
	}
	if preview.Version != "0002" || preview.Name != "rename_bio" || len(preview.Up) == 0 || len(preview.Down) == 0 {
		t.Fatalf("unexpected Preview(0002): %+v", preview)
	}
	if !strings.Contains(strings.Join(preview.Up, "\n"), `RENAME COLUMN "users"."bio" TO "about"`) ||
		!strings.Contains(strings.Join(preview.Down, "\n"), `RENAME COLUMN "users"."about" TO "bio"`) {
		t.Fatalf("Preview(0002) missing expected rename statements: up=%v down=%v", preview.Up, preview.Down)
	}
	if prov.applyUpHits != 0 || prov.applyDnHits != 0 {
		t.Fatal("Preview must not invoke ApplyUp or ApplyDown")
	}

	// 2. UpN(1) applies only 0001_init.
	applied1, err := runner.UpN(ctx, 1)
	if err != nil || len(applied1) != 1 || applied1[0].Version != "0001" {
		t.Fatalf("UpN(1) = (%+v, %v)", applied1, err)
	}
	if prov.schema.Table("users").Column("bio") == nil {
		t.Fatal("expected v1 schema to contain bio column")
	}

	// Status should show 1 applied + 2 pending.
	statuses, err := runner.Status(ctx)
	if err != nil || len(statuses) != 3 {
		t.Fatalf("Status = (%+v, %v)", statuses, err)
	}
	if statuses[0].State != mkit.StateApplied || statuses[1].State != mkit.StatePending || statuses[2].State != mkit.StatePending {
		t.Fatalf("unexpected states: %+v", statuses)
	}

	// 3. Up applies remaining 0002 & 0003.
	appliedRest, err := runner.Up(ctx)
	if err != nil || len(appliedRest) != 2 {
		t.Fatalf("Up = (%+v, %v), want 2", appliedRest, err)
	}
	if prov.schema.Table("users").Column("about") == nil || prov.schema.Table("users").Column("phone") == nil {
		t.Fatal("expected v3 schema to contain about and phone columns")
	}

	// Re-running Up is a clean no-op without calling ApplyUp again.
	hitsBefore := prov.applyUpHits
	again, err := runner.Up(ctx)
	if err != nil || len(again) != 0 || prov.applyUpHits != hitsBefore {
		t.Fatalf("second Up = (%+v, %v), hits=%d->%d", again, err, hitsBefore, prov.applyUpHits)
	}

	// 4. Down(2) rolls back 0003 and 0002, restoring bio column state.
	rolled, err := runner.Down(ctx, 2)
	if err != nil || len(rolled) != 2 || rolled[0].Version != "0003" || rolled[1].Version != "0002" {
		t.Fatalf("Down(2) = (%+v, %v)", rolled, err)
	}
	if prov.schema.Table("users").Column("bio") == nil || prov.schema.Table("users").Column("phone") != nil {
		t.Fatal("expected rolled-back schema to restore bio and remove phone")
	}

	// 5. Modifying an already-applied YAML triggers ErrChecksumMismatch and Status flag.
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

	// 6. Deleting an applied YAML triggers ErrMissingChangelog and StateMissingFile.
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

func TestRunner_LazyWriteReadOnlyAndErrorPropagation(t *testing.T) {
	ctx := context.Background()
	prov := newMemProvider()
	dir := t.TempDir()

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		Provider: prov,
		FS:       os.DirFS(dir),
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 1. Empty directory: Status, CheckDBSync, Up, and Down never invoke ApplyUp or ApplyDown.
	statuses, err := runner.Status(ctx)
	if err != nil || len(statuses) != 0 {
		t.Fatalf("Status(empty) = (%+v, %v), want empty", statuses, err)
	}
	if err := runner.CheckDBSync(ctx); err != nil {
		t.Fatalf("CheckDBSync(empty) = %v, want nil", err)
	}
	applied, err := runner.Up(ctx)
	if err != nil || len(applied) != 0 {
		t.Fatalf("Up(empty) = (%+v, %v), want empty", applied, err)
	}
	if _, err := runner.Down(ctx, 1); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("Down(empty) = %v, want ErrNoAppliedMigrations", err)
	}
	if prov.applyUpHits != 0 || prov.applyDnHits != 0 {
		t.Fatalf("expected zero provider writes, got up=%d down=%d", prov.applyUpHits, prov.applyDnHits)
	}

	// 2. Add a changelog: Status and Down still do not mutate provider state.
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
		t.Fatalf("Status(pending) = (%+v, %v), want 1 pending", statuses, err)
	}
	if _, err := runner.Down(ctx, 1); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("Down(0 applied) = %v, want ErrNoAppliedMigrations", err)
	}
	if prov.applyUpHits != 0 || prov.applyDnHits != 0 {
		t.Fatalf("Status/Down must not write, got up=%d down=%d", prov.applyUpHits, prov.applyDnHits)
	}

	// 3. Simulated provider ApplyUp failure surfaces ErrMigrationFailed without recording state.
	prov.failVersion = "0001"
	if _, err := runner.Up(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("Up(simulated failure) = %v, want ErrMigrationFailed", err)
	}
	if len(prov.records) != 0 {
		t.Fatalf("expected 0 records after failed ApplyUp, got %+v", prov.records)
	}
	prov.failVersion = ""

	// 4. Up succeeds, Down rolls back, and a second Down returns ErrNoAppliedMigrations.
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if _, err := runner.Down(ctx, 1); err != nil {
		t.Fatalf("Down(1): %v", err)
	}
	if _, err := runner.Down(ctx, 1); !errors.Is(err, mkit.ErrNoAppliedMigrations) {
		t.Fatalf("second Down(1) = %v, want ErrNoAppliedMigrations", err)
	}

	// 5. LoadApplied errors surface directly without being masked.
	prov.loadErr = fmt.Errorf("%w: connection lost", mkit.ErrMigrationFailed)
	if _, err := runner.Status(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("Status(loadErr) = %v, want ErrMigrationFailed", err)
	}
	if err := runner.CheckDBSync(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("CheckDBSync(loadErr) = %v, want ErrMigrationFailed", err)
	}
}
