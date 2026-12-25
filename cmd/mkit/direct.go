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
	"strings"
	"text/tabwriter"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
	"github.com/is-adjekofori/gokit/mkit/postgres"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func init() {
	_ = mkit.RegisterProvider("postgres", openBundledPostgres, "postgresql")
}

func openBundledPostgres(ctx context.Context, dsn string) (mkit.Provider, func() error, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("open postgres database: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("ping postgres database: %w", err)
	}
	provider, err := postgres.NewProvider(db)
	if err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	return provider, db.Close, nil
}

type directDBOptions struct {
	Action        string // "up", "down", "status", or "check"
	MigrationsDir string
	DialectName   string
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
	if f.providerImport != "" {
		cfg.ProviderImport = f.providerImport
	}
	if f.dsnEnv != "" {
		cfg.DSNEnv = f.dsnEnv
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

	// Fast path: run directly in-process whenever no custom provider_import was
	// requested and a provider is built into cmd/mkit.
	if cfg.ProviderImport == "" {
		if !mkit.HasProvider(dialectName) {
			return nil, fmt.Errorf(
				"provider %q is not built into cmd/mkit (pass --provider-import or set provider_import in %s)",
				dialectName, defaultConfigFilename,
			)
		}

		return &dbExecutionPlan{
			UseHarness: false,
			Direct: directDBOptions{
				Action:        action,
				MigrationsDir: migDir,
				DialectName:   dialectName,
				Steps:         steps,
				DSN:           dsn,
			},
		}, nil
	}

	// Custom fallback: user explicitly configured a custom provider_import, so
	// run the ephemeral project harness inside their module.
	modDir, err := findModuleDir(workDir)
	if err != nil {
		return nil, err
	}

	return &dbExecutionPlan{
		UseHarness: true,
		ModuleDir:  modDir,
		Harness: dbHarnessOptions{
			Action:         action,
			MigrationsDir:  migDir,
			DialectName:    dialectName,
			ProviderImport: cfg.ProviderImport,
			Steps:          steps,
			DSN:            dsn,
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

func openDirectProvider(dialectName, dsn string) (mkit.Provider, func() error, error) {
	openCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return mkit.OpenProvider(openCtx, dialectName, dsn)
}

func runDirectDB(opts directDBOptions, stdout io.Writer) error {
	migFS, err := openMigrationsFS(opts.MigrationsDir, false)
	if err != nil {
		return err
	}

	provider, closeFn, err := openDirectProvider(opts.DialectName, opts.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = closeFn() }()

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		Provider: provider,
		FS:       migFS,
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
	//    model-only harness (zero provider/driver dependencies needed in user module).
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

	// 2. Connect directly in-process using cmd/mkit's registered provider and
	//    verify both DB <-> Changelogs and Changelogs <-> Models.
	migFS, err := openMigrationsFS(opts.MigrationsDir, true)
	if err != nil {
		return err
	}

	provider, closeFn, err := openDirectProvider(opts.DialectName, opts.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = closeFn() }()

	runner, err := mkit.NewRunner(mkit.RunnerConfig{
		Provider: provider,
		FS:       migFS,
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
