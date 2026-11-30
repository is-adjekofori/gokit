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

// Filter holds query constraints
type Filter struct {
	conditions []condition
	limit      int // 0 = no limit
	offset     int
	orderBy    string // e.g. "created_at DESC"
}

// NewFilter returns an empty filter with sane defaults
func NewFilter() Filter {
	return Filter{}
}

func (f *Filter) Where(field ColumnName, op operator, value any) *Filter {
	f.conditions = append(f.conditions, condition{field: field, op: op, value: value})
	return f
}

func (f *Filter) WhereIn(field ColumnName, values ...any) *Filter {
	if len(values) == 0 {
		return f
	}
	return f.Where(field, opIn, values)
}

func (f *Filter) WhereNotIn(field ColumnName, values ...any) *Filter {
	if len(values) == 0 {
		return f
	}
	return f.Where(field, opNotIn, values)
}

func (f *Filter) WhereEqual(field ColumnName, value any) *Filter {
	if value == nil {
		return f
	}
	return f.Where(field, opEq, value)
}

func (f *Filter) WithLimit(n int) *Filter {
	f.limit = n
	return f
}

func (f *Filter) WithOffset(n int) *Filter {
	f.offset = n
	return f
}

func (f *Filter) WithOrderBy(clause string) *Filter {
	f.orderBy = clause
	return f
}

type builtQuery struct {
	Sql  string
	Args []any
}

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
