package mkit_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
)

// noDDLTestDialect wraps sqliteTestDialect but fails on RenderUp so tests can
// prove CheckSync, CheckDBSync, Status, and Down never invoke DDL on either a
// fresh database (no tracking table) or an already-migrated database.
type noDDLTestDialect struct {
	sqliteTestDialect
}

func (noDDLTestDialect) RenderUp(*mkit.Changelog, *mkit.Schema) ([]string, error) {
	return nil, errors.New("DDL forbidden in read-only operation")
}

func TestRunner_CheckSync_AndRegisterModes(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t)
	dir := t.TempDir()

	userModel := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull()
	})
	jobModel := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("jobs")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.Int64Column("user_id").NotNull().References("users", "id")
	})

	if _, err := mkit.Generate(dir, "init", []mkit.Migrator{userModel, jobModel}, nil, mkit.GenerateOptions{}); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	// 1. Fresh DB (no tracking table): read-only CheckDBSync and CheckSync MUST NOT invoke DDL.
	freshReadOnlyRunner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: noDDLTestDialect{},
		Models:  []mkit.Migrator{userModel, jobModel},
	})
	if err != nil {
		t.Fatalf("NewRunner(fresh noDDL): %v", err)
	}
	if err := freshReadOnlyRunner.CheckDBSync(ctx); !errors.Is(err, mkit.ErrNotSynced) || !errors.Is(err, mkit.ErrPendingMigrations) {
		t.Fatalf("fresh read-only CheckDBSync = %v, want ErrNotSynced + ErrPendingMigrations", err)
	}
	if err := freshReadOnlyRunner.CheckSync(ctx); !errors.Is(err, mkit.ErrNotSynced) || !errors.Is(err, mkit.ErrPendingMigrations) {
		t.Fatalf("fresh read-only CheckSync = %v, want ErrNotSynced + ErrPendingMigrations", err)
	}

	// Zero models registered: CheckSync fails loudly with ErrInvalidSchema.
	runnerNoModels, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: sqliteTestDialect{},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if err := runnerNoModels.CheckSync(ctx); !errors.Is(err, mkit.ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema when 0 models registered, got %v", err)
	}

	// CheckDBSync works with 0 models and detects the pending migration.
	err = runnerNoModels.CheckDBSync(ctx)
	if !errors.Is(err, mkit.ErrNotSynced) || !errors.Is(err, mkit.ErrPendingMigrations) {
		t.Fatalf("expected ErrNotSynced + ErrPendingMigrations from CheckDBSync, got %v", err)
	}

	// Apply migration, then CheckDBSync passes.
	if _, err := runnerNoModels.Up(ctx); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if err := runnerNoModels.CheckDBSync(ctx); err != nil {
		t.Fatalf("expected nil CheckDBSync after Up, got %v", err)
	}

	// 2. Registering via RunnerConfig.Models + chained Register(...) both combine cleanly.
	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: sqliteTestDialect{},
		Models:  []mkit.Migrator{userModel},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	runner.Register(jobModel)

	if err := runner.CheckSync(ctx); err != nil {
		t.Fatalf("expected CheckSync to pass when DB, changelogs, and models match, got %v", err)
	}

	// 3. Read-only safety on an already-migrated DB: CheckSync and CheckDBSync MUST NOT invoke DDL.
	readOnlyRunner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: noDDLTestDialect{},
		Models:  []mkit.Migrator{userModel, jobModel},
	})
	if err != nil {
		t.Fatalf("NewRunner(noDDL): %v", err)
	}
	if err := readOnlyRunner.CheckDBSync(ctx); err != nil {
		t.Fatalf("read-only CheckDBSync should not invoke DDL: %v", err)
	}
	if err := readOnlyRunner.CheckSync(ctx); err != nil {
		t.Fatalf("read-only CheckSync should not invoke DDL: %v", err)
	}
}

func TestRunner_CheckSync_CombinedPendingAndModelDrift(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t)
	dir := t.TempDir()

	v1 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull()
	})
	v2 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull()
		t.StringColumn("bio")
	})
	// v3 adds phone in Go code WITHOUT generating a changelog!
	v3Drifted := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull()
		t.StringColumn("bio")
		t.StringColumn("phone").MaxLen(32)
	})

	if _, err := mkit.Generate(dir, "init", []mkit.Migrator{v1}, nil, mkit.GenerateOptions{}); err != nil {
		t.Fatalf("Generate v1: %v", err)
	}
	if _, err := mkit.Generate(dir, "add_bio", []mkit.Migrator{v2}, nil, mkit.GenerateOptions{}); err != nil {
		t.Fatalf("Generate v2: %v", err)
	}

	// Apply ONLY 0001 so 0002 is pending, while registering v3Drifted so models ALSO drifted.
	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: sqliteTestDialect{},
		Models:  []mkit.Migrator{v3Drifted},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.UpN(ctx, 1); err != nil {
		t.Fatalf("UpN(1): %v", err)
	}

	err = runner.CheckSync(ctx)
	if err == nil {
		t.Fatal("expected SyncError for combined pending migration + model drift")
	}
	if !errors.Is(err, mkit.ErrNotSynced) {
		t.Errorf("expected errors.Is(err, ErrNotSynced), got %v", err)
	}
	if !errors.Is(err, mkit.ErrPendingMigrations) {
		t.Errorf("expected errors.Is(err, ErrPendingMigrations), got %v", err)
	}
	if !errors.Is(err, mkit.ErrSchemaDrift) {
		t.Errorf("expected errors.Is(err, ErrSchemaDrift), got %v", err)
	}

	var syncErr *mkit.SyncError
	if !errors.As(err, &syncErr) {
		t.Fatalf("expected *mkit.SyncError, got %T", err)
	}
	if len(syncErr.Pending) != 1 || syncErr.Pending[0].Version != "0002" {
		t.Errorf("Pending = %+v, want [0002]", syncErr.Pending)
	}
	if !syncErr.Drift.HasDrift() || !strings.Contains(syncErr.Error(), `column "phone"`) {
		t.Errorf("expected phone drift in SyncError:\n%s", syncErr.Error())
	}

	// Now apply 0002 -> CheckDBSync passes, while CheckSync STILL catches the model drift!
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if err := runner.CheckDBSync(ctx); err != nil {
		t.Fatalf("expected CheckDBSync to pass after Up, got %v", err)
	}
	err = runner.CheckSync(ctx)
	if !errors.Is(err, mkit.ErrNotSynced) || !errors.Is(err, mkit.ErrSchemaDrift) {
		t.Fatalf("expected ErrNotSynced + ErrSchemaDrift after Up, got %v", err)
	}
	if errors.Is(err, mkit.ErrPendingMigrations) {
		t.Fatalf("did not expect ErrPendingMigrations after Up, got %v", err)
	}
}

func TestRunner_CheckSync_ChecksumMissingAndOutOfOrder(t *testing.T) {
	ctx := context.Background()
	db := openTestSQLite(t)
	dir := t.TempDir()

	v1 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().MaxLen(255)
	})
	v2 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().MaxLen(255)
		t.StringColumn("bio")
	})

	cf1, err := mkit.Generate(dir, "init", []mkit.Migrator{v1}, nil, mkit.GenerateOptions{})
	if err != nil {
		t.Fatalf("Generate v1: %v", err)
	}
	cf2, err := mkit.Generate(dir, "add_bio", []mkit.Migrator{v2}, nil, mkit.GenerateOptions{})
	if err != nil {
		t.Fatalf("Generate v2: %v", err)
	}

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: sqliteTestDialect{},
		Models:  []mkit.Migrator{v2},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("Up: %v", err)
	}

	// 1. Hand-edit already-applied 0001_init.yml (max_len: 255 -> 120):
	// CheckSync catches BOTH checksum mismatch AND model drift!
	mig1Path := filepath.Join(dir, cf1.Filename)
	origBytes, err := os.ReadFile(mig1Path)
	if err != nil {
		t.Fatalf("read 0001: %v", err)
	}
	edited := strings.Replace(string(origBytes), "max_len: 255", "max_len: 120", 1)
	if err := os.WriteFile(mig1Path, []byte(edited), 0o644); err != nil {
		t.Fatalf("tamper 0001: %v", err)
	}

	err = runner.CheckSync(ctx)
	if !errors.Is(err, mkit.ErrNotSynced) || !errors.Is(err, mkit.ErrChecksumMismatch) || !errors.Is(err, mkit.ErrSchemaDrift) {
		t.Fatalf("expected ErrNotSynced + ErrChecksumMismatch + ErrSchemaDrift, got %v", err)
	}

	// 2. Delete already-applied 0001_init.yml while 0002_add_bio.yml still depends on it:
	// CheckSync must surface ErrMissingChangelog rather than masking it behind ErrInvalidOperation!
	if err := os.Remove(mig1Path); err != nil {
		t.Fatalf("remove 0001: %v", err)
	}
	err = runner.CheckSync(ctx)
	if !errors.Is(err, mkit.ErrNotSynced) || !errors.Is(err, mkit.ErrMissingChangelog) {
		t.Fatalf("expected ErrNotSynced + ErrMissingChangelog, got %v", err)
	}

	// 3. Restore 0001 and simulate out-of-order history (0002 applied while 0001 missing from tracking table).
	if err := os.WriteFile(mig1Path, origBytes, 0o644); err != nil {
		t.Fatalf("restore 0001: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM "mkit_migrations" WHERE "version" = '0001';`); err != nil {
		t.Fatalf("delete 0001 tracking row: %v", err)
	}
	err = runner.CheckSync(ctx)
	if !errors.Is(err, mkit.ErrNotSynced) || !errors.Is(err, mkit.ErrPendingMigrations) || !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("expected ErrNotSynced + ErrPendingMigrations + ErrMigrationFailed (out-of-order), got %v", err)
	}
	var syncErr *mkit.SyncError
	if !errors.As(err, &syncErr) || len(syncErr.OutOfOrder) != 1 || syncErr.OutOfOrder[0].Version != cf2.Version {
		t.Fatalf("expected OutOfOrder=[0002], got %+v", syncErr)
	}
}
