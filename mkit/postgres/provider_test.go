package postgres_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/is-adjekofori/gokit/mkit"
	"github.com/is-adjekofori/gokit/mkit/postgres"
)

// fakePGState simulates PostgreSQL tracking-table state and transactional
// commit/rollback behind a standard-library database/sql/driver.
type fakePGState struct {
	mu               sync.Mutex
	tableExists      bool
	records          []mkit.AppliedRecord
	events           []string
	failExecContains string
	failSelectErr    error

	// In-flight tx staging (applied on Commit, discarded on Rollback).
	inTx            bool
	txTableExists   bool
	txRecords       []mkit.AppliedRecord
}

type fakePGConnector struct {
	state *fakePGState
}

func (c *fakePGConnector) Connect(context.Context) (driver.Conn, error) {
	return &fakePGConn{state: c.state}, nil
}

func (c *fakePGConnector) Driver() driver.Driver { return nil }

type fakePGConn struct {
	state *fakePGState
}

func (c *fakePGConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *fakePGConn) Close() error                        { return nil }
func (c *fakePGConn) Begin() (driver.Tx, error)           { return c.BeginTx(context.Background(), driver.TxOptions{}) }

func (c *fakePGConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	s := c.state
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inTx = true
	s.txTableExists = s.tableExists
	s.txRecords = slices.Clone(s.records)
	s.events = append(s.events, "BEGIN")
	return &fakePGTx{state: s}, nil
}

func (c *fakePGConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	s := c.state
	s.mu.Lock()
	defer s.mu.Unlock()

	s.events = append(s.events, "QUERY: "+query)

	if strings.Contains(query, "information_schema.tables") {
		if len(args) != 1 || args[0].Value != "mkit_migrations" {
			return nil, fmt.Errorf("unexpected tableExists args: %+v", args)
		}
		exists := s.tableExists
		if s.inTx {
			exists = s.txTableExists
		}
		return &fakePGRows{
			cols: []string{"exists"},
			rows: [][]driver.Value{{exists}},
		}, nil
	}

	if strings.Contains(query, `FROM "mkit_migrations"`) {
		if s.failSelectErr != nil {
			return nil, s.failSelectErr
		}
		recs := s.records
		if s.inTx {
			recs = s.txRecords
		}
		rows := make([][]driver.Value, len(recs))
		for i, r := range recs {
			rows[i] = []driver.Value{r.Version, r.Name, r.Checksum, r.AppliedAt}
		}
		return &fakePGRows{
			cols: []string{"version", "name", "checksum", "applied_at"},
			rows: rows,
		}, nil
	}

	return nil, fmt.Errorf("unexpected query: %s", query)
}

func (c *fakePGConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	s := c.state
	s.mu.Lock()
	defer s.mu.Unlock()

	s.events = append(s.events, "EXEC: "+query)

	if s.failExecContains != "" && strings.Contains(query, s.failExecContains) {
		return nil, errors.New("simulated postgres execution error")
	}

	if strings.HasPrefix(query, `CREATE TABLE "mkit_migrations"`) {
		if s.inTx {
			s.txTableExists = true
		} else {
			s.tableExists = true
		}
		return driver.RowsAffected(0), nil
	}

	if strings.HasPrefix(query, `INSERT INTO "mkit_migrations"`) {
		if len(args) != 4 {
			return nil, fmt.Errorf("expected 4 INSERT args, got %d", len(args))
		}
		rec := mkit.AppliedRecord{
			Version:   args[0].Value.(string),
			Name:      args[1].Value.(string),
			Checksum:  args[2].Value.(string),
			AppliedAt: args[3].Value.(time.Time),
		}
		if s.inTx {
			s.txRecords = append(s.txRecords, rec)
		} else {
			s.records = append(s.records, rec)
		}
		return driver.RowsAffected(1), nil
	}

	if strings.HasPrefix(query, `DELETE FROM "mkit_migrations"`) {
		if len(args) != 1 {
			return nil, fmt.Errorf("expected 1 DELETE arg, got %d", len(args))
		}
		ver := args[0].Value.(string)
		if s.inTx {
			s.txRecords = slices.DeleteFunc(s.txRecords, func(r mkit.AppliedRecord) bool {
				return r.Version == ver
			})
		} else {
			s.records = slices.DeleteFunc(s.records, func(r mkit.AppliedRecord) bool {
				return r.Version == ver
			})
		}
		return driver.RowsAffected(1), nil
	}

	return driver.RowsAffected(0), nil
}

type fakePGTx struct {
	state *fakePGState
}

func (t *fakePGTx) Commit() error {
	s := t.state
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tableExists = s.txTableExists
	s.records = slices.Clone(s.txRecords)
	s.inTx = false
	s.events = append(s.events, "COMMIT")
	return nil
}

func (t *fakePGTx) Rollback() error {
	s := t.state
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inTx = false
	s.txTableExists = false
	s.txRecords = nil
	s.events = append(s.events, "ROLLBACK")
	return nil
}

type fakePGRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *fakePGRows) Columns() []string { return r.cols }
func (r *fakePGRows) Close() error      { return nil }
func (r *fakePGRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func openFakePGDB(t *testing.T) (*sql.DB, *fakePGState) {
	t.Helper()
	state := &fakePGState{}
	db := sql.OpenDB(&fakePGConnector{state: state})
	t.Cleanup(func() { _ = db.Close() })
	return db, state
}

func TestNewProvider_NilDB(t *testing.T) {
	if _, err := postgres.NewProvider(nil); err == nil {
		t.Fatal("expected error for nil *sql.DB")
	}
}

func TestProvider_LoadAppliedLazyBootstrapApplyUpDownAndRollback(t *testing.T) {
	ctx := context.Background()
	db, state := openFakePGDB(t)

	provider, err := postgres.NewProvider(db)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	if provider.Name() != "postgres" {
		t.Fatalf("Name() = %q, want postgres", provider.Name())
	}

	// 1. Fresh DB: LoadApplied checks information_schema, returns nil without any DDL.
	recs, err := provider.LoadApplied(ctx)
	if err != nil || len(recs) != 0 {
		t.Fatalf("LoadApplied(fresh) = (%+v, %v), want empty", recs, err)
	}
	if state.tableExists {
		t.Fatal("LoadApplied must not create mkit_migrations")
	}

	v1Schema := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().MaxLen(255)
	}))
	cl1, err := mkit.Diff(nil, v1Schema, nil)
	if err != nil {
		t.Fatalf("Diff v1: %v", err)
	}

	// 2. Failure during first ApplyUp rolls back BOTH user DDL and tracking-table creation!
	state.failExecContains = `CREATE TABLE "users"`
	_, err = provider.ApplyUp(ctx, cl1, &mkit.Schema{Version: mkit.SchemaVersion}, mkit.AppliedRecord{
		Version:  "0001",
		Name:     "init",
		Checksum: "abc",
	})
	if !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("ApplyUp(failed) = %v, want ErrMigrationFailed", err)
	}
	if state.tableExists || len(state.records) != 0 {
		t.Fatalf("expected atomic rollback on failure: tableExists=%v records=%+v", state.tableExists, state.records)
	}
	state.failExecContains = ""
	state.events = nil

	// 3. First ApplyUp lazily creates mkit_migrations, runs CREATE TABLE "users", inserts 0001, and commits.
	appliedAt := time.Date(2026, 12, 25, 1, 2, 3, 0, time.UTC)
	stmts, err := provider.ApplyUp(ctx, cl1, &mkit.Schema{Version: mkit.SchemaVersion}, mkit.AppliedRecord{
		Version:   "0001",
		Name:      "init",
		Checksum:  "sha256-0001",
		AppliedAt: appliedAt,
	})
	if err != nil {
		t.Fatalf("ApplyUp(0001) failed: %v", err)
	}
	if len(stmts) != 1 || !strings.Contains(stmts[0], `CREATE TABLE "users"`) {
		t.Fatalf("ApplyUp statements should only contain changelog DDL, got: %v", stmts)
	}
	if !state.tableExists || len(state.records) != 1 {
		t.Fatalf("expected tracking table + 1 record, got tableExists=%v records=%+v", state.tableExists, state.records)
	}
	joinedEvents := strings.Join(state.events, "\n")
	if !strings.Contains(joinedEvents, `CREATE TABLE "mkit_migrations"`) ||
		!strings.Contains(joinedEvents, `"version" VARCHAR(255) NOT NULL`) ||
		!strings.Contains(joinedEvents, `"checksum" VARCHAR(128) NOT NULL`) ||
		!strings.Contains(joinedEvents, `"applied_at" TIMESTAMPTZ NOT NULL`) ||
		!strings.Contains(joinedEvents, `INSERT INTO "mkit_migrations" ("version", "name", "checksum", "applied_at") VALUES ($1, $2, $3, $4)`) ||
		!strings.Contains(joinedEvents, "COMMIT") {
		t.Fatalf("unexpected SQL trace on first ApplyUp:\n%s", joinedEvents)
	}

	// 4. LoadApplied now reads the persisted record back.
	recs, err = provider.LoadApplied(ctx)
	if err != nil || len(recs) != 1 || recs[0].Version != "0001" || recs[0].Checksum != "sha256-0001" || !recs[0].AppliedAt.Equal(appliedAt) {
		t.Fatalf("LoadApplied = (%+v, %v)", recs, err)
	}

	// 5. Second ApplyUp MUST NOT recreate mkit_migrations.
	v2Schema := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().MaxLen(255)
		t.StringColumn("bio")
	}))
	cl2, err := mkit.Diff(v1Schema, v2Schema, nil)
	if err != nil {
		t.Fatalf("Diff v2: %v", err)
	}
	state.events = nil
	stmts2, err := provider.ApplyUp(ctx, cl2, v1Schema, mkit.AppliedRecord{
		Version:  "0002",
		Name:     "add_bio",
		Checksum: "sha256-0002",
	})
	if err != nil {
		t.Fatalf("ApplyUp(0002) failed: %v", err)
	}
	if len(stmts2) != 1 || !strings.Contains(stmts2[0], `ALTER TABLE "users" ADD COLUMN "bio" TEXT;`) {
		t.Fatalf("unexpected v2 stmts: %v", stmts2)
	}
	if strings.Contains(strings.Join(state.events, "\n"), `CREATE TABLE "mkit_migrations"`) {
		t.Fatalf("second ApplyUp must not recreate mkit_migrations:\n%s", strings.Join(state.events, "\n"))
	}

	// 6. ApplyDown rolls back 0002 and deletes its tracking row inside one tx.
	state.events = nil
	downStmts, err := provider.ApplyDown(ctx, cl2, v1Schema, "0002")
	if err != nil {
		t.Fatalf("ApplyDown(0002) failed: %v", err)
	}
	if len(downStmts) != 1 || !strings.Contains(downStmts[0], `ALTER TABLE "users" DROP COLUMN "bio";`) {
		t.Fatalf("unexpected ApplyDown stmts: %v", downStmts)
	}
	if len(state.records) != 1 || state.records[0].Version != "0001" {
		t.Fatalf("expected only 0001 remaining after ApplyDown, got %+v", state.records)
	}
	downTrace := strings.Join(state.events, "\n")
	if !strings.Contains(downTrace, `DELETE FROM "mkit_migrations" WHERE "version" = $1`) || !strings.Contains(downTrace, "COMMIT") {
		t.Fatalf("unexpected ApplyDown trace:\n%s", downTrace)
	}

	// 7. Corrupt tracking table / query failure surfaces ErrMigrationFailed without masking.
	state.failSelectErr = errors.New("column checksum does not exist")
	if _, err := provider.LoadApplied(ctx); !errors.Is(err, mkit.ErrMigrationFailed) {
		t.Fatalf("LoadApplied(query err) = %v, want ErrMigrationFailed", err)
	}
}
