package mkit_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
)

func TestApply_DoesNotMutateBase(t *testing.T) {
	base := mustCollect(t, sampleUser{})
	snapshot := mustCollect(t, sampleUser{})

	cl := &mkit.Changelog{
		Version: mkit.ChangelogVersion,
		Operations: []mkit.Operation{
			{
				Type:  mkit.OpAddColumn,
				Table: "users",
				Column: &mkit.Column{
					Name: "nickname",
					Type: mkit.TypeString,
				},
			},
			{
				Type:  mkit.OpRenameTable,
				From:  "users",
				To:    "members",
			},
		},
	}

	next, err := mkit.Apply(base, cl)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if !base.Equal(snapshot) {
		t.Fatal("Apply mutated base schema")
	}
	if next.Table("members") == nil || next.Table("members").Column("nickname") == nil {
		t.Fatalf("unexpected next schema: %+v", next)
	}
}

func TestApply_HandEditedValidationErrors(t *testing.T) {
	base := mustCollect(t, sampleUser{}, &sampleJob{})

	tests := []struct {
		name    string
		base    *mkit.Schema
		cl      *mkit.Changelog
		wantMsg string
	}{
		{
			name:    "nil changelog",
			base:    base,
			cl:      nil,
			wantMsg: "nil changelog",
		},
		{
			name: "unknown operation type",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: "nuke_db"}},
			},
			wantMsg: `unknown operation type "nuke_db"`,
		},
		{
			name: "create table missing table_def",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpCreateTable, Table: "x"}},
			},
			wantMsg: "table_def is required",
		},
		{
			name: "create table mismatched table name",
			base: base,
			cl: &mkit.Changelog{
				Version: 1,
				Operations: []mkit.Operation{{
					Type:  mkit.OpCreateTable,
					Table: "wrong",
					TableDef: &mkit.Table{
						Name:    "right",
						Columns: []*mkit.Column{{Name: "id", Type: mkit.TypeInt64}},
					},
				}},
			},
			wantMsg: "does not match table_def.name",
		},
		{
			name: "create duplicate table",
			base: base,
			cl: &mkit.Changelog{
				Version: 1,
				Operations: []mkit.Operation{{
					Type: mkit.OpCreateTable,
					TableDef: &mkit.Table{
						Name:    "users",
						Columns: []*mkit.Column{{Name: "id", Type: mkit.TypeInt64}},
					},
				}},
			},
			wantMsg: `table "users" already exists`,
		},
		{
			name: "drop referenced parent table",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpDropTable, Table: "users"}},
			},
			wantMsg: "still referenced by foreign key",
		},
		{
			name: "drop missing table",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpDropTable, Table: "ghosts"}},
			},
			wantMsg: `table "ghosts" does not exist`,
		},
		{
			name: "rename table to existing name",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpRenameTable, From: "users", To: "jobs"}},
			},
			wantMsg: `target table "jobs" already exists`,
		},
		{
			name: "add column with typo in type",
			base: base,
			cl: &mkit.Changelog{
				Version: 1,
				Operations: []mkit.Operation{{
					Type:   mkit.OpAddColumn,
					Table:  "users",
					Column: &mkit.Column{Name: "x", Type: "strng"},
				}},
			},
			wantMsg: `unsupported column type "strng"`,
		},
		{
			name: "add duplicate column",
			base: base,
			cl: &mkit.Changelog{
				Version: 1,
				Operations: []mkit.Operation{{
					Type:   mkit.OpAddColumn,
					Table:  "users",
					Column: &mkit.Column{Name: "email", Type: mkit.TypeString},
				}},
			},
			wantMsg: `column "email" already exists`,
		},
		{
			name: "drop primary key column directly",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpDropColumn, Table: "users", ColumnName: "id"}},
			},
			wantMsg: "still part of the primary key",
		},
		{
			name: "drop column still referenced by index",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpDropColumn, Table: "users", ColumnName: "external_id"}},
			},
			wantMsg: "still referenced by index",
		},
		{
			name: "drop column still referenced by incoming FK",
			base: mustCollect(t,
				migratorFunc(func(t *mkit.TableBuilder) {
					t.TableName("parents")
					t.Int64Column("id").PrimaryKey()
					t.StringColumn("code").Unique()
				}),
				migratorFunc(func(t *mkit.TableBuilder) {
					t.TableName("children")
					t.Int64Column("id").PrimaryKey()
					t.StringColumn("parent_code").References("parents", "code")
				}),
			),
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpDropColumn, Table: "parents", ColumnName: "code"}},
			},
			wantMsg: "still referenced by foreign key",
		},
		{
			name: "rename nonexistent column",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpRenameColumn, Table: "users", From: "biio", To: "about"}},
			},
			wantMsg: `column "biio" does not exist`,
		},
		{
			name: "alter primary key column to nullable",
			base: base,
			cl: &mkit.Changelog{
				Version: 1,
				Operations: []mkit.Operation{{
					Type:   mkit.OpAlterColumn,
					Table:  "users",
					Column: &mkit.Column{Name: "id", Type: mkit.TypeInt64, NotNull: false},
				}},
			},
			wantMsg: "primary key column",
		},
		{
			name: "drop primary key when none exists",
			base: mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("logs")
				t.StringColumn("msg")
			})),
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpDropPrimaryKey, Table: "logs"}},
			},
			wantMsg: "no primary key to drop",
		},
		{
			name: "add duplicate index across tables",
			base: base,
			cl: &mkit.Changelog{
				Version: 1,
				Operations: []mkit.Operation{{
					Type:  mkit.OpCreateIndex,
					Table: "jobs",
					Index: &mkit.Index{Name: "idx_users_external_id", Columns: []string{"title"}},
				}},
			},
			wantMsg: `duplicate index "idx_users_external_id"`,
		},
		{
			name: "drop nonexistent foreign key",
			base: base,
			cl: &mkit.Changelog{
				Version:    1,
				Operations: []mkit.Operation{{Type: mkit.OpDropForeignKey, Table: "jobs", Name: "fk_nope"}},
			},
			wantMsg: `foreign key "fk_nope" does not exist`,
		},
		{
			name: "add foreign key introducing circular dependency",
			base: base,
			cl: &mkit.Changelog{
				Version: 1,
				Operations: []mkit.Operation{
					{
						Type:   mkit.OpAddColumn,
						Table:  "users",
						Column: &mkit.Column{Name: "featured_job_id", Type: mkit.TypeInt64},
					},
					{
						Type:  mkit.OpAddForeignKey,
						Table: "users",
						ForeignKey: &mkit.ForeignKey{
							Name:      "fk_users_featured_job",
							Column:    "featured_job_id",
							RefTable:  "jobs",
							RefColumn: "id",
						},
					},
				},
			},
			wantMsg: "circular foreign key dependency",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := mkit.Apply(tc.base, tc.cl)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantMsg)
			}
			if !errors.Is(err, mkit.ErrInvalidOperation) {
				t.Errorf("error %v does not wrap ErrInvalidOperation", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantMsg)
			}
		})
	}
}
