package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/template"
)

type harnessOptions struct {
	Action        string // "generate", "inspect", or "check"
	MigrationsDir string
	Name          string
	Numbering     string
	DryRun        bool
	NoPrompt      bool
	Verbose       bool
}

type dbHarnessOptions struct {
	Action        string // "up", "down", or "status"
	MigrationsDir string
	DialectName   string
	DialectImport string
	DriverName    string
	DriverImport  string
	TableName     string
	Steps         int
	DSN           string // passed strictly via MKIT_DSN env var, never written to disk
}

type checkDBHarnessOptions struct {
	MigrationsDir string
	DialectName   string
	DialectImport string
	DriverName    string
	DriverImport  string
	TableName     string
	DSN           string // passed strictly via MKIT_DSN env var, never written to disk
	Verbose       bool
}

type harnessImport struct {
	Alias string
	Path  string
}

type harnessModel struct {
	PkgAlias string
	TypeName string
}

type harnessTemplateData struct {
	Imports       []harnessImport
	Models        []harnessModel
	Action        string
	MigrationsDir string
	Name          string
	Numbering     string
	DryRun        bool
	NoPrompt      bool
	Verbose       bool
}

type checkDBHarnessTemplateData struct {
	Imports       []harnessImport
	Models        []harnessModel
	MigrationsDir string
	DialectName   string
	DialectImport string
	DriverName    string
	DriverImport  string
	TableName     string
	Verbose       bool
}

const harnessTemplateSrc = `// Code generated temporarily by cmd/mkit. DO NOT EDIT.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/is-adjekofori/gokit/mkit"
{{- range .Imports }}
	{{ .Alias }} {{ printf "%q" .Path }}
{{- end }}
)

func main() {
	models := []mkit.Migrator{
{{- range .Models }}
		new({{ .PkgAlias }}.{{ .TypeName }}),
{{- end }}
	}

	switch {{ printf "%q" .Action }} {
	case "inspect":
		schema, err := mkit.Collect(models...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit inspect: %v\n", err)
			os.Exit(1)
		}
		raw, err := mkit.MarshalSchema(schema)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit inspect: %v\n", err)
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(raw)

	case "generate":
		var resolver mkit.RenameResolver
		if !{{ .NoPrompt }} {
			resolver = mkit.NewPromptResolver(os.Stdin, os.Stdout)
		}
		cf, err := mkit.Generate(
			{{ printf "%q" .MigrationsDir }},
			{{ printf "%q" .Name }},
			models,
			resolver,
			mkit.GenerateOptions{
				Numbering: mkit.NumberingStyle({{ printf "%q" .Numbering }}),
				DryRun:    {{ .DryRun }},
			},
		)
		if errors.Is(err, mkit.ErrNoChanges) {
			fmt.Println("No schema changes detected.")
			return
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit generate: %v\n", err)
			os.Exit(1)
		}
		if {{ .DryRun }} {
			raw, err := mkit.MarshalChangelog(cf.Changelog)
			if err != nil {
				fmt.Fprintf(os.Stderr, "mkit generate: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("# Dry run — would write %s (%d operations)\n", cf.Filename, len(cf.Changelog.Operations))
			os.Stdout.Write(raw)
			return
		}
		fmt.Printf("Created changelog: %s (%d operations)\n", cf.Filename, len(cf.Changelog.Operations))

	case "check":
		report, err := mkit.CheckDriftDir({{ printf "%q" .MigrationsDir }}, models...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit check: %v\n", err)
			os.Exit(1)
		}
		if !report.HasDrift() {
			fmt.Printf("OK: models match %d changelog(s) — no schema drift detected.\n", report.ChangelogCount)
			return
		}
		fmt.Fprintln(os.Stderr, report.String())
		if {{ .Verbose }} && report.Pending != nil {
			if raw, merr := mkit.MarshalChangelog(report.Pending); merr == nil {
				fmt.Fprintln(os.Stderr, "\n# Pending changelog diff (non-interactive):")
				_, _ = os.Stderr.Write(raw)
			}
		}
		fmt.Fprintln(os.Stderr, "\nRun \"mkit generate <name>\" to create a changelog or reconcile your models/changelogs.")
		os.Exit(1)
	}
}
`

const dbHarnessTemplateSrc = `// Code generated temporarily by cmd/mkit. DO NOT EDIT.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
{{- if .DialectImport }}
	_ {{ printf "%q" .DialectImport }}
{{- end }}
	_ {{ printf "%q" .DriverImport }}
)

func main() {
	dsn := os.Getenv("MKIT_DSN")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "mkit: MKIT_DSN environment variable is empty")
		os.Exit(1)
	}

	dialect, err := mkit.DialectByName({{ printf "%q" .DialectName }})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkit: %v\n", err)
		os.Exit(1)
	}

	db, err := sql.Open({{ printf "%q" .DriverName }}, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkit: open database: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = db.Close() }()

	pingCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := db.PingContext(pingCtx); err != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "mkit: ping database: %v\n", err)
		os.Exit(1)
	}
	cancel()

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:        db,
		FS:        os.DirFS({{ printf "%q" .MigrationsDir }}),
		Dialect:   dialect,
		TableName: {{ printf "%q" .TableName }},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkit: %v\n", err)
		os.Exit(1)
	}

	ctx := context.Background()
	switch {{ printf "%q" .Action }} {
	case "up":
		var applied []mkit.AppliedMigration
		if {{ .Steps }} > 0 {
			applied, err = runner.UpN(ctx, {{ .Steps }})
		} else {
			applied, err = runner.Up(ctx)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit up: %v\n", err)
			os.Exit(1)
		}
		if len(applied) == 0 {
			fmt.Println("Database is already up to date.")
			return
		}
		for _, m := range applied {
			fmt.Printf("Applied %s_%s (%d statements)\n", m.Version, m.Name, len(m.Statements))
		}

	case "down":
		rolled, err := runner.Down(ctx, {{ .Steps }})
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit down: %v\n", err)
			os.Exit(1)
		}
		if len(rolled) == 0 {
			fmt.Println("No applied migrations to roll back.")
			return
		}
		for _, m := range rolled {
			fmt.Printf("Rolled back %s_%s (%d statements)\n", m.Version, m.Name, len(m.Statements))
		}

	case "status":
		statuses, err := runner.Status(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mkit status: %v\n", err)
			os.Exit(1)
		}
		if len(statuses) == 0 {
			fmt.Println("No migrations found.")
			return
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "VERSION\tNAME\tSTATE\tAPPLIED AT")
		for _, st := range statuses {
			appliedAt := "-"
			if st.AppliedAt != nil && !st.AppliedAt.IsZero() {
				appliedAt = st.AppliedAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", st.Version, st.Name, st.State, appliedAt)
		}
		_ = tw.Flush()
	}
}
`

const checkDBHarnessTemplateSrc = `// Code generated temporarily by cmd/mkit. DO NOT EDIT.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
{{- if .DialectImport }}
	_ {{ printf "%q" .DialectImport }}
{{- end }}
	_ {{ printf "%q" .DriverImport }}
{{- range .Imports }}
	{{ .Alias }} {{ printf "%q" .Path }}
{{- end }}
)

type emptyFS struct{}

func (emptyFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }
func (emptyFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == "." {
		return nil, nil
	}
	return nil, fs.ErrNotExist
}

func main() {
	dsn := os.Getenv("MKIT_DSN")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "mkit check: MKIT_DSN environment variable is empty")
		os.Exit(1)
	}

	dialect, err := mkit.DialectByName({{ printf "%q" .DialectName }})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkit check: %v\n", err)
		os.Exit(1)
	}

	db, err := sql.Open({{ printf "%q" .DriverName }}, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkit check: open database: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = db.Close() }()

	pingCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := db.PingContext(pingCtx); err != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "mkit check: ping database: %v\n", err)
		os.Exit(1)
	}
	cancel()

	migDir := {{ printf "%q" .MigrationsDir }}
	var migFS fs.FS
	if info, statErr := os.Stat(migDir); errors.Is(statErr, os.ErrNotExist) {
		migFS = emptyFS{}
	} else if statErr != nil {
		fmt.Fprintf(os.Stderr, "mkit check: stat migrations dir: %v\n", statErr)
		os.Exit(1)
	} else if !info.IsDir() {
		fmt.Fprintf(os.Stderr, "mkit check: migrations path %q is not a directory\n", migDir)
		os.Exit(1)
	} else {
		migFS = os.DirFS(migDir)
	}

	models := []mkit.Migrator{
{{- range .Models }}
		new({{ .PkgAlias }}.{{ .TypeName }}),
{{- end }}
	}

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:        db,
		FS:        migFS,
		Dialect:   dialect,
		TableName: {{ printf "%q" .TableName }},
		Models:    models,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkit check: %v\n", err)
		os.Exit(1)
	}

	if err := runner.CheckSync(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		if {{ .Verbose }} {
			var syncErr *mkit.SyncError
			if errors.As(err, &syncErr) && syncErr.Drift != nil && syncErr.Drift.Pending != nil {
				if raw, merr := mkit.MarshalChangelog(syncErr.Drift.Pending); merr == nil {
					fmt.Fprintln(os.Stderr, "\n# Pending changelog diff (non-interactive):")
					_, _ = os.Stderr.Write(raw)
				}
			}
		}
		os.Exit(1)
	}

	fmt.Printf("OK: database, changelogs, and %d model(s) are in sync.\n", len(models))
}
`

var (
	harnessTmpl        = template.Must(template.New("harness").Parse(harnessTemplateSrc))
	dbHarnessTmpl      = template.Must(template.New("db_harness").Parse(dbHarnessTemplateSrc))
	checkDBHarnessTmpl = template.Must(template.New("check_db_harness").Parse(checkDBHarnessTemplateSrc))
)

var builtInDialectImports = map[string]string{
	"postgres":   "github.com/is-adjekofori/gokit/mkit/postgres",
	"postgresql": "github.com/is-adjekofori/gokit/mkit/postgres",
}

var knownDriverNames = map[string]string{
	"github.com/jackc/pgx/v5/stdlib": "pgx",
	"github.com/jackc/pgx/v4/stdlib": "pgx",
	"github.com/lib/pq":              "postgres",
	"github.com/mattn/go-sqlite3":    "sqlite3",
	"modernc.org/sqlite":             "sqlite",
	"github.com/go-sql-driver/mysql": "mysql",
}

func resolveDialectImport(dialectName, explicitImport string) string {
	if trimmed := strings.TrimSpace(explicitImport); trimmed != "" {
		return trimmed
	}
	return builtInDialectImports[strings.ToLower(strings.TrimSpace(dialectName))]
}

func inferDriverName(explicitDriver, driverImport string) (string, error) {
	if d := strings.TrimSpace(explicitDriver); d != "" {
		return d, nil
	}
	if name, ok := knownDriverNames[strings.TrimSpace(driverImport)]; ok {
		return name, nil
	}
	return "", fmt.Errorf("driver name is required for %q (pass --driver or set driver in mkit.config.yml)", driverImport)
}

func runHarness(workDir string, disc *DiscoverResult, opts harnessOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	src, err := renderHarnessSource(disc.Models, opts)
	if err != nil {
		return err
	}

	// Place the ephemeral runner inside the user's module root so Go permits
	// importing internal/... packages from the user's project.
	tmpDir, err := os.MkdirTemp(disc.ModuleDir, ".mkit-run-*")
	if err != nil {
		return fmt.Errorf("create temp runner dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	mainFile := filepath.Join(tmpDir, "main.go")
	if err := os.WriteFile(mainFile, src, 0o600); err != nil {
		return fmt.Errorf("write temp runner: %w", err)
	}

	cmd := exec.Command("go", "run", mainFile)
	cmd.Dir = workDir
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run discovered models: %w", err)
	}
	return nil
}

func runDBHarness(workDir, moduleDir string, opts dbHarnessOptions, stdout, stderr io.Writer) error {
	var buf bytes.Buffer
	if err := dbHarnessTmpl.Execute(&buf, opts); err != nil {
		return fmt.Errorf("render db runner template: %w", err)
	}

	tmpDir, err := os.MkdirTemp(moduleDir, ".mkit-db-*")
	if err != nil {
		return fmt.Errorf("create temp db runner dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	mainFile := filepath.Join(tmpDir, "main.go")
	if err := os.WriteFile(mainFile, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write temp db runner: %w", err)
	}

	cmd := exec.Command("go", "run", mainFile)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "MKIT_DSN="+opts.DSN)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run database migration command %q: %w", opts.Action, err)
	}
	return nil
}

func runCheckDBHarness(workDir string, disc *DiscoverResult, opts checkDBHarnessOptions, stdout, stderr io.Writer) error {
	imports, hModels := buildHarnessModels(disc.Models)
	data := checkDBHarnessTemplateData{
		Imports:       imports,
		Models:        hModels,
		MigrationsDir: opts.MigrationsDir,
		DialectName:   opts.DialectName,
		DialectImport: opts.DialectImport,
		DriverName:    opts.DriverName,
		DriverImport:  opts.DriverImport,
		TableName:     opts.TableName,
		Verbose:       opts.Verbose,
	}

	var buf bytes.Buffer
	if err := checkDBHarnessTmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("render check-db runner template: %w", err)
	}

	tmpDir, err := os.MkdirTemp(disc.ModuleDir, ".mkit-check-*")
	if err != nil {
		return fmt.Errorf("create temp check-db runner dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	mainFile := filepath.Join(tmpDir, "main.go")
	if err := os.WriteFile(mainFile, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write temp check-db runner: %w", err)
	}

	cmd := exec.Command("go", "run", mainFile)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "MKIT_DSN="+opts.DSN)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run database sync check: %w", err)
	}
	return nil
}

func buildHarnessModels(models []DiscoveredModel) ([]harnessImport, []harnessModel) {
	importSet := make(map[string]struct{})
	for _, m := range models {
		importSet[m.ImportPath] = struct{}{}
	}
	paths := make([]string, 0, len(importSet))
	for p := range importSet {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	aliasByPath := make(map[string]string, len(paths))
	imports := make([]harnessImport, len(paths))
	for i, p := range paths {
		alias := fmt.Sprintf("pkg%d", i)
		aliasByPath[p] = alias
		imports[i] = harnessImport{Alias: alias, Path: p}
	}

	hModels := make([]harnessModel, len(models))
	for i, m := range models {
		hModels[i] = harnessModel{
			PkgAlias: aliasByPath[m.ImportPath],
			TypeName: m.TypeName,
		}
	}
	return imports, hModels
}

func renderHarnessSource(models []DiscoveredModel, opts harnessOptions) ([]byte, error) {
	imports, hModels := buildHarnessModels(models)

	data := harnessTemplateData{
		Imports:       imports,
		Models:        hModels,
		Action:        opts.Action,
		MigrationsDir: opts.MigrationsDir,
		Name:          opts.Name,
		Numbering:     opts.Numbering,
		DryRun:        opts.DryRun,
		NoPrompt:      opts.NoPrompt,
		Verbose:       opts.Verbose,
	}

	var buf bytes.Buffer
	if err := harnessTmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("render runner template: %w", err)
	}
	return buf.Bytes(), nil
}
