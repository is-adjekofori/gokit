package mkit

import (
	"fmt"
	"slices"
	"strings"
)

// Apply validates and applies every upward operation in cl onto a deep copy of
// base, returning the resulting normalized [Schema]. Neither base nor cl is
// mutated. A nil base is treated as an empty schema.
//
// Validation errors wrap [ErrInvalidOperation] and identify the failing
// operation index, type, and table/column to aid debugging hand-edited
// changelogs.
func Apply(base *Schema, cl *Changelog) (*Schema, error) {
	if cl == nil {
		return nil, fmt.Errorf("%w: nil changelog", ErrInvalidOperation)
	}

	state := cloneSchema(base)
	for i, op := range cl.Operations {
		if err := applyOperation(state, i, op); err != nil {
			return nil, err
		}
	}

	sorted, err := sortTablesTopologically(state.Tables)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidOperation, err)
	}
	state.Tables = sorted
	return state, nil
}

// Step captures the schema state immediately before and after a single
// validated [Operation] produced by [StepChangelog]. Dialect implementations
// use Step slices to render granular upward ALTER statements and infer exact
// downward (rollback) SQL.
type Step struct {
	Before    *Schema
	After     *Schema
	Operation Operation
}

// StepChangelog validates and applies every upward operation in cl starting
// from prev, returning the ordered before/after snapshots for each step.
// Neither prev nor cl is mutated. A nil prev is treated as an empty schema.
func StepChangelog(cl *Changelog, prev *Schema) ([]Step, error) {
	if cl == nil {
		return nil, fmt.Errorf("%w: nil changelog", ErrInvalidOperation)
	}
	state := cloneSchema(prev)
	steps := make([]Step, 0, len(cl.Operations))
	for i, op := range cl.Operations {
		before := cloneSchema(state)
		if err := applyOperation(state, i, op); err != nil {
			return nil, err
		}
		steps = append(steps, Step{
			Before:    before,
			After:     cloneSchema(state),
			Operation: op,
		})
	}
	if _, err := sortTablesTopologically(state.Tables); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidOperation, err)
	}
	return steps, nil
}

// Replay reconstructs a [Schema] by applying changelogs sequentially starting
// from an empty schema.
func Replay(changelogs ...*Changelog) (*Schema, error) {
	state := &Schema{Version: SchemaVersion}
	for i, cl := range changelogs {
		next, err := Apply(state, cl)
		if err != nil {
			if cl != nil && cl.Name != "" {
				return nil, fmt.Errorf("changelog %d (%s): %w", i, cl.Name, err)
			}
			return nil, fmt.Errorf("changelog %d: %w", i, err)
		}
		state = next
	}
	return state, nil
}

func opErr(idx int, op Operation, msg string, args ...any) error {
	detail := fmt.Sprintf(msg, args...)
	if op.Table != "" {
		return fmt.Errorf("%w: op #%d (%s) on table %q: %s", ErrInvalidOperation, idx, op.Type, op.Table, detail)
	}
	return fmt.Errorf("%w: op #%d (%s): %s", ErrInvalidOperation, idx, op.Type, detail)
}

func applyOperation(state *Schema, idx int, op Operation) error {
	switch op.Type {
	case OpCreateTable:
		return applyCreateTable(state, idx, op)
	case OpDropTable:
		return applyDropTable(state, idx, op)
	case OpRenameTable:
		return applyRenameTable(state, idx, op)
	case OpAddColumn:
		return applyAddColumn(state, idx, op)
	case OpDropColumn:
		return applyDropColumn(state, idx, op)
	case OpRenameColumn:
		return applyRenameColumn(state, idx, op)
	case OpAlterColumn:
		return applyAlterColumn(state, idx, op)
	case OpDropPrimaryKey:
		return applyDropPrimaryKey(state, idx, op)
	case OpSetPrimaryKey:
		return applySetPrimaryKey(state, idx, op)
	case OpAddUnique:
		return applyAddUnique(state, idx, op)
	case OpDropUnique:
		return applyDropUnique(state, idx, op)
	case OpAddCheck:
		return applyAddCheck(state, idx, op)
	case OpDropCheck:
		return applyDropCheck(state, idx, op)
	case OpAddForeignKey:
		return applyAddForeignKey(state, idx, op)
	case OpDropForeignKey:
		return applyDropForeignKey(state, idx, op)
	case OpCreateIndex:
		return applyCreateIndex(state, idx, op)
	case OpDropIndex:
		return applyDropIndex(state, idx, op)
	default:
		return opErr(idx, op, "unknown operation type %q", op.Type)
	}
}

func applyCreateTable(state *Schema, idx int, op Operation) error {
	if op.TableDef == nil {
		return opErr(idx, op, "table_def is required")
	}
	tbl := cloneTable(op.TableDef)
	tbl.Name = strings.TrimSpace(tbl.Name)
	if tbl.Name == "" {
		return opErr(idx, op, "table_def.name is required")
	}
	if op.Table != "" && strings.TrimSpace(op.Table) != tbl.Name {
		return opErr(idx, op, "table %q does not match table_def.name %q", op.Table, tbl.Name)
	}
	if state.Table(tbl.Name) != nil {
		return opErr(idx, op, "table %q already exists", tbl.Name)
	}
	if len(tbl.Columns) == 0 {
		return opErr(idx, op, "table %q must define at least one column", tbl.Name)
	}

	colsByName := make(map[string]*Column, len(tbl.Columns))
	var inferredPK []string
	for _, col := range tbl.Columns {
		if col == nil {
			return opErr(idx, op, "table %q contains a nil column", tbl.Name)
		}
		if err := validateColumnStruct(col); err != nil {
			return opErr(idx, op, "%v", err)
		}
		if _, dup := colsByName[col.Name]; dup {
			return opErr(idx, op, "duplicate column %q", col.Name)
		}
		if col.PrimaryKey {
			col.NotNull = true
			inferredPK = append(inferredPK, col.Name)
		}
		colsByName[col.Name] = col
	}

	if len(tbl.PrimaryKey) == 0 && len(inferredPK) > 0 {
		tbl.PrimaryKey = inferredPK
	}
	if len(tbl.PrimaryKey) > 0 {
		if err := validateColumnNames(tbl.PrimaryKey, colsByName, "primary key"); err != nil {
			return opErr(idx, op, "%v", err)
		}
		pkSet := make(map[string]struct{}, len(tbl.PrimaryKey))
		for _, c := range tbl.PrimaryKey {
			pkSet[c] = struct{}{}
			colsByName[c].PrimaryKey = true
			colsByName[c].NotNull = true
		}
		for _, col := range tbl.Columns {
			if _, ok := pkSet[col.Name]; !ok {
				col.PrimaryKey = false
			}
		}
	}

	// Validate uniques.
	seenUniques := make(map[string]struct{}, len(tbl.Uniques))
	for _, u := range tbl.Uniques {
		if u == nil || strings.TrimSpace(u.Name) == "" {
			return opErr(idx, op, "unique constraint name is required")
		}
		u.Name = strings.TrimSpace(u.Name)
		if err := validateColumnNames(u.Columns, colsByName, "unique constraint"); err != nil {
			return opErr(idx, op, "%v", err)
		}
		if _, dup := seenUniques[u.Name]; dup {
			return opErr(idx, op, "duplicate unique constraint %q", u.Name)
		}
		seenUniques[u.Name] = struct{}{}
	}
	slices.SortFunc(tbl.Uniques, func(a, b *UniqueConstraint) int { return strings.Compare(a.Name, b.Name) })

	// Validate checks.
	seenChecks := make(map[string]struct{}, len(tbl.Checks))
	for _, c := range tbl.Checks {
		if c == nil || strings.TrimSpace(c.Name) == "" {
			return opErr(idx, op, "check constraint name is required")
		}
		c.Name = strings.TrimSpace(c.Name)
		c.Expr = strings.TrimSpace(c.Expr)
		if c.Expr == "" {
			return opErr(idx, op, "check constraint %q expression must not be empty", c.Name)
		}
		if _, dup := seenChecks[c.Name]; dup {
			return opErr(idx, op, "duplicate check constraint %q", c.Name)
		}
		seenChecks[c.Name] = struct{}{}
	}
	slices.SortFunc(tbl.Checks, func(a, b *CheckConstraint) int { return strings.Compare(a.Name, b.Name) })

	// Validate indexes (global schema uniqueness).
	seenIdx := collectIndexOwners(state)
	for _, ix := range tbl.Indexes {
		if ix == nil || strings.TrimSpace(ix.Name) == "" {
			return opErr(idx, op, "index name is required")
		}
		ix.Name = strings.TrimSpace(ix.Name)
		if err := validateColumnNames(ix.Columns, colsByName, "index"); err != nil {
			return opErr(idx, op, "%v", err)
		}
		if owner, dup := seenIdx[ix.Name]; dup {
			return opErr(idx, op, "duplicate index %q (already exists on table %q)", ix.Name, owner)
		}
		seenIdx[ix.Name] = tbl.Name
	}
	slices.SortFunc(tbl.Indexes, func(a, b *Index) int { return strings.Compare(a.Name, b.Name) })

	// Validate foreign keys (allowing self-references to tbl).
	seenFKs := make(map[string]struct{}, len(tbl.ForeignKeys))
	for _, fk := range tbl.ForeignKeys {
		if err := validateForeignKeyStruct(fk, tbl, state, true); err != nil {
			return opErr(idx, op, "%v", err)
		}
		if _, dup := seenFKs[fk.Name]; dup {
			return opErr(idx, op, "duplicate foreign key %q", fk.Name)
		}
		seenFKs[fk.Name] = struct{}{}
	}
	slices.SortFunc(tbl.ForeignKeys, func(a, b *ForeignKey) int { return strings.Compare(a.Name, b.Name) })

	state.Tables = append(state.Tables, tbl)
	return nil
}

func applyDropTable(state *Schema, idx int, op Operation) error {
	name := strings.TrimSpace(op.Table)
	if name == "" {
		return opErr(idx, op, "table name is required")
	}
	pos := -1
	for i, tbl := range state.Tables {
		if tbl.Name == name {
			pos = i
			break
		}
	}
	if pos < 0 {
		return opErr(idx, op, "table %q does not exist", name)
	}
	for _, other := range state.Tables {
		if other.Name == name {
			continue
		}
		for _, fk := range other.ForeignKeys {
			if fk.RefTable == name {
				return opErr(idx, op, "table %q is still referenced by foreign key %q on table %q", name, fk.Name, other.Name)
			}
		}
	}
	state.Tables = slices.Delete(state.Tables, pos, pos+1)
	return nil
}

func applyRenameTable(state *Schema, idx int, op Operation) error {
	from := strings.TrimSpace(op.From)
	to := strings.TrimSpace(op.To)
	if from == "" || to == "" {
		return opErr(idx, op, "both from and to table names are required")
	}
	if from == to {
		return opErr(idx, op, "from and to table names must differ (%q)", from)
	}
	tbl := state.Table(from)
	if tbl == nil {
		return opErr(idx, op, "table %q does not exist", from)
	}
	if state.Table(to) != nil {
		return opErr(idx, op, "target table %q already exists", to)
	}

	tbl.Name = to
	for _, t := range state.Tables {
		for _, fk := range t.ForeignKeys {
			if fk.RefTable == from {
				fk.RefTable = to
			}
		}
	}
	return nil
}

func applyAddColumn(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	if op.Column == nil {
		return opErr(idx, op, "column is required")
	}
	col := cloneColumn(op.Column)
	if err := validateColumnStruct(col); err != nil {
		return opErr(idx, op, "%v", err)
	}
	if tbl.Column(col.Name) != nil {
		return opErr(idx, op, "column %q already exists", col.Name)
	}
	if col.PrimaryKey {
		col.NotNull = true
		if !slices.Contains(tbl.PrimaryKey, col.Name) {
			tbl.PrimaryKey = append(tbl.PrimaryKey, col.Name)
		}
	}
	tbl.Columns = append(tbl.Columns, col)
	return nil
}

func applyDropColumn(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	colName := strings.TrimSpace(op.ColumnName)
	if colName == "" {
		return opErr(idx, op, "column_name is required")
	}
	pos := -1
	for i, c := range tbl.Columns {
		if c.Name == colName {
			pos = i
			break
		}
	}
	if pos < 0 {
		return opErr(idx, op, "column %q does not exist", colName)
	}

	if slices.Contains(tbl.PrimaryKey, colName) {
		return opErr(idx, op, "column %q is still part of the primary key", colName)
	}
	for _, u := range tbl.Uniques {
		if slices.Contains(u.Columns, colName) {
			return opErr(idx, op, "column %q is still referenced by unique constraint %q", colName, u.Name)
		}
	}
	for _, ix := range tbl.Indexes {
		if slices.Contains(ix.Columns, colName) {
			return opErr(idx, op, "column %q is still referenced by index %q", colName, ix.Name)
		}
	}
	for _, fk := range tbl.ForeignKeys {
		if fk.Column == colName {
			return opErr(idx, op, "column %q is still referenced by foreign key %q", colName, fk.Name)
		}
	}
	for _, other := range state.Tables {
		for _, fk := range other.ForeignKeys {
			if fk.RefTable == tbl.Name && fk.RefColumn == colName {
				return opErr(idx, op, "column %q is still referenced by foreign key %q on table %q", colName, fk.Name, other.Name)
			}
		}
	}

	tbl.Columns = slices.Delete(tbl.Columns, pos, pos+1)
	return nil
}

func applyRenameColumn(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	from := strings.TrimSpace(op.From)
	to := strings.TrimSpace(op.To)
	if from == "" || to == "" {
		return opErr(idx, op, "both from and to column names are required")
	}
	if from == to {
		return opErr(idx, op, "from and to column names must differ (%q)", from)
	}
	col := tbl.Column(from)
	if col == nil {
		return opErr(idx, op, "column %q does not exist", from)
	}
	if tbl.Column(to) != nil {
		return opErr(idx, op, "target column %q already exists", to)
	}

	col.Name = to
	replaceInSlice(tbl.PrimaryKey, from, to)
	for _, u := range tbl.Uniques {
		replaceInSlice(u.Columns, from, to)
	}
	for _, ix := range tbl.Indexes {
		replaceInSlice(ix.Columns, from, to)
	}
	for _, fk := range tbl.ForeignKeys {
		if fk.Column == from {
			fk.Column = to
		}
	}
	for _, other := range state.Tables {
		for _, fk := range other.ForeignKeys {
			if fk.RefTable == tbl.Name && fk.RefColumn == from {
				fk.RefColumn = to
			}
		}
	}
	return nil
}

func applyAlterColumn(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	if op.Column == nil {
		return opErr(idx, op, "column is required")
	}
	nextCol := cloneColumn(op.Column)
	if err := validateColumnStruct(nextCol); err != nil {
		return opErr(idx, op, "%v", err)
	}
	existing := tbl.Column(nextCol.Name)
	if existing == nil {
		return opErr(idx, op, "column %q does not exist", nextCol.Name)
	}
	if existing.PrimaryKey && !nextCol.NotNull {
		return opErr(idx, op, "primary key column %q cannot be made nullable", nextCol.Name)
	}

	// PrimaryKey membership is managed exclusively by DropPrimaryKey / SetPrimaryKey.
	existing.Type = nextCol.Type
	existing.RawType = nextCol.RawType
	existing.MaxLen = nextCol.MaxLen
	existing.Precision = nextCol.Precision
	existing.Scale = nextCol.Scale
	existing.EnumValues = nextCol.EnumValues
	existing.AutoIncrement = nextCol.AutoIncrement
	existing.NotNull = nextCol.NotNull
	existing.Unique = nextCol.Unique
	existing.Default = nextCol.Default
	existing.Check = nextCol.Check
	return nil
}

func applyDropPrimaryKey(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	if len(tbl.PrimaryKey) == 0 {
		return opErr(idx, op, "table has no primary key to drop")
	}
	tbl.PrimaryKey = nil
	for _, col := range tbl.Columns {
		col.PrimaryKey = false
	}
	return nil
}

func applySetPrimaryKey(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	cols := trimSlice(op.Columns)
	colsByName := columnMap(tbl)
	if err := validateColumnNames(cols, colsByName, "primary key"); err != nil {
		return opErr(idx, op, "%v", err)
	}
	for _, col := range tbl.Columns {
		col.PrimaryKey = false
	}
	for _, name := range cols {
		colsByName[name].PrimaryKey = true
		colsByName[name].NotNull = true
	}
	tbl.PrimaryKey = cols
	return nil
}

func applyAddUnique(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	if op.Unique == nil {
		return opErr(idx, op, "unique constraint is required")
	}
	u := cloneUnique(op.Unique)
	u.Name = strings.TrimSpace(u.Name)
	if u.Name == "" {
		return opErr(idx, op, "unique constraint name is required")
	}
	u.Columns = trimSlice(u.Columns)
	if err := validateColumnNames(u.Columns, columnMap(tbl), "unique constraint"); err != nil {
		return opErr(idx, op, "%v", err)
	}
	for _, existing := range tbl.Uniques {
		if existing.Name == u.Name {
			return opErr(idx, op, "duplicate unique constraint %q", u.Name)
		}
	}
	tbl.Uniques = append(tbl.Uniques, u)
	slices.SortFunc(tbl.Uniques, func(a, b *UniqueConstraint) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

func applyDropUnique(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(op.Name)
	if name == "" {
		return opErr(idx, op, "unique constraint name is required")
	}
	for i, u := range tbl.Uniques {
		if u.Name == name {
			tbl.Uniques = slices.Delete(tbl.Uniques, i, i+1)
			return nil
		}
	}
	return opErr(idx, op, "unique constraint %q does not exist", name)
}

func applyAddCheck(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	if op.Check == nil {
		return opErr(idx, op, "check constraint is required")
	}
	c := cloneCheck(op.Check)
	c.Name = strings.TrimSpace(c.Name)
	c.Expr = strings.TrimSpace(c.Expr)
	if c.Name == "" {
		return opErr(idx, op, "check constraint name is required")
	}
	if c.Expr == "" {
		return opErr(idx, op, "check constraint %q expression must not be empty", c.Name)
	}
	for _, existing := range tbl.Checks {
		if existing.Name == c.Name {
			return opErr(idx, op, "duplicate check constraint %q", c.Name)
		}
	}
	tbl.Checks = append(tbl.Checks, c)
	slices.SortFunc(tbl.Checks, func(a, b *CheckConstraint) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

func applyDropCheck(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(op.Name)
	if name == "" {
		return opErr(idx, op, "check constraint name is required")
	}
	for i, c := range tbl.Checks {
		if c.Name == name {
			tbl.Checks = slices.Delete(tbl.Checks, i, i+1)
			return nil
		}
	}
	return opErr(idx, op, "check constraint %q does not exist", name)
}

func applyAddForeignKey(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	if op.ForeignKey == nil {
		return opErr(idx, op, "foreign_key is required")
	}
	fk := cloneForeignKey(op.ForeignKey)
	if err := validateForeignKeyStruct(fk, tbl, state, false); err != nil {
		return opErr(idx, op, "%v", err)
	}
	for _, existing := range tbl.ForeignKeys {
		if existing.Name == fk.Name {
			return opErr(idx, op, "duplicate foreign key %q", fk.Name)
		}
	}
	tbl.ForeignKeys = append(tbl.ForeignKeys, fk)
	slices.SortFunc(tbl.ForeignKeys, func(a, b *ForeignKey) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

func applyDropForeignKey(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(op.Name)
	if name == "" {
		return opErr(idx, op, "foreign key name is required")
	}
	for i, fk := range tbl.ForeignKeys {
		if fk.Name == name {
			tbl.ForeignKeys = slices.Delete(tbl.ForeignKeys, i, i+1)
			return nil
		}
	}
	return opErr(idx, op, "foreign key %q does not exist", name)
}

func applyCreateIndex(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	if op.Index == nil {
		return opErr(idx, op, "index is required")
	}
	ix := cloneIndex(op.Index)
	ix.Name = strings.TrimSpace(ix.Name)
	if ix.Name == "" {
		return opErr(idx, op, "index name is required")
	}
	ix.Columns = trimSlice(ix.Columns)
	if err := validateColumnNames(ix.Columns, columnMap(tbl), "index"); err != nil {
		return opErr(idx, op, "%v", err)
	}
	if owner, exists := collectIndexOwners(state)[ix.Name]; exists {
		return opErr(idx, op, "duplicate index %q (already exists on table %q)", ix.Name, owner)
	}
	tbl.Indexes = append(tbl.Indexes, ix)
	slices.SortFunc(tbl.Indexes, func(a, b *Index) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

func applyDropIndex(state *Schema, idx int, op Operation) error {
	tbl, err := requireTable(state, idx, op)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(op.Name)
	if name == "" {
		return opErr(idx, op, "index name is required")
	}
	for i, ix := range tbl.Indexes {
		if ix.Name == name {
			tbl.Indexes = slices.Delete(tbl.Indexes, i, i+1)
			return nil
		}
	}
	return opErr(idx, op, "index %q does not exist", name)
}

// ---------- validation & cloning helpers ----------

func requireTable(state *Schema, idx int, op Operation) (*Table, error) {
	name := strings.TrimSpace(op.Table)
	if name == "" {
		return nil, opErr(idx, op, "table name is required")
	}
	tbl := state.Table(name)
	if tbl == nil {
		return nil, opErr(idx, op, "table %q does not exist", name)
	}
	return tbl, nil
}

func validateColumnStruct(col *Column) error {
	col.Name = strings.TrimSpace(col.Name)
	if col.Name == "" {
		return fmt.Errorf("column name is required")
	}
	if !isValidColumnType(col.Type) {
		return fmt.Errorf("column %q: unsupported column type %q", col.Name, col.Type)
	}
	if col.MaxLen != 0 {
		if col.Type != TypeString {
			return fmt.Errorf("column %q: max_len is only valid on string columns", col.Name)
		}
		if col.MaxLen < 0 {
			return fmt.Errorf("column %q: max_len must be positive", col.Name)
		}
	}
	if col.AutoIncrement && col.Type != TypeInt && col.Type != TypeInt64 {
		return fmt.Errorf("column %q: auto_increment is only valid on int or int64 columns", col.Name)
	}
	switch col.Type {
	case TypeDecimal:
		if col.Precision <= 0 || col.Scale < 0 || col.Scale > col.Precision {
			return fmt.Errorf("column %q: invalid decimal precision/scale (%d, %d)", col.Name, col.Precision, col.Scale)
		}
	case TypeEnum:
		if len(col.EnumValues) == 0 {
			return fmt.Errorf("column %q: enum column requires at least one value", col.Name)
		}
		seen := make(map[string]struct{}, len(col.EnumValues))
		for _, v := range col.EnumValues {
			if _, dup := seen[v]; dup {
				return fmt.Errorf("column %q: duplicate enum value %q", col.Name, v)
			}
			seen[v] = struct{}{}
		}
	case TypeCustom:
		col.RawType = strings.TrimSpace(col.RawType)
		if col.RawType == "" {
			return fmt.Errorf("column %q: custom column requires non-empty raw_type", col.Name)
		}
	}
	return nil
}

func isValidColumnType(t ColumnType) bool {
	switch t {
	case TypeString, TypeInt, TypeInt64, TypeFloat64, TypeDecimal, TypeBool,
		TypeDateTime, TypeDate, TypeBytes, TypeUUID, TypeJSON, TypeEnum, TypeCustom:
		return true
	default:
		return false
	}
}

func validateColumnNames(cols []string, colsByName map[string]*Column, kind string) error {
	if len(cols) == 0 {
		return fmt.Errorf("%s requires at least one column", kind)
	}
	seen := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		if c == "" {
			return fmt.Errorf("%s contains an empty column name", kind)
		}
		if _, ok := colsByName[c]; !ok {
			return fmt.Errorf("%s references unknown column %q", kind, c)
		}
		if _, dup := seen[c]; dup {
			return fmt.Errorf("%s lists duplicate column %q", kind, c)
		}
		seen[c] = struct{}{}
	}
	return nil
}

func validateForeignKeyStruct(fk *ForeignKey, owner *Table, state *Schema, creatingOwner bool) error {
	if fk == nil {
		return fmt.Errorf("foreign key is nil")
	}
	fk.Name = strings.TrimSpace(fk.Name)
	fk.Column = strings.TrimSpace(fk.Column)
	fk.RefTable = strings.TrimSpace(fk.RefTable)
	fk.RefColumn = strings.TrimSpace(fk.RefColumn)
	if fk.Name == "" {
		return fmt.Errorf("foreign key name is required")
	}
	if fk.Column == "" || owner.Column(fk.Column) == nil {
		return fmt.Errorf("foreign key %q references unknown local column %q", fk.Name, fk.Column)
	}
	if fk.RefTable == "" || fk.RefColumn == "" {
		return fmt.Errorf("foreign key %q requires ref_table and ref_column", fk.Name)
	}
	if !fk.OnDelete.isValid() {
		return fmt.Errorf("foreign key %q has invalid on_delete action %q", fk.Name, fk.OnDelete)
	}
	if !fk.OnUpdate.isValid() {
		return fmt.Errorf("foreign key %q has invalid on_update action %q", fk.Name, fk.OnUpdate)
	}
	var target *Table
	if creatingOwner && fk.RefTable == owner.Name {
		target = owner
	} else {
		target = state.Table(fk.RefTable)
	}
	if target == nil {
		return fmt.Errorf("foreign key %q references unknown table %q", fk.Name, fk.RefTable)
	}
	if target.Column(fk.RefColumn) == nil {
		return fmt.Errorf("foreign key %q references unknown column %q.%q", fk.Name, fk.RefTable, fk.RefColumn)
	}
	return nil
}

func columnMap(tbl *Table) map[string]*Column {
	m := make(map[string]*Column, len(tbl.Columns))
	for _, c := range tbl.Columns {
		m[c.Name] = c
	}
	return m
}

func collectIndexOwners(s *Schema) map[string]string {
	owners := make(map[string]string)
	for _, t := range s.Tables {
		for _, ix := range t.Indexes {
			owners[ix.Name] = t.Name
		}
	}
	return owners
}

func replaceInSlice(ss []string, from, to string) {
	for i, s := range ss {
		if s == from {
			ss[i] = to
		}
	}
}

func cloneSchema(s *Schema) *Schema {
	if s == nil {
		return &Schema{Version: SchemaVersion}
	}
	version := s.Version
	if version == 0 {
		version = SchemaVersion
	}
	out := &Schema{
		Version: version,
		Tables:  make([]*Table, len(s.Tables)),
	}
	for i, t := range s.Tables {
		out.Tables[i] = cloneTable(t)
	}
	return out
}

func cloneTable(t *Table) *Table {
	if t == nil {
		return nil
	}
	out := &Table{
		Name:       t.Name,
		Columns:    make([]*Column, len(t.Columns)),
		PrimaryKey: slices.Clone(t.PrimaryKey),
	}
	for i, c := range t.Columns {
		out.Columns[i] = cloneColumn(c)
	}
	if len(t.Uniques) > 0 {
		out.Uniques = make([]*UniqueConstraint, len(t.Uniques))
		for i, u := range t.Uniques {
			out.Uniques[i] = cloneUnique(u)
		}
	}
	if len(t.Checks) > 0 {
		out.Checks = make([]*CheckConstraint, len(t.Checks))
		for i, c := range t.Checks {
			out.Checks[i] = cloneCheck(c)
		}
	}
	if len(t.ForeignKeys) > 0 {
		out.ForeignKeys = make([]*ForeignKey, len(t.ForeignKeys))
		for i, fk := range t.ForeignKeys {
			out.ForeignKeys[i] = cloneForeignKey(fk)
		}
	}
	if len(t.Indexes) > 0 {
		out.Indexes = make([]*Index, len(t.Indexes))
		for i, ix := range t.Indexes {
			out.Indexes[i] = cloneIndex(ix)
		}
	}
	return out
}

func cloneColumn(c *Column) *Column {
	if c == nil {
		return nil
	}
	cp := *c
	cp.EnumValues = slices.Clone(c.EnumValues)
	return &cp
}

func cloneForeignKey(fk *ForeignKey) *ForeignKey {
	if fk == nil {
		return nil
	}
	cp := *fk
	return &cp
}

func cloneIndex(ix *Index) *Index {
	if ix == nil {
		return nil
	}
	cp := *ix
	cp.Columns = slices.Clone(ix.Columns)
	return &cp
}

func cloneUnique(u *UniqueConstraint) *UniqueConstraint {
	if u == nil {
		return nil
	}
	cp := *u
	cp.Columns = slices.Clone(u.Columns)
	return &cp
}

func cloneCheck(c *CheckConstraint) *CheckConstraint {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}
