package rkit

import (
	"fmt"
	"strings"
)

// operator represents a comparison operator for a filter condition
type operator string

const (
	opEq    operator = "="
	opGt    operator = ">"
	opLt    operator = "<"
	opGte   operator = ">="
	opLte   operator = "<="
	opIn    operator = "IN"
	opNotIn operator = "NOT IN"
)

// condition is a single WHERE clause condition
type condition struct {
	field  ColumnName
	op     operator
	value  any
	values []any
}

// Filter builds parameterized SQL WHERE, ORDER BY, LIMIT, and OFFSET clauses.
type Filter struct {
	conditions []condition
	limit      int // 0 = no limit
	offset     int
	orderBy    string // e.g. "created_at DESC"
}

// NewFilter returns an empty [Filter] with default settings (no conditions,
// ordering, limit, or offset).
func NewFilter() Filter {
	return Filter{}
}

// Where appends a condition comparing field to value using op and returns f
// for chaining.
func (f *Filter) Where(field ColumnName, op operator, value any) *Filter {
	f.conditions = append(f.conditions, condition{field: field, op: op, value: value})
	return f
}

// WhereIn appends a "field IN (...)" condition if values is non-empty and
// returns f for chaining.
func (f *Filter) WhereIn(field ColumnName, values ...any) *Filter {
	if len(values) == 0 {
		return f
	}
	f.conditions = append(f.conditions, condition{field: field, op: opIn, values: values})
	return f
}

// WhereNotIn appends a "field NOT IN (...)" condition if values is non-empty
// and returns f for chaining.
func (f *Filter) WhereNotIn(field ColumnName, values ...any) *Filter {
	if len(values) == 0 {
		return f
	}
	f.conditions = append(f.conditions, condition{field: field, op: opNotIn, values: values})
	return f
}

// WhereEqual appends a "field = value" condition if value is non-nil and
// returns f for chaining.
func (f *Filter) WhereEqual(field ColumnName, value any) *Filter {
	if value == nil {
		return f
	}
	return f.Where(field, opEq, value)
}

// WithLimit sets the maximum number of rows returned by the query and returns
// f for chaining. A value of 0 means no limit.
func (f *Filter) WithLimit(n int) *Filter {
	f.limit = n
	return f
}

// WithOffset sets the number of rows to skip before returning results and
// returns f for chaining.
func (f *Filter) WithOffset(n int) *Filter {
	f.offset = n
	return f
}

// WithOrderBy sets the SQL ORDER BY expression (for example, "created_at DESC")
// and returns f for chaining.
func (f *Filter) WithOrderBy(clause string) *Filter {
	f.orderBy = clause
	return f
}

type builtQuery struct {
	Sql  string
	Args []any
}

// GenerateSQL renders the filter's conditions, ordering, limit, and offset into
// a SQL fragment with "?" placeholders and its corresponding argument slice.
func (f *Filter) GenerateSQL() builtQuery {
	q := builtQuery{}

	if len(f.conditions) > 0 {
		clauses := make([]string, 0, len(f.conditions))

		for _, c := range f.conditions {
			switch c.op {
			case opIn, opNotIn:
				placeholders := strings.Repeat("?,", len(c.values))
				placeholders = strings.TrimSuffix(placeholders, ",")
				clauses = append(clauses, fmt.Sprintf("%s %s (%s)", c.field, c.op, placeholders))
				q.Args = append(q.Args, c.values...)

			default:
				clauses = append(clauses, fmt.Sprintf("%s %s ?", c.field, c.op))
				q.Args = append(q.Args, c.value)
			}
		}

		q.Sql += " WHERE " + strings.Join(clauses, " AND ")
	}

	if f.orderBy != "" {
		q.Sql += " ORDER BY " + f.orderBy
	}
	if f.limit > 0 {
		q.Sql += fmt.Sprintf(" LIMIT %d", f.limit)
	}
	if f.offset > 0 {
		q.Sql += fmt.Sprintf(" OFFSET %d", f.offset)
	}

	return q
}
