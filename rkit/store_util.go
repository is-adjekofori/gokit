package rkit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/is-adjekofori/gokit/ckit"
	"github.com/is-adjekofori/gokit/ekit"

	"github.com/jmoiron/sqlx"
)

// DBTXx is the minimal [sqlx] database/transaction interface accepted by rkit
// store helpers. Both [*sqlx.DB] and transaction wrappers satisfy it.
type DBTXx interface {
	GetContext(ctx context.Context, dest any, query string, args ...any) error
	SelectContext(ctx context.Context, dest any, query string, args ...any) error
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	NamedQueryContext(ctx context.Context, query string, arg interface{}) (*sqlx.Rows, error)
}

// TableName identifies a SQL table name.
type TableName string

// ColumnName identifies a SQL column name (optionally table-qualified).
type ColumnName string

// TableFields is an ordered list of SQL columns to select or insert.
type TableFields []ColumnName

// DefaultDriverName controls how [sqlx.Rebind] rewrites "?" placeholders for the
// target SQL dialect (defaults to "pgx").
var DefaultDriverName = "pgx"

// Join describes a LEFT JOIN clause against Table on Columns[0] = Columns[1].
type Join struct {
	Table   TableName
	Columns [2]ColumnName
}

// QueryOption configures SELECT and DELETE operations in [GetFromStore],
// [ListFromStore], and [RemoveFromStore].
type QueryOption struct {
	Table     TableName
	Fields    []ColumnName
	Filter    *Filter
	CacheKeys []string
	Join      *Join
	Joins     []Join
}

func (opt *QueryOption) allJoins() []Join {
	if opt == nil {
		return nil
	}
	var joins []Join
	if opt.Join != nil && opt.Join.Table != "" {
		joins = append(joins, *opt.Join)
	}
	for _, j := range opt.Joins {
		if j.Table != "" {
			joins = append(joins, j)
		}
	}
	return joins
}

func buildJoinClause(opt *QueryOption) string {
	if opt == nil {
		return ""
	}
	joins := opt.allJoins()
	if len(joins) == 0 {
		return ""
	}

	var clauses []string
	for _, j := range joins {
		if j.Table == "" {
			continue
		}
		if j.Columns[0] != "" && j.Columns[1] != "" {
			clauses = append(clauses, fmt.Sprintf("LEFT JOIN %s ON %s = %s", j.Table, j.Columns[0], j.Columns[1]))
		} else {
			clauses = append(clauses, fmt.Sprintf("LEFT JOIN %s", j.Table))
		}
	}

	if len(clauses) == 0 {
		return ""
	}
	return " " + strings.Join(clauses, " ")
}

// GetFromStore fetches a single record into obj. When cache is non-nil and
// opt.CacheKeys is non-empty, it checks opt.CacheKeys[0] first and caches the
// loaded record on a cache miss. Returns an [ekit.ErrNotFound] domain error if
// no matching row exists.
func GetFromStore(ctx context.Context, dbx DBTXx, cache ckit.Cacher, obj any, opt *QueryOption) error {
	if opt == nil {
		opt = new(QueryOption)
	}

	if cache != nil && len(opt.CacheKeys) != 0 {
		key := opt.CacheKeys[0]
		if err := cache.Get(ctx, key, obj); err == nil {
			return nil
		}
		defer func() { cache.Set(ctx, key, obj) }()
	}

	if opt.Filter == nil {
		opt.Filter = new(Filter)
	}

	filter := opt.Filter.GenerateSQL()
	joinClause := buildJoinClause(opt)
	query := fmt.Sprintf(`SELECT %s FROM %s%s%s`, joinFields(opt.Fields, ", "), opt.Table, joinClause, filter.Sql)
	query = sqlx.Rebind(sqlx.BindType(DefaultDriverName), query)

	if err := dbx.GetContext(ctx, obj, query, filter.Args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ekit.ErrorD("GetFromStore: not found", ekit.ErrNotFound, err)
		}
		return ekit.ErrorD("GetFromStore", ekit.ErrInternal, err)
	}
	return nil
}

// ListFromStore selects zero or more records matching opt into the slice
// pointer obj.
func ListFromStore(ctx context.Context, dbx DBTXx, obj any, opt *QueryOption) error {
	if opt == nil {
		opt = new(QueryOption)
	}
	if opt.Filter == nil {
		opt.Filter = new(Filter)
	}
	filter := opt.Filter.GenerateSQL()
	joinClause := buildJoinClause(opt)
	query := fmt.Sprintf(`SELECT %s FROM %s%s%s`, joinFields(opt.Fields, ", "), opt.Table, joinClause, filter.Sql)
	query = sqlx.Rebind(sqlx.BindType(DefaultDriverName), query)

	if err := dbx.SelectContext(ctx, obj, query, filter.Args...); err != nil {
		return ekit.ErrorD("ListFromStore", ekit.ErrInternal, err)
	}
	return nil
}

// RemoveFromStore deletes rows matching opt.Filter, invalidates any keys in
// opt.CacheKeys when cache is non-nil, and returns the number of rows deleted.
func RemoveFromStore(ctx context.Context, dbx DBTXx, cache ckit.Cacher, opt *QueryOption) (int64, error) {
	if opt == nil {
		opt = new(QueryOption)
	}
	if opt.Filter == nil {
		opt.Filter = new(Filter)
	}
	filter := opt.Filter.GenerateSQL()
	query := fmt.Sprintf(`DELETE FROM %s %s`, opt.Table, filter.Sql)
	query = sqlx.Rebind(sqlx.BindType(DefaultDriverName), query)

	res, err := dbx.ExecContext(ctx, query, filter.Args...)
	if err != nil {
		return 0, ekit.ErrorD("RemoveFromStore", ekit.ErrInternal, err)
	}

	if cache != nil {
		for _, key := range opt.CacheKeys {
			cache.Delete(ctx, key)
		}
	}

	if n, err := res.RowsAffected(); err != nil {
		return 0, ekit.ErrorD("RemoveFromStore", ekit.ErrInternal, err)
	} else {
		return n, nil
	}

}

// InsertOption configures table, inserted columns, and the RETURNING ID column
// for [InsertIntoStore].
type InsertOption struct {
	Table  TableName
	IdCol  ColumnName
	Fields []ColumnName
}

// InsertIntoStore inserts obj into opt.Table using named parameters from
// opt.Fields and scans the RETURNING opt.IdCol value into id. It does not check
// for uniqueness conflicts; callers should handle duplicate checks as needed.
func InsertIntoStore(ctx context.Context, dbx DBTXx, id, obj any, opt *InsertOption) error {
	if opt == nil {
		opt = new(InsertOption)
	}
	query := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) RETURNING %s`, opt.Table, joinFields(opt.Fields, ", "), namedPlaceHolder(opt.Fields), opt.IdCol)
	query = sqlx.Rebind(sqlx.BindType(DefaultDriverName), query)
	rows, err := dbx.NamedQueryContext(ctx, query, obj)
	if err != nil {
		return ekit.ErrorD("InsertIntoStore", ekit.ErrInternal, err)
	}
	defer rows.Close()

	if rows.Next() {
		if err := rows.Scan(id); err != nil {
			return ekit.ErrorD("InsertIntoStore", ekit.ErrInternal, err)
		}
	}

	if err = rows.Err(); err != nil {
		return ekit.ErrorD("InsertIntoStore", ekit.ErrInternal, err)
	}
	return nil
}

// UpdateField maps column names to their new values in [UpdateOption].
type UpdateField map[ColumnName]any

// UpdateOption configures the target table, updated columns, WHERE filter, and
// cache keys to invalidate for [UpdateStoreRecord].
type UpdateOption struct {
	Table     TableName
	Fields    UpdateField
	Filter    *Filter
	CacheKeys []string
}

// UpdateStoreRecord updates rows matching opt.Filter with the column values in
// opt.Fields, invalidates opt.CacheKeys when cache is non-nil, and returns the
// number of rows affected. Callers should verify row existence if a missing
// record should be treated as [ekit.ErrNotFound].
func UpdateStoreRecord(ctx context.Context, dbx DBTXx, cache ckit.Cacher, opt *UpdateOption) (int64, error) {
	if opt == nil {
		opt = new(UpdateOption)
	}
	if opt.Filter == nil {
		opt.Filter = new(Filter)
	}
	setClause, setArgs := setWithPlaceHolder(opt.Fields)
	filter := opt.Filter.GenerateSQL()
	query := fmt.Sprintf(`UPDATE %s SET %s %s`, opt.Table, setClause, filter.Sql)
	return ExecQuery(ctx, dbx, cache, opt.CacheKeys, query, append(setArgs, filter.Args...)...)
}

// ExecQuery rebinds and executes a write SQL query with args, invalidates
// cacheKeys when cache is non-nil, and returns the number of rows affected.
func ExecQuery(ctx context.Context, dbx DBTXx, cache ckit.Cacher, cacheKeys []string, query string, args ...any) (int64, error) {
	query = sqlx.Rebind(sqlx.BindType(DefaultDriverName), query)

	res, err := dbx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, ekit.ErrorD("ExecQuery", ekit.ErrInternal, err)
	}

	invalidateCacheRecord(ctx, cache, cacheKeys)
	if n, err := res.RowsAffected(); err != nil {
		return 0, ekit.ErrorD("ExecQuery", ekit.ErrInternal, err)
	} else {
		return n, nil
	}

}

func invalidateCacheRecord(ctx context.Context, cache ckit.Cacher, keys []string) {
	if cache != nil {
		for _, key := range keys {
			cache.Delete(ctx, key)
		}
	}
}

func namedPlaceHolder(fields []ColumnName) string {
	res := make([]string, 0, len(fields))
	for _, field := range fields {
		if field == "" {
			continue
		}
		res = append(res, fmt.Sprintf(":%s", field))
	}
	return strings.Join(res, ", ")
}

func setWithPlaceHolder(fields UpdateField) (string, []any) {
	setClause := make([]string, 0, len(fields))
	args := make([]any, 0, len(fields))

	for k, v := range fields {
		setClause = append(setClause, fmt.Sprintf("%s = ?", k))
		args = append(args, v)
	}

	return strings.Join(setClause, ", "), args
}

func joinFields(fields []ColumnName, sep string) string {
	res := make([]string, 0, len(fields))
	for _, v := range fields {
		res = append(res, string(v))
	}

	return strings.Join(res, sep)
}
