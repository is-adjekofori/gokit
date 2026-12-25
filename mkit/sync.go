package mkit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// SyncError describes every discrepancy detected by [Runner.CheckSync] or
// [Runner.CheckDBSync] across the database tracking table, stored YAML
// changelogs, and registered Go [Migrator] models.
//
// Use [errors.Is] with [ErrNotSynced], [ErrPendingMigrations],
// [ErrSchemaDrift], [ErrChecksumMismatch], [ErrMissingChangelog], or
// [ErrMigrationFailed] to test for specific failure categories, or [errors.As]
// to inspect the structured fields directly.
type SyncError struct {
	Pending          []MigrationStatus
	ChecksumMismatch []MigrationStatus
	MissingFiles     []MigrationStatus
	OutOfOrder       []MigrationStatus	
	Drift            *DriftReport
}

func (e *SyncError) hasIssues() bool {
	if e == nil {
		return false
	}
	return len(e.Pending) > 0 ||
		len(e.ChecksumMismatch) > 0 ||
		len(e.MissingFiles) > 0 ||
		len(e.OutOfOrder) > 0 ||
		e.Drift.HasDrift()
}

// Unwrap exposes [ErrNotSynced] together with every specific sentinel error
// matching the detected discrepancies so [errors.Is] works cleanly.
func (e *SyncError) Unwrap() []error {
	if !e.hasIssues() {
		return nil
	}
	errs := []error{ErrNotSynced}
	if len(e.Pending) > 0 {
		errs = append(errs, ErrPendingMigrations)
	}
	if len(e.ChecksumMismatch) > 0 {
		errs = append(errs, ErrChecksumMismatch)
	}
	if len(e.MissingFiles) > 0 {
		errs = append(errs, ErrMissingChangelog)
	}
	if len(e.OutOfOrder) > 0 {
		errs = append(errs, ErrMigrationFailed)
	}
	if e.Drift.HasDrift() {
		errs = append(errs, ErrSchemaDrift)
	}
	return errs
}

// Error renders a structured summary of every out-of-sync condition found.
func (e *SyncError) Error() string {
	if !e.hasIssues() {
		return "mkit: synced"
	}

	var b strings.Builder
	b.WriteString("mkit: database and schema are not synced:")

	if len(e.Pending) > 0 {
		fmt.Fprintf(&b, "\n  - pending migrations (%d): %s", len(e.Pending), formatMigrationList(e.Pending))
	}
	if len(e.ChecksumMismatch) > 0 {
		fmt.Fprintf(&b, "\n  - checksum mismatches (%d): %s (applied changelog modified after execution)", len(e.ChecksumMismatch), formatMigrationList(e.ChecksumMismatch))
	}
	if len(e.MissingFiles) > 0 {
		fmt.Fprintf(&b, "\n  - missing changelog files (%d): %s (recorded in database but missing from filesystem)", len(e.MissingFiles), formatMigrationList(e.MissingFiles))
	}
	if len(e.OutOfOrder) > 0 {
		fmt.Fprintf(&b, "\n  - out-of-order applied migrations (%d): %s (applied after a pending migration)", len(e.OutOfOrder), formatMigrationList(e.OutOfOrder))
	}
	if e.Drift.HasDrift() {
		fmt.Fprintf(&b, "\n  - model vs. changelog drift: %s", indentMultiline(e.Drift.String(), "    "))
	}

	return b.String()
}

// CheckDBSync verifies that the database tracking table is completely in sync
// with the stored YAML changelogs in FS (no pending migrations, no checksum
// mismatches, no missing changelog files, and no out-of-order history).
//
// Unlike [Runner.CheckSync], CheckDBSync does not inspect registered Go models.
// When out of sync, it returns a [*SyncError] wrapping [ErrNotSynced] and the
// specific category sentinel(s).
func (r *Runner) CheckDBSync(ctx context.Context) error {
	_, syncErr, err := r.inspectDBSync(ctx)
	if err != nil {
		return err
	}
	if syncErr.hasIssues() {
		return syncErr
	}
	return nil
}

// CheckSync verifies both axes of migration integrity in a single call:
//  1. Database vs. YAML changelogs (no pending migrations, checksum mismatches,
//     missing changelog files, or out-of-order applied history).
//  2. YAML changelogs vs. registered Go [Migrator] models (no ungenerated model
//     edits or hand-edited changelog divergence).
//
// At least one model must be registered via [RunnerConfig.Models] or
// [Runner.Register]; otherwise CheckSync returns [ErrInvalidSchema] rather than
// silently skipping model verification (use [Runner.CheckDBSync] to check only
// the database against changelogs).
//
// Both axes are evaluated so all discrepancies are reported together in a single
// [*SyncError] wrapping [ErrNotSynced] and each applicable sentinel error.
// Infrastructure and schema-validity failures (database connectivity errors,
// malformed YAML, invalid [Migrator] definitions) are returned directly.
func (r *Runner) CheckSync(ctx context.Context) error {
	if len(r.models) == 0 {
		return fmt.Errorf("%w: no models registered on Runner (pass Models in RunnerConfig, call Runner.Register, or use CheckDBSync to verify database migrations only)", ErrInvalidSchema)
	}

	files, syncErr, err := r.inspectDBSync(ctx)
	if err != nil {
		return err
	}

	report, err := checkDriftFiles(files, r.models...)
	if err != nil {
		// If an already-applied changelog was deleted from FS, replaying the
		// remaining files frequently fails with ErrInvalidOperation. Surface the
		// underlying missing-file SyncError so callers see ErrMissingChangelog.
		if len(syncErr.MissingFiles) > 0 && errors.Is(err, ErrInvalidOperation) {
			return syncErr
		}
		return err
	}
	if report.HasDrift() {
		syncErr.Drift = report
	}

	if syncErr.hasIssues() {
		return syncErr
	}
	return nil
}

func (r *Runner) inspectDBSync(ctx context.Context) ([]*ChangelogFile, *SyncError, error) {
	files, err := LoadChangelogs(r.fsys)
	if err != nil {
		return nil, nil, err
	}
	appliedRecords, err := r.loadApplied(ctx)
	if err != nil {
		return nil, nil, err
	}

	appliedByVer := make(map[string]AppliedRecord, len(appliedRecords))
	for _, rec := range appliedRecords {
		appliedByVer[rec.Version] = rec
	}

	syncErr := &SyncError{}
	seenFiles := make(map[string]struct{}, len(files))
	sawPending := false

	for _, f := range files {
		seenFiles[f.Version] = struct{}{}
		rec, ok := appliedByVer[f.Version]
		if !ok {
			sawPending = true
			syncErr.Pending = append(syncErr.Pending, MigrationStatus{
				Version: f.Version,
				Name:    f.Name,
				State:   StatePending,
			})
			continue
		}
		t := rec.AppliedAt
		if rec.Checksum != f.Checksum {
			syncErr.ChecksumMismatch = append(syncErr.ChecksumMismatch, MigrationStatus{
				Version:   f.Version,
				Name:      f.Name,
				State:     StateChecksumMismatch,
				AppliedAt: &t,
			})
		}
		if sawPending {
			syncErr.OutOfOrder = append(syncErr.OutOfOrder, MigrationStatus{
				Version:   f.Version,
				Name:      f.Name,
				State:     StateApplied,
				AppliedAt: &t,
			})
		}
	}

	for _, rec := range appliedRecords {
		if _, ok := seenFiles[rec.Version]; ok {
			continue
		}
		t := rec.AppliedAt
		syncErr.MissingFiles = append(syncErr.MissingFiles, MigrationStatus{
			Version:   rec.Version,
			Name:      rec.Name,
			State:     StateMissingFile,
			AppliedAt: &t,
		})
	}

	slices.SortFunc(syncErr.MissingFiles, func(a, b MigrationStatus) int {
		return compareVersions(a.Version, b.Version)
	})

	return files, syncErr, nil
}

func formatMigrationList(items []MigrationStatus) string {
	parts := make([]string, len(items))
	for i, it := range items {
		if it.Name != "" {
			parts[i] = fmt.Sprintf("%s_%s", it.Version, it.Name)
		} else {
			parts[i] = it.Version
		}
	}
	return strings.Join(parts, ", ")
}

func indentMultiline(s, indent string) string {
	return strings.ReplaceAll(s, "\n", "\n"+indent)
}
