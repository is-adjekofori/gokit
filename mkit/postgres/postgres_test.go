package postgres_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
	"github.com/is-adjekofori/gokit/mkit/postgres"
)

type migratorFunc func(t *mkit.TableBuilder)

func (fn migratorFunc) Migrate(t *mkit.TableBuilder) { fn(t) }

type stubResolver struct {
	tableRenames  map[string]string
	columnRenames map[string]map[string]string
}

func (r *stubResolver) ResolveTableRename(oldName string, _ []string) (string, bool, error) {
	if target, ok := r.tableRenames[oldName]; ok {
		return target, true, nil
	}
	return "", false, nil
}

func (r *stubResolver) ResolveColumnRename(table, oldName string, _ []string) (string, bool, error) {
	if cols, ok := r.columnRenames[table]; ok {
		if target, ok := cols[oldName]; ok {
			return target, true, nil
		}
	}
	return "", false, nil
}

func mustCollect(t *testing.T, models ...mkit.Migrator) *mkit.Schema {
	t.Helper()
	s, err := mkit.Collect(models...)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	return s
}

func TestInitRegistrationAndDSNInference(t *testing.T) {
	pg, err := mkit.DialectByName("postgres")
	if err != nil || pg.Name() != "postgres" {
		t.Fatalf("DialectByName(postgres) = %v, %v", pg, err)
	}
	pgAlias, err := mkit.DialectByName("  PostgreSQL ")
	if err != nil || pgAlias.Name() != "postgres" {
		t.Fatalf("DialectByName(PostgreSQL) = %v, %v", pgAlias, err)
	}
	fromDSN, err := mkit.DialectFromDSN("postgres://user:pass@localhost:5432/app")
	if err != nil || fromDSN.Name() != "postgres" {
		t.Fatalf("DialectFromDSN(postgres://...) = %v, %v", fromDSN, err)
	}
}

func TestPlaceholderTableExistsAndMigrationsTableDDL(t *testing.T) {
	pg := postgres.New()
	if pg.Placeholder(1) != "$1" || pg.Placeholder(4) != "$4" {
		t.Fatalf("unexpected placeholders: %q, %q", pg.Placeholder(1), pg.Placeholder(4))
	}

	q, args := pg.TableExistsQuery(mkit.DefaultMigrationsTable)
	wantQ := `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1);`
	if q != wantQ || len(args) != 1 || args[0] != mkit.DefaultMigrationsTable {
		t.Fatalf("TableExistsQuery = (%q, %v), want (%q, [%q])", q, args, wantQ, mkit.DefaultMigrationsTable)
	}

	tbl := mkit.MigrationsTableSchema(mkit.DefaultMigrationsTable)
	cl := &mkit.Changelog{
		Version: mkit.ChangelogVersion,
		Operations: []mkit.Operation{{
			Type:     mkit.OpCreateTable,
			Table:    tbl.Name,
			TableDef: tbl,
		}},
	}
	stmts, err := pg.RenderUp(cl, &mkit.Schema{Version: mkit.SchemaVersion})
	if err != nil {
		t.Fatalf("RenderUp(MigrationsTableSchema) failed: %v", err)
	}
	want := `CREATE TABLE "mkit_migrations" (` + "\n" +
		`    "version" VARCHAR(255) NOT NULL,` + "\n" +
		`    "name" VARCHAR(255) NOT NULL,` + "\n" +
		`    "checksum" VARCHAR(128) NOT NULL,` + "\n" +
		`    "applied_at" TIMESTAMPTZ NOT NULL,` + "\n" +
		`    CONSTRAINT "pk_mkit_migrations" PRIMARY KEY ("version")` + "\n" +
		`);`
	if len(stmts) != 1 || stmts[0] != want {
		t.Fatalf("RenderUp(MigrationsTableSchema) mismatch:\ngot:\n%v\nwant:\n%s", stmts, want)
	}
}

func TestQuoteIdentAndColumnTypes(t *testing.T) {
	pg := postgres.New()

	if got := pg.QuoteIdent("users"); got != `"users"` {
		t.Errorf("QuoteIdent(users) = %s", got)
	}
	if got := pg.QuoteIdent(`weird"name`); got != `"weird""name"` {
		t.Errorf("QuoteIdent(weird\"name) = %s", got)
	}

	typeTests := []struct {
		name string
		col  *mkit.Column
		want string
	}{
		{"string text", &mkit.Column{Name: "a", Type: mkit.TypeString}, "TEXT"},
		{"string varchar", &mkit.Column{Name: "a", Type: mkit.TypeString, MaxLen: 120}, "VARCHAR(120)"},
		{"int", &mkit.Column{Name: "a", Type: mkit.TypeInt}, "INTEGER"},
		{"int64", &mkit.Column{Name: "a", Type: mkit.TypeInt64}, "BIGINT"},
		{"float64", &mkit.Column{Name: "a", Type: mkit.TypeFloat64}, "DOUBLE PRECISION"},
		{"decimal", &mkit.Column{Name: "a", Type: mkit.TypeDecimal, Precision: 10, Scale: 2}, "NUMERIC(10, 2)"},
		{"bool", &mkit.Column{Name: "a", Type: mkit.TypeBool}, "BOOLEAN"},
		{"datetime", &mkit.Column{Name: "a", Type: mkit.TypeDateTime}, "TIMESTAMPTZ"},
		{"date", &mkit.Column{Name: "a", Type: mkit.TypeDate}, "DATE"},
		{"bytes", &mkit.Column{Name: "a", Type: mkit.TypeBytes}, "BYTEA"},
		{"uuid", &mkit.Column{Name: "a", Type: mkit.TypeUUID}, "UUID"},
		{"json", &mkit.Column{Name: "a", Type: mkit.TypeJSON}, "JSONB"},
		{"enum", &mkit.Column{Name: "a", Type: mkit.TypeEnum, EnumValues: []string{"x"}}, "TEXT"},
		{"custom", &mkit.Column{Name: "a", Type: mkit.TypeCustom, RawType: "INET"}, "INET"},
	}
	for _, tc := range typeTests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pg.ColumnTypeSQL(tc.col)
			if err != nil {
				t.Fatalf("ColumnTypeSQL failed: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	errCols := []*mkit.Column{
		nil,
		{Name: "a", Type: mkit.TypeString, MaxLen: -1},
		{Name: "a", Type: mkit.TypeDecimal, Precision: 0, Scale: 0},
		{Name: "a", Type: mkit.TypeCustom, RawType: " "},
		{Name: "a", Type: "unknown"},
	}
	for _, col := range errCols {
		if _, err := pg.ColumnTypeSQL(col); !errors.Is(err, mkit.ErrInvalidOperation) {
			t.Errorf("ColumnTypeSQL(%+v) err = %v, want ErrInvalidOperation", col, err)
		}
	}
}

func TestInitialCreateTableUpAndDown(t *testing.T) {
	pg := postgres.New()

	v1 := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.StringColumn("email").NotNull().Unique().MaxLen(255)
			t.EnumColumn("role", "user", "admin", "owner's").NotNull().Default("'user'")
			t.DateTimeColumn("created_at").NotNull().Default("now()")
			t.IntColumn("age").Check("age >= 0")
			t.Check("chk_users_valid", "char_length(email) > 3")
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("jobs")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.Int64Column("client_id").NotNull().Index().References("users", "id").OnDelete(mkit.Cascade).OnUpdate(mkit.NoAction)
			t.StringColumn("title").NotNull()
			t.DecimalColumn("budget", 12, 2)
			t.Unique("uq_jobs_client_title", "client_id", "title")
			t.UniqueIndex("uidx_jobs_title", "title")
		}),
	)

	cl, err := mkit.Diff(nil, v1, nil)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}

	up, err := pg.RenderUp(cl, nil)
	if err != nil {
		t.Fatalf("RenderUp failed: %v", err)
	}

	wantUp := []string{
		`CREATE TABLE "users" (` + "\n" +
			`    "id" BIGINT GENERATED BY DEFAULT AS IDENTITY NOT NULL,` + "\n" +
			`    "email" VARCHAR(255) NOT NULL CONSTRAINT "uq_users_email" UNIQUE,` + "\n" +
			`    "role" TEXT NOT NULL DEFAULT 'user' CONSTRAINT "chk_users_role_enum" CHECK ("role" IN ('user', 'admin', 'owner''s')),` + "\n" +
			`    "created_at" TIMESTAMPTZ NOT NULL DEFAULT now(),` + "\n" +
			`    "age" INTEGER CONSTRAINT "chk_users_age" CHECK (age >= 0),` + "\n" +
			`    CONSTRAINT "pk_users" PRIMARY KEY ("id"),` + "\n" +
			`    CONSTRAINT "chk_users_valid" CHECK (char_length(email) > 3)` + "\n" +
			`);`,
		`CREATE TABLE "jobs" (` + "\n" +
			`    "id" BIGINT GENERATED BY DEFAULT AS IDENTITY NOT NULL,` + "\n" +
			`    "client_id" BIGINT NOT NULL,` + "\n" +
			`    "title" TEXT NOT NULL,` + "\n" +
			`    "budget" NUMERIC(12, 2),` + "\n" +
			`    CONSTRAINT "pk_jobs" PRIMARY KEY ("id"),` + "\n" +
			`    CONSTRAINT "uq_jobs_client_title" UNIQUE ("client_id", "title"),` + "\n" +
			`    CONSTRAINT "fk_jobs_client_id" FOREIGN KEY ("client_id") REFERENCES "users" ("id") ON DELETE CASCADE ON UPDATE NO ACTION` + "\n" +
			`);`,
		`CREATE INDEX "idx_jobs_client_id" ON "jobs" ("client_id");`,
		`CREATE UNIQUE INDEX "uidx_jobs_title" ON "jobs" ("title");`,
	}

	if !slices.Equal(up, wantUp) {
		t.Fatalf("RenderUp mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(up, "\n---\n"), strings.Join(wantUp, "\n---\n"))
	}

	down, err := pg.RenderDown(cl, nil)
	if err != nil {
		t.Fatalf("RenderDown failed: %v", err)
	}

	wantDown := []string{
		`DROP INDEX "uidx_jobs_title";`,
		`DROP INDEX "idx_jobs_client_id";`,
		`DROP TABLE "jobs";`,
		`DROP TABLE "users";`,
	}
	if !slices.Equal(down, wantDown) {
		t.Fatalf("RenderDown mismatch:\ngot:  %q\nwant: %q", down, wantDown)
	}
}

func TestRenameTableAndColumnConstraintPropagation(t *testing.T) {
	pg := postgres.New()

	prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().Unique()
		t.EnumColumn("role", "user", "admin").NotNull()
		t.IntColumn("score").Check("score >= 0")
	}))
	next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("accounts")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("contact_email").NotNull().Unique()
		t.EnumColumn("role", "user", "admin").NotNull()
		t.IntColumn("score").Check("score >= 0")
	}))

	resolver := &stubResolver{
		tableRenames: map[string]string{"users": "accounts"},
		columnRenames: map[string]map[string]string{
			"accounts": {"email": "contact_email"},
		},
	}

	cl, err := mkit.Diff(prev, next, resolver)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}

	up, err := pg.RenderUp(cl, prev)
	if err != nil {
		t.Fatalf("RenderUp failed: %v", err)
	}
	wantUp := []string{
		`ALTER TABLE "users" RENAME TO "accounts";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "pk_users" TO "pk_accounts";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "uq_users_email" TO "uq_accounts_email";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "chk_users_role_enum" TO "chk_accounts_role_enum";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "chk_users_score" TO "chk_accounts_score";`,
		`ALTER TABLE "accounts" RENAME COLUMN "email" TO "contact_email";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "uq_accounts_email" TO "uq_accounts_contact_email";`,
	}
	if !slices.Equal(up, wantUp) {
		t.Fatalf("RenderUp mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(up, "\n"), strings.Join(wantUp, "\n"))
	}

	down, err := pg.RenderDown(cl, prev)
	if err != nil {
		t.Fatalf("RenderDown failed: %v", err)
	}
	wantDown := []string{
		`ALTER TABLE "accounts" RENAME CONSTRAINT "uq_accounts_contact_email" TO "uq_accounts_email";`,
		`ALTER TABLE "accounts" RENAME COLUMN "contact_email" TO "email";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "chk_accounts_score" TO "chk_users_score";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "chk_accounts_role_enum" TO "chk_users_role_enum";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "uq_accounts_email" TO "uq_users_email";`,
		`ALTER TABLE "accounts" RENAME CONSTRAINT "pk_accounts" TO "pk_users";`,
		`ALTER TABLE "accounts" RENAME TO "users";`,
	}
	if !slices.Equal(down, wantDown) {
		t.Fatalf("RenderDown mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(down, "\n"), strings.Join(wantDown, "\n"))
	}
}

func TestAlterColumnGranularity(t *testing.T) {
	pg := postgres.New()

	t.Run("toggle NotNull only does not emit TYPE", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey()
			t.StringColumn("bio")
		}))
		next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey()
			t.StringColumn("bio").NotNull()
		}))

		cl, _ := mkit.Diff(prev, next, nil)
		up, err := pg.RenderUp(cl, prev)
		if err != nil {
			t.Fatalf("RenderUp: %v", err)
		}
		if !slices.Equal(up, []string{`ALTER TABLE "users" ALTER COLUMN "bio" SET NOT NULL;`}) {
			t.Fatalf("up = %q", up)
		}

		down, err := pg.RenderDown(cl, prev)
		if err != nil {
			t.Fatalf("RenderDown: %v", err)
		}
		if !slices.Equal(down, []string{`ALTER TABLE "users" ALTER COLUMN "bio" DROP NOT NULL;`}) {
			t.Fatalf("down = %q", down)
		}
	})

	t.Run("change MaxLen only emits TYPE without USING note", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.StringColumn("code").MaxLen(16)
		}))
		next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.StringColumn("code").MaxLen(64)
		}))

		cl, _ := mkit.Diff(prev, next, nil)
		up, err := pg.RenderUp(cl, prev)
		if err != nil {
			t.Fatalf("RenderUp: %v", err)
		}
		if !slices.Equal(up, []string{`ALTER TABLE "users" ALTER COLUMN "code" TYPE VARCHAR(64);`}) {
			t.Fatalf("up = %q", up)
		}
		down, err := pg.RenderDown(cl, prev)
		if err != nil {
			t.Fatalf("RenderDown: %v", err)
		}
		if !slices.Equal(down, []string{`ALTER TABLE "users" ALTER COLUMN "code" TYPE VARCHAR(16);`}) {
			t.Fatalf("down = %q", down)
		}
	})

	t.Run("change base ColumnType drops default and check before TYPE and includes USING note", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("metrics")
			t.StringColumn("val").Default("'0'").Check("val <> ''")
		}))
		next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("metrics")
			t.IntColumn("val").NotNull().Default("0").Check("val >= 0")
		}))

		cl, _ := mkit.Diff(prev, next, nil)
		up, err := pg.RenderUp(cl, prev)
		if err != nil {
			t.Fatalf("RenderUp: %v", err)
		}
		wantUp := []string{
			`ALTER TABLE "metrics" ALTER COLUMN "val" DROP DEFAULT;`,
			`ALTER TABLE "metrics" DROP CONSTRAINT "chk_metrics_val";`,
			"-- NOTE: verify USING cast if table has existing rows\n" + `ALTER TABLE "metrics" ALTER COLUMN "val" TYPE INTEGER;`,
			`ALTER TABLE "metrics" ALTER COLUMN "val" SET DEFAULT 0;`,
			`ALTER TABLE "metrics" ALTER COLUMN "val" SET NOT NULL;`,
			`ALTER TABLE "metrics" ADD CONSTRAINT "chk_metrics_val" CHECK (val >= 0);`,
		}
		if !slices.Equal(up, wantUp) {
			t.Fatalf("up mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(up, "\n"), strings.Join(wantUp, "\n"))
		}

		down, err := pg.RenderDown(cl, prev)
		if err != nil {
			t.Fatalf("RenderDown: %v", err)
		}
		wantDown := []string{
			`ALTER TABLE "metrics" ALTER COLUMN "val" DROP DEFAULT;`,
			`ALTER TABLE "metrics" DROP CONSTRAINT "chk_metrics_val";`,
			"-- NOTE: verify USING cast if table has existing rows\n" + `ALTER TABLE "metrics" ALTER COLUMN "val" TYPE TEXT;`,
			`ALTER TABLE "metrics" ALTER COLUMN "val" SET DEFAULT '0';`,
			`ALTER TABLE "metrics" ALTER COLUMN "val" DROP NOT NULL;`,
			`ALTER TABLE "metrics" ADD CONSTRAINT "chk_metrics_val" CHECK (val <> '');`,
		}
		if !slices.Equal(down, wantDown) {
			t.Fatalf("down mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(down, "\n"), strings.Join(wantDown, "\n"))
		}
	})

	t.Run("toggle AutoIncrement and NotNull respects identity ordering", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("events")
			t.Int64Column("seq")
		}))
		next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("events")
			t.Int64Column("seq").NotNull().AutoIncrement()
		}))

		cl, _ := mkit.Diff(prev, next, nil)
		up, err := pg.RenderUp(cl, prev)
		if err != nil {
			t.Fatalf("RenderUp: %v", err)
		}
		wantUp := []string{
			`ALTER TABLE "events" ALTER COLUMN "seq" SET NOT NULL;`,
			`ALTER TABLE "events" ALTER COLUMN "seq" ADD GENERATED BY DEFAULT AS IDENTITY;`,
		}
		if !slices.Equal(up, wantUp) {
			t.Fatalf("up = %q, want %q", up, wantUp)
		}

		down, err := pg.RenderDown(cl, prev)
		if err != nil {
			t.Fatalf("RenderDown: %v", err)
		}
		wantDown := []string{
			`ALTER TABLE "events" ALTER COLUMN "seq" DROP IDENTITY IF EXISTS;`,
			`ALTER TABLE "events" ALTER COLUMN "seq" DROP NOT NULL;`,
		}
		if !slices.Equal(down, wantDown) {
			t.Fatalf("down = %q, want %q", down, wantDown)
		}
	})

	t.Run("evolve enum values and toggle unique", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("orders")
			t.EnumColumn("status", "pending", "paid").NotNull()
			t.StringColumn("ref").Unique()
		}))
		next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("orders")
			t.EnumColumn("status", "pending", "paid", "refunded").NotNull()
			t.StringColumn("ref")
		}))

		cl, _ := mkit.Diff(prev, next, nil)
		up, err := pg.RenderUp(cl, prev)
		if err != nil {
			t.Fatalf("RenderUp: %v", err)
		}
		wantUp := []string{
			`ALTER TABLE "orders" DROP CONSTRAINT "chk_orders_status_enum";`,
			`ALTER TABLE "orders" ADD CONSTRAINT "chk_orders_status_enum" CHECK ("status" IN ('pending', 'paid', 'refunded'));`,
			`ALTER TABLE "orders" DROP CONSTRAINT "uq_orders_ref";`,
		}
		if !slices.Equal(up, wantUp) {
			t.Fatalf("up mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(up, "\n"), strings.Join(wantUp, "\n"))
		}

		down, err := pg.RenderDown(cl, prev)
		if err != nil {
			t.Fatalf("RenderDown: %v", err)
		}
		wantDown := []string{
			`ALTER TABLE "orders" ADD CONSTRAINT "uq_orders_ref" UNIQUE ("ref");`,
			`ALTER TABLE "orders" DROP CONSTRAINT "chk_orders_status_enum";`,
			`ALTER TABLE "orders" ADD CONSTRAINT "chk_orders_status_enum" CHECK ("status" IN ('pending', 'paid'));`,
		}
		if !slices.Equal(down, wantDown) {
			t.Fatalf("down mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(down, "\n"), strings.Join(wantDown, "\n"))
		}
	})
}

func TestDropTableAndDropColumnRollbackWarnings(t *testing.T) {
	pg := postgres.New()

	prev := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.StringColumn("legacy_code").MaxLen(32).Default("'n/a'")
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("temp_logs")
			t.Int64Column("id").PrimaryKey()
			t.StringColumn("msg").NotNull()
			t.Index("idx_temp_logs_msg", "msg")
		}),
	)
	next := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
		}),
	)

	cl, err := mkit.Diff(prev, next, nil)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}

	up, err := pg.RenderUp(cl, prev)
	if err != nil {
		t.Fatalf("RenderUp failed: %v", err)
	}
	wantUp := []string{
		`DROP TABLE "temp_logs";`,
		`ALTER TABLE "users" DROP COLUMN "legacy_code";`,
	}
	if !slices.Equal(up, wantUp) {
		t.Fatalf("up = %q, want %q", up, wantUp)
	}

	down, err := pg.RenderDown(cl, prev)
	if err != nil {
		t.Fatalf("RenderDown failed: %v", err)
	}
	wantDown := []string{
		"-- WARNING: rolling back dropped column \"users\".\"legacy_code\" restores the schema but not previously deleted data\n" +
			`ALTER TABLE "users" ADD COLUMN "legacy_code" VARCHAR(32) DEFAULT 'n/a';`,
		"-- WARNING: rolling back dropped table \"temp_logs\" restores the schema but not previously deleted data\n" +
			`CREATE TABLE "temp_logs" (` + "\n" +
			`    "id" BIGINT NOT NULL,` + "\n" +
			`    "msg" TEXT NOT NULL,` + "\n" +
			`    CONSTRAINT "pk_temp_logs" PRIMARY KEY ("id")` + "\n" +
			`);`,
		`CREATE INDEX "idx_temp_logs_msg" ON "temp_logs" ("msg");`,
	}
	if !slices.Equal(down, wantDown) {
		t.Fatalf("down mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(down, "\n---\n"), strings.Join(wantDown, "\n---\n"))
	}
}

func TestAllConstraintOperationsUpAndDown(t *testing.T) {
	pg := postgres.New()

	prev := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey()
			t.StringColumn("email").NotNull()
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("items")
			t.Int64Column("id").PrimaryKey()
			t.Int64Column("user_id").NotNull().References("users", "id").ConstraintName("fk_items_user").OnDelete(mkit.Restrict)
			t.StringColumn("sku").NotNull()
			t.IntColumn("qty").NotNull()
			t.Unique("uq_items_sku", "sku")
			t.Check("chk_items_qty", "qty >= 0")
			t.Index("idx_items_user", "user_id")
		}),
	)

	next := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey()
			t.StringColumn("email").NotNull()
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("items")
			t.Int64Column("id").NotNull()
			t.Int64Column("user_id").NotNull().References("users", "id").ConstraintName("fk_items_user").OnDelete(mkit.Cascade)
			t.StringColumn("sku").NotNull()
			t.IntColumn("qty").NotNull()
			t.PrimaryKey("id", "sku")
			t.Unique("uq_items_sku", "user_id", "sku")
			t.Check("chk_items_qty", "qty > 0")
			t.UniqueIndex("idx_items_user", "user_id", "sku")
		}),
	)

	cl, err := mkit.Diff(prev, next, nil)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}

	up, err := pg.RenderUp(cl, prev)
	if err != nil {
		t.Fatalf("RenderUp failed: %v", err)
	}
	wantUp := []string{
		`DROP INDEX "idx_items_user";`,
		`ALTER TABLE "items" DROP CONSTRAINT "fk_items_user";`,
		`ALTER TABLE "items" DROP CONSTRAINT "uq_items_sku";`,
		`ALTER TABLE "items" DROP CONSTRAINT "chk_items_qty";`,
		`ALTER TABLE "items" DROP CONSTRAINT "pk_items";`,
		`CREATE UNIQUE INDEX "idx_items_user" ON "items" ("user_id", "sku");`,
		`ALTER TABLE "items" ADD CONSTRAINT "fk_items_user" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE;`,
		`ALTER TABLE "items" ADD CONSTRAINT "uq_items_sku" UNIQUE ("user_id", "sku");`,
		`ALTER TABLE "items" ADD CONSTRAINT "chk_items_qty" CHECK (qty > 0);`,
		`ALTER TABLE "items" ADD CONSTRAINT "pk_items" PRIMARY KEY ("id", "sku");`,
	}
	if !slices.Equal(up, wantUp) {
		t.Fatalf("up mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(up, "\n"), strings.Join(wantUp, "\n"))
	}

	down, err := pg.RenderDown(cl, prev)
	if err != nil {
		t.Fatalf("RenderDown failed: %v", err)
	}
	wantDown := []string{
		`ALTER TABLE "items" DROP CONSTRAINT "pk_items";`,
		`ALTER TABLE "items" DROP CONSTRAINT "chk_items_qty";`,
		`ALTER TABLE "items" DROP CONSTRAINT "uq_items_sku";`,
		`ALTER TABLE "items" DROP CONSTRAINT "fk_items_user";`,
		`DROP INDEX "idx_items_user";`,
		`ALTER TABLE "items" ADD CONSTRAINT "pk_items" PRIMARY KEY ("id");`,
		`ALTER TABLE "items" ADD CONSTRAINT "chk_items_qty" CHECK (qty >= 0);`,
		`ALTER TABLE "items" ADD CONSTRAINT "uq_items_sku" UNIQUE ("sku");`,
		`ALTER TABLE "items" ADD CONSTRAINT "fk_items_user" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE RESTRICT;`,
		`CREATE INDEX "idx_items_user" ON "items" ("user_id");`,
	}
	if !slices.Equal(down, wantDown) {
		t.Fatalf("down mismatch:\ngot:\n%s\n\nwant:\n%s", strings.Join(down, "\n"), strings.Join(wantDown, "\n"))
	}
}

func TestValidationErrors(t *testing.T) {
	pg := postgres.New()

	if _, err := pg.RenderUp(nil, nil); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Errorf("RenderUp(nil) err = %v, want ErrInvalidOperation", err)
	}
	if _, err := pg.RenderDown(nil, nil); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Errorf("RenderDown(nil) err = %v, want ErrInvalidOperation", err)
	}

	badCL := &mkit.Changelog{
		Version: mkit.ChangelogVersion,
		Operations: []mkit.Operation{{
			Type:  mkit.OpCreateTable,
			Table: "bad",
			TableDef: &mkit.Table{
				Name: "bad",
				Columns: []*mkit.Column{{
					Name:          "id",
					Type:          mkit.TypeInt64,
					AutoIncrement: true,
					Default:       "1",
				}},
			},
		}},
	}
	if _, err := pg.RenderUp(badCL, nil); !errors.Is(err, mkit.ErrInvalidOperation) {
		t.Errorf("AutoIncrement+Default RenderUp err = %v, want ErrInvalidOperation", err)
	}
}
