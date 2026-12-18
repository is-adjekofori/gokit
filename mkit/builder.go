package mkit

import (
	"fmt"
	"slices"
	"strings"
)

// Migrator is implemented by domain models that declare their current database
// table schema.
//
// Implementations should describe only the model's current state (table name,
// columns, constraints, foreign keys, and indexes) rather than imperative
// migration steps.
type Migrator interface {
	Migrate(t *TableBuilder)
}

// TableBuilder declares the current schema state of a single database table.
//
// Column methods return a [*ColumnBuilder] for fluent constraint chaining, and
// [TableBuilder.ForeignKey] returns a [*ForeignKeyBuilder] for referential
// actions and constraint naming. Columns are nullable by default unless
// [ColumnBuilder.NotNull] or [ColumnBuilder.PrimaryKey] is called.
type TableBuilder struct {
	name        string
	columns     []*ColumnBuilder
	tablePK     []string
	tablePKSet  bool
	uniques     []*UniqueConstraint
	checks      []*CheckConstraint
	foreignKeys []*ForeignKey
	indexes     []*Index
	errs        []error
}

// TableName sets the SQL table name for this model.
func (tb *TableBuilder) TableName(name string) {
	tb.name = strings.TrimSpace(name)
}

func (tb *TableBuilder) addColumn(col *Column) *ColumnBuilder {
	cb := &ColumnBuilder{
		tb:  tb,
		col: col,
	}
	tb.columns = append(tb.columns, cb)
	return cb
}

// StringColumn declares a text/varchar column. Call [ColumnBuilder.MaxLen] on
// the returned builder to constrain its length; otherwise it represents
// unbounded text.
func (tb *TableBuilder) StringColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeString})
}

// IntColumn declares a 32-bit integer column.
func (tb *TableBuilder) IntColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeInt})
}

// Int64Column declares a 64-bit integer column.
func (tb *TableBuilder) Int64Column(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeInt64})
}

// Float64Column declares a double-precision floating-point column.
func (tb *TableBuilder) Float64Column(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeFloat64})
}

// DecimalColumn declares a fixed-point numeric column with the given precision
// (total digits) and scale (fractional digits).
func (tb *TableBuilder) DecimalColumn(name string, precision, scale int) *ColumnBuilder {
	return tb.addColumn(&Column{
		Name:      strings.TrimSpace(name),
		Type:      TypeDecimal,
		Precision: precision,
		Scale:     scale,
	})
}

// BoolColumn declares a boolean column.
func (tb *TableBuilder) BoolColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeBool})
}

// DateTimeColumn declares a timezone-aware timestamp column.
func (tb *TableBuilder) DateTimeColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeDateTime})
}

// DateColumn declares a calendar date column (without time of day).
func (tb *TableBuilder) DateColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeDate})
}

// BytesColumn declares a binary byte-array column.
func (tb *TableBuilder) BytesColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeBytes})
}

// UUIDColumn declares a UUID column.
func (tb *TableBuilder) UUIDColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeUUID})
}

// JSONColumn declares a structured JSON column (e.g. JSONB on PostgreSQL).
func (tb *TableBuilder) JSONColumn(name string) *ColumnBuilder {
	return tb.addColumn(&Column{Name: strings.TrimSpace(name), Type: TypeJSON})
}

// EnumColumn declares a string-backed column restricted to the given values.
func (tb *TableBuilder) EnumColumn(name string, values ...string) *ColumnBuilder {
	return tb.addColumn(&Column{
		Name:       strings.TrimSpace(name),
		Type:       TypeEnum,
		EnumValues: slices.Clone(values),
	})
}

// CustomColumn declares a column with an explicit vendor-specific SQL type.
func (tb *TableBuilder) CustomColumn(name string, rawType string) *ColumnBuilder {
	return tb.addColumn(&Column{
		Name:    strings.TrimSpace(name),
		Type:    TypeCustom,
		RawType: strings.TrimSpace(rawType),
	})
}

// PrimaryKey declares a table-level (typically composite) primary key across
// columns. All referenced columns are marked NOT NULL automatically.
func (tb *TableBuilder) PrimaryKey(columns ...string) {
	if tb.tablePKSet {
		tb.errs = append(tb.errs, fmt.Errorf("duplicate table-level PrimaryKey declaration"))
		return
	}
	tb.tablePKSet = true
	tb.tablePK = trimSlice(columns)
}

// Unique declares a table-level unique constraint across columns. Pass an empty
// name to generate a deterministic default name.
func (tb *TableBuilder) Unique(name string, columns ...string) {
	tb.uniques = append(tb.uniques, &UniqueConstraint{
		Name:    strings.TrimSpace(name),
		Columns: trimSlice(columns),
	})
}

// ForeignKey declares a table-level foreign key constraint from column to
// refTable(refColumn).
func (tb *TableBuilder) ForeignKey(column, refTable, refColumn string) *ForeignKeyBuilder {
	fk := &ForeignKey{
		Column:    strings.TrimSpace(column),
		RefTable:  strings.TrimSpace(refTable),
		RefColumn: strings.TrimSpace(refColumn),
	}
	tb.foreignKeys = append(tb.foreignKeys, fk)
	return &ForeignKeyBuilder{fk: fk}
}

// Index declares a non-unique index across columns. Pass an empty name to
// generate a deterministic default name.
func (tb *TableBuilder) Index(name string, columns ...string) {
	tb.indexes = append(tb.indexes, &Index{
		Name:    strings.TrimSpace(name),
		Columns: trimSlice(columns),
		Unique:  false,
	})
}

// UniqueIndex declares a unique index across columns. Pass an empty name to
// generate a deterministic default name.
func (tb *TableBuilder) UniqueIndex(name string, columns ...string) {
	tb.indexes = append(tb.indexes, &Index{
		Name:    strings.TrimSpace(name),
		Columns: trimSlice(columns),
		Unique:  true,
	})
}

// Check declares a table-level CHECK constraint with a raw SQL expression. Pass
// an empty name to generate a deterministic default name.
func (tb *TableBuilder) Check(name string, expr string) {
	tb.checks = append(tb.checks, &CheckConstraint{
		Name: strings.TrimSpace(name),
		Expr: strings.TrimSpace(expr),
	})
}

// ColumnBuilder configures constraints and attributes on a single column via
// fluent method chaining.
type ColumnBuilder struct {
	tb         *TableBuilder
	col        *Column
	maxLenSet  bool
	defaultSet bool
	checkSet   bool
	indexed    bool
}

// PrimaryKey marks the column as part of the table's primary key and implies
// NotNull.
func (cb *ColumnBuilder) PrimaryKey() *ColumnBuilder {
	cb.col.PrimaryKey = true
	cb.col.NotNull = true
	return cb
}

// AutoIncrement marks an integer column (IntColumn or Int64Column) as
// auto-incrementing / identity-generated.
func (cb *ColumnBuilder) AutoIncrement() *ColumnBuilder {
	cb.col.AutoIncrement = true
	return cb
}

// NotNull marks the column as NOT NULL.
func (cb *ColumnBuilder) NotNull() *ColumnBuilder {
	cb.col.NotNull = true
	return cb
}

// Unique adds a single-column UNIQUE constraint.
func (cb *ColumnBuilder) Unique() *ColumnBuilder {
	cb.col.Unique = true
	return cb
}

// Index creates a single-column non-unique index on this column using a
// deterministic default name (idx_<table>_<column>).
func (cb *ColumnBuilder) Index() *ColumnBuilder {
	cb.indexed = true
	return cb
}

// Default sets the column's SQL DEFAULT expression (for example: "now()",
// "true", "0", or "'active'"). String literals must include SQL quotes.
func (cb *ColumnBuilder) Default(expr string) *ColumnBuilder {
	cb.defaultSet = true
	cb.col.Default = strings.TrimSpace(expr)
	return cb
}

// MaxLen sets a maximum character length on a StringColumn (for example,
// VARCHAR(255)). Calling MaxLen on non-string columns fails validation.
func (cb *ColumnBuilder) MaxLen(n int) *ColumnBuilder {
	cb.maxLenSet = true
	cb.col.MaxLen = n
	return cb
}

// Check sets a column-level SQL CHECK expression.
func (cb *ColumnBuilder) Check(expr string) *ColumnBuilder {
	cb.checkSet = true
	cb.col.Check = strings.TrimSpace(expr)
	return cb
}

// References adds a foreign key constraint from this column to
// refTable(refColumn) and returns a [*ForeignKeyBuilder] for actions and naming.
func (cb *ColumnBuilder) References(refTable, refColumn string) *ForeignKeyBuilder {
	return cb.tb.ForeignKey(cb.col.Name, refTable, refColumn)
}

// ForeignKeyBuilder configures referential actions and naming on a foreign key
// constraint.
type ForeignKeyBuilder struct {
	fk *ForeignKey
}

// OnDelete sets the ON DELETE referential action (e.g. [Cascade], [SetNull]).
func (fb *ForeignKeyBuilder) OnDelete(action ReferentialAction) *ForeignKeyBuilder {
	fb.fk.OnDelete = action
	return fb
}

// OnUpdate sets the ON UPDATE referential action.
func (fb *ForeignKeyBuilder) OnUpdate(action ReferentialAction) *ForeignKeyBuilder {
	fb.fk.OnUpdate = action
	return fb
}

// ConstraintName overrides the default generated foreign key constraint name.
func (fb *ForeignKeyBuilder) ConstraintName(name string) *ForeignKeyBuilder {
	fb.fk.Name = strings.TrimSpace(name)
	return fb
}

// ReferentialAction defines a SQL foreign key ON DELETE or ON UPDATE action.
type ReferentialAction string

const (
	// NoAction raises an error if any referencing rows still exist (SQL default).
	NoAction ReferentialAction = "NO ACTION"
	// Restrict prevents deletion or update of a referenced row.
	Restrict ReferentialAction = "RESTRICT"
	// Cascade propagates deletes or updates to referencing rows.
	Cascade ReferentialAction = "CASCADE"
	// SetNull sets referencing foreign key columns to NULL.
	SetNull ReferentialAction = "SET NULL"
	// SetDefault sets referencing foreign key columns to their default values.
	SetDefault ReferentialAction = "SET DEFAULT"
)

func (a ReferentialAction) isValid() bool {
	switch a {
	case "", NoAction, Restrict, Cascade, SetNull, SetDefault:
		return true
	default:
		return false
	}
}
