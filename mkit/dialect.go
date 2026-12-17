package mkit

// Dialect defines the vendor-specific SQL contract implemented for each
// supported database engine (starting with PostgreSQL).
//
// Diff rendering methods will extend this interface in Part 2 alongside the
// diff model.
type Dialect interface {
	// Name returns the canonical dialect identifier (for example, "postgres").
	Name() string
	// QuoteIdent quotes a SQL identifier (table, column, constraint, or index
	// name) using the vendor's quoting syntax.
	QuoteIdent(ident string) string
	// ColumnTypeSQL returns the vendor-specific SQL type expression for col.
	ColumnTypeSQL(col *Column) (string, error)
}
