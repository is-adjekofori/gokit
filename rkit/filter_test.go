package rkit_test

import (
	"reflect"
	"testing"

	"github.com/is-adjekofori/gokit/rkit"
)

func TestFilterGenerateSQL(t *testing.T) {
	tests := []struct {
		name     string
		build    func() *rkit.Filter
		wantSQL  string
		wantArgs []any
	}{
		{
			name: "WhereIn with multiple values",
			build: func() *rkit.Filter {
				f := rkit.NewFilter()
				return f.WhereIn("id", 1, 2, 3)
			},
			wantSQL:  " WHERE id IN (?,?,?)",
			wantArgs: []any{1, 2, 3},
		},
		{
			name: "WhereNotIn with multiple values",
			build: func() *rkit.Filter {
				f := rkit.NewFilter()
				return f.WhereNotIn("status", "deleted", "archived")
			},
			wantSQL:  " WHERE status NOT IN (?,?)",
			wantArgs: []any{"deleted", "archived"},
		},
		{
			name: "WhereIn and WhereNotIn with no values are ignored",
			build: func() *rkit.Filter {
				f := rkit.NewFilter()
				return f.WhereIn("id").WhereNotIn("status")
			},
			wantSQL:  "",
			wantArgs: nil,
		},
		{
			name: "Combined conditions with ordering, limit, and offset",
			build: func() *rkit.Filter {
				f := rkit.NewFilter()
				return f.
					WhereEqual("active", true).
					WhereIn("role", "admin", "editor").
					WhereNotIn("id", 99).
					WithOrderBy("created_at DESC").
					WithLimit(20).
					WithOffset(40)
			},
			wantSQL:  " WHERE active = ? AND role IN (?,?) AND id NOT IN (?) ORDER BY created_at DESC LIMIT 20 OFFSET 40",
			wantArgs: []any{true, "admin", "editor", 99},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.build().GenerateSQL()
			if got.Sql != tt.wantSQL {
				t.Errorf("Sql = %q, want %q", got.Sql, tt.wantSQL)
			}
			if !reflect.DeepEqual(got.Args, tt.wantArgs) {
				t.Errorf("Args = %#v, want %#v", got.Args, tt.wantArgs)
			}
		})
	}
}
