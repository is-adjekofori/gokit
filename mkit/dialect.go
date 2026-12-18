package mkit

// Dialect defines the vendor-specific SQL contract implemented for each
// supported database engine.
//
// Vendor implementations translate vendor-neutral [Changelog] operations into
// executable upward SQL and infer corresponding downward (rollback) SQL using
// the schema state prior to the changelog.
type Dialect interface {
	// Name returns the canonical dialect identifier (for example, "postgres").
	Name() string
	// QuoteIdent quotes a SQL identifier (table, column, constraint, or index
	// name) using the vendor's quoting syntax.
	QuoteIdent(ident string) string
	// ColumnTypeSQL returns the vendor-specific SQL type expression for col.
	ColumnTypeSQL(col *Column) (string, error)
	// RenderUp translates an upward Changelog into vendor-specific SQL
	// statements given the schema state prior to applying cl.
	RenderUp(cl *Changelog, prev *Schema) ([]string, error)
	// RenderDown infers and renders the reverse (rollback) SQL statements for
	// an upward Changelog given the schema state prior to applying cl.
	RenderDown(cl *Changelog, prev *Schema) ([]string, error)
}
