package rkit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/is-adjekofori/gokit/ckit"
	"github.com/is-adjekofori/gokit/ekit"
	"strings"

	"github.com/jmoiron/sqlx"
)

type DBTXx interface {
	GetContext(ctx context.Context, dest any, query string, args ...any) error
	SelectContext(ctx context.Context, dest any, query string, args ...any) error
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	NamedQueryContext(ctx context.Context, query string, arg interface{}) (*sqlx.Rows, error)
}

type TableName string
type ColumnName string
type TableFields []ColumnName

var DriverName = "pgx"

type Join struct {
	Table   TableName
	Columns [2]ColumnName
}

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
	query = sqlx.Rebind(sqlx.BindType(DriverName), query)

	if err := dbx.GetContext(ctx, obj, query, filter.Args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ekit.ErrorD("GetFromStore: not found", ekit.ErrNotFound, err)
		}
		return ekit.ErrorD("GetFromStore", ekit.ErrInternal, err)
	}
	return nil
}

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
	query = sqlx.Rebind(sqlx.BindType(DriverName), query)

	if err := dbx.SelectContext(ctx, obj, query, filter.Args...); err != nil {
		return ekit.ErrorD("ListFromStore", ekit.ErrInternal, err)
	}
	return nil
}

func RemoveFromStore(ctx context.Context, dbx DBTXx, cache ckit.Cacher, opt *QueryOption) (int64, error) {
	if opt == nil {
		opt = new(QueryOption)
	}
	if opt.Filter == nil {
		opt.Filter = new(Filter)
	}
	filter := opt.Filter.GenerateSQL()
	query := fmt.Sprintf(`DELETE FROM %s %s`, opt.Table, filter.Sql)
	query = sqlx.Rebind(sqlx.BindType(DriverName), query)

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

type InsertOption struct {
	Table  TableName
	IdCol  ColumnName
	Fields []ColumnName
}

// Insert doesn't check for conflict, if record to be inserted doesn't exist, insert
// returns a server error. The caller sholud check if duplicate record exist before attempting an insert
func InsertIntoStore(ctx context.Context, dbx DBTXx, id, obj any, opt *InsertOption) error {
	if opt == nil {
		opt = new(InsertOption)
	}
	query := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s) RETURNING %s`, opt.Table, joinFields(opt.Fields, ", "), namedPlaceHolder(opt.Fields), opt.IdCol)
	query = sqlx.Rebind(sqlx.BindType(DriverName), query)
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

type UpdateField map[ColumnName]any
type UpdateOption struct {
	Table     TableName
	Fields    UpdateField
	Filter    *Filter
	CacheKeys []string
}

// Update doesn't check for missing record, if record to be updated doesn't exist, update
// returns a server error. The caller sholud check if record exist before attempting an update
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

func ExecQuery(ctx context.Context, dbx DBTXx, cache ckit.Cacher, cacheKeys []string, query string, args ...any) (int64, error) {
	query = sqlx.Rebind(sqlx.BindType(DriverName), query)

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
