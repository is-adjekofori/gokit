package mkit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// DefaultMigrationsDir is the default directory used to store YAML changelog
// files when no custom directory is specified.
const DefaultMigrationsDir = "./migrations"

// NumberingStyle controls how migration changelog filenames are versioned.
type NumberingStyle string

const (
	// NumberingSequential produces zero-padded sequential prefixes
	// (0001_init.yml, 0002_add_posts.yml, ...).
	NumberingSequential NumberingStyle = "sequential"
	// NumberingTimestamp produces UTC timestamp prefixes
	// (20261219013000_init.yml).
	NumberingTimestamp NumberingStyle = "timestamp"
)

// ChangelogFile represents a numbered YAML changelog discovered on disk or in
// an [io/fs.FS] (including //go:embed).
type ChangelogFile struct {
	Version   string
	Name      string
	Filename  string
	Checksum  string
	Changelog *Changelog
}

// SaveOptions configures [SaveChangelog].
type SaveOptions struct {
	Numbering NumberingStyle
	Now       func() time.Time // optional clock override for timestamp numbering
}

// GenerateOptions configures [Generate].
type GenerateOptions struct {
	Numbering NumberingStyle
	DryRun    bool
	Now       func() time.Time
}

// MarshalSchema serializes s as human-readable 2-space indented YAML.
func MarshalSchema(s *Schema) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil schema", ErrInvalidSchema)
	}
	cp := *s
	if cp.Version == 0 {
		cp.Version = SchemaVersion
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&cp); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("mkit: encode schema yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("mkit: close yaml encoder: %w", err)
	}
	return buf.Bytes(), nil
}

// MarshalChangelog serializes cl as human-readable 2-space indented YAML.
func MarshalChangelog(cl *Changelog) ([]byte, error) {
	if cl == nil {
		return nil, fmt.Errorf("%w: nil changelog", ErrInvalidOperation)
	}
	cp := *cl
	if cp.Version == 0 {
		cp.Version = ChangelogVersion
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&cp); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("mkit: encode changelog yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("mkit: close yaml encoder: %w", err)
	}
	return buf.Bytes(), nil
}

// UnmarshalChangelog parses YAML bytes into a [Changelog] using strict field
// checking (unknown keys fail immediately to catch typos in hand-edited files).
func UnmarshalChangelog(data []byte) (*Changelog, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty changelog yaml", ErrInvalidOperation)
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var cl Changelog
	if err := dec.Decode(&cl); err != nil {
		return nil, fmt.Errorf("%w: parse changelog yaml: %v", ErrInvalidOperation, err)
	}
	// Ensure there is no trailing garbage document.
	var extra any
	if err := dec.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing yaml content: %v", ErrInvalidOperation, err)
	}

	if cl.Version == 0 {
		cl.Version = ChangelogVersion
	}
	if cl.Version != ChangelogVersion {
		return nil, fmt.Errorf("%w: unsupported changelog version %d (want %d)", ErrInvalidOperation, cl.Version, ChangelogVersion)
	}
	return &cl, nil
}

// LoadChangelogs reads and parses all numbered YAML changelog files
// (<digits>_<name>.yml or .yaml) from the root of fsys, sorted in ascending
// version order. Non-matching files and subdirectories are ignored.
func LoadChangelogs(fsys fs.FS) ([]*ChangelogFile, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: nil filesystem", ErrInvalidOperation)
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("mkit: read changelogs dir: %w", err)
	}

	var files []*ChangelogFile
	seenVersions := make(map[string]string) // version -> filename

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		filename := entry.Name()
		ver, slug, ok := parseChangelogFilename(filename)
		if !ok {
			continue
		}
		if prevFile, dup := seenVersions[ver]; dup {
			return nil, fmt.Errorf("%w: duplicate migration version %q in %q and %q", ErrInvalidOperation, ver, prevFile, filename)
		}
		seenVersions[ver] = filename

		raw, err := fs.ReadFile(fsys, filename)
		if err != nil {
			return nil, fmt.Errorf("mkit: read %q: %w", filename, err)
		}
		cl, err := UnmarshalChangelog(raw)
		if err != nil {
			return nil, fmt.Errorf("mkit: %s: %w", filename, err)
		}
		if cl.Name == "" {
			cl.Name = slug
		}

		files = append(files, &ChangelogFile{
			Version:   ver,
			Name:      slug,
			Filename:  filename,
			Checksum:  sha256Hex(raw),
			Changelog: cl,
		})
	}

	slices.SortFunc(files, func(a, b *ChangelogFile) int {
		return compareVersions(a.Version, b.Version)
	})
	return files, nil
}

// SaveChangelog writes cl as the next numbered YAML file in dir (defaulting to
// [DefaultMigrationsDir] if dir is empty). The file is written atomically.
func SaveChangelog(dir, name string, cl *Changelog, opts SaveOptions) (*ChangelogFile, error) {
	if cl == nil {
		return nil, fmt.Errorf("%w: nil changelog", ErrInvalidOperation)
	}
	if strings.TrimSpace(dir) == "" {
		dir = DefaultMigrationsDir
	}

	slug, err := sanitizeSlug(name)
	if err != nil {
		return nil, err
	}

	existing, err := loadChangelogsIfExists(dir)
	if err != nil {
		return nil, err
	}

	version, err := nextVersion(existing, opts.Numbering, opts.Now)
	if err != nil {
		return nil, err
	}

	clCopy := *cl
	if clCopy.Version == 0 {
		clCopy.Version = ChangelogVersion
	}
	if clCopy.Name == "" {
		clCopy.Name = slug
	}

	raw, err := MarshalChangelog(&clCopy)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("mkit: create migrations dir %q: %w", dir, err)
	}

	filename := fmt.Sprintf("%s_%s.yml", version, slug)
	targetPath := filepath.Join(dir, filename)
	if err := writeFileAtomic(dir, targetPath, raw); err != nil {
		return nil, err
	}

	return &ChangelogFile{
		Version:   version,
		Name:      slug,
		Filename:  filename,
		Checksum:  sha256Hex(raw),
		Changelog: &clCopy,
	}, nil
}

// Generate loads existing YAML changelogs from dir, replays them to construct
// the previous [Schema], collects the next [Schema] from models, diffs them
// using resolver, and saves the new YAML changelog file (unless opts.DryRun is
// true). Returns [ErrNoChanges] when no schema differences exist.
func Generate(dir, name string, models []Migrator, resolver RenameResolver, opts GenerateOptions) (*ChangelogFile, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultMigrationsDir
	}

	slug, err := sanitizeSlug(name)
	if err != nil {
		return nil, err
	}

	existing, err := loadChangelogsIfExists(dir)
	if err != nil {
		return nil, err
	}

	history := make([]*Changelog, len(existing))
	for i, f := range existing {
		history[i] = f.Changelog
	}

	prev, err := Replay(history...)
	if err != nil {
		return nil, err
	}

	next, err := Collect(models...)
	if err != nil {
		return nil, err
	}

	cl, err := Diff(prev, next, resolver)
	if err != nil {
		return nil, err
	}
	cl.Name = slug

	if opts.DryRun {
		version, err := nextVersion(existing, opts.Numbering, opts.Now)
		if err != nil {
			return nil, err
		}
		raw, err := MarshalChangelog(cl)
		if err != nil {
			return nil, err
		}
		return &ChangelogFile{
			Version:   version,
			Name:      slug,
			Filename:  fmt.Sprintf("%s_%s.yml", version, slug),
			Checksum:  sha256Hex(raw),
			Changelog: cl,
		}, nil
	}

	return SaveChangelog(dir, slug, cl, SaveOptions{
		Numbering: opts.Numbering,
		Now:       opts.Now,
	})
}

// ---------- internal helpers ----------

func loadChangelogsIfExists(dir string) ([]*ChangelogFile, error) {
	info, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mkit: stat migrations dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("mkit: migrations path %q is not a directory", dir)
	}
	return LoadChangelogs(os.DirFS(dir))
}

func parseChangelogFilename(filename string) (version, name string, ok bool) {
	lower := strings.ToLower(filename)
	var base string
	switch {
	case strings.HasSuffix(lower, ".yml"):
		base = filename[:len(filename)-len(".yml")]
	case strings.HasSuffix(lower, ".yaml"):
		base = filename[:len(filename)-len(".yaml")]
	default:
		return "", "", false
	}

	ver, slug, found := strings.Cut(base, "_")
	if !found || ver == "" || slug == "" || !isAllDigits(ver) {
		return "", "", false
	}
	return ver, slug, true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func compareVersions(a, b string) int {
	na, errA := strconv.ParseUint(a, 10, 64)
	nb, errB := strconv.ParseUint(b, 10, 64)
	if errA == nil && errB == nil {
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
	}
	return strings.Compare(a, b)
}

func nextVersion(existing []*ChangelogFile, style NumberingStyle, nowFn func() time.Time) (string, error) {
	if style == "" {
		style = NumberingSequential
	}
	switch style {
	case NumberingSequential:
		var maxVer uint64
		for _, f := range existing {
			if n, err := strconv.ParseUint(f.Version, 10, 64); err == nil && n > maxVer {
				maxVer = n
			}
		}
		return fmt.Sprintf("%04d", maxVer+1), nil

	case NumberingTimestamp:
		if nowFn == nil {
			nowFn = time.Now
		}
		used := make(map[string]struct{}, len(existing))
		for _, f := range existing {
			used[f.Version] = struct{}{}
		}
		ts := nowFn().UTC()
		for {
			ver := ts.Format("20060102150405")
			if _, exists := used[ver]; !exists {
				return ver, nil
			}
			ts = ts.Add(time.Second)
		}

	default:
		return "", fmt.Errorf("%w: unsupported numbering style %q", ErrInvalidOperation, style)
	}
}

func sanitizeSlug(name string) (string, error) {
	raw := strings.ToLower(strings.TrimSpace(name))
	if raw == "" {
		return "", fmt.Errorf("%w: migration name is required", ErrInvalidOperation)
	}

	var b strings.Builder
	prevUnderscore := false
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevUnderscore = false
		case r == '_' || r == '-' || r == ' ':
			if !prevUnderscore && b.Len() > 0 {
				b.WriteByte('_')
				prevUnderscore = true
			}
		}
	}

	slug := strings.Trim(b.String(), "_")
	if slug == "" {
		return "", fmt.Errorf("%w: migration name %q contains no valid alphanumeric characters", ErrInvalidOperation, name)
	}
	return slug, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeFileAtomic(dir, targetPath string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".mkit-*.tmp")
	if err != nil {
		return fmt.Errorf("mkit: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("mkit: write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("mkit: close temp file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return fmt.Errorf("mkit: chmod temp file: %w", err)
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return fmt.Errorf("mkit: save changelog %q: %w", targetPath, err)
	}
	cleanup = false
	return nil
}
