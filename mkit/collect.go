package mkit

import (
	"fmt"
	"slices"
	"strings"
)

// Collect evaluates each model's [Migrator.Migrate] method, validates all table
// definitions and cross-table foreign keys, assigns deterministic names to
// unnamed constraints and indexes, and returns a topologically sorted [Schema].
func Collect(models ...Migrator) (*Schema, error) {
	tables := make([]*Table, 0, len(models))
	tablesByName := make(map[string]*Table, len(models))
	seenIndexes := make(map[string]string) // index name -> owning table name

	for i, model := range models {
		if model == nil {
			return nil, fmt.Errorf("%w: nil migrator at index %d", ErrInvalidSchema, i)
		}

		tb := newTableBuilder()
		model.Migrate(tb)

		tbl, err := tb.build()
		if err != nil {
			return nil, err
		}

		if _, exists := tablesByName[tbl.Name]; exists {
			return nil, fmt.Errorf("%w: duplicate table %q", ErrInvalidSchema, tbl.Name)
		}

		for _, idx := range tbl.Indexes {
			if owner, exists := seenIndexes[idx.Name]; exists {
				return nil, fmt.Errorf("%w: duplicate index %q on tables %q and %q", ErrInvalidSchema, idx.Name, owner, tbl.Name)
			}
			seenIndexes[idx.Name] = tbl.Name
		}

		tablesByName[tbl.Name] = tbl
		tables = append(tables, tbl)
	}

	if err := validateForeignKeyTargets(tables, tablesByName); err != nil {
		return nil, err
	}

	sorted, err := sortTablesTopologically(tables)
	if err != nil {
		return nil, err
	}

	return &Schema{
		Version: SchemaVersion,
		Tables:  sorted,
	}, nil
}

// ---------- internal builder implementation ----------

type tableBuilder struct {
	name        string
	columns     []*columnBuilder
	tablePK     []string
	tablePKSet  bool
	uniques     []*UniqueConstraint
	checks      []*CheckConstraint
	foreignKeys []*ForeignKey
	indexes     []*Index
	errs        []error
}

func newTableBuilder() *tableBuilder {
	return &tableBuilder{}
}

func (tb *tableBuilder) TableName(name string) {
	tb.name = strings.TrimSpace(name)
}

func (tb *tableBuilder) addColumn(col *Column) *columnBuilder {
	cb := &columnBuilder{
		tb:  tb,
		col: col,
	}
	tb.columns = append(tb.columns, cb)
	return cb
}

func (tb *tableBuilder) StringColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeString})
}

func (tb *tableBuilder) IntColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeInt})
}

func (tb *tableBuilder) Int64Column(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeInt64})
}

func (tb *tableBuilder) Float64Column(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeFloat64})
}

func (tb *tableBuilder) DecimalColumn(name string, precision, scale int) ColumnBuilder {
	return tb.addColumn(&Column{
		Name:      strings.TrimSpace(name),
		Type:      TypeDecimal,
		Precision: precision,
		Scale:     scale,
	})
}

func (tb *tableBuilder) BoolColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeBool})
}

func (tb *tableBuilder) DateTimeColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeDateTime})
}

func (tb *tableBuilder) DateColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeDate})
}

func (tb *tableBuilder) BytesColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeBytes})
}

func (tb *tableBuilder) UUIDColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeUUID})
}

func (tb *tableBuilder) JSONColumn(name string) ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeJSON})
}

func (tb *tableBuilder) EnumColumn(name string, values ...string) ColumnBuilder {
	cloned := slices.Clone(values)
	return tb.addColumn(&Column{
		Name:       strings.TrimSpace(name),
		Type:       TypeEnum,
		EnumValues: cloned,
	})
}

func (tb *tableBuilder) CustomColumn(name string, rawType string) ColumnBuilder {
	return tb.addColumn(&Column{
		Name:    strings.TrimSpace(name),
		Type:    TypeCustom,
		RawType: strings.TrimSpace(rawType),
	})
}

func (tb *tableBuilder) PrimaryKey(columns ...string) {
	if tb.tablePKSet {
		tb.errs = append(tb.errs, fmt.Errorf("duplicate table-level PrimaryKey declaration"))
		return
	}
	tb.tablePKSet = true
	tb.tablePK = trimSlice(columns)
}

func (tb *tableBuilder) Unique(name string, columns ...string) {
	tb.uniques = append(tb.uniques, &UniqueConstraint{
		Name:    strings.TrimSpace(name),
		Columns: trimSlice(columns),
	})
}

func (tb *tableBuilder) ForeignKey(column, refTable, refColumn string) ForeignKeyBuilder {
	fk := &ForeignKey{
		Column:    strings.TrimSpace(column),
		RefTable:  strings.TrimSpace(refTable),
		RefColumn: strings.TrimSpace(refColumn),
	}
	tb.foreignKeys = append(tb.foreignKeys, fk)
	return &foreignKeyBuilder{fk: fk}
}

func (tb *tableBuilder) Index(name string, columns ...string) {
	tb.indexes = append(tb.indexes, &Index{
		Name:    strings.TrimSpace(name),
		Columns: trimSlice(columns),
		Unique:  false,
	})
}

func (tb *tableBuilder) UniqueIndex(name string, columns ...string) {
	tb.indexes = append(tb.indexes, &Index{
		Name:    strings.TrimSpace(name),
		Columns: trimSlice(columns),
		Unique:  true,
	})
}

func (tb *tableBuilder) Check(name string, expr string) {
	tb.checks = append(tb.checks, &CheckConstraint{
		Name: strings.TrimSpace(name),
		Expr: strings.TrimSpace(expr),
	})
}

type columnBuilder struct {
	tb         *tableBuilder
	col        *Column
	maxLenSet  bool
	defaultSet bool
	checkSet   bool
	indexed    bool
}

func (cb *columnBuilder) PrimaryKey() ColumnBuilder {
	cb.col.PrimaryKey = true
	cb.col.NotNull = true
	return cb
}

func (cb *columnBuilder) AutoIncrement() ColumnBuilder {
	cb.col.AutoIncrement = true
	return cb
}

func (cb *columnBuilder) NotNull() ColumnBuilder {
	cb.col.NotNull = true
	return cb
}

func (cb *columnBuilder) Unique() ColumnBuilder {
	cb.col.Unique = true
	return cb
}

func (cb *columnBuilder) Index() ColumnBuilder {
	cb.indexed = true
	return cb
}

func (cb *columnBuilder) Default(expr string) ColumnBuilder {
	cb.defaultSet = true
	cb.col.Default = strings.TrimSpace(expr)
	return cb
}

func (cb *columnBuilder) MaxLen(n int) ColumnBuilder {
	cb.maxLenSet = true
	cb.col.MaxLen = n
	return cb
}

func (cb *columnBuilder) Check(expr string) ColumnBuilder {
	cb.checkSet = true
	cb.col.Check = strings.TrimSpace(expr)
	return cb
}

func (cb *columnBuilder) References(refTable, refColumn string) ForeignKeyBuilder {
	return cb.tb.ForeignKey(cb.col.Name, refTable, refColumn)
}

type foreignKeyBuilder struct {
	fk *ForeignKey
}

func (fb *foreignKeyBuilder) OnDelete(action ReferentialAction) ForeignKeyBuilder {
	fb.fk.OnDelete = action
	return fb
}

func (fb *foreignKeyBuilder) OnUpdate(action ReferentialAction) ForeignKeyBuilder {
	fb.fk.OnUpdate = action
	return fb
}

func (fb *foreignKeyBuilder) ConstraintName(name string) ForeignKeyBuilder {
	fb.fk.Name = strings.TrimSpace(name)
	return fb
}

// ---------- validation & normalization ----------

func (tb *tableBuilder) build() (*Table, error) {
	if tb.name == "" {
		return nil, fmt.Errorf("%w: table name is required", ErrInvalidSchema)
	}
	if len(tb.errs) > 0 {
		return nil, fmt.Errorf("%w: table %q: %v", ErrInvalidSchema, tb.name, tb.errs[0])
	}
	if len(tb.columns) == 0 {
		return nil, fmt.Errorf("%w: table %q must declare at least one column", ErrInvalidSchema, tb.name)
	}

	cols := make([]*Column, 0, len(tb.columns))
	colsByName := make(map[string]*Column, len(tb.columns))
	var colPK []string

	for _, cb := range tb.columns {
		col := cb.col
		if col.Name == "" {
			return nil, fmt.Errorf("%w: table %q: column name is required", ErrInvalidSchema, tb.name)
		}
		if _, dup := colsByName[col.Name]; dup {
			return nil, fmt.Errorf("%w: table %q: duplicate column %q", ErrInvalidSchema, tb.name, col.Name)
		}

		if err := validateColumn(tb.name, cb); err != nil {
			return nil, err
		}

		if col.PrimaryKey {
			colPK = append(colPK, col.Name)
		}

		if cb.indexed {
			tb.indexes = append(tb.indexes, &Index{
				Name:    fmt.Sprintf("idx_%s_%s", tb.name, col.Name),
				Columns: []string{col.Name},
				Unique:  false,
			})
		}

		colsByName[col.Name] = col
		cols = append(cols, col)
	}

	pk, err := resolvePrimaryKey(tb.name, colPK, tb.tablePK, tb.tablePKSet, colsByName)
	if err != nil {
		return nil, err
	}

	uniques, err := normalizeUniques(tb.name, tb.uniques, colsByName)
	if err != nil {
		return nil, err
	}

	checks, err := normalizeChecks(tb.name, tb.checks)
	if err != nil {
		return nil, err
	}

	fks, err := normalizeForeignKeys(tb.name, tb.foreignKeys, colsByName)
	if err != nil {
		return nil, err
	}

	indexes, err := normalizeIndexes(tb.name, tb.indexes, colsByName)
	if err != nil {
		return nil, err
	}

	return &Table{
		Name:        tb.name,
		Columns:     cols,
		PrimaryKey:  pk,
		Uniques:     uniques,
		Checks:      checks,
		ForeignKeys: fks,
		Indexes:     indexes,
	}, nil
}

func validateColumn(tableName string, cb *columnBuilder) error {
	col := cb.col

	if cb.maxLenSet {
		if col.Type != TypeString {
			return fmt.Errorf("%w: table %q, column %q: MaxLen is only valid on string columns", ErrInvalidSchema, tableName, col.Name)
		}
		if col.MaxLen <= 0 {
			return fmt.Errorf("%w: table %q, column %q: MaxLen must be greater than 0", ErrInvalidSchema, tableName, col.Name)
		}
	}

	if col.AutoIncrement && col.Type != TypeInt && col.Type != TypeInt64 {
		return fmt.Errorf("%w: table %q, column %q: AutoIncrement is only valid on int or int64 columns", ErrInvalidSchema, tableName, col.Name)
	}

	if cb.defaultSet && col.Default == "" {
		return fmt.Errorf("%w: table %q, column %q: Default expression must not be empty", ErrInvalidSchema, tableName, col.Name)
	}

	if cb.checkSet && col.Check == "" {
		return fmt.Errorf("%w: table %q, column %q: Check expression must not be empty", ErrInvalidSchema, tableName, col.Name)
	}

	switch col.Type {
	case TypeDecimal:
		if col.Precision <= 0 || col.Scale < 0 || col.Scale > col.Precision {
			return fmt.Errorf("%w: table %q, column %q: invalid decimal precision/scale (%d, %d)", ErrInvalidSchema, tableName, col.Name, col.Precision, col.Scale)
		}
	case TypeEnum:
		if len(col.EnumValues) == 0 {
			return fmt.Errorf("%w: table %q, column %q: EnumColumn requires at least one allowed value", ErrInvalidSchema, tableName, col.Name)
		}
		seen := make(map[string]struct{}, len(col.EnumValues))
		for _, v := range col.EnumValues {
			if _, dup := seen[v]; dup {
				return fmt.Errorf("%w: table %q, column %q: duplicate enum value %q", ErrInvalidSchema, tableName, col.Name, v)
			}
			seen[v] = struct{}{}
		}
	case TypeCustom:
		if col.RawType == "" {
			return fmt.Errorf("%w: table %q, column %q: CustomColumn requires a non-empty SQL type", ErrInvalidSchema, tableName, col.Name)
		}
	}

	return nil
}

func resolvePrimaryKey(tableName string, colPK, tablePK []string, tablePKSet bool, colsByName map[string]*Column) ([]string, error) {
	if tablePKSet && len(colPK) > 0 {
		return nil, fmt.Errorf("%w: table %q: cannot mix column-level PrimaryKey() with table-level PrimaryKey()", ErrInvalidSchema, tableName)
	}
	if !tablePKSet {
		return colPK, nil
	}
	if err := validateColumnList(tableName, "primary key", tablePK, colsByName); err != nil {
		return nil, err
	}
	for _, name := range tablePK {
		col := colsByName[name]
		col.PrimaryKey = true
		col.NotNull = true
	}
	return tablePK, nil
}

func normalizeUniques(tableName string, uniques []*UniqueConstraint, colsByName map[string]*Column) ([]*UniqueConstraint, error) {
	if len(uniques) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(uniques))
	out := make([]*UniqueConstraint, 0, len(uniques))
	for _, u := range uniques {
		if err := validateColumnList(tableName, "unique constraint", u.Columns, colsByName); err != nil {
			return nil, err
		}
		name := u.Name
		if name == "" {
			name = fmt.Sprintf("uq_%s_%s", tableName, strings.Join(u.Columns, "_"))
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("%w: table %q: duplicate unique constraint %q", ErrInvalidSchema, tableName, name)
		}
		seen[name] = struct{}{}
		out = append(out, &UniqueConstraint{Name: name, Columns: u.Columns})
	}
	slices.SortFunc(out, func(a, b *UniqueConstraint) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func normalizeChecks(tableName string, checks []*CheckConstraint) ([]*CheckConstraint, error) {
	if len(checks) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(checks))
	out := make([]*CheckConstraint, 0, len(checks))
	for i, c := range checks {
		if c.Expr == "" {
			return nil, fmt.Errorf("%w: table %q: check constraint expression must not be empty", ErrInvalidSchema, tableName)
		}
		name := c.Name
		if name == "" {
			name = fmt.Sprintf("chk_%s_%d", tableName, i+1)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("%w: table %q: duplicate check constraint %q", ErrInvalidSchema, tableName, name)
		}
		seen[name] = struct{}{}
		out = append(out, &CheckConstraint{Name: name, Expr: c.Expr})
	}
	slices.SortFunc(out, func(a, b *CheckConstraint) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func normalizeForeignKeys(tableName string, fks []*ForeignKey, colsByName map[string]*Column) ([]*ForeignKey, error) {
	if len(fks) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(fks))
	out := make([]*ForeignKey, 0, len(fks))
	for _, fk := range fks {
		if fk.Column == "" {
			return nil, fmt.Errorf("%w: table %q: foreign key column is required", ErrInvalidSchema, tableName)
		}
		if _, ok := colsByName[fk.Column]; !ok {
			return nil, fmt.Errorf("%w: table %q: foreign key references unknown local column %q", ErrInvalidSchema, tableName, fk.Column)
		}
		if fk.RefTable == "" || fk.RefColumn == "" {
			return nil, fmt.Errorf("%w: table %q, column %q: foreign key target table and column are required", ErrInvalidSchema, tableName, fk.Column)
		}
		if !fk.OnDelete.isValid() {
			return nil, fmt.Errorf("%w: table %q, column %q: invalid ON DELETE action %q", ErrInvalidSchema, tableName, fk.Column, fk.OnDelete)
		}
		if !fk.OnUpdate.isValid() {
			return nil, fmt.Errorf("%w: table %q, column %q: invalid ON UPDATE action %q", ErrInvalidSchema, tableName, fk.Column, fk.OnUpdate)
		}
		name := fk.Name
		if name == "" {
			name = fmt.Sprintf("fk_%s_%s", tableName, fk.Column)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("%w: table %q: duplicate foreign key constraint %q", ErrInvalidSchema, tableName, name)
		}
		seen[name] = struct{}{}
		out = append(out, &ForeignKey{
			Name:      name,
			Column:    fk.Column,
			RefTable:  fk.RefTable,
			RefColumn: fk.RefColumn,
			OnDelete:  fk.OnDelete,
			OnUpdate:  fk.OnUpdate,
		})
	}
	slices.SortFunc(out, func(a, b *ForeignKey) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func normalizeIndexes(tableName string, indexes []*Index, colsByName map[string]*Column) ([]*Index, error) {
	if len(indexes) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(indexes))
	out := make([]*Index, 0, len(indexes))
	for _, idx := range indexes {
		if err := validateColumnList(tableName, "index", idx.Columns, colsByName); err != nil {
			return nil, err
		}
		name := idx.Name
		if name == "" {
			prefix := "idx"
			if idx.Unique {
				prefix = "uidx"
			}
			name = fmt.Sprintf("%s_%s_%s", prefix, tableName, strings.Join(idx.Columns, "_"))
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("%w: table %q: duplicate index %q", ErrInvalidSchema, tableName, name)
		}
		seen[name] = struct{}{}
		out = append(out, &Index{
			Name:    name,
			Columns: idx.Columns,
			Unique:  idx.Unique,
		})
	}
	slices.SortFunc(out, func(a, b *Index) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func validateColumnList(tableName, kind string, cols []string, colsByName map[string]*Column) error {
	if len(cols) == 0 {
		return fmt.Errorf("%w: table %q: %s requires at least one column", ErrInvalidSchema, tableName, kind)
	}
	seen := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		if c == "" {
			return fmt.Errorf("%w: table %q: %s contains an empty column name", ErrInvalidSchema, tableName, kind)
		}
		if _, ok := colsByName[c]; !ok {
			return fmt.Errorf("%w: table %q: %s references unknown column %q", ErrInvalidSchema, tableName, kind, c)
		}
		if _, dup := seen[c]; dup {
			return fmt.Errorf("%w: table %q: %s lists duplicate column %q", ErrInvalidSchema, tableName, kind, c)
		}
		seen[c] = struct{}{}
	}
	return nil
}

func validateForeignKeyTargets(tables []*Table, tablesByName map[string]*Table) error {
	for _, tbl := range tables {
		for _, fk := range tbl.ForeignKeys {
			target, ok := tablesByName[fk.RefTable]
			if !ok {
				return fmt.Errorf("%w: table %q, foreign key %q: referenced table %q is not registered", ErrInvalidSchema, tbl.Name, fk.Name, fk.RefTable)
			}
			if target.Column(fk.RefColumn) == nil {
				return fmt.Errorf("%w: table %q, foreign key %q: referenced column %q.%q does not exist", ErrInvalidSchema, tbl.Name, fk.Name, fk.RefTable, fk.RefColumn)
			}
		}
	}
	return nil
}

// sortTablesTopologically orders parent tables before child tables using Kahn's
// algorithm with alphabetical tie-breaking. Self-referencing tables are allowed;
// cycles between distinct tables return ErrInvalidSchema.
func sortTablesTopologically(tables []*Table) ([]*Table, error) {
	byName := make(map[string]*Table, len(tables))
	inDegree := make(map[string]int, len(tables))
	dependents := make(map[string][]string, len(tables))

	for _, tbl := range tables {
		byName[tbl.Name] = tbl
		inDegree[tbl.Name] = 0
	}

	for _, tbl := range tables {
		seenParents := make(map[string]struct{})
		for _, fk := range tbl.ForeignKeys {
			if fk.RefTable == tbl.Name {
				continue // self-reference does not impose an inter-table ordering edge
			}
			if _, dup := seenParents[fk.RefTable]; dup {
				continue
			}
			seenParents[fk.RefTable] = struct{}{}
			dependents[fk.RefTable] = append(dependents[fk.RefTable], tbl.Name)
			inDegree[tbl.Name]++
		}
	}

	var ready []string
	for name, deg := range inDegree {
		if deg == 0 {
			ready = append(ready, name)
		}
	}
	slices.Sort(ready)

	sorted := make([]*Table, 0, len(tables))
	for len(ready) > 0 {
		curr := ready[0]
		ready = ready[1:]
		sorted = append(sorted, byName[curr])

		for _, child := range dependents[curr] {
			inDegree[child]--
			if inDegree[child] == 0 {
				ready = append(ready, child)
			}
		}
		slices.Sort(ready)
	}

	if len(sorted) != len(tables) {
		var stuck []string
		for name, deg := range inDegree {
			if deg > 0 {
				stuck = append(stuck, name)
			}
		}
		slices.Sort(stuck)
		return nil, fmt.Errorf("%w: circular foreign key dependency involving tables: %s", ErrInvalidSchema, strings.Join(stuck, ", "))
	}

	return sorted, nil
}

func trimSlice(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.TrimSpace(s)
	}
	return out
}
