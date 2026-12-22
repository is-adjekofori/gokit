package mkit_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
)

func TestStore_MarshalUnmarshalRoundTripAndStrictFields(t *testing.T) {
	v1 := mustCollect(t, sampleUser{}, &sampleJob{})
	cl, err := mkit.Diff(nil, v1, nil)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	cl.Name = "initial_schema"

	raw, err := mkit.MarshalChangelog(cl)
	if err != nil {
		t.Fatalf("MarshalChangelog: %v", err)
	}

	got, err := mkit.UnmarshalChangelog(raw)
	if err != nil {
		t.Fatalf("UnmarshalChangelog: %v", err)
	}
	replayed, err := mkit.Replay(got)
	if err != nil {
		t.Fatalf("Replay(unmarshaled): %v", err)
	}
	if !replayed.Equal(v1) {
		t.Fatalf("replayed schema after YAML round-trip != v1")
	}

	// Verify strict YAML parsing catches hand-edit key typos.
	badYAML := []byte("version: 1\nname: bad\noperations:\n  - type: add_column\n    table: users\n    colunm:\n      name: x\n      type: string\n")
	if _, err := mkit.UnmarshalChangelog(badYAML); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Fatalf("expected ErrInvalidOperation on typo key, got %v", err)
	}
	if _, err := mkit.UnmarshalChangelog([]byte("   ")); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Fatalf("expected ErrInvalidOperation on empty yaml, got %v", err)
	}
	if _, err := mkit.UnmarshalChangelog([]byte("version: 99\noperations: []\n")); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Fatalf("expected ErrInvalidOperation on unsupported version, got %v", err)
	}
}

func TestStore_LoadChangelogsOrderingAndErrors(t *testing.T) {
	clYAML := "version: 1\noperations: []\n"
	memFS := fstest.MapFS{
		"0010_tenth.yml":  {Data: []byte(clYAML)},
		"0002_second.yaml": {Data: []byte(clYAML)},
		"0001_first.yml":  {Data: []byte(clYAML)},
		"README.md":       {Data: []byte("ignored")},
		"mkit.config.yml": {Data: []byte("ignored")},
		"notes.yml":       {Data: []byte("ignored — no numeric prefix")},
		"subdir/0003.yml": {Data: []byte(clYAML)},
	}

	files, err := mkit.LoadChangelogs(memFS)
	if err != nil {
		t.Fatalf("LoadChangelogs: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("len(files) = %d, want 3", len(files))
	}
	if files[0].Version != "0001" || files[1].Version != "0002" || files[2].Version != "0010" {
		t.Fatalf("unexpected order: %q, %q, %q", files[0].Version, files[1].Version, files[2].Version)
	}
	if files[0].Checksum == "" || files[0].Changelog.Name != "first" {
		t.Fatalf("unexpected file metadata: %+v", files[0])
	}

	// Duplicate version detection.
	dupFS := fstest.MapFS{
		"0001_a.yml":  {Data: []byte(clYAML)},
		"0001_b.yaml": {Data: []byte(clYAML)},
	}
	if _, err := mkit.LoadChangelogs(dupFS); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Fatalf("expected ErrInvalidOperation on duplicate version, got %v", err)
	}
}

func TestStore_GenerateSequentialTimestampCustomDirAndDryRun(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "custom", "db", "changelogs")

	userV1 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("bio")
	})
	userV2 := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("about").NotNull()
	})

	// 1. Initial sequential migration in custom directory (dir doesn't exist yet).
	cf1, err := mkit.Generate(customDir, "Initial Schema!", []mkit.Migrator{userV1}, nil, mkit.GenerateOptions{})
	if err != nil {
		t.Fatalf("Generate v1: %v", err)
	}
	if cf1.Filename != "0001_initial_schema.yml" {
		t.Fatalf("cf1.Filename = %q, want 0001_initial_schema.yml", cf1.Filename)
	}
	if _, err := os.Stat(filepath.Join(customDir, cf1.Filename)); err != nil {
		t.Fatalf("expected file on disk: %v", err)
	}

	// 2. Re-running with same models returns ErrNoChanges.
	if _, err := mkit.Generate(customDir, "noop", []mkit.Migrator{userV1}, nil, mkit.GenerateOptions{}); !errors.Is(err, mkit.ErrNoChanges) {
		t.Fatalf("expected ErrNoChanges, got %v", err)
	}

	// 3. DryRun returns preview without writing a file.
	resolver := &stubResolver{
		columnRenames: map[string]map[string]string{
			"users": {"bio": "about"},
		},
	}
	dryCF, err := mkit.Generate(customDir, "rename-bio", []mkit.Migrator{userV2}, resolver, mkit.GenerateOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Generate dry-run: %v", err)
	}
	if dryCF.Filename != "0002_rename_bio.yml" {
		t.Fatalf("dryCF.Filename = %q, want 0002_rename_bio.yml", dryCF.Filename)
	}
	if _, err := os.Stat(filepath.Join(customDir, dryCF.Filename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run should not write file, stat err = %v", err)
	}

	// 4. Write v2 with rename resolver.
	cf2, err := mkit.Generate(customDir, "rename-bio", []mkit.Migrator{userV2}, resolver, mkit.GenerateOptions{})
	if err != nil {
		t.Fatalf("Generate v2: %v", err)
	}
	if cf2.Filename != "0002_rename_bio.yml" {
		t.Fatalf("cf2.Filename = %q, want 0002_rename_bio.yml", cf2.Filename)
	}

	// 5. Timestamp numbering with fixed clock (and collision increment).
	tsDir := filepath.Join(t.TempDir(), "ts_migs")
	fixedNow := func() time.Time { return time.Date(2026, 12, 19, 1, 30, 0, 0, time.UTC) }
	ts1, err := mkit.SaveChangelog(tsDir, "first", cf1.Changelog, mkit.SaveOptions{
		Numbering: mkit.NumberingTimestamp,
		Now:       fixedNow,
	})
	if err != nil {
		t.Fatalf("SaveChangelog ts1: %v", err)
	}
	if ts1.Filename != "20261219013000_first.yml" {
		t.Fatalf("ts1.Filename = %q", ts1.Filename)
	}
	ts2, err := mkit.SaveChangelog(tsDir, "second", cf2.Changelog, mkit.SaveOptions{
		Numbering: mkit.NumberingTimestamp,
		Now:       fixedNow,
	})
	if err != nil {
		t.Fatalf("SaveChangelog ts2: %v", err)
	}
	if ts2.Filename != "20261219013001_second.yml" {
		t.Fatalf("ts2.Filename = %q, want incremented second", ts2.Filename)
	}

	// 6. MarshalSchema produces clean YAML.
	schemaYAML, err := mkit.MarshalSchema(mustCollect(t, userV1))
	if err != nil || !strings.Contains(string(schemaYAML), "name: users") {
		t.Fatalf("MarshalSchema failed: %v, %s", err, schemaYAML)
	}
}
