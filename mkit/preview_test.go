package mkit_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/is-adjekofori/gokit/mkit"
)

func TestPreview_OfflineUpAndDownAndErrors(t *testing.T) {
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

	// Preview middle version 0002 via standalone PreviewDir: replays 0001 to infer DOWN accurately.
	p2, err := mkit.PreviewDir(dir, sqliteTestDialect{}, "0002")
	if err != nil {
		t.Fatalf("PreviewDir(0002): %v", err)
	}
	if p2.Version != "0002" || p2.Name != "rename_bio" || p2.Filename != "0002_rename_bio.yml" {
		t.Fatalf("unexpected metadata: %+v", p2)
	}
	upSQL := strings.Join(p2.Up, "\n")
	downSQL := strings.Join(p2.Down, "\n")
	if !strings.Contains(upSQL, `RENAME COLUMN "bio" TO "about"`) || !strings.Contains(upSQL, `CREATE INDEX`) {
		t.Fatalf("unexpected Up SQL:\n%s", upSQL)
	}
	if !strings.Contains(downSQL, `RENAME COLUMN "about" TO "bio"`) || !strings.Contains(downSQL, `DROP INDEX`) {
		t.Fatalf("unexpected Down SQL:\n%s", downSQL)
	}

	// Runner.Preview is completely offline: succeeds even when the DB handle is already closed!
	db := openTestSQLite(t)
	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:      db,
		FS:      os.DirFS(dir),
		Dialect: sqliteTestDialect{},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	_ = db.Close()

	p3, err := runner.Preview("0003")
	if err != nil {
		t.Fatalf("Runner.Preview(0003) on closed DB failed: %v", err)
	}
	if p3.Version != "0003" || !strings.Contains(strings.Join(p3.Up, "\n"), `ADD COLUMN "phone"`) {
		t.Fatalf("unexpected Runner.Preview(0003): %+v", p3)
	}

	// Missing version returns ErrMissingChangelog.
	if _, err := mkit.Preview(os.DirFS(dir), sqliteTestDialect{}, "9999"); !errors.Is(err, mkit.ErrMissingChangelog) {
		t.Fatalf("Preview(9999) = %v, want ErrMissingChangelog", err)
	}

	// Missing directory returns ErrMissingChangelog.
	if _, err := mkit.PreviewDir(filepath.Join(dir, "does_not_exist"), sqliteTestDialect{}, "0001"); !errors.Is(err, mkit.ErrMissingChangelog) {
		t.Fatalf("PreviewDir(missing dir) = %v, want ErrMissingChangelog", err)
	}

	// Input validation errors.
	if _, err := mkit.Preview(nil, sqliteTestDialect{}, "0001"); err == nil {
		t.Fatal("expected error for nil fsys")
	}
	if _, err := mkit.Preview(fstest.MapFS{}, nil, "0001"); err == nil {
		t.Fatal("expected error for nil dialect")
	}
	if _, err := mkit.Preview(fstest.MapFS{}, sqliteTestDialect{}, "   "); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Fatalf("Preview(empty version) = %v, want ErrInvalidOperation", err)
	}
}
