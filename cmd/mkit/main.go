// Command mkit scans Go packages for models implementing [mkit.Migrator],
// diffs their declared schema state against stored YAML changelogs, generates
// new human-editable YAML changelog files, previews on-the-fly SQL, and
// applies/rolls back migrations against a configured database.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/is-adjekofori/gokit/mkit"
	_ "github.com/is-adjekofori/gokit/mkit/postgres"
)

func main() {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkit: get working directory: %v\n", err)
		os.Exit(1)
	}
	if err := run(os.Args[1:], wd, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "mkit: %v\n", err)
		os.Exit(1)
	}
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(val string) error {
	for part := range strings.SplitSeq(val, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*s = append(*s, trimmed)
		}
	}
	return nil
}

func run(args []string, workDir string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(stdout)
		return nil
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "init":
		return runInit(rest, workDir, stdout, stderr)
	case "generate", "gen", "diff":
		return runGenerate(rest, workDir, stdin, stdout, stderr)
	case "preview":
		return runPreview(rest, workDir, stdout, stderr)
	case "inspect":
		return runInspect(rest, workDir, stdout, stderr)
	case "check":
		return runCheck(rest, workDir, stdout, stderr)
	case "up":
		return runUp(rest, workDir, stdout, stderr)
	case "down":
		return runDown(rest, workDir, stdout, stderr)
	case "status":
		return runStatus(rest, workDir, stdout, stderr)
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `mkit — declarative YAML migration CLI for gokit

Usage:
  mkit <command> [flags] [args]

Commands:
  init                Create a starter mkit.config.yml config and migrations directory
  generate <name>     Scan packages, diff against YAML changelogs, and write a new changelog
                      (aliases: gen, diff)
  preview [version]   Render on-the-fly SQL from stored YAML changelogs (requires --dialect or --dsn)
  inspect             List discovered Migrator models and print the collected schema YAML
  check               Verify models match stored YAML changelogs (add --db to also verify the database)
  up                  Apply pending YAML changelogs to the database on the fly
  down [steps]        Roll back the last N applied migrations (default 1)
  status              Show applied/pending migration status from the database
  help                Show this help text

Run "mkit <command> -h" for command-specific flags.
`)
}

func runInit(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		cfgPath      = fs.String("config", defaultConfigFilename, "Path to mkit config file")
		dir          = fs.String("dir", mkit.DefaultMigrationsDir, "Directory to store YAML migration changelogs")
		dialect      = fs.String("dialect", "", "Optional explicit SQL dialect (otherwise inferred from DSN)")
		dialectImp   = fs.String("dialect-import", "", "Optional Go import path for a custom dialect package")
		driver       = fs.String("driver", "", "Optional database/sql driver name (e.g. pgx, sqlite3)")
		driverImp    = fs.String("driver-import", "", "Optional Go import path for the database/sql driver")
		dsnEnv       = fs.String("dsn-env", "", "Optional environment variable name holding the database DSN (e.g. DATABASE_URL)")
		tableName    = fs.String("table", "", "Optional version-tracking table name (default mkit_migrations)")
		num          = fs.String("numbering", string(mkit.NumberingSequential), "Changelog numbering style (sequential or timestamp)")
		force        = fs.Bool("force", false, "Overwrite existing config file")
		pkgs         stringSliceFlag
	)
	fs.Var(&pkgs, "pkg", "Package pattern to scan for Migrator models (repeatable)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if trimmed := strings.TrimSpace(*dialect); trimmed != "" && strings.TrimSpace(*dialectImp) == "" {
		if _, err := mkit.DialectByName(trimmed); err != nil {
			return err
		}
	}
	if len(pkgs) == 0 {
		pkgs = []string{"."}
	}

	cfg := &Config{
		Dialect:       strings.TrimSpace(*dialect),
		DialectImport: strings.TrimSpace(*dialectImp),
		MigrationsDir: *dir,
		Numbering:     *num,
		Packages:      pkgs,
		Driver:        strings.TrimSpace(*driver),
		DriverImport:  strings.TrimSpace(*driverImp),
		DSNEnv:        strings.TrimSpace(*dsnEnv),
		TableName:     strings.TrimSpace(*tableName),
	}

	written, err := writeConfigFile(workDir, *cfgPath, cfg, *force)
	if err != nil {
		return err
	}
	migDir := resolvePath(workDir, cfg.MigrationsDir)
	if err := os.MkdirAll(migDir, 0o755); err != nil {
		return fmt.Errorf("create migrations dir %q: %w", cfg.MigrationsDir, err)
	}

	fmt.Fprintf(stdout, "Initialized %s and migrations directory %s\n", written, cfg.MigrationsDir)
	return nil
}

func runGenerate(args []string, workDir string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		cfgPath  = fs.String("config", "", "Path to mkit config file (default mkit.config.yml)")
		dirFlag  = fs.String("dir", "", "Directory to store YAML migration changelogs (overrides mkit.config.yml)")
		numFlag  = fs.String("numbering", "", "Numbering style: sequential or timestamp (overrides mkit.config.yml)")
		dryRun   = fs.Bool("dry-run", false, "Print generated YAML changelog without writing a file")
		noPrompt = fs.Bool("no-prompt", false, "Disable interactive rename prompts (treat removals as drops)")
		pkgsFlag stringSliceFlag
	)
	fs.Var(&pkgsFlag, "pkg", "Package pattern to scan (repeatable, overrides mkit.config.yml)")

	reordered := reorderFlagsBeforePositional(args, map[string]bool{
		"config": true, "dir": true, "numbering": true, "pkg": true,
	})
	if err := fs.Parse(reordered); err != nil {
		return err
	}

	if fs.NArg() != 1 {
		return errors.New("generate requires a migration name, e.g.: mkit generate initial_schema")
	}
	name := fs.Arg(0)

	cfg, err := loadConfig(workDir, *cfgPath, *cfgPath != "")
	if err != nil {
		return err
	}
	if *dirFlag != "" {
		cfg.MigrationsDir = *dirFlag
	}
	if *numFlag != "" {
		cfg.Numbering = *numFlag
	}
	if len(pkgsFlag) > 0 {
		cfg.Packages = pkgsFlag
	}

	disc, err := discoverModels(workDir, cfg.Packages)
	if err != nil {
		return err
	}
	for _, w := range disc.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if len(disc.Models) == 0 {
		return fmt.Errorf("no exported models implementing mkit.Migrator found in %v", cfg.Packages)
	}

	return runHarness(workDir, disc, harnessOptions{
		Action:        "generate",
		MigrationsDir: resolvePath(workDir, cfg.MigrationsDir),
		Name:          name,
		Numbering:     cfg.Numbering,
		DryRun:        *dryRun,
		NoPrompt:      *noPrompt,
	}, stdin, stdout, stderr)
}

func runPreview(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("preview", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		cfgPath     = fs.String("config", "", "Path to mkit config file (default mkit.config.yml)")
		dirFlag     = fs.String("dir", "", "Directory containing YAML changelogs (overrides mkit.config.yml)")
		dialectFlag = fs.String("dialect", "", "Explicit SQL dialect to render with (overrides mkit.config.yml)")
		dsnFlag     = fs.String("dsn", "", "Optional DSN used to infer the SQL dialect when --dialect is omitted")
		dsnEnvFlag  = fs.String("dsn-env", "", "Optional env var holding DSN used to infer the SQL dialect")
		down        = fs.Bool("down", false, "Render inferred downward (rollback) SQL instead of upward SQL")
	)
	reordered := reorderFlagsBeforePositional(args, map[string]bool{
		"config": true, "dir": true, "dialect": true, "dsn": true, "dsn-env": true,
	})
	if err := fs.Parse(reordered); err != nil {
		return err
	}

	var targetVersion string
	if fs.NArg() > 1 {
		return errors.New("preview accepts at most one optional version argument")
	}
	if fs.NArg() == 1 {
		targetVersion = strings.TrimSpace(fs.Arg(0))
	}

	cfg, err := loadConfig(workDir, *cfgPath, *cfgPath != "")
	if err != nil {
		return err
	}
	if *dirFlag != "" {
		cfg.MigrationsDir = *dirFlag
	}
	if *dialectFlag != "" {
		cfg.Dialect = *dialectFlag
	}
	if *dsnEnvFlag != "" {
		cfg.DSNEnv = *dsnEnvFlag
	}

	dsn := strings.TrimSpace(*dsnFlag)
	if dsn == "" && cfg.DSNEnv != "" {
		dsn = strings.TrimSpace(os.Getenv(cfg.DSNEnv))
	}

	dialectName, err := resolveDialectName(cfg.Dialect, dsn)
	if err != nil {
		return err
	}
	dialect, err := mkit.DialectByName(dialectName)
	if err != nil {
		return err
	}

	migDir := resolvePath(workDir, cfg.MigrationsDir)
	files, err := mkit.LoadChangelogs(os.DirFS(migDir))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Fprintf(stdout, "No YAML changelogs found in %s\n", cfg.MigrationsDir)
		return nil
	}

	schema := &mkit.Schema{Version: mkit.SchemaVersion}
	found := false
	direction := "UP"
	if *down {
		direction = "DOWN"
	}

	for _, f := range files {
		prev := schema
		next, err := mkit.Apply(prev, f.Changelog)
		if err != nil {
			return fmt.Errorf("%s: %w", f.Filename, err)
		}

		if targetVersion == "" || f.Version == targetVersion {
			found = true
			var stmts []string
			if *down {
				stmts, err = dialect.RenderDown(f.Changelog, prev)
			} else {
				stmts, err = dialect.RenderUp(f.Changelog, prev)
			}
			if err != nil {
				return fmt.Errorf("render %s for %s: %w", direction, f.Filename, err)
			}

			fmt.Fprintf(stdout, "-- [%s] %s (%s)\n", direction, f.Filename, dialect.Name())
			for _, stmt := range stmts {
				fmt.Fprintln(stdout, stmt)
			}
			fmt.Fprintln(stdout)
		}
		schema = next
	}

	if targetVersion != "" && !found {
		return fmt.Errorf("changelog version %q not found in %s", targetVersion, cfg.MigrationsDir)
	}
	return nil
}

func runInspect(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		cfgPath  = fs.String("config", "", "Path to mkit config file (default mkit.config.yml)")
		pkgsFlag stringSliceFlag
	)
	fs.Var(&pkgsFlag, "pkg", "Package pattern to scan (repeatable, overrides mkit.config.yml)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadConfig(workDir, *cfgPath, *cfgPath != "")
	if err != nil {
		return err
	}
	if len(pkgsFlag) > 0 {
		cfg.Packages = pkgsFlag
	}

	disc, err := discoverModels(workDir, cfg.Packages)
	if err != nil {
		return err
	}
	for _, w := range disc.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if len(disc.Models) == 0 {
		fmt.Fprintf(stdout, "No exported models implementing mkit.Migrator found in %v\n", cfg.Packages)
		return nil
	}

	fmt.Fprintf(stdout, "# Discovered %d Migrator model(s):\n", len(disc.Models))
	for _, m := range disc.Models {
		fmt.Fprintf(stdout, "#   - %s.%s\n", m.ImportPath, m.TypeName)
	}

	return runHarness(workDir, disc, harnessOptions{
		Action: "inspect",
	}, strings.NewReader(""), stdout, stderr)
}

func runCheck(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		f        dbFlags
		pkgsFlag stringSliceFlag
		verbose  = fs.Bool("verbose", false, "Print pending non-interactive YAML diff when model drift is found")
		checkDB  = fs.Bool("db", false, "Also connect to the database and verify applied migrations via Runner.CheckSync")
	)
	registerDBFlags(fs, &f)
	fs.Var(&pkgsFlag, "pkg", "Package pattern to scan (repeatable, overrides mkit.config.yml)")

	valueFlags := map[string]bool{
		"config": true, "dir": true, "dialect": true, "dialect-import": true,
		"dsn": true, "dsn-env": true, "driver": true, "driver-import": true,
		"table": true, "pkg": true,
	}
	if err := fs.Parse(reorderFlagsBeforePositional(args, valueFlags)); err != nil {
		return err
	}

	cfg, err := loadConfig(workDir, f.cfgPath, f.cfgPath != "")
	if err != nil {
		return err
	}
	if f.dir != "" {
		cfg.MigrationsDir = f.dir
	}
	if len(pkgsFlag) > 0 {
		cfg.Packages = pkgsFlag
	}

	disc, err := discoverModels(workDir, cfg.Packages)
	if err != nil {
		return err
	}
	for _, w := range disc.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if len(disc.Models) == 0 {
		return fmt.Errorf("no exported models implementing mkit.Migrator found in %v", cfg.Packages)
	}

	if !*checkDB {
		return runHarness(workDir, disc, harnessOptions{
			Action:        "check",
			MigrationsDir: resolvePath(workDir, cfg.MigrationsDir),
			Verbose:       *verbose,
		}, strings.NewReader(""), stdout, stderr)
	}

	_, dbOpts, err := resolveDBHarnessOptions(workDir, "check", 0, f)
	if err != nil {
		return err
	}

	return runCheckDBHarness(workDir, disc, checkDBHarnessOptions{
		MigrationsDir: dbOpts.MigrationsDir,
		DialectName:   dbOpts.DialectName,
		DialectImport: dbOpts.DialectImport,
		DriverName:    dbOpts.DriverName,
		DriverImport:  dbOpts.DriverImport,
		TableName:     dbOpts.TableName,
		DSN:           dbOpts.DSN,
		Verbose:       *verbose,
	}, stdout, stderr)
}

type dbFlags struct {
	cfgPath       string
	dir           string
	dialect       string
	dialectImport string
	dsn           string
	dsnEnv        string
	driver        string
	driverImport  string
	tableName     string
}

func registerDBFlags(fs *flag.FlagSet, f *dbFlags) {
	fs.StringVar(&f.cfgPath, "config", "", "Path to mkit config file (default mkit.config.yml)")
	fs.StringVar(&f.dir, "dir", "", "Directory containing YAML changelogs (overrides mkit.config.yml)")
	fs.StringVar(&f.dialect, "dialect", "", "Explicit SQL dialect (overrides DSN inference and mkit.config.yml)")
	fs.StringVar(&f.dialectImport, "dialect-import", "", "Go import path for a custom dialect package")
	fs.StringVar(&f.dsn, "dsn", "", "Database DSN (overrides dsn_env; passed to runner via env var)")
	fs.StringVar(&f.dsnEnv, "dsn-env", "", "Environment variable holding the database DSN (overrides mkit.config.yml)")
	fs.StringVar(&f.driver, "driver", "", "Registered database/sql driver name (inferred for common drivers)")
	fs.StringVar(&f.driverImport, "driver-import", "", "Go import path of the database/sql driver package")
	fs.StringVar(&f.tableName, "table", "", "Version-tracking table name (default mkit_migrations)")
}

var dbValueFlags = map[string]bool{
	"config": true, "dir": true, "dialect": true, "dialect-import": true,
	"dsn": true, "dsn-env": true, "driver": true, "driver-import": true,
	"table": true, "steps": true,
}

func resolveDBHarnessOptions(workDir, action string, steps int, f dbFlags) (moduleDir string, opts dbHarnessOptions, err error) {
	cfg, err := loadConfig(workDir, f.cfgPath, f.cfgPath != "")
	if err != nil {
		return "", dbHarnessOptions{}, err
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
		return "", dbHarnessOptions{}, err
	}

	dialectName, err := resolveDialectName(cfg.Dialect, dsn)
	if err != nil {
		return "", dbHarnessOptions{}, err
	}

	dialectImport := resolveDialectImport(dialectName, cfg.DialectImport)
	if dialectImport == "" {
		return "", dbHarnessOptions{}, fmt.Errorf("no Go import path known for dialect %q (pass --dialect-import or set dialect_import in mkit.config.yml)", dialectName)
	}

	if cfg.DriverImport == "" {
		return "", dbHarnessOptions{}, errors.New("driver_import is required (pass --driver-import or set driver_import in mkit.config.yml, e.g. github.com/jackc/pgx/v5/stdlib)")
	}
	driverName, err := inferDriverName(cfg.Driver, cfg.DriverImport)
	if err != nil {
		return "", dbHarnessOptions{}, err
	}

	modDir, err := findModuleDir(workDir)
	if err != nil {
		return "", dbHarnessOptions{}, err
	}

	return modDir, dbHarnessOptions{
		Action:        action,
		MigrationsDir: resolvePath(workDir, cfg.MigrationsDir),
		DialectName:   dialectName,
		DialectImport: dialectImport,
		DriverName:    driverName,
		DriverImport:  cfg.DriverImport,
		TableName:     cfg.TableName,
		Steps:         steps,
		DSN:           dsn,
	}, nil
}

func runUp(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		f     dbFlags
		steps = fs.Int("steps", 0, "Maximum number of pending migrations to apply (0 = all)")
	)
	registerDBFlags(fs, &f)
	if err := fs.Parse(reorderFlagsBeforePositional(args, dbValueFlags)); err != nil {
		return err
	}
	if *steps < 0 {
		return errors.New("steps must be >= 0")
	}

	modDir, opts, err := resolveDBHarnessOptions(workDir, "up", *steps, f)
	if err != nil {
		return err
	}
	return runDBHarness(workDir, modDir, opts, stdout, stderr)
}

func runDown(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var f dbFlags
	registerDBFlags(fs, &f)
	if err := fs.Parse(reorderFlagsBeforePositional(args, dbValueFlags)); err != nil {
		return err
	}

	steps := 1 // safe default: roll back only the most recent migration
	if fs.NArg() > 1 {
		return errors.New("down accepts at most one optional step count, e.g.: mkit down 2")
	}
	if fs.NArg() == 1 {
		n, err := strconv.Atoi(fs.Arg(0))
		if err != nil || n <= 0 {
			return fmt.Errorf("invalid rollback step count %q (must be a positive integer)", fs.Arg(0))
		}
		steps = n
	}

	modDir, opts, err := resolveDBHarnessOptions(workDir, "down", steps, f)
	if err != nil {
		return err
	}
	return runDBHarness(workDir, modDir, opts, stdout, stderr)
}

func runStatus(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var f dbFlags
	registerDBFlags(fs, &f)
	if err := fs.Parse(reorderFlagsBeforePositional(args, dbValueFlags)); err != nil {
		return err
	}

	modDir, opts, err := resolveDBHarnessOptions(workDir, "status", 0, f)
	if err != nil {
		return err
	}
	return runDBHarness(workDir, modDir, opts, stdout, stderr)
}

func resolveDialectName(explicitDialect, dsn string) (string, error) {
	if d := strings.TrimSpace(explicitDialect); d != "" {
		return d, nil
	}
	if strings.TrimSpace(dsn) != "" {
		return mkit.InferDialectFromDSN(dsn)
	}
	return "", fmt.Errorf("%w: dialect is required (pass --dialect, set dialect in mkit.config.yml, or provide --dsn / dsn_env)", mkit.ErrUnknownDialect)
}

func resolveDSN(dsnFlag, dsnEnv string) (string, error) {
	if d := strings.TrimSpace(dsnFlag); d != "" {
		return d, nil
	}
	if envName := strings.TrimSpace(dsnEnv); envName != "" {
		if val := strings.TrimSpace(os.Getenv(envName)); val != "" {
			return val, nil
		}
		return "", fmt.Errorf("environment variable %q (from dsn_env) is empty or unset", envName)
	}
	return "", errors.New("database DSN is required (pass --dsn or set dsn_env in mkit.config.yml)")
}

// reorderFlagsBeforePositional lets callers pass flags after a positional arg
// (e.g., "mkit generate init --dir ./db/migrations --dry-run"), which Go's
// standard flag.FlagSet otherwise stops parsing at the first positional arg.
func reorderFlagsBeforePositional(args []string, takesValue map[string]bool) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags = append(flags, arg)
			name := strings.TrimLeft(arg, "-")
			if !strings.Contains(name, "=") && takesValue[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, arg)
	}
	return append(flags, positional...)
}
