package mkit

// Migrator is implemented by domain models that declare their current database
// table schema.
//
// Implementations should describe only the model's current state (table name,
// columns, constraints, foreign keys, and indexes) rather than imperative
// migration steps.
type Migrator interface {
	Migrate(t TableBuilder)
}

// TableBuilder declares the current schema state of a single database table.
//
// Column methods return a [ColumnBuilder] for fluent constraint chaining, and
// [TableBuilder.ForeignKey] returns a [ForeignKeyBuilder] for referential
// actions and constraint naming. Columns are nullable by default unless
// [ColumnBuilder.NotNull] or [ColumnBuilder.PrimaryKey] is called.
type TableBuilder interface {
	// TableName sets the SQL table name for this model.
	TableName(name string)

	// StringColumn declares a text/varchar column. Call MaxLen on the returned
	// ColumnBuilder to constrain its length; otherwise it represents unbounded text.
	StringColumn(name string) ColumnBuilder
	// IntColumn declares a 32-bit integer column.
	IntColumn(name string) ColumnBuilder
	// Int64Column declares a 64-bit integer column.
	Int64Column(name string) ColumnBuilder
	// Float64Column declares a double-precision floating-point column.
	Float64Column(name string) ColumnBuilder
	// DecimalColumn declares a fixed-point numeric column with the given
	// precision (total digits) and scale (fractional digits).
	DecimalColumn(name string, precision, scale int) ColumnBuilder
	// BoolColumn declares a boolean column.
	BoolColumn(name string) ColumnBuilder
	// DateTimeColumn declares a timezone-aware timestamp column.
	DateTimeColumn(name string) ColumnBuilder
	// DateColumn declares a calendar date column (without time of day).
	DateColumn(name string) ColumnBuilder
	// BytesColumn declares a binary byte-array column.
	BytesColumn(name string) ColumnBuilder
	// UUIDColumn declares a UUID column.
	UUIDColumn(name string) ColumnBuilder
	// JSONColumn declares a structured JSON column (e.g. JSONB on PostgreSQL).
	JSONColumn(name string) ColumnBuilder
	// EnumColumn declares a string-backed column restricted to the given values.
	EnumColumn(name string, values ...string) ColumnBuilder
	// CustomColumn declares a column with an explicit vendor-specific SQL type.
	CustomColumn(name string, rawType string) ColumnBuilder

	// PrimaryKey declares a table-level (typically composite) primary key across
	// columns. All referenced columns are marked NOT NULL automatically.
	PrimaryKey(columns ...string)
	// Unique declares a table-level unique constraint across columns. Pass an
	// empty name to generate a deterministic default name.
	Unique(name string, columns ...string)
	// ForeignKey declares a table-level foreign key constraint from column to
	// refTable(refColumn).
	ForeignKey(column, refTable, refColumn string) ForeignKeyBuilder
	// Index declares a non-unique index across columns. Pass an empty name to
	// generate a deterministic default name.
	Index(name string, columns ...string)
	// UniqueIndex declares a unique index across columns. Pass an empty name to
	// generate a deterministic default name.
	UniqueIndex(name string, columns ...string)
	// Check declares a table-level CHECK constraint with a raw SQL expression.
	// Pass an empty name to generate a deterministic default name.
	Check(name string, expr string)
}

// ColumnBuilder configures constraints and attributes on a single column via
// fluent method chaining.
type ColumnBuilder interface {
	// PrimaryKey marks the column as part of the table's primary key and implies
	// NotNull.
	PrimaryKey() ColumnBuilder
	// AutoIncrement marks an integer column (IntColumn or Int64Column) as
	// auto-incrementing / identity-generated.
	AutoIncrement() ColumnBuilder
	// NotNull marks the column as NOT NULL.
	NotNull() ColumnBuilder
	// Unique adds a single-column UNIQUE constraint.
	Unique() ColumnBuilder
	// Index creates a single-column non-unique index on this column using a
	// deterministic default name (idx_<table>_<column>).
	Index() ColumnBuilder
	// Default sets the column's SQL DEFAULT expression (for example: "now()",
	// "true", "0", or "'active'"). String literals must include SQL quotes.
	Default(expr string) ColumnBuilder
	// MaxLen sets a maximum character length on a StringColumn (for example,
	// VARCHAR(255)). Calling MaxLen on non-string columns fails validation.
	MaxLen(n int) ColumnBuilder
	// Check sets a column-level SQL CHECK expression.
	Check(expr string) ColumnBuilder
	// References adds a foreign key constraint from this column to
	// refTable(refColumn) and returns a ForeignKeyBuilder for actions and naming.
	References(refTable, refColumn string) ForeignKeyBuilder
}

// ForeignKeyBuilder configures referential actions and naming on a foreign key
// constraint.
type ForeignKeyBuilder interface {
	// OnDelete sets the ON DELETE referential action (e.g. [Cascade], [SetNull]).
	OnDelete(action ReferentialAction) ForeignKeyBuilder
	// OnUpdate sets the ON UPDATE referential action.
	OnUpdate(action ReferentialAction) ForeignKeyBuilder
	// ConstraintName overrides the default generated foreign key constraint name.
	ConstraintName(name string) ForeignKeyBuilder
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
