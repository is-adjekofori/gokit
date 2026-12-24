package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
)

// builtInDriverByDialect maps built-in dialect names to the database/sql driver
// bundled directly inside cmd/mkit so up/down/status and check --db run
// in-process with zero driver_import configuration or Go toolchain requirement.
var builtInDriverByDialect = map[string]string{
	"postgres":   "pgx",
	"postgresql": "pgx",
}

type directDBOptions struct {
	Action        string // "up", "down", "status", or "check"
	MigrationsDir string
	Dialect       mkit.Dialect
	DriverName    string
	TableName     string
	Steps         int
	DSN           string
}

type dbExecutionPlan struct {
	UseHarness bool
	Direct     directDBOptions
	ModuleDir  string
	Harness    dbHarnessOptions
}

type emptyFS struct{}

func (emptyFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }
func (emptyFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == "." {
		return nil, nil
	}
	return nil, fs.ErrNotExist
}

func resolveDBExecution(workDir, action string, steps int, f dbFlags) (*dbExecutionPlan, error) {
	cfg, err := loadConfig(workDir, f.cfgPath, f.cfgPath != "")
	if err != nil {
		return nil, err
	}
	if f.dir != "" {
		cfg.MigrationsDir = f.dir
	}
	if f.dialect != "" {
		cfg.Dialect = f.dialect
	}
	if f.dialectImport != "" {
		cfg.DialectImport = f.dialectImport
	}
	if f.dsnEnv != "" {
		cfg.DSNEnv = f.dsnEnv
	}
	if f.driver != "" {
		cfg.Driver = f.driver
	}
	if f.driverImport != "" {
		cfg.DriverImport = f.driverImport
	}
	if f.tableName != "" {
		cfg.TableName = f.tableName
	}

	dsn, err := resolveDSN(f.dsn, cfg.DSNEnv)
	if err != nil {
		return nil, err
	}

	dialectName, err := resolveDialectName(cfg.Dialect, dsn)
	if err != nil {
		return nil, err
	}

	migDir := resolvePath(workDir, cfg.MigrationsDir)

	// Fast path: run directly in-process whenever no custom dialect_import or
	// driver_import was requested and the dialect is built into cmd/mkit.
	if cfg.DialectImport == "" && cfg.DriverImport == "" {
		key := strings.ToLower(strings.TrimSpace(dialectName))
		bundledDriver, hasBundledDriver := builtInDriverByDialect[key]
		dialect, dialectErr := mkit.DialectByName(dialectName)
		if dialectErr != nil || !hasBundledDriver {
			return nil, fmt.Errorf(
				"dialect %q does not have a built-in driver in cmd/mkit (pass --dialect-import and --driver-import or configure them in %s)",
				dialectName, defaultConfigFilename,
			)
		}

		driverName := bundledDriver
		if cfg.Driver != "" {
			if !slices.Contains(sql.Drivers(), cfg.Driver) {
				return nil, fmt.Errorf(
					"driver %q is not built into cmd/mkit (pass --driver-import or set driver_import in %s)",
					cfg.Driver, defaultConfigFilename,
				)
			}
			driverName = cfg.Driver
		}

		return &dbExecutionPlan{
			UseHarness: false,
			Direct: directDBOptions{
				Action:        action,
				MigrationsDir: migDir,
				Dialect:       dialect,
				DriverName:    driverName,
				TableName:     cfg.TableName,
				Steps:         steps,
				DSN:           dsn,
			},
		}, nil
	}

	// Custom fallback: user explicitly configured a custom dialect_import or
	// driver_import, so run the ephemeral project harness inside their module.
	dialectImport := resolveDialectImport(dialectName, cfg.DialectImport)
	if dialectImport == "" {
		return nil, fmt.Errorf("no Go import path known for dialect %q (pass --dialect-import or set dialect_import in %s)", dialectName, defaultConfigFilename)
	}
	if cfg.DriverImport == "" {
		return nil, fmt.Errorf("driver_import is required when using a custom dialect_import (pass --driver-import or set driver_import in %s, e.g. github.com/jackc/pgx/v5/stdlib)", defaultConfigFilename)
	}
	driverName, err := inferDriverName(cfg.Driver, cfg.DriverImport)
	if err != nil {
		return nil, err
	}
	modDir, err := findModuleDir(workDir)
	if err != nil {
		return nil, err
	}

	return &dbExecutionPlan{
		UseHarness: true,
		ModuleDir:  modDir,
		Harness: dbHarnessOptions{
			Action:        action,
			MigrationsDir: migDir,
			DialectName:   dialectName,
			DialectImport: dialectImport,
			DriverName:    driverName,
			DriverImport:  cfg.DriverImport,
			TableName:     cfg.TableName,
			Steps:         steps,
			DSN:           dsn,
		},
	}, nil
}

func openMigrationsFS(migDir string, allowMissing bool) (fs.FS, error) {
	info, err := os.Stat(migDir)
	if errors.Is(err, os.ErrNotExist) {
		if allowMissing {
			return emptyFS{}, nil
		}
		return nil, fmt.Errorf("migrations directory %q does not exist", migDir)
	}
	if err != nil {
		return nil, fmt.Errorf("stat migrations dir %q: %w", migDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("migrations path %q is not a directory", migDir)
	}
	return os.DirFS(migDir), nil
}

func openDirectDB(driverName, dsn string) (*sql.DB, error) {
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return db, nil
}

func runDirectDB(opts directDBOptions, stdout io.Writer) error {
	migFS, err := openMigrationsFS(opts.MigrationsDir, false)
	if err != nil {
		return err
	}

	db, err := openDirectDB(opts.DriverName, opts.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:        db,
		FS:        migFS,
		Dialect:   opts.Dialect,
		TableName: opts.TableName,
	})
	if err != nil {
		return err
	}

	ctx := context.Background()
	switch opts.Action {
	case "up":
		var applied []mkit.AppliedMigration
		if opts.Steps > 0 {
			applied, err = runner.UpN(ctx, opts.Steps)
		} else {
			applied, err = runner.Up(ctx)
		}
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			fmt.Fprintln(stdout, "Database is already up to date.")
			return nil
		}
		for _, m := range applied {
			fmt.Fprintf(stdout, "Applied %s_%s (%d statements)\n", m.Version, m.Name, len(m.Statements))
		}
		return nil

	case "down":
		rolled, err := runner.Down(ctx, opts.Steps)
		if err != nil {
			return err
		}
		for _, m := range rolled {
			fmt.Fprintf(stdout, "Rolled back %s_%s (%d statements)\n", m.Version, m.Name, len(m.Statements))
		}
		return nil

	case "status":
		statuses, err := runner.Status(ctx)
		if err != nil {
			return err
		}
		if len(statuses) == 0 {
			fmt.Fprintln(stdout, "No migrations found.")
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "VERSION\tNAME\tSTATE\tAPPLIED AT")
		for _, st := range statuses {
			appliedAt := "-"
			if st.AppliedAt != nil && !st.AppliedAt.IsZero() {
				appliedAt = st.AppliedAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", st.Version, st.Name, st.State, appliedAt)
		}
		return tw.Flush()

	default:
		return fmt.Errorf("unsupported direct database action %q", opts.Action)
	}
}

func runDirectCheckDB(workDir string, disc *DiscoverResult, opts directDBOptions, verbose bool, stdout, stderr io.Writer) error {
	// 1. Collect the schema declared by the user's Go models via the lightweight
	//    model-only harness (zero SQL driver dependencies needed in user module).
	var schemaBuf bytes.Buffer
	if err := runHarness(workDir, disc, harnessOptions{
		Action: "inspect",
	}, strings.NewReader(""), &schemaBuf, stderr); err != nil {
		return err
	}

	declared, err := mkit.UnmarshalSchema(schemaBuf.Bytes())
	if err != nil {
		return err
	}

	// 2. Connect directly in-process using cmd/mkit's bundled driver and verify
	//    both DB <-> Changelogs and Changelogs <-> Models.
	migFS, err := openMigrationsFS(opts.MigrationsDir, true)
	if err != nil {
		return err
	}

	db, err := openDirectDB(opts.DriverName, opts.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		DB:        db,
		FS:        migFS,
		Dialect:   opts.Dialect,
		TableName: opts.TableName,
	})
	if err != nil {
		return err
	}

	syncErr := &mkit.SyncError{}
	if dbErr := runner.CheckDBSync(context.Background()); dbErr != nil {
		var se *mkit.SyncError
		if !errors.As(dbErr, &se) {
			return dbErr
		}
		syncErr = se
	}

	report, driftErr := mkit.CheckDriftSchema(migFS, declared)
	if driftErr != nil {
		if len(syncErr.MissingFiles) > 0 && errors.Is(driftErr, mkit.ErrInvalidOperation) {
			// Surface the root missing-file error instead of secondary replay failure.
		} else {
			return driftErr
		}
	} else if report.HasDrift() {
		syncErr.Drift = report
	}

	hasIssues := len(syncErr.Pending) > 0 ||
		len(syncErr.ChecksumMismatch) > 0 ||
		len(syncErr.MissingFiles) > 0 ||
		len(syncErr.OutOfOrder) > 0 ||
		syncErr.Drift.HasDrift()
	if hasIssues {
		fmt.Fprintln(stderr, syncErr.Error())
		if verbose && syncErr.Drift != nil && syncErr.Drift.Pending != nil {
			if raw, merr := mkit.MarshalChangelog(syncErr.Drift.Pending); merr == nil {
				fmt.Fprintln(stderr, "\n# Pending changelog diff (non-interactive):")
				_, _ = stderr.Write(raw)
			}
		}
		return mkit.ErrNotSynced
	}

	fmt.Fprintf(stdout, "OK: database, changelogs, and %d model(s) are in sync.\n", len(disc.Models))
	return nil
}
