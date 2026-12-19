package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
)

func setupSampleProject(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	projDir := t.TempDir()
	goMod := "module example.com/sampleapp\n\ngo 1.26.0\n\n" +
		"require github.com/is-adjekofori/gokit v0.0.0\n\n" +
		"require gopkg.in/yaml.v3 v3.0.1 // indirect\n\n" +
		"replace github.com/is-adjekofori/gokit => " + repoRoot + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	// Copy go.sum from gokit so transitive dependencies (yaml.v3) resolve offline.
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

	return projDir
}

func TestCLI_EndToEndWorkflowWithCustomDirAndInteractiveRename(t *testing.T) {
	projDir := setupSampleProject(t)

	// 1. mkit init with custom migrations directory.
	var stdout, stderr bytes.Buffer
	if err := run([]string{"init", "--dir", "./db/changelogs", "--pkg", "./internal/domain/..."}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit init failed: %v\nstderr: %s", err, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(projDir, "mkit.yml")); err != nil {
		t.Fatalf("expected mkit.yml: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projDir, "db", "changelogs")); err != nil {
		t.Fatalf("expected custom db/changelogs dir: %v", err)
	}

	// 2. mkit inspect discovers User (aliased import, value recv) and Job (pointer recv), warns on unexportedModel.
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

	// 3. mkit generate initial_schema writes ONLY YAML changelog to custom dir (no .sql files!).
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"generate", "initial_schema"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit generate init failed: %v\nstderr: %s", err, stderr.String())
	}
	mig1Path := filepath.Join(projDir, "db", "changelogs", "0001_initial_schema.yml")
	if _, err := os.Stat(mig1Path); err != nil {
		t.Fatalf("expected 0001_initial_schema.yml: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(projDir, "db", "changelogs"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			t.Fatalf("unexpected .sql file stored on disk: %s", e.Name())
		}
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

	// 5. Modify User model: rename bio -> about (NotNull) and add phone;
	// run interactive generate with stdin choosing [1] Renamed to "about".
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
	// Candidates are sorted alphabetically: [1] "about", [2] "phone". Choose 1!
	if err := run([]string{"generate", "rename_bio"}, projDir, strings.NewReader("1\n"), &stdout, &stderr); err != nil {
		t.Fatalf("mkit generate rename_bio failed: %v\nstderr: %s", err, stderr.String())
	}

	mig2Path := filepath.Join(projDir, "db", "changelogs", "0002_rename_bio.yml")
	raw2, err := os.ReadFile(mig2Path)
	if err != nil {
		t.Fatalf("read 0002_rename_bio.yml: %v", err)
	}
	cl2, err := mkit.UnmarshalChangelog(raw2)
	if err != nil {
		t.Fatalf("parse 0002_rename_bio.yml: %v", err)
	}
	var sawRename, sawAdd, sawAlter bool
	for _, op := range cl2.Operations {
		switch op.Type {
		case mkit.OpRenameColumn:
			if op.From == "bio" && op.To == "about" {
				sawRename = true
			}
		case mkit.OpAddColumn:
			if op.Column.Name == "phone" {
				sawAdd = true
			}
		case mkit.OpAlterColumn:
			if op.Column.Name == "about" && op.Column.NotNull {
				sawAlter = true
			}
		}
	}
	if !sawRename || !sawAdd || !sawAlter {
		t.Fatalf("expected rename+add+alter in 0002 YAML, got:\n%s", string(raw2))
	}

	// 6. mkit preview renders on-the-fly Postgres UP and inferred DOWN SQL for version 0002.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "0002"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit preview 0002 failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), `ALTER TABLE "users" RENAME COLUMN "bio" TO "about";`) ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" ADD COLUMN "phone" VARCHAR(32);`) {
		t.Fatalf("unexpected preview UP output:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"preview", "0002", "--down"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit preview 0002 --down failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), `ALTER TABLE "users" DROP COLUMN "phone";`) ||
		!strings.Contains(stdout.String(), `ALTER TABLE "users" RENAME COLUMN "about" TO "bio";`) {
		t.Fatalf("unexpected preview DOWN output:\n%s", stdout.String())
	}

	// 7. Override storage location via --dir flag on generate --dry-run (isolated empty dir -> initial schema preview).
	altDir := filepath.Join(projDir, "alt_migs")
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"generate", "alt_init", "--dir", altDir, "--dry-run"}, projDir, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("mkit generate --dir --dry-run failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "# Dry run — would write 0001_alt_init.yml") {
		t.Fatalf("unexpected dry-run output:\n%s", stdout.String())
	}
	if _, err := os.Stat(altDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create altDir")
	}
}
