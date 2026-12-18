package mkit_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
)

type renameCall struct {
	kind       string // "table" or "column"
	table      string
	oldName    string
	candidates []string
}

type stubResolver struct {
	tableRenames  map[string]string            // oldTable -> newTable
	columnRenames map[string]map[string]string // table -> oldCol -> newCol
	tableErr      error
	columnErr     error
	calls         []renameCall
}

func (r *stubResolver) ResolveTableRename(oldName string, candidates []string) (string, bool, error) {
	r.calls = append(r.calls, renameCall{
		kind:       "table",
		oldName:    oldName,
		candidates: slices.Clone(candidates),
	})
	if r.tableErr != nil {
		return "", false, r.tableErr
	}
	if target, ok := r.tableRenames[oldName]; ok {
		return target, true, nil
	}
	return "", false, nil
}

func (r *stubResolver) ResolveColumnRename(table, oldName string, candidates []string) (string, bool, error) {
	r.calls = append(r.calls, renameCall{
		kind:       "column",
		table:      table,
		oldName:    oldName,
		candidates: slices.Clone(candidates),
	})
	if r.columnErr != nil {
		return "", false, r.columnErr
	}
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

func assertDiffRoundTrip(t *testing.T, prev, next *mkit.Schema, resolver mkit.RenameResolver) *mkit.Changelog {
	t.Helper()
	cl, err := mkit.Diff(prev, next, resolver)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}
	got, err := mkit.Apply(prev, cl)
	if err != nil {
		t.Fatalf("Apply failed on Diff output: %v\nops: %+v", err, cl.Operations)
	}
	if !got.Equal(next) {
		t.Fatalf("Apply(prev, Diff(prev, next)) != next\ngot:  %+v\nwant: %+v", got, next)
	}
	return cl
}

func TestDiff_InitialSchemaAndNoChanges(t *testing.T) {
	v1 := mustCollect(t, sampleInvoice{}, &sampleJob{}, sampleUser{})

	cl := assertDiffRoundTrip(t, nil, v1, nil)
	if cl.Version != mkit.ChangelogVersion {
		t.Fatalf("Changelog.Version = %d, want %d", cl.Version, mkit.ChangelogVersion)
	}

	// Verify CreateTable ops appear in topological parent-first order (users -> jobs -> invoices),
	// followed by explicit CreateIndex ops.
	var createdTables []string
	var createdIndexes []string
	for _, op := range cl.Operations {
		switch op.Type {
		case mkit.OpCreateTable:
			if len(op.TableDef.Indexes) != 0 {
				t.Errorf("CreateTable %q should emit indexes as separate CreateIndex ops", op.Table)
			}
			createdTables = append(createdTables, op.Table)
		case mkit.OpCreateIndex:
			createdIndexes = append(createdIndexes, op.Index.Name)
		default:
			t.Errorf("unexpected op in initial migration: %s", op.Type)
		}
	}
	if !slices.Equal(createdTables, []string{"users", "jobs", "invoices"}) {
		t.Fatalf("CreateTable order = %v, want [users jobs invoices]", createdTables)
	}
	if len(createdIndexes) != 3 {
		t.Fatalf("CreateIndex count = %d, want 3 (%v)", len(createdIndexes), createdIndexes)
	}

	// Diffing identical schemas (even with reordered columns) returns ErrNoChanges.
	if _, err := mkit.Diff(v1, v1, nil); !errors.Is(err, mkit.ErrNoChanges) {
		t.Fatalf("identical schema Diff err = %v, want ErrNoChanges", err)
	}
	if _, err := mkit.Diff(nil, nil, nil); !errors.Is(err, mkit.ErrNoChanges) {
		t.Fatalf("empty schema Diff err = %v, want ErrNoChanges", err)
	}
}

func TestDiff_ColumnReorderingProducesNoChanges(t *testing.T) {
	v1 := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("email").NotNull()
		t.StringColumn("name")
	}))
	v2 := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("name")
		t.StringColumn("email").NotNull()
	}))

	if _, err := mkit.Diff(v1, v2, nil); !errors.Is(err, mkit.ErrNoChanges) {
		t.Fatalf("reordered columns Diff err = %v, want ErrNoChanges", err)
	}
}

func TestDiff_DefensiveRename_AddedLargerThanRemoved(t *testing.T) {
	// User's exact example: 2 columns renamed + 3 columns added
	// => removed set K has 2 items, unknown/added set U has 5 items (|U| > |K|).
	prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("old_a")
		t.StringColumn("old_b")
	}))
	next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("new_a")
		t.StringColumn("new_b")
		t.StringColumn("added_1")
		t.StringColumn("added_2")
		t.StringColumn("added_3")
	}))

	resolver := &stubResolver{
		columnRenames: map[string]map[string]string{
			"users": {
				"old_a": "new_a",
				"old_b": "new_b",
			},
		},
	}

	cl := assertDiffRoundTrip(t, prev, next, resolver)

	// Resolver should have been prompted exactly twice, and the second prompt
	// should NOT offer "new_a" anymore because it was already claimed.
	if len(resolver.calls) != 2 {
		t.Fatalf("resolver prompt count = %d, want 2", len(resolver.calls))
	}
	if len(resolver.calls[0].candidates) != 5 {
		t.Errorf("prompt 1 candidates = %v, want 5 items", resolver.calls[0].candidates)
	}
	if len(resolver.calls[1].candidates) != 4 || slices.Contains(resolver.calls[1].candidates, "new_a") {
		t.Errorf("prompt 2 candidates = %v, expected new_a removed (4 items)", resolver.calls[1].candidates)
	}

	var renames, adds, drops int
	for _, op := range cl.Operations {
		switch op.Type {
		case mkit.OpRenameColumn:
			renames++
		case mkit.OpAddColumn:
			adds++
		case mkit.OpDropColumn:
			drops++
		}
	}
	if renames != 2 || adds != 3 || drops != 0 {
		t.Fatalf("ops counts: renames=%d adds=%d drops=%d, want 2/3/0", renames, adds, drops)
	}
}

func TestDiff_DefensiveRename_AddedSmallerThanRemoved_ShortCircuits(t *testing.T) {
	// |U| < |K|: 3 columns dropped + 1 column renamed (removed=4, added=1).
	// When the first removed column ("a") claims the only candidate ("renamed_a"),
	// remaining removed columns ("b", "c", "d") must automatically become drops
	// with NO further resolver prompts.
	prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("a")
		t.StringColumn("b")
		t.StringColumn("c")
		t.StringColumn("d")
	}))
	next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("renamed_a")
	}))

	resolver := &stubResolver{
		columnRenames: map[string]map[string]string{
			"users": {"a": "renamed_a"},
		},
	}

	cl := assertDiffRoundTrip(t, prev, next, resolver)

	if len(resolver.calls) != 1 {
		t.Fatalf("expected short-circuit after 1 prompt when candidates empty, got %d prompts", len(resolver.calls))
	}

	var renames []string
	var drops []string
	for _, op := range cl.Operations {
		switch op.Type {
		case mkit.OpRenameColumn:
			renames = append(renames, op.From+"->"+op.To)
		case mkit.OpDropColumn:
			drops = append(drops, op.ColumnName)
		default:
			t.Errorf("unexpected op: %+v", op)
		}
	}
	if !slices.Equal(renames, []string{"a->renamed_a"}) {
		t.Errorf("renames = %v, want [a->renamed_a]", renames)
	}
	if !slices.Equal(drops, []string{"b", "c", "d"}) {
		t.Errorf("drops = %v, want [b c d]", drops)
	}
}

func TestDiff_DefensiveRename_EqualCardinality_MixedDropAndRename(t *testing.T) {
	// |U| == |K| == 2: one renamed, one dropped + one newly added.
	prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("bio")
		t.StringColumn("legacy")
	}))
	next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("about").NotNull() // renamed AND altered to NotNull!
		t.StringColumn("website")
	}))

	resolver := &stubResolver{
		columnRenames: map[string]map[string]string{
			"users": {"bio": "about"},
		},
	}

	cl := assertDiffRoundTrip(t, prev, next, resolver)

	var opTypes []mkit.OperationType
	for _, op := range cl.Operations {
		opTypes = append(opTypes, op.Type)
	}
	wantTypes := []mkit.OperationType{
		mkit.OpRenameColumn, // bio -> about
		mkit.OpAddColumn,    // website
		mkit.OpAlterColumn,  // about: NotNull=true
		mkit.OpDropColumn,   // legacy
	}
	if !slices.Equal(opTypes, wantTypes) {
		t.Fatalf("opTypes = %v, want %v", opTypes, wantTypes)
	}
}

func TestDiff_TableRenamePreservesIncomingFKAndAppliesInnerChanges(t *testing.T) {
	prev := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.StringColumn("bio")
			t.Index("idx_users_bio", "bio")
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("jobs")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.Int64Column("owner_id").NotNull().References("users", "id").ConstraintName("fk_jobs_owner").OnDelete(mkit.Cascade)
		}),
	)

	next := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("accounts")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.StringColumn("about").NotNull()
			t.Index("idx_accounts_about", "about")
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("jobs")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.Int64Column("owner_id").NotNull().References("accounts", "id").ConstraintName("fk_jobs_owner").OnDelete(mkit.Cascade)
		}),
	)

	resolver := &stubResolver{
		tableRenames: map[string]string{"users": "accounts"},
		columnRenames: map[string]map[string]string{
			"accounts": {"bio": "about"},
		},
	}

	cl := assertDiffRoundTrip(t, prev, next, resolver)

	// Because fk_jobs_owner kept the same name and follows users -> accounts,
	// there should be NO DropForeignKey or AddForeignKey churn.
	for _, op := range cl.Operations {
		if op.Type == mkit.OpDropForeignKey || op.Type == mkit.OpAddForeignKey {
			t.Errorf("unexpected FK churn on table rename: %+v", op)
		}
	}
}

func TestDiff_NilResolverDefaultsToDropAndAdd(t *testing.T) {
	prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("old_tbl")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("a")
	}))
	next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("new_tbl")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("b")
	}))

	cl := assertDiffRoundTrip(t, prev, next, nil)

	var types []mkit.OperationType
	for _, op := range cl.Operations {
		types = append(types, op.Type)
	}
	want := []mkit.OperationType{mkit.OpDropTable, mkit.OpCreateTable}
	if !slices.Equal(types, want) {
		t.Fatalf("op types = %v, want %v", types, want)
	}
}

func TestDiff_ResolverErrors(t *testing.T) {
	prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("old_col")
	}))
	next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey()
		t.StringColumn("new_col")
	}))

	t.Run("invalid column candidate", func(t *testing.T) {
		res := &stubResolver{
			columnRenames: map[string]map[string]string{
				"users": {"old_col": "bogus_col"},
			},
		}
		_, err := mkit.Diff(prev, next, res)
		if !errors.Is(err, mkit.ErrInvalidOperation) {
			t.Fatalf("err = %v, want ErrInvalidOperation", err)
		}
	})

	t.Run("resolver cancellation error propagates", func(t *testing.T) {
		cancelErr := errors.New("user aborted prompt")
		res := &stubResolver{columnErr: cancelErr}
		_, err := mkit.Diff(prev, next, res)
		if !errors.Is(err, cancelErr) {
			t.Fatalf("err = %v, want %v", err, cancelErr)
		}
	})

	t.Run("invalid table candidate", func(t *testing.T) {
		nextTbl := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("accounts")
			t.Int64Column("id").PrimaryKey()
		}))
		res := &stubResolver{
			tableRenames: map[string]string{"users": "not_a_candidate"},
		}
		_, err := mkit.Diff(prev, nextTbl, res)
		if !errors.Is(err, mkit.ErrInvalidOperation) {
			t.Fatalf("err = %v, want ErrInvalidOperation", err)
		}
	})
}

func TestDiff_ComplexOrderingEdgeCases(t *testing.T) {
	t.Run("drop child and parent tables in reverse topological order", func(t *testing.T) {
		prev := mustCollect(t, sampleInvoice{}, &sampleJob{}, sampleUser{})
		cl := assertDiffRoundTrip(t, prev, nil, nil)

		var dropped []string
		for _, op := range cl.Operations {
			if op.Type == mkit.OpDropTable {
				dropped = append(dropped, op.Table)
			}
		}
		want := []string{"invoices", "jobs", "users"}
		if !slices.Equal(dropped, want) {
			t.Fatalf("DropTable order = %v, want %v", dropped, want)
		}
	})

	t.Run("new table references newly-added column on existing table AND existing table adds FK to new table", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey()
		}))
		next := mustCollect(t,
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.Int64Column("id").PrimaryKey()
				t.UUIDColumn("ext_id").NotNull().Unique()
				t.Int64Column("org_id").References("orgs", "id").OnDelete(mkit.SetNull)
			}),
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("orgs")
				t.Int64Column("id").PrimaryKey()
			}),
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("profiles")
				t.Int64Column("id").PrimaryKey()
				t.UUIDColumn("user_ext_id").NotNull().References("users", "ext_id").OnDelete(mkit.Cascade)
			}),
		)

		assertDiffRoundTrip(t, prev, next, nil)
	})

	t.Run("primary key swap and nullability flip", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("items")
			t.Int64Column("id").PrimaryKey()
			t.StringColumn("sku")
		}))
		next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("items")
			t.Int64Column("id") // no longer PK, now nullable
			t.StringColumn("sku").PrimaryKey()
		}))

		assertDiffRoundTrip(t, prev, next, nil)
	})

	t.Run("retarget FK from dropped table to new table and reuse index name", func(t *testing.T) {
		prev := mustCollect(t,
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("old_owners")
				t.Int64Column("id").PrimaryKey()
				t.StringColumn("code")
				t.Index("idx_shared", "code")
			}),
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("items")
				t.Int64Column("id").PrimaryKey()
				t.Int64Column("owner_id").References("old_owners", "id").ConstraintName("fk_item_owner")
			}),
		)
		next := mustCollect(t,
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("new_owners")
				t.Int64Column("id").PrimaryKey()
				t.StringColumn("code")
				t.Index("idx_shared", "code")
			}),
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("items")
				t.Int64Column("id").PrimaryKey()
				t.Int64Column("owner_id").References("new_owners", "id").ConstraintName("fk_item_owner")
			}),
		)

		assertDiffRoundTrip(t, prev, next, nil)
	})

	t.Run("rename table while dropping FK to dropped parent table", func(t *testing.T) {
		prev := mustCollect(t,
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("users")
				t.Int64Column("id").PrimaryKey()
			}),
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("jobs")
				t.Int64Column("id").PrimaryKey()
				t.Int64Column("user_id").References("users", "id")
				t.StringColumn("title").NotNull()
			}),
		)
		next := mustCollect(t,
			migratorFunc(func(t *mkit.TableBuilder) {
				t.TableName("tasks")
				t.Int64Column("id").PrimaryKey()
				t.StringColumn("title").NotNull()
			}),
		)

		resolver := &stubResolver{
			tableRenames: map[string]string{"jobs": "tasks"},
		}
		assertDiffRoundTrip(t, prev, next, resolver)
	})

	t.Run("alter all column attributes, uniques, checks, and indexes", func(t *testing.T) {
		prev := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("products")
			t.Int64Column("id").PrimaryKey()
			t.StringColumn("code").MaxLen(16)
			t.DecimalColumn("price", 8, 2).Default("0")
			t.EnumColumn("status", "draft", "live")
			t.Unique("uq_prod_code", "code")
			t.Check("chk_price", "price >= 0")
			t.Index("idx_prod_status", "status")
		}))
		next := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("products")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.StringColumn("code").NotNull().Unique().MaxLen(64)
			t.DecimalColumn("price", 12, 2).NotNull().Default("1.00").Check("price > 0")
			t.EnumColumn("status", "draft", "live", "archived").NotNull()
			t.Unique("uq_prod_code", "code", "status")
			t.Check("chk_price", "price > 0")
			t.UniqueIndex("idx_prod_status", "status", "code")
		}))

		cl := assertDiffRoundTrip(t, prev, next, nil)
		// Verify we didn't drop/recreate the table.
		for _, op := range cl.Operations {
			if op.Type == mkit.OpDropTable || op.Type == mkit.OpCreateTable {
				t.Fatalf("unexpected table recreate op: %+v", op)
			}
		}
		if len(cl.Operations) == 0 {
			t.Fatal("expected operations")
		}
		// Spot check no error messages in schema equality.
		if prev.Equal(next) {
			t.Fatal("prev and next should not be equal")
		}
	})
}

func TestDiff_MultiStepReplayCycle(t *testing.T) {
	// Simulate the real mkit lifecycle:
	// Replay(past...) -> prev; Collect(models...) -> next; Diff -> clN; append clN!
	v1 := mustCollect(t, migratorFunc(func(t *mkit.TableBuilder) {
		t.TableName("users")
		t.Int64Column("id").PrimaryKey().AutoIncrement()
		t.StringColumn("email").NotNull().Unique()
		t.StringColumn("bio")
	}))

	v2 := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("users")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.StringColumn("email").NotNull().Unique().MaxLen(255)
			t.StringColumn("about").NotNull().Default("''")
			t.DateTimeColumn("created_at").NotNull().Default("now()")
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("posts")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.Int64Column("author_id").NotNull().Index().References("users", "id").OnDelete(mkit.Cascade)
			t.StringColumn("title").NotNull()
		}),
	)

	v3 := mustCollect(t,
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("accounts")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.StringColumn("email").NotNull().Unique().MaxLen(255)
			t.StringColumn("about").NotNull().Default("''")
			t.DateTimeColumn("created_at").NotNull().Default("now()")
		}),
		migratorFunc(func(t *mkit.TableBuilder) {
			t.TableName("posts")
			t.Int64Column("id").PrimaryKey().AutoIncrement()
			t.Int64Column("author_id").NotNull().Index().References("accounts", "id").OnDelete(mkit.Cascade)
			t.StringColumn("headline").NotNull()
			t.EnumColumn("state", "draft", "published").NotNull().Default("'draft'")
		}),
	)

	var history []*mkit.Changelog

	// Migration 1: empty -> v1
	prev, err := mkit.Replay(history...)
	if err != nil {
		t.Fatalf("Replay empty: %v", err)
	}
	cl1, err := mkit.Diff(prev, v1, nil)
	if err != nil {
		t.Fatalf("Diff v1: %v", err)
	}
	cl1.Name = "0001_init"
	history = append(history, cl1)

	// Migration 2: Replay(cl1) -> v2 (bio renamed to about)
	prev, err = mkit.Replay(history...)
	if err != nil {
		t.Fatalf("Replay v1: %v", err)
	}
	if !prev.Equal(v1) {
		t.Fatal("Replay(cl1) != v1")
	}
	cl2, err := mkit.Diff(prev, v2, &stubResolver{
		columnRenames: map[string]map[string]string{
			"users": {"bio": "about"},
		},
	})
	if err != nil {
		t.Fatalf("Diff v2: %v", err)
	}
	cl2.Name = "0002_add_posts_and_rename_bio"
	history = append(history, cl2)

	// Migration 3: Replay(cl1, cl2) -> v3 (users -> accounts, posts.title -> posts.headline)
	prev, err = mkit.Replay(history...)
	if err != nil {
		t.Fatalf("Replay v2: %v", err)
	}
	if !prev.Equal(v2) {
		t.Fatal("Replay(cl1, cl2) != v2")
	}
	cl3, err := mkit.Diff(prev, v3, &stubResolver{
		tableRenames: map[string]string{"users": "accounts"},
		columnRenames: map[string]map[string]string{
			"posts": {"title": "headline"},
		},
	})
	if err != nil {
		t.Fatalf("Diff v3: %v", err)
	}
	cl3.Name = "0003_rename_users_and_headline"
	history = append(history, cl3)

	// Final replay matches v3 cleanly, and re-diffing yields ErrNoChanges.
	finalSchema, err := mkit.Replay(history...)
	if err != nil {
		t.Fatalf("Replay v3: %v", err)
	}
	if !finalSchema.Equal(v3) {
		t.Fatalf("final replayed schema != v3")
	}
	if _, err := mkit.Diff(finalSchema, v3, nil); !errors.Is(err, mkit.ErrNoChanges) {
		t.Fatalf("post-replay Diff err = %v, want ErrNoChanges", err)
	}

	// Ensure changelog name is surfaced if a later hand-edited op fails in Replay.
	badCL := &mkit.Changelog{
		Version: mkit.ChangelogVersion,
		Name:    "0004_hand_edited",
		Operations: []mkit.Operation{
			{Type: mkit.OpDropColumn, Table: "accounts", ColumnName: "typo_col"},
		},
	}
	_, err = mkit.Replay(append(history, badCL)...)
	if !errors.Is(err, mkit.ErrInvalidOperation) || !strings.Contains(err.Error(), "0004_hand_edited") {
		t.Fatalf("expected wrapped ErrInvalidOperation mentioning changelog name, got %v", err)
	}
}
