package mkit_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
)

// migratorFunc adapts a plain function to mkit.Migrator for concise table-driven tests.
type migratorFunc func(t *mkit.TableBuilder)

func (fn migratorFunc) Migrate(t *mkit.TableBuilder) { fn(t) }

type sampleUser struct{}

func (sampleUser) Migrate(t *mkit.TableBuilder) {
	t.TableName("users")
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.StringColumn("email").NotNull().Unique().MaxLen(255)
	t.StringColumn("bio") // nullable by default
	t.IntColumn("login_count").NotNull().Default("0")
	t.Float64Column("rating").Check("rating >= 0 AND rating <= 5")
	t.DecimalColumn("balance", 12, 2).NotNull().Default("0.00")
	t.BoolColumn("is_active").NotNull().Default("true")
	t.DateTimeColumn("created_at").NotNull().Default("now()")
	t.DateColumn("birth_date")
	t.BytesColumn("avatar")
	t.UUIDColumn("external_id").NotNull().Unique().Index()
	t.JSONColumn("metadata")
	t.EnumColumn("role", "user", "admin").NotNull().Default("'user'")
	t.CustomColumn("tags", "TEXT[]")
	t.Check("chk_users_login_nonneg", "login_count >= 0")
}

type sampleJob struct{}

func (*sampleJob) Migrate(t *mkit.TableBuilder) {
	// Deliberately declare columns before TableName to verify order independence.
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.Int64Column("client_id").NotNull().Index().References("users", "id").OnDelete(mkit.Cascade).OnUpdate(mkit.NoAction)
	t.Int64Column("reviewer_id")
	t.StringColumn("title").NotNull()
	t.ForeignKey("reviewer_id", "users", "id").OnDelete(mkit.SetNull).ConstraintName("fk_jobs_reviewer")
	t.Unique("", "client_id", "title")
	t.UniqueIndex("uidx_jobs_client_title", "client_id", "title")
	t.TableName("jobs")
}

type sampleInvoice struct{}

func (sampleInvoice) Migrate(t *mkit.TableBuilder) {
	t.TableName("invoices")
	t.Int64Column("id").PrimaryKey().AutoIncrement()
	t.Int64Column("job_id").NotNull().References("jobs", "id").OnDelete(mkit.Restrict)
}

func TestCollect_AllColumnTypesAndDefaults(t *testing.T) {
	schema, err := mkit.Collect(sampleUser{})
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if schema.Version != mkit.SchemaVersion {
		t.Fatalf("Version = %d, want %d", schema.Version, mkit.SchemaVersion)
	}
	if len(schema.Tables) != 1 {
		t.Fatalf("len(Tables) = %d, want 1", len(schema.Tables))
	}

	users := schema.Table("users")
	if users == nil {
		t.Fatal("expected table 'users'")
	}
	if schema.Table("missing") != nil {
		t.Fatal("expected nil for missing table")
	}

	// Verify exact column declaration order and types.
	wantOrder := []struct {
		name    string
		typ     mkit.ColumnType
		notNull bool
	}{
		{"id", mkit.TypeInt64, true},
		{"email", mkit.TypeString, true},
		{"bio", mkit.TypeString, false}, // nullable by default
		{"login_count", mkit.TypeInt, true},
		{"rating", mkit.TypeFloat64, false},
		{"balance", mkit.TypeDecimal, true},
		{"is_active", mkit.TypeBool, true},
		{"created_at", mkit.TypeDateTime, true},
		{"birth_date", mkit.TypeDate, false},
		{"avatar", mkit.TypeBytes, false},
		{"external_id", mkit.TypeUUID, true},
		{"metadata", mkit.TypeJSON, false},
		{"role", mkit.TypeEnum, true},
		{"tags", mkit.TypeCustom, false},
	}

	if len(users.Columns) != len(wantOrder) {
		t.Fatalf("len(Columns) = %d, want %d", len(users.Columns), len(wantOrder))
	}

	for i, want := range wantOrder {
		got := users.Columns[i]
		if got.Name != want.name || got.Type != want.typ || got.NotNull != want.notNull {
			t.Errorf("col[%d] = {%q, %q, notNull=%v}, want {%q, %q, notNull=%v}",
				i, got.Name, got.Type, got.NotNull, want.name, want.typ, want.notNull)
		}
	}

	// Verify detailed attributes.
	if !slices.Equal(users.PrimaryKey, []string{"id"}) {
		t.Errorf("PrimaryKey = %v, want [id]", users.PrimaryKey)
	}
	if !users.Column("id").PrimaryKey || !users.Column("id").AutoIncrement {
		t.Errorf("id column flags mismatch: %+v", users.Column("id"))
	}
	if users.Column("email").MaxLen != 255 || !users.Column("email").Unique {
		t.Errorf("email column mismatch: %+v", users.Column("email"))
	}
	if users.Column("rating").Check != "rating >= 0 AND rating <= 5" {
		t.Errorf("rating check = %q", users.Column("rating").Check)
	}
	if users.Column("balance").Precision != 12 || users.Column("balance").Scale != 2 || users.Column("balance").Default != "0.00" {
		t.Errorf("balance column mismatch: %+v", users.Column("balance"))
	}
	if !slices.Equal(users.Column("role").EnumValues, []string{"user", "admin"}) {
		t.Errorf("role enum values = %v, want [user admin]", users.Column("role").EnumValues)
	}
	if users.Column("tags").RawType != "TEXT[]" {
		t.Errorf("tags RawType = %q, want TEXT[]", users.Column("tags").RawType)
	}
	if len(users.Indexes) != 1 || users.Indexes[0].Name != "idx_users_external_id" || users.Indexes[0].Unique {
		t.Errorf("unexpected users indexes: %+v", users.Indexes)
	}
	if len(users.Checks) != 1 || users.Checks[0].Name != "chk_users_login_nonneg" {
		t.Errorf("unexpected users checks: %+v", users.Checks)
	}
}

func TestCollect_ForeignKeysAndTopologicalOrder(t *testing.T) {
	// Register grandchild before child before parent to verify topological ordering.
	schema, err := mkit.Collect(sampleInvoice{}, &sampleJob{}, sampleUser{})
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}

	gotNames := []string{schema.Tables[0].Name, schema.Tables[1].Name, schema.Tables[2].Name}
	wantNames := []string{"users", "jobs", "invoices"}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("table order = %v, want %v", gotNames, wantNames)
	}

	jobs := schema.Table("jobs")
	if len(jobs.ForeignKeys) != 2 {
		t.Fatalf("len(jobs.ForeignKeys) = %d, want 2", len(jobs.ForeignKeys))
	}

	// Foreign keys are sorted by constraint name.
	fk0, fk1 := jobs.ForeignKeys[0], jobs.ForeignKeys[1]
	if fk0.Name != "fk_jobs_client_id" || fk0.Column != "client_id" || fk0.RefTable != "users" || fk0.RefColumn != "id" ||
		fk0.OnDelete != mkit.Cascade || fk0.OnUpdate != mkit.NoAction {
		t.Errorf("unexpected fk0: %+v", fk0)
	}
	if fk1.Name != "fk_jobs_reviewer" || fk1.Column != "reviewer_id" || fk1.RefTable != "users" || fk1.RefColumn != "id" ||
		fk1.OnDelete != mkit.SetNull {
		t.Errorf("unexpected fk1: %+v", fk1)
	}

	if len(jobs.Uniques) != 1 || jobs.Uniques[0].Name != "uq_jobs_client_id_title" {
		t.Errorf("unexpected jobs uniques: %+v", jobs.Uniques)
	}
	if len(jobs.Indexes) != 2 {
		t.Fatalf("len(jobs.Indexes) = %d, want 2", len(jobs.Indexes))
	}
	if jobs.Indexes[0].Name != "idx_jobs_client_id" || jobs.Indexes[0].Unique {
		t.Errorf("unexpected jobs index[0]: %+v", jobs.Indexes[0])
	}
	if jobs.Indexes[1].Name != "uidx_jobs_client_title" || !jobs.Indexes[1].Unique {
		t.Errorf("unexpected jobs index[1]: %+v", jobs.Indexes[1])
	}
}

func TestCollect_CompositePrimaryKeyAndSelfReference(t *testing.T) {
	category := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("categories")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.Int64Column("parent_id").References("categories", "id").OnDelete(mkit.SetNull)
		t.StringColumn("name").NotNull()
	})

	membership := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("memberships")
		t.Int64Column("user_id")
		t.Int64Column("category_id").References("categories", "id")
		t.PrimaryKey("user_id", "category_id")
		t.Index("", "category_id", "user_id")
		t.UniqueIndex("", "user_id", "category_id")
		t.Check("", "user_id > 0")
	})

	schema, err := mkit.Collect(membership, category)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}

	if schema.Tables[0].Name != "categories" || schema.Tables[1].Name != "memberships" {
		t.Fatalf("unexpected table order: %q, %q", schema.Tables[0].Name, schema.Tables[1].Name)
	}

	m := schema.Table("memberships")
	if !slices.Equal(m.PrimaryKey, []string{"user_id", "category_id"}) {
		t.Errorf("PrimaryKey = %v, want [user_id category_id]", m.PrimaryKey)
	}
	// Table-level PrimaryKey marks columns PrimaryKey + NotNull.
	for _, colName := range []string{"user_id", "category_id"} {
		c := m.Column(colName)
		if !c.PrimaryKey || !c.NotNull {
			t.Errorf("column %q should be PrimaryKey and NotNull: %+v", colName, c)
		}
	}
	if len(m.Indexes) != 2 || m.Indexes[0].Name != "idx_memberships_category_id_user_id" || m.Indexes[1].Name != "uidx_memberships_user_id_category_id" {
		t.Errorf("unexpected default index names: %+v", m.Indexes)
	}
	if len(m.Checks) != 1 || m.Checks[0].Name != "chk_memberships_1" {
		t.Errorf("unexpected default check name: %+v", m.Checks)
	}
}

func TestCollect_AlphabeticalTieBreaking(t *testing.T) {
	zebra := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("zebra")
		t.Int64Column("id").PrimaryKey()
	})
	alpha := migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("alpha")
		t.Int64Column("id").PrimaryKey()
	})

	schema, err := mkit.Collect(zebra, alpha)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if schema.Tables[0].Name != "alpha" || schema.Tables[1].Name != "zebra" {
		t.Fatalf("table order = [%s, %s], want [alpha, zebra]", schema.Tables[0].Name, schema.Tables[1].Name)
	}
}

func TestCollect_ValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		models  []mkit.Migrator
		wantMsg string
	}{
		{
			name:    "nil migrator",
			models:  []mkit.Migrator{nil},
			wantMsg: "nil migrator",
		},
		{
			name: "missing table name",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.Int64Column("id").PrimaryKey()
			})},
			wantMsg: "table name is required",
		},
		{
			name: "zero columns",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("empty")
			})},
			wantMsg: "at least one column",
		},
		{
			name: "duplicate table",
			models: []mkit.Migrator{
				migratorFunc(func(t *mkit.TableBuilder) { t.TableName("users"); t.Int64Column("id") }),
				migratorFunc(func(t *mkit.TableBuilder) { t.TableName("users"); t.Int64Column("id") }),
			},
			wantMsg: `duplicate table "users"`,
		},
		{
			name: "empty column name",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.StringColumn("   ")
			})},
			wantMsg: "column name is required",
		},
		{
			name: "duplicate column",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.StringColumn("email")
				t.StringColumn("email")
			})},
			wantMsg: `duplicate column "email"`,
		},
		{
			name: "MaxLen on non-string column",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.Int64Column("id").MaxLen(10)
			})},
			wantMsg: "MaxLen is only valid on string columns",
		},
		{
			name: "non-positive MaxLen",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.StringColumn("email").MaxLen(0)
			})},
			wantMsg: "MaxLen must be greater than 0",
		},
		{
			name: "AutoIncrement on string column",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.StringColumn("id").AutoIncrement()
			})},
			wantMsg: "AutoIncrement is only valid on int or int64 columns",
		},
		{
			name: "empty Default",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.StringColumn("email").Default(" ")
			})},
			wantMsg: "Default expression must not be empty",
		},
		{
			name: "empty column Check",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.IntColumn("age").Check("")
			})},
			wantMsg: "Check expression must not be empty",
		},
		{
			name: "empty table Check",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.IntColumn("age")
				t.Check("chk_age", " ")
			})},
			wantMsg: "check constraint expression must not be empty",
		},
		{
			name: "invalid decimal precision",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("items")
				t.DecimalColumn("price", 0, 0)
			})},
			wantMsg: "invalid decimal precision/scale",
		},
		{
			name: "decimal scale exceeds precision",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("items")
				t.DecimalColumn("price", 4, 5)
			})},
			wantMsg: "invalid decimal precision/scale",
		},
		{
			name: "enum without values",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.EnumColumn("role")
			})},
			wantMsg: "at least one allowed value",
		},
		{
			name: "enum with duplicate values",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.EnumColumn("role", "admin", "admin")
			})},
			wantMsg: `duplicate enum value "admin"`,
		},
		{
			name: "custom column with empty type",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.CustomColumn("meta", " ")
			})},
			wantMsg: "non-empty SQL type",
		},
		{
			name: "mix column and table PrimaryKey",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.Int64Column("id").PrimaryKey()
				t.PrimaryKey("id")
			})},
			wantMsg: "cannot mix column-level PrimaryKey()",
		},
		{
			name: "duplicate table PrimaryKey",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.Int64Column("id")
				t.PrimaryKey("id")
				t.PrimaryKey("id")
			})},
			wantMsg: "duplicate table-level PrimaryKey",
		},
		{
			name: "index on unknown column",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.Int64Column("id")
				t.Index("idx_missing", "nope")
			})},
			wantMsg: `unknown column "nope"`,
		},
		{
			name: "duplicate index across tables",
			models: []mkit.Migrator{
				migratorFunc(func(t *mkit.TableBuilder) { t.TableName("a"); t.Int64Column("id"); t.Index("idx_shared", "id") }),
				migratorFunc(func(t *mkit.TableBuilder) { t.TableName("b"); t.Int64Column("id"); t.Index("idx_shared", "id") }),
			},
			wantMsg: `duplicate index "idx_shared"`,
		},
		{
			name: "foreign key unknown local column",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("jobs")
				t.Int64Column("id")
				t.ForeignKey("missing_id", "users", "id")
			})},
			wantMsg: `unknown local column "missing_id"`,
		},
		{
			name: "foreign key invalid OnDelete action",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("jobs")
				t.Int64Column("id")
				t.Int64Column("user_id").References("users", "id").OnDelete("EXPLODE")
			})},
			wantMsg: `invalid ON DELETE action "EXPLODE"`,
		},
		{
			name: "foreign key unregistered target table",
			models: []mkit.Migrator{migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("jobs")
				t.Int64Column("id")
				t.Int64Column("user_id").References("users", "id")
			})},
			wantMsg: `referenced table "users" is not registered`,
		},
		{
			name: "foreign key unknown target column",
			models: []mkit.Migrator{
				migratorFunc(func(t *mkit.TableBuilder) { t.TableName("users"); t.Int64Column("id") }),
				migratorFunc(func(t *mkit.TableBuilder) {
					t.TableName("jobs")
					t.Int64Column("user_id").References("users", "nonexistent")
				}),
			},
			wantMsg: `referenced column "users"."nonexistent" does not exist`,
		},
		{
			name: "circular foreign key dependency",
			models: []mkit.Migrator{
				migratorFunc(func(t *mkit.TableBuilder) {
					t.TableName("orgs")
					t.Int64Column("id").PrimaryKey()
					t.Int64Column("owner_id").References("users", "id")
				}),
				migratorFunc(func(t *mkit.TableBuilder) {
					t.TableName("users")
					t.Int64Column("id").PrimaryKey()
					t.Int64Column("org_id").References("orgs", "id")
				}),
			},
			wantMsg: "circular foreign key dependency",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := mkit.Collect(tc.models...)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantMsg)
			}
			if !errors.Is(err, mkit.ErrInvalidSchema) {
				t.Errorf("error %v does not wrap ErrInvalidSchema", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestNilReceivers(t *testing.T) {
	var s *mkit.Schema
	if s.Table("users") != nil {
		t.Fatal("expected nil from nil Schema.Table")
	}
	var tbl *mkit.Table
	if tbl.Column("id") != nil {
		t.Fatal("expected nil from nil Table.Column")
	}
}
