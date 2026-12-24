package mkit

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// DriftItem describes a single difference between the schema reconstructed from
// stored YAML changelogs and the schema declared by Go [Migrator] models.
type DriftItem struct {
	Kind    OperationType
	Table   string
	Target  string // column, constraint, or index name (when applicable)
	Summary string // human-readable description with attribute-level details
}

// DriftReport summarizes the result of [CheckDrift] or [CheckDriftDir].
type DriftReport struct {
	ChangelogCount int
	Changelogs     []*ChangelogFile
	Items          []DriftItem
	Hints          []string   // actionable hints such as possible renames
	Pending        *Changelog // non-interactive Diff(replayed, models, nil); nil when in sync
}

// HasDrift reports whether any schema differences were detected between the
// replayed YAML changelogs and the declared Go models.
func (r *DriftReport) HasDrift() bool {
	return r != nil && len(r.Items) > 0
}

// Err returns nil if the models match the changelogs, or a formatted error
// wrapping [ErrSchemaDrift] describing every detected drift item.
func (r *DriftReport) Err() error {
	if !r.HasDrift() {
		return nil
	}
	return fmt.Errorf("%w:\n%s", ErrSchemaDrift, r.String())
}

// String renders a deterministic, human-readable summary of the drift report.
func (r *DriftReport) String() string {
	if r == nil || !r.HasDrift() {
		count := 0
		if r != nil {
			count = r.ChangelogCount
		}
		return fmt.Sprintf("no schema drift detected (models match %d changelog(s))", count)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "detected %d schema drift item(s) across %d changelog(s):", len(r.Items), r.ChangelogCount)
	for _, item := range r.Items {
		fmt.Fprintf(&b, "\n  - %s", item.Summary)
	}
	for _, hint := range r.Hints {
		fmt.Fprintf(&b, "\n  hint: %s", hint)
	}
	return b.String()
}

// CheckDrift compares the schema replayed from all numbered YAML changelogs in
// fsys against the schema collected from models. It requires no database
// connection or SQL dialect and works with both [os.DirFS] and //go:embed.
//
// Execution and validity errors (unreadable or invalid YAML, broken hand-edited
// changelog operations during [Replay], or invalid [Migrator] declarations) are
// returned as non-nil errors. When both changelogs and models are valid, CheckDrift
// returns a non-nil [*DriftReport] with err == nil; check [DriftReport.HasDrift]
// or [DriftReport.Err].
func CheckDrift(fsys fs.FS, models ...Migrator) (*DriftReport, error) {
	files, err := LoadChangelogs(fsys)
	if err != nil {
		return nil, err
	}
	return checkDriftFiles(files, models...)
}

// CheckDriftDir is a convenience wrapper around [CheckDrift] for a directory
// path on disk (defaulting to [DefaultMigrationsDir] when dir is empty). A
// non-existent directory is treated as zero changelogs.
func CheckDriftDir(dir string, models ...Migrator) (*DriftReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultMigrationsDir
	}
	files, err := loadChangelogsIfExists(dir)
	if err != nil {
		return nil, err
	}
	return checkDriftFiles(files, models...)
}

// CheckDriftSchema compares the schema replayed from all numbered YAML
// changelogs in fsys against a pre-collected target [Schema] (for example,
// loaded via [UnmarshalSchema]).
func CheckDriftSchema(fsys fs.FS, declared *Schema) (*DriftReport, error) {
	files, err := LoadChangelogs(fsys)
	if err != nil {
		return nil, err
	}
	return checkDriftFilesAgainstSchema(files, declared)
}

func checkDriftFiles(files []*ChangelogFile, models ...Migrator) (*DriftReport, error) {
	declared, err := Collect(models...)
	if err != nil {
		return nil, err
	}
	return checkDriftFilesAgainstSchema(files, declared)
}

func checkDriftFilesAgainstSchema(files []*ChangelogFile, declared *Schema) (*DriftReport, error) {
	history := make([]*Changelog, len(files))
	for i, f := range files {
		history[i] = f.Changelog
	}

	replayed, err := Replay(history...)
	if err != nil {
		return nil, err
	}

	if declared == nil {
		declared = &Schema{Version: SchemaVersion}
	}

	cl, err := Diff(replayed, declared, nil)
	if errors.Is(err, ErrNoChanges) {
		return &DriftReport{
			ChangelogCount: len(files),
			Changelogs:     files,
		}, nil
	}
	if err != nil {
		return nil, err
	}

	items, hints := buildDriftDetails(replayed, declared, cl)
	return &DriftReport{
		ChangelogCount: len(files),
		Changelogs:     files,
		Items:          items,
		Hints:          hints,
		Pending:        cl,
	}, nil
}

// ---------- human-readable drift formatting ----------

type namedKey struct {
	table string
	name  string
}

func buildDriftDetails(replayed, declared *Schema, cl *Changelog) (items []DriftItem, hints []string) {
	createdTables := make(map[string]struct{})
	var createdTableList []string
	var droppedTableList []string

	addedColsByTable := make(map[string][]string)
	droppedColsByTable := make(map[string][]string)

	// Index paired Drop + Add operations on surviving tables so modified
	// constraints, indexes, and primary keys collapse into a single concise item.
	droppedPK := make(map[string]bool)
	setPK := make(map[string][]string)
	droppedUnique := make(map[namedKey]bool)
	addedUnique := make(map[namedKey]*UniqueConstraint)
	droppedCheck := make(map[namedKey]bool)
	addedCheck := make(map[namedKey]*CheckConstraint)
	droppedFK := make(map[namedKey]bool)
	addedFK := make(map[namedKey]*ForeignKey)
	droppedIdx := make(map[namedKey]bool)
	addedIdx := make(map[namedKey]*Index)

	for _, op := range cl.Operations {
		switch op.Type {
		case OpCreateTable:
			createdTables[op.Table] = struct{}{}
			createdTableList = append(createdTableList, op.Table)
		case OpDropTable:
			droppedTableList = append(droppedTableList, op.Table)
		case OpAddColumn:
			addedColsByTable[op.Table] = append(addedColsByTable[op.Table], op.Column.Name)
		case OpDropColumn:
			droppedColsByTable[op.Table] = append(droppedColsByTable[op.Table], op.ColumnName)
		case OpDropPrimaryKey:
			droppedPK[op.Table] = true
		case OpSetPrimaryKey:
			setPK[op.Table] = op.Columns
		case OpDropUnique:
			droppedUnique[namedKey{op.Table, op.Name}] = true
		case OpAddUnique:
			addedUnique[namedKey{op.Table, op.Unique.Name}] = op.Unique
		case OpDropCheck:
			droppedCheck[namedKey{op.Table, op.Name}] = true
		case OpAddCheck:
			addedCheck[namedKey{op.Table, op.Check.Name}] = op.Check
		case OpDropForeignKey:
			droppedFK[namedKey{op.Table, op.Name}] = true
		case OpAddForeignKey:
			addedFK[namedKey{op.Table, op.ForeignKey.Name}] = op.ForeignKey
		case OpDropIndex:
			droppedIdx[namedKey{op.Table, op.Name}] = true
		case OpCreateIndex:
			addedIdx[namedKey{op.Table, op.Index.Name}] = op.Index
		}
	}

	emittedPK := make(map[string]bool)
	emittedUnique := make(map[namedKey]bool)
	emittedCheck := make(map[namedKey]bool)
	emittedFK := make(map[namedKey]bool)
	emittedIdx := make(map[namedKey]bool)

	for _, op := range cl.Operations {
		switch op.Type {
		case OpCreateTable:
			items = append(items, DriftItem{
				Kind:    OpCreateTable,
				Table:   op.Table,
				Summary: fmt.Sprintf("table %q exists in models (%d column(s)) but is missing from changelogs", op.Table, len(op.TableDef.Columns)),
			})

		case OpDropTable:
			items = append(items, DriftItem{
				Kind:    OpDropTable,
				Table:   op.Table,
				Summary: fmt.Sprintf("table %q exists in changelogs but is missing from models", op.Table),
			})

		case OpAddColumn:
			items = append(items, DriftItem{
				Kind:    OpAddColumn,
				Table:   op.Table,
				Target:  op.Column.Name,
				Summary: fmt.Sprintf("table %q: column %q (%s) exists in models but is missing from changelogs", op.Table, op.Column.Name, formatColumnType(op.Column)),
			})

		case OpDropColumn:
			items = append(items, DriftItem{
				Kind:    OpDropColumn,
				Table:   op.Table,
				Target:  op.ColumnName,
				Summary: fmt.Sprintf("table %q: column %q exists in changelogs but is missing from models", op.Table, op.ColumnName),
			})

		case OpAlterColumn:
			var prevCol *Column
			if tbl := replayed.Table(op.Table); tbl != nil {
				prevCol = tbl.Column(op.Column.Name)
			}
			diffs := diffColumnAttrs(prevCol, op.Column)
			summary := fmt.Sprintf("table %q: column %q differs", op.Table, op.Column.Name)
			if len(diffs) > 0 {
				summary = fmt.Sprintf("table %q: column %q differs (%s)", op.Table, op.Column.Name, strings.Join(diffs, ", "))
			}
			items = append(items, DriftItem{
				Kind:    OpAlterColumn,
				Table:   op.Table,
				Target:  op.Column.Name,
				Summary: summary,
			})

		case OpDropPrimaryKey:
			if nextCols, paired := setPK[op.Table]; paired {
				if emittedPK[op.Table] {
					continue
				}
				emittedPK[op.Table] = true
				var prevCols []string
				if tbl := replayed.Table(op.Table); tbl != nil {
					prevCols = tbl.PrimaryKey
				}
				items = append(items, DriftItem{
					Kind:    OpSetPrimaryKey,
					Table:   op.Table,
					Summary: fmt.Sprintf("table %q: primary key differs (%s in changelogs -> %s in models)", op.Table, formatColList(prevCols), formatColList(nextCols)),
				})
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpDropPrimaryKey,
				Table:   op.Table,
				Summary: fmt.Sprintf("table %q: primary key exists in changelogs but is missing from models", op.Table),
			})

		case OpSetPrimaryKey:
			if droppedPK[op.Table] {
				continue // already emitted as paired diff
			}
			items = append(items, DriftItem{
				Kind:    OpSetPrimaryKey,
				Table:   op.Table,
				Summary: fmt.Sprintf("table %q: primary key %s exists in models but is missing from changelogs", op.Table, formatColList(op.Columns)),
			})

		case OpDropUnique:
			k := namedKey{op.Table, op.Name}
			if nextU, paired := addedUnique[k]; paired {
				if emittedUnique[k] {
					continue
				}
				emittedUnique[k] = true
				prevU := findUnique(replayed.Table(op.Table), op.Name)
				prevDesc := "unknown"
				if prevU != nil {
					prevDesc = formatColList(prevU.Columns)
				}
				items = append(items, DriftItem{
					Kind:    OpAddUnique,
					Table:   op.Table,
					Target:  op.Name,
					Summary: fmt.Sprintf("table %q: unique constraint %q differs (%s in changelogs -> %s in models)", op.Table, op.Name, prevDesc, formatColList(nextU.Columns)),
				})
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpDropUnique,
				Table:   op.Table,
				Target:  op.Name,
				Summary: fmt.Sprintf("table %q: unique constraint %q exists in changelogs but is missing from models", op.Table, op.Name),
			})

		case OpAddUnique:
			k := namedKey{op.Table, op.Unique.Name}
			if droppedUnique[k] {
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpAddUnique,
				Table:   op.Table,
				Target:  op.Unique.Name,
				Summary: fmt.Sprintf("table %q: unique constraint %q %s exists in models but is missing from changelogs", op.Table, op.Unique.Name, formatColList(op.Unique.Columns)),
			})

		case OpDropCheck:
			k := namedKey{op.Table, op.Name}
			if nextC, paired := addedCheck[k]; paired {
				if emittedCheck[k] {
					continue
				}
				emittedCheck[k] = true
				prevC := findCheck(replayed.Table(op.Table), op.Name)
				prevExpr := ""
				if prevC != nil {
					prevExpr = prevC.Expr
				}
				items = append(items, DriftItem{
					Kind:    OpAddCheck,
					Table:   op.Table,
					Target:  op.Name,
					Summary: fmt.Sprintf("table %q: check constraint %q differs (%q in changelogs -> %q in models)", op.Table, op.Name, prevExpr, nextC.Expr),
				})
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpDropCheck,
				Table:   op.Table,
				Target:  op.Name,
				Summary: fmt.Sprintf("table %q: check constraint %q exists in changelogs but is missing from models", op.Table, op.Name),
			})

		case OpAddCheck:
			k := namedKey{op.Table, op.Check.Name}
			if droppedCheck[k] {
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpAddCheck,
				Table:   op.Table,
				Target:  op.Check.Name,
				Summary: fmt.Sprintf("table %q: check constraint %q (%s) exists in models but is missing from changelogs", op.Table, op.Check.Name, op.Check.Expr),
			})

		case OpDropForeignKey:
			k := namedKey{op.Table, op.Name}
			if nextFK, paired := addedFK[k]; paired {
				if emittedFK[k] {
					continue
				}
				emittedFK[k] = true
				prevFK := findFK(replayed.Table(op.Table), op.Name)
				items = append(items, DriftItem{
					Kind:    OpAddForeignKey,
					Table:   op.Table,
					Target:  op.Name,
					Summary: fmt.Sprintf("table %q: foreign key %q differs (%s in changelogs -> %s in models)", op.Table, op.Name, formatFK(prevFK), formatFK(nextFK)),
				})
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpDropForeignKey,
				Table:   op.Table,
				Target:  op.Name,
				Summary: fmt.Sprintf("table %q: foreign key %q exists in changelogs but is missing from models", op.Table, op.Name),
			})

		case OpAddForeignKey:
			k := namedKey{op.Table, op.ForeignKey.Name}
			if droppedFK[k] {
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpAddForeignKey,
				Table:   op.Table,
				Target:  op.ForeignKey.Name,
				Summary: fmt.Sprintf("table %q: foreign key %q (%s) exists in models but is missing from changelogs", op.Table, op.ForeignKey.Name, formatFK(op.ForeignKey)),
			})

		case OpDropIndex:
			k := namedKey{op.Table, op.Name}
			if nextIdx, paired := addedIdx[k]; paired {
				if emittedIdx[k] {
					continue
				}
				emittedIdx[k] = true
				prevIdx := findIndex(replayed.Table(op.Table), op.Name)
				items = append(items, DriftItem{
					Kind:    OpCreateIndex,
					Table:   op.Table,
					Target:  op.Name,
					Summary: fmt.Sprintf("table %q: index %q differs (%s in changelogs -> %s in models)", op.Table, op.Name, formatIndex(prevIdx), formatIndex(nextIdx)),
				})
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpDropIndex,
				Table:   op.Table,
				Target:  op.Name,
				Summary: fmt.Sprintf("table %q: index %q exists in changelogs but is missing from models", op.Table, op.Name),
			})

		case OpCreateIndex:
			if _, isNewTable := createdTables[op.Table]; isNewTable {
				continue // table itself is already reported as missing from changelogs
			}
			k := namedKey{op.Table, op.Index.Name}
			if droppedIdx[k] {
				continue
			}
			items = append(items, DriftItem{
				Kind:    OpCreateIndex,
				Table:   op.Table,
				Target:  op.Index.Name,
				Summary: fmt.Sprintf("table %q: index %q (%s) exists in models but is missing from changelogs", op.Table, op.Index.Name, formatIndex(op.Index)),
			})
		}
	}

	// Build possible rename hints (deterministic ordering).
	if len(droppedTableList) > 0 && len(createdTableList) > 0 {
		slices.Sort(droppedTableList)
		slices.Sort(createdTableList)
		hints = append(hints, fmt.Sprintf(
			"possible table rename between changelog table(s) %s and model table(s) %s; run \"mkit generate <name>\" to resolve interactively",
			formatQuotedList(droppedTableList), formatQuotedList(createdTableList),
		))
	}

	tableNames := make([]string, 0, len(droppedColsByTable))
	for tbl := range droppedColsByTable {
		if len(addedColsByTable[tbl]) > 0 {
			tableNames = append(tableNames, tbl)
		}
	}
	slices.Sort(tableNames)
	for _, tbl := range tableNames {
		dropped := slices.Clone(droppedColsByTable[tbl])
		added := slices.Clone(addedColsByTable[tbl])
		slices.Sort(dropped)
		slices.Sort(added)
		hints = append(hints, fmt.Sprintf(
			"table %q: possible column rename between changelog column(s) %s and model column(s) %s; run \"mkit generate <name>\" to resolve interactively",
			tbl, formatQuotedList(dropped), formatQuotedList(added),
		))
	}

	_ = declared
	return items, hints
}

func diffColumnAttrs(prev, next *Column) []string {
	if prev == nil || next == nil {
		return nil
	}
	var diffs []string
	if prev.Type != next.Type {
		diffs = append(diffs, fmt.Sprintf("type: %s -> %s", prev.Type, next.Type))
	}
	if prev.RawType != next.RawType {
		diffs = append(diffs, fmt.Sprintf("raw_type: %q -> %q", prev.RawType, next.RawType))
	}
	if prev.MaxLen != next.MaxLen {
		diffs = append(diffs, fmt.Sprintf("max_len: %d -> %d", prev.MaxLen, next.MaxLen))
	}
	if prev.Precision != next.Precision || prev.Scale != next.Scale {
		diffs = append(diffs, fmt.Sprintf("precision/scale: (%d,%d) -> (%d,%d)", prev.Precision, prev.Scale, next.Precision, next.Scale))
	}
	if !slices.Equal(prev.EnumValues, next.EnumValues) {
		diffs = append(diffs, fmt.Sprintf("enum_values: %v -> %v", prev.EnumValues, next.EnumValues))
	}
	if prev.AutoIncrement != next.AutoIncrement {
		diffs = append(diffs, fmt.Sprintf("auto_increment: %t -> %t", prev.AutoIncrement, next.AutoIncrement))
	}
	if prev.NotNull != next.NotNull {
		diffs = append(diffs, fmt.Sprintf("not_null: %t -> %t", prev.NotNull, next.NotNull))
	}
	if prev.Unique != next.Unique {
		diffs = append(diffs, fmt.Sprintf("unique: %t -> %t", prev.Unique, next.Unique))
	}
	if prev.Default != next.Default {
		diffs = append(diffs, fmt.Sprintf("default: %q -> %q", prev.Default, next.Default))
	}
	if prev.Check != next.Check {
		diffs = append(diffs, fmt.Sprintf("check: %q -> %q", prev.Check, next.Check))
	}
	return diffs
}

func formatColumnType(col *Column) string {
	if col == nil {
		return ""
	}
	switch col.Type {
	case TypeCustom:
		return fmt.Sprintf("custom(%s)", col.RawType)
	case TypeString:
		if col.MaxLen > 0 {
			return fmt.Sprintf("string(%d)", col.MaxLen)
		}
		return "string"
	case TypeDecimal:
		if col.Precision > 0 {
			return fmt.Sprintf("decimal(%d,%d)", col.Precision, col.Scale)
		}
		return "decimal"
	case TypeEnum:
		return fmt.Sprintf("enum(%s)", strings.Join(col.EnumValues, ","))
	default:
		return string(col.Type)
	}
}

func formatColList(cols []string) string {
	return "(" + strings.Join(cols, ", ") + ")"
}

func formatQuotedList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func formatFK(fk *ForeignKey) string {
	if fk == nil {
		return "unknown"
	}
	s := fmt.Sprintf("%s -> %s.%s", fk.Column, fk.RefTable, fk.RefColumn)
	if fk.OnDelete != "" {
		s += " ON DELETE " + string(fk.OnDelete)
	}
	if fk.OnUpdate != "" {
		s += " ON UPDATE " + string(fk.OnUpdate)
	}
	return s
}

func formatIndex(ix *Index) string {
	if ix == nil {
		return "unknown"
	}
	prefix := "index"
	if ix.Unique {
		prefix = "unique index"
	}
	return fmt.Sprintf("%s %s", prefix, formatColList(ix.Columns))
}

func findUnique(tbl *Table, name string) *UniqueConstraint {
	if tbl == nil {
		return nil
	}
	for _, u := range tbl.Uniques {
		if u.Name == name {
			return u
		}
	}
	return nil
}

func findCheck(tbl *Table, name string) *CheckConstraint {
	if tbl == nil {
		return nil
	}
	for _, c := range tbl.Checks {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func findFK(tbl *Table, name string) *ForeignKey {
	if tbl == nil {
		return nil
	}
	for _, fk := range tbl.ForeignKeys {
		if fk.Name == name {
			return fk
		}
	}
	return nil
}

func findIndex(tbl *Table, name string) *Index {
	if tbl == nil {
		return nil
	}
	for _, ix := range tbl.Indexes {
		if ix.Name == name {
			return ix
		}
	}
	return nil
}
