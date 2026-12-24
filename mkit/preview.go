package mkit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// MigrationPreview holds both the upward and inferred downward SQL statements
// rendered offline for a single YAML changelog version.
type MigrationPreview struct {
	Version  string
	Name     string
	Filename string
	Up       []string
	Down     []string
}

// Preview loads the YAML changelogs from fsys, replays all preceding versions
// in memory to reconstruct the prior schema state, and renders both upward and
// inferred downward SQL statements for version using dialect.
//
// Preview is completely offline and never connects to a database. It returns an
// error wrapping [ErrMissingChangelog] if version does not exist in fsys.
func Preview(fsys fs.FS, dialect Dialect, version string) (*MigrationPreview, error) {
	if fsys == nil {
		return nil, errors.New("mkit: nil changelog filesystem")
	}
	if dialect == nil {
		return nil, errors.New("mkit: nil dialect (pass an explicit Dialect such as postgres.New())")
	}
	target := strings.TrimSpace(version)
	if target == "" {
		return nil, fmt.Errorf("%w: changelog version is required", ErrInvalidOperation)
	}

	files, err := LoadChangelogs(fsys)
	if err != nil {
		return nil, err
	}

	schema := &Schema{Version: SchemaVersion}
	for _, f := range files {
		if f.Version == target {
			upStmts, err := dialect.RenderUp(f.Changelog, schema)
			if err != nil {
				return nil, fmt.Errorf("mkit: render up %s (%s): %w", f.Version, f.Name, err)
			}
			if _, err := Apply(schema, f.Changelog); err != nil {
				return nil, fmt.Errorf("mkit: validate %s (%s): %w", f.Version, f.Name, err)
			}
			downStmts, err := dialect.RenderDown(f.Changelog, schema)
			if err != nil {
				return nil, fmt.Errorf("mkit: render down %s (%s): %w", f.Version, f.Name, err)
			}
			return &MigrationPreview{
				Version:  f.Version,
				Name:     f.Name,
				Filename: f.Filename,
				Up:       upStmts,
				Down:     downStmts,
			}, nil
		}

		schema, err = Apply(schema, f.Changelog)
		if err != nil {
			return nil, fmt.Errorf("mkit: replay version %q (%s): %w", f.Version, f.Name, err)
		}
	}

	return nil, fmt.Errorf("%w: changelog version %q not found", ErrMissingChangelog, target)
}

// PreviewDir is a convenience wrapper around [Preview] for a directory path on
// disk (defaulting to [DefaultMigrationsDir] when dir is empty).
func PreviewDir(dir string, dialect Dialect, version string) (*MigrationPreview, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultMigrationsDir
	}
	info, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: migrations directory %q does not exist", ErrMissingChangelog, dir)
	}
	if err != nil {
		return nil, fmt.Errorf("mkit: stat migrations dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("mkit: migrations path %q is not a directory", dir)
	}
	return Preview(os.DirFS(dir), dialect, version)
}
