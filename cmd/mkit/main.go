// Command mkit scans Go packages for models implementing [mkit.Migrator],
// diffs their declared schema state against stored YAML changelogs, and
// generates new human-editable YAML changelog files.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/is-adjekofori/gokit/mkit"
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
	for _, part := range strings.Split(val, ",") {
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
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `mkit — declarative YAML migration changelog CLI for gokit

Usage:
  mkit <command> [flags] [args]

Commands:
  init                Create a starter mkit.yml config and migrations directory
  generate <name>     Scan packages, diff against YAML changelogs, and write a new changelog
                      (aliases: gen, diff)
  preview [version]   Render on-the-fly SQL from stored YAML changelogs without modifying files
  inspect             List discovered Migrator models and print the collected schema YAML
  help                Show this help text

Run "mkit <command> -h" for command-specific flags.
`)
}

func runInit(args []string, workDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		cfgPath = fs.String("config", defaultConfigFilename, "Path to mkit config file")
		dir     = fs.String("dir", mkit.DefaultMigrationsDir, "Directory to store YAML migration changelogs")
		dialect = fs.String("dialect", "postgres", "Default SQL dialect for previewing migrations")
		num     = fs.String("numbering", string(mkit.NumberingSequential), "Changelog numbering style (sequential or timestamp)")
		force   = fs.Bool("force", false, "Overwrite existing config file")
		pkgs    stringSliceFlag
	)
	fs.Var(&pkgs, "pkg", "Package pattern to scan for Migrator models (repeatable)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if _, err := mkit.DialectByName(*dialect); err != nil {
		return err
	}
	if len(pkgs) == 0 {
		pkgs = []string{"./internal/domain/..."}
	}

	cfg := &Config{
		Dialect:       *dialect,
		MigrationsDir: *dir,
		Numbering:     *num,
		Packages:      pkgs,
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
		cfgPath   = fs.String("config", "", "Path to mkit config file (default mkit.yml)")
		dirFlag   = fs.String("dir", "", "Directory to store YAML migration changelogs (overrides mkit.yml)")
		numFlag   = fs.String("numbering", "", "Numbering style: sequential or timestamp (overrides mkit.yml)")
		dryRun    = fs.Bool("dry-run", false, "Print generated YAML changelog without writing a file")
		noPrompt  = fs.Bool("no-prompt", false, "Disable interactive rename prompts (treat removals as drops)")
		pkgsFlag  stringSliceFlag
	)
	fs.Var(&pkgsFlag, "pkg", "Package pattern to scan (repeatable, overrides mkit.yml)")

	// Support "mkit generate <name> [flags]" as well as "mkit generate [flags] <name>".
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
		cfgPath     = fs.String("config", "", "Path to mkit config file (default mkit.yml)")
		dirFlag     = fs.String("dir", "", "Directory containing YAML changelogs (overrides mkit.yml)")
		dialectFlag = fs.String("dialect", "", "SQL dialect to render with (overrides mkit.yml)")
		down        = fs.Bool("down", false, "Render inferred downward (rollback) SQL instead of upward SQL")
	)
	reordered := reorderFlagsBeforePositional(args, map[string]bool{
		"config": true, "dir": true, "dialect": true,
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

	dialect, err := mkit.DialectByName(cfg.Dialect)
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
		cfgPath  = fs.String("config", "", "Path to mkit config file (default mkit.yml)")
		pkgsFlag stringSliceFlag
	)
	fs.Var(&pkgsFlag, "pkg", "Package pattern to scan (repeatable, overrides mkit.yml)")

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
