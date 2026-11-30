package rkit_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/is-adjekofori/gokit/ckit"
	"github.com/is-adjekofori/gokit/ekit"
	"github.com/is-adjekofori/gokit/rkit"

	"github.com/jmoiron/sqlx"
	_ "github.com/mattn/go-sqlite3"
)

type TestUser struct {
	ID    int64  `db:"user_id"`
	Name  string `db:"username"`
	Email string `db:"email"`
}

type TestUserJoined struct {
	ID        int64   `db:"user_id"`
	Name      string  `db:"username"`
	Email     string  `db:"email"`
	Specialty *string `db:"specialty"`
	City      *string `db:"city"`
}

func setupTestDB(t *testing.T) (*sqlx.DB, func()) {
	t.Helper()
	oldDriver := rkit.DefaultDriverName
	rkit.DefaultDriverName = "sqlite3"

	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("failed to open sqlite3 db: %v", err)
	}

	dbx := sqlx.NewDb(db, "sqlite3")

	schema := `
	CREATE TABLE users (
		user_id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL,
		email TEXT NOT NULL UNIQUE
	);

	CREATE TABLE profiles (
		user_id INTEGER PRIMARY KEY,
		specialty TEXT NOT NULL
	);

	CREATE TABLE locations (
		user_id INTEGER PRIMARY KEY,
		city TEXT NOT NULL
	);

	INSERT INTO users (username, email) VALUES ('alice', 'alice@test.com');
	INSERT INTO users (username, email) VALUES ('bob', 'bob@test.com');
	INSERT INTO users (username, email) VALUES ('charlie', 'charlie@test.com');

	INSERT INTO profiles (user_id, specialty) VALUES (1, 'Carpentry');
	INSERT INTO profiles (user_id, specialty) VALUES (2, 'Plumbing');

	INSERT INTO locations (user_id, city) VALUES (1, 'Accra');
	`
	if _, err := dbx.Exec(schema); err != nil {
		t.Fatalf("failed to create test schema: %v", err)
	}

	cleanup := func() {
		rkit.DefaultDriverName = oldDriver
		dbx.Close()
	}

	return dbx, cleanup
}

type txWrapper struct {
	*sqlx.Tx
}

func (t txWrapper) NamedQueryContext(ctx context.Context, query string, arg interface{}) (*sqlx.Rows, error) {
	return t.Tx.NamedQuery(query, arg)
}

func txDBTX(tx *sqlx.Tx) rkit.DBTXx {
	return txWrapper{Tx: tx}
}

// ============================================================================
// 1. GetFromStore Tests
// ============================================================================

func TestGetFromStore(t *testing.T) {
	dbx, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	t.Run("Basic Retrieval without Cache", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 1)

		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}

		var u TestUser
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.ID != 1 || u.Name != "alice" || u.Email != "alice@test.com" {
			t.Errorf("unexpected user: %+v", u)
		}
	})

	t.Run("Nil Filter defaults to all rows and returns first", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: nil,
		}

		var u TestUser
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.ID != 1 {
			t.Errorf("expected first user (ID 1), got %d", u.ID)
		}
	})

	t.Run("Cache Hit returns cached object without DB query", func(t *testing.T) {
		cache := ckit.NewMockCache()
		cacheKey := "user:999"
		cachedUser := TestUser{ID: 999, Name: "cached_ghost", Email: "ghost@test.com"}
		_ = cache.Set(ctx, cacheKey, &cachedUser)

		opt := &rkit.QueryOption{
			Table:     "users",
			Fields:    []rkit.ColumnName{"user_id", "username", "email"},
			CacheKeys: []string{cacheKey},
		}

		var u TestUser
		err := rkit.GetFromStore(ctx, dbx, cache, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error on cache hit: %v", err)
		}
		if u.ID != 999 || u.Name != "cached_ghost" {
			t.Errorf("expected cached user, got %+v", u)
		}
	})

	t.Run("Cache Miss queries DB and populates cache via defer", func(t *testing.T) {
		cache := ckit.NewMockCache()
		cacheKey := "user:1"

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 1)

		opt := &rkit.QueryOption{
			Table:     "users",
			Fields:    []rkit.ColumnName{"user_id", "username", "email"},
			Filter:    &filter,
			CacheKeys: []string{cacheKey},
		}

		var u TestUser
		err := rkit.GetFromStore(ctx, dbx, cache, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.Name != "alice" {
			t.Errorf("expected alice, got %s", u.Name)
		}

		if !cache.HasKey(cacheKey) {
			t.Errorf("expected cache key %q to be populated after cache miss", cacheKey)
		}

		var cached TestUser
		if err := cache.Get(ctx, cacheKey, &cached); err != nil {
			t.Fatalf("failed to read from cache: %v", err)
		}
		if cached.ID != 1 || cached.Name != "alice" {
			t.Errorf("cached object mismatch: %+v", cached)
		}
	})

	t.Run("Record Not Found returns ErrNotFound", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 88888)

		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}

		var u TestUser
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err == nil {
			t.Fatal("expected error for non-existent row, got nil")
		}
		if !ekit.Is(err, ekit.ErrNotFound) {
			t.Errorf("expected ekit.ErrNotFound, got %v", err)
		}
	})

	t.Run("Database Error returns ErrInternal", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Table:  "non_existent_table",
			Fields: []rkit.ColumnName{"col1"},
		}

		var u TestUser
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err == nil {
			t.Fatal("expected error for non-existent table, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ekit.ErrInternal, got %v", err)
		}
	})

	t.Run("Single Left Join - matched row", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WhereEqual("u.user_id", 1)

		opt := &rkit.QueryOption{
			Table: "users u",
			Fields: []rkit.ColumnName{
				"u.user_id", "u.username", "u.email", "p.specialty",
			},
			Filter: &filter,
			Join: &rkit.Join{
				Table:   "profiles p",
				Columns: [2]rkit.ColumnName{"u.user_id", "p.user_id"},
			},
		}

		var u TestUserJoined
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.Specialty == nil || *u.Specialty != "Carpentry" {
			t.Errorf("expected specialty 'Carpentry', got %v", u.Specialty)
		}
	})

	t.Run("Single Left Join - unmatched row preserves base entity with nil join fields", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WhereEqual("u.user_id", 3) // user 3 has no profile

		opt := &rkit.QueryOption{
			Table: "users u",
			Fields: []rkit.ColumnName{
				"u.user_id", "u.username", "u.email", "p.specialty",
			},
			Filter: &filter,
			Join: &rkit.Join{
				Table:   "profiles p",
				Columns: [2]rkit.ColumnName{"u.user_id", "p.user_id"},
			},
		}

		var u TestUserJoined
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.ID != 3 || u.Name != "charlie" {
			t.Errorf("expected charlie (id 3), got %+v", u)
		}
		if u.Specialty != nil {
			t.Errorf("expected nil specialty, got %v", *u.Specialty)
		}
	})

	t.Run("Multiple Left Joins via Joins slice", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WhereEqual("u.user_id", 1)

		opt := &rkit.QueryOption{
			Table: "users u",
			Fields: []rkit.ColumnName{
				"u.user_id", "u.username", "u.email", "p.specialty", "l.city",
			},
			Filter: &filter,
			Joins: []rkit.Join{
				{
					Table:   "profiles p",
					Columns: [2]rkit.ColumnName{"u.user_id", "p.user_id"},
				},
				{
					Table:   "locations l",
					Columns: [2]rkit.ColumnName{"u.user_id", "l.user_id"},
				},
			},
		}

		var u TestUserJoined
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.Specialty == nil || *u.Specialty != "Carpentry" {
			t.Errorf("expected specialty 'Carpentry', got %v", u.Specialty)
		}
		if u.City == nil || *u.City != "Accra" {
			t.Errorf("expected city 'Accra', got %v", u.City)
		}
	})

	t.Run("Combined Join and Joins fields", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WhereEqual("u.user_id", 1)

		opt := &rkit.QueryOption{
			Table: "users u",
			Fields: []rkit.ColumnName{
				"u.user_id", "u.username", "u.email", "p.specialty", "l.city",
			},
			Filter: &filter,
			Join: &rkit.Join{
				Table:   "profiles p",
				Columns: [2]rkit.ColumnName{"u.user_id", "p.user_id"},
			},
			Joins: []rkit.Join{
				{
					Table:   "locations l",
					Columns: [2]rkit.ColumnName{"u.user_id", "l.user_id"},
				},
			},
		}

		var u TestUserJoined
		err := rkit.GetFromStore(ctx, dbx, nil, &u, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.City == nil || *u.City != "Accra" {
			t.Errorf("expected city 'Accra', got %v", u.City)
		}
	})

	t.Run("Inside Transaction (*sqlx.Tx)", func(t *testing.T) {
		tx, err := dbx.Beginx()
		if err != nil {
			t.Fatalf("failed to begin tx: %v", err)
		}
		defer tx.Rollback()

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 2)

		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}

		var u TestUser
		if err := rkit.GetFromStore(ctx, txDBTX(tx), nil, &u, opt); err != nil {
			t.Fatalf("GetFromStore inside tx failed: %v", err)
		}
		if u.ID != 2 || u.Name != "bob" {
			t.Errorf("expected bob, got %+v", u)
		}
	})
}

// ============================================================================
// 2. ListFromStore Tests
// ============================================================================

func TestListFromStore(t *testing.T) {
	dbx, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	t.Run("List all with Nil Filter", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: nil,
		}

		var list []TestUser
		err := rkit.ListFromStore(ctx, dbx, &list, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 3 {
			t.Fatalf("expected 3 users, got %d", len(list))
		}
	})

	t.Run("List with Filter (Where, OrderBy, Limit, Offset)", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.Where("user_id", ">=", 1)
		filter.WithOrderBy("user_id DESC")
		filter.WithLimit(2)
		filter.WithOffset(1)

		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}

		var list []TestUser
		err := rkit.ListFromStore(ctx, dbx, &list, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 2 {
			t.Fatalf("expected 2 users, got %d", len(list))
		}
		// IDs in descending order: 3, 2, 1. With offset 1 and limit 2: 2, 1
		if list[0].ID != 2 || list[1].ID != 1 {
			t.Errorf("expected IDs [2, 1], got [%d, %d]", list[0].ID, list[1].ID)
		}
	})

	t.Run("List with Left Join", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WithOrderBy("u.user_id ASC")

		opt := &rkit.QueryOption{
			Table: "users u",
			Fields: []rkit.ColumnName{
				"u.user_id", "u.username", "u.email", "p.specialty",
			},
			Filter: &filter,
			Join: &rkit.Join{
				Table:   "profiles p",
				Columns: [2]rkit.ColumnName{"u.user_id", "p.user_id"},
			},
		}

		var list []TestUserJoined
		err := rkit.ListFromStore(ctx, dbx, &list, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 3 {
			t.Fatalf("expected 3 items, got %d", len(list))
		}
		if list[0].Specialty == nil || *list[0].Specialty != "Carpentry" {
			t.Errorf("user 1 specialty mismatch: %v", list[0].Specialty)
		}
		if list[1].Specialty == nil || *list[1].Specialty != "Plumbing" {
			t.Errorf("user 2 specialty mismatch: %v", list[1].Specialty)
		}
		if list[2].Specialty != nil {
			t.Errorf("user 3 specialty expected nil, got %v", *list[2].Specialty)
		}
	})

	t.Run("Empty Result slice when no rows match", func(t *testing.T) {
		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 99999)

		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}

		var list []TestUser
		err := rkit.ListFromStore(ctx, dbx, &list, opt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 0 {
			t.Errorf("expected 0 items, got %d", len(list))
		}
	})

	t.Run("Database Error returns ErrInternal", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Table:  "invalid_table",
			Fields: []rkit.ColumnName{"bad_col"},
		}

		var list []TestUser
		err := rkit.ListFromStore(ctx, dbx, &list, opt)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})

	t.Run("Inside Transaction (*sqlx.Tx)", func(t *testing.T) {
		tx, err := dbx.Beginx()
		if err != nil {
			t.Fatalf("failed to begin tx: %v", err)
		}
		defer tx.Rollback()

		opt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
		}

		var list []TestUser
		if err := rkit.ListFromStore(ctx, txDBTX(tx), &list, opt); err != nil {
			t.Fatalf("ListFromStore inside tx failed: %v", err)
		}
		if len(list) != 3 {
			t.Errorf("expected 3 users, got %d", len(list))
		}
	})
}

// ============================================================================
// 3. RemoveFromStore Tests
// ============================================================================

func TestRemoveFromStore(t *testing.T) {
	ctx := context.Background()

	t.Run("Delete matching row with filter", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 1)

		opt := &rkit.QueryOption{
			Table:  "users",
			Filter: &filter,
		}

		deleted, err := rkit.RemoveFromStore(ctx, dbx, nil, opt)
		if err != nil {
			t.Fatalf("RemoveFromStore failed: %v", err)
		}
		if deleted != 1 {
			t.Errorf("expected 1 row deleted, got %d", deleted)
		}

		// Verify row 1 is gone
		var u TestUser
		checkOpt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id"},
			Filter: &filter,
		}
		err = rkit.GetFromStore(ctx, dbx, nil, &u, checkOpt)
		if !ekit.Is(err, ekit.ErrNotFound) {
			t.Errorf("expected ErrNotFound for deleted row, got %v", err)
		}
	})

	t.Run("Delete all rows when filter is nil", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		opt := &rkit.QueryOption{
			Table:  "users",
			Filter: nil,
		}

		deleted, err := rkit.RemoveFromStore(ctx, dbx, nil, opt)
		if err != nil {
			t.Fatalf("RemoveFromStore failed: %v", err)
		}
		if deleted != 3 {
			t.Errorf("expected 3 rows deleted, got %d", deleted)
		}
	})

	t.Run("Cache Invalidation on Remove", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		cache := ckit.NewMockCache()
		cacheKey1 := "user:1"
		cacheKey2 := "user:profile:1"
		_ = cache.Set(ctx, cacheKey1, "val1")
		_ = cache.Set(ctx, cacheKey2, "val2")

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 1)

		opt := &rkit.QueryOption{
			Table:     "users",
			Filter:    &filter,
			CacheKeys: []string{cacheKey1, cacheKey2},
		}

		_, err := rkit.RemoveFromStore(ctx, dbx, cache, opt)
		if err != nil {
			t.Fatalf("RemoveFromStore failed: %v", err)
		}

		if cache.HasKey(cacheKey1) || cache.HasKey(cacheKey2) {
			t.Errorf("expected cache keys to be deleted, found in cache")
		}
		if !cache.WasDeleted(cacheKey1) || !cache.WasDeleted(cacheKey2) {
			t.Errorf("expected WasDeleted to be true for both keys")
		}
	})

	t.Run("Database Error returns ErrInternal", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		opt := &rkit.QueryOption{
			Table: "bad_table",
		}

		_, err := rkit.RemoveFromStore(ctx, dbx, nil, opt)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})

	t.Run("Inside Transaction (*sqlx.Tx)", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		tx, err := dbx.Beginx()
		if err != nil {
			t.Fatalf("failed to begin tx: %v", err)
		}

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 2)

		opt := &rkit.QueryOption{
			Table:  "users",
			Filter: &filter,
		}

		deleted, err := rkit.RemoveFromStore(ctx, txDBTX(tx), nil, opt)
		if err != nil {
			t.Fatalf("RemoveFromStore in tx failed: %v", err)
		}
		if deleted != 1 {
			t.Errorf("expected 1 row deleted, got %d", deleted)
		}

		// Rollback transaction and verify user 2 still exists
		if err := tx.Rollback(); err != nil {
			t.Fatalf("rollback failed: %v", err)
		}

		var u TestUser
		checkOpt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username"},
			Filter: &filter,
		}
		err = rkit.GetFromStore(ctx, dbx, nil, &u, checkOpt)
		if err != nil {
			t.Errorf("expected user 2 to exist after rollback, got %v", err)
		}
	})
}

// ============================================================================
// 4. InsertIntoStore Tests
// ============================================================================

func TestInsertIntoStore(t *testing.T) {
	ctx := context.Background()

	t.Run("Insert new record and scan generated ID", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		type NewUser struct {
			Username string `db:"username"`
			Email    string `db:"email"`
		}

		newUser := NewUser{
			Username: "david",
			Email:    "david@test.com",
		}

		opt := &rkit.InsertOption{
			Table:  "users",
			IdCol:  "user_id",
			Fields: []rkit.ColumnName{"username", "email"},
		}

		var insertedID int64
		err := rkit.InsertIntoStore(ctx, dbx, &insertedID, &newUser, opt)
		if err != nil {
			t.Fatalf("InsertIntoStore failed: %v", err)
		}
		if insertedID != 4 {
			t.Errorf("expected auto-increment ID 4, got %d", insertedID)
		}

		// Verify record is queryable
		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", insertedID)
		var queried TestUser
		getOpt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}
		if err := rkit.GetFromStore(ctx, dbx, nil, &queried, getOpt); err != nil {
			t.Fatalf("failed to query inserted user: %v", err)
		}
		if queried.Name != "david" || queried.Email != "david@test.com" {
			t.Errorf("inserted user mismatch: %+v", queried)
		}
	})

	t.Run("Insert Conflict/Duplicate returns ErrInternal", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		type DuplicateUser struct {
			Username string `db:"username"`
			Email    string `db:"email"`
		}

		// alice@test.com already exists in seeded schema
		dup := DuplicateUser{
			Username: "alice_clone",
			Email:    "alice@test.com",
		}

		opt := &rkit.InsertOption{
			Table:  "users",
			IdCol:  "user_id",
			Fields: []rkit.ColumnName{"username", "email"},
		}

		var id int64
		err := rkit.InsertIntoStore(ctx, dbx, &id, &dup, opt)
		if err == nil {
			t.Fatal("expected UNIQUE constraint error, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal on DB constraint error, got %v", err)
		}
	})

	t.Run("Inside Transaction (*sqlx.Tx)", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		tx, err := dbx.Beginx()
		if err != nil {
			t.Fatalf("failed to begin tx: %v", err)
		}

		type NewUser struct {
			Username string `db:"username"`
			Email    string `db:"email"`
		}
		u := NewUser{Username: "eva", Email: "eva@test.com"}
		opt := &rkit.InsertOption{
			Table:  "users",
			IdCol:  "user_id",
			Fields: []rkit.ColumnName{"username", "email"},
		}

		var id int64
		if err := rkit.InsertIntoStore(ctx, txDBTX(tx), &id, &u, opt); err != nil {
			t.Fatalf("InsertIntoStore in tx failed: %v", err)
		}

		if err := tx.Commit(); err != nil {
			t.Fatalf("commit failed: %v", err)
		}

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", id)
		var queried TestUser
		getOpt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}
		if err := rkit.GetFromStore(ctx, dbx, nil, &queried, getOpt); err != nil {
			t.Fatalf("failed to retrieve committed user: %v", err)
		}
		if queried.Name != "eva" {
			t.Errorf("expected eva, got %s", queried.Name)
		}
	})
}

// ============================================================================
// 5. UpdateStoreRecord Tests
// ============================================================================

func TestUpdateStoreRecord(t *testing.T) {
	ctx := context.Background()

	t.Run("Update matching row with Filter", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 1)

		opt := &rkit.UpdateOption{
			Table: "users",
			Fields: rkit.UpdateField{
				"username": "alice_updated",
				"email":    "alice_updated@test.com",
			},
			Filter: &filter,
		}

		affected, err := rkit.UpdateStoreRecord(ctx, dbx, nil, opt)
		if err != nil {
			t.Fatalf("UpdateStoreRecord failed: %v", err)
		}
		if affected != 1 {
			t.Errorf("expected 1 row affected, got %d", affected)
		}

		var u TestUser
		getOpt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username", "email"},
			Filter: &filter,
		}
		if err := rkit.GetFromStore(ctx, dbx, nil, &u, getOpt); err != nil {
			t.Fatalf("GetFromStore failed: %v", err)
		}
		if u.Name != "alice_updated" || u.Email != "alice_updated@test.com" {
			t.Errorf("updated fields mismatch: %+v", u)
		}
	})

	t.Run("Update without Filter updates all rows", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		opt := &rkit.UpdateOption{
			Table: "users",
			Fields: rkit.UpdateField{
				"username": "common_name",
			},
			Filter: nil,
		}

		affected, err := rkit.UpdateStoreRecord(ctx, dbx, nil, opt)
		if err != nil {
			t.Fatalf("UpdateStoreRecord failed: %v", err)
		}
		if affected != 3 {
			t.Errorf("expected 3 rows affected, got %d", affected)
		}

		var list []TestUser
		getOpt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"username"},
		}
		_ = rkit.ListFromStore(ctx, dbx, &list, getOpt)
		for _, item := range list {
			if item.Name != "common_name" {
				t.Errorf("expected common_name, got %s", item.Name)
			}
		}
	})

	t.Run("Cache Invalidation on Update", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		cache := ckit.NewMockCache()
		key := "user:1"
		_ = cache.Set(ctx, key, "some_data")

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 1)

		opt := &rkit.UpdateOption{
			Table: "users",
			Fields: rkit.UpdateField{
				"username": "alice_cache_test",
			},
			Filter:    &filter,
			CacheKeys: []string{key},
		}

		_, err := rkit.UpdateStoreRecord(ctx, dbx, cache, opt)
		if err != nil {
			t.Fatalf("UpdateStoreRecord failed: %v", err)
		}

		if cache.HasKey(key) {
			t.Errorf("expected cache key %q to be invalidated", key)
		}
		if !cache.WasDeleted(key) {
			t.Errorf("expected WasDeleted to be true for %q", key)
		}
	})

	t.Run("Database Error returns ErrInternal", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		opt := &rkit.UpdateOption{
			Table: "non_existent_table",
			Fields: rkit.UpdateField{
				"col": "val",
			},
		}

		_, err := rkit.UpdateStoreRecord(ctx, dbx, nil, opt)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})

	t.Run("Inside Transaction (*sqlx.Tx)", func(t *testing.T) {
		dbx, cleanup := setupTestDB(t)
		defer cleanup()

		tx, err := dbx.Beginx()
		if err != nil {
			t.Fatalf("failed to begin tx: %v", err)
		}

		filter := rkit.NewFilter()
		filter.WhereEqual("user_id", 2)

		opt := &rkit.UpdateOption{
			Table: "users",
			Fields: rkit.UpdateField{
				"username": "bob_in_tx",
			},
			Filter: &filter,
		}

		affected, err := rkit.UpdateStoreRecord(ctx, txDBTX(tx), nil, opt)
		if err != nil {
			t.Fatalf("UpdateStoreRecord inside tx failed: %v", err)
		}
		if affected != 1 {
			t.Errorf("expected 1 row affected, got %d", affected)
		}

		_ = tx.Rollback()

		var u TestUser
		getOpt := &rkit.QueryOption{
			Table:  "users",
			Fields: []rkit.ColumnName{"user_id", "username"},
			Filter: &filter,
		}
		_ = rkit.GetFromStore(ctx, dbx, nil, &u, getOpt)
		if u.Name != "bob" {
			t.Errorf("expected rollback to revert name to 'bob', got %s", u.Name)
		}
	})
}

// ============================================================================
// 6. ExecQuery Tests
// ============================================================================

func TestExecQuery(t *testing.T) {
	dbx, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	t.Run("Execute Raw SQL with Invalidation", func(t *testing.T) {
		cache := ckit.NewMockCache()
		key := "user:raw:1"
		_ = cache.Set(ctx, key, "cached")

		query := "UPDATE users SET username = ? WHERE user_id = ?"
		affected, err := rkit.ExecQuery(ctx, dbx, cache, []string{key}, query, "alice_raw", 1)
		if err != nil {
			t.Fatalf("ExecQuery failed: %v", err)
		}
		if affected != 1 {
			t.Errorf("expected 1 row affected, got %d", affected)
		}
		if cache.HasKey(key) {
			t.Errorf("expected cache key %q to be deleted", key)
		}
	})

	t.Run("ExecQuery with Nil Cache", func(t *testing.T) {
		query := "UPDATE users SET username = ? WHERE user_id = ?"
		affected, err := rkit.ExecQuery(ctx, dbx, nil, []string{"dummy_key"}, query, "alice_raw2", 1)
		if err != nil {
			t.Fatalf("ExecQuery with nil cache failed: %v", err)
		}
		if affected != 1 {
			t.Errorf("expected 1 row affected, got %d", affected)
		}
	})

	t.Run("ExecQuery Syntax Error returns ErrInternal", func(t *testing.T) {
		query := "MALFORMED SQL STATEMENT"
		_, err := rkit.ExecQuery(ctx, dbx, nil, nil, query)
		if err == nil {
			t.Fatal("expected syntax error, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})
}

// ============================================================================
// 7. Join and Option Helpers Unit Tests
// ============================================================================

func TestQueryOption_AllJoins(t *testing.T) {
	t.Run("nil QueryOption returns nil", func(t *testing.T) {
		var opt *rkit.QueryOption
		joins := opt.AllJoins()
		if joins != nil {
			t.Errorf("expected nil joins, got %v", joins)
		}
	})

	t.Run("empty QueryOption returns nil", func(t *testing.T) {
		opt := &rkit.QueryOption{}
		joins := opt.AllJoins()
		if len(joins) != 0 {
			t.Errorf("expected 0 joins, got %d", len(joins))
		}
	})

	t.Run("single Join populated", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Join: &rkit.Join{
				Table:   "profiles",
				Columns: [2]rkit.ColumnName{"users.id", "profiles.user_id"},
			},
		}
		joins := opt.AllJoins()
		if len(joins) != 1 {
			t.Fatalf("expected 1 join, got %d", len(joins))
		}
		if joins[0].Table != "profiles" {
			t.Errorf("expected table profiles, got %s", joins[0].Table)
		}
	})

	t.Run("Joins slice populated", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Joins: []rkit.Join{
				{Table: "profiles"},
				{Table: "locations"},
			},
		}
		joins := opt.AllJoins()
		if len(joins) != 2 {
			t.Fatalf("expected 2 joins, got %d", len(joins))
		}
	})

	t.Run("both Join and Joins populated and empty table filtered out", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Join: &rkit.Join{Table: ""}, // empty table should be filtered out
			Joins: []rkit.Join{
				{Table: "t1"},
				{Table: ""}, // empty table should be filtered out
				{Table: "t2"},
			},
		}
		joins := opt.AllJoins()
		if len(joins) != 2 {
			t.Fatalf("expected 2 joins, got %d", len(joins))
		}
		if joins[0].Table != "t1" || joins[1].Table != "t2" {
			t.Errorf("unexpected joins: %+v", joins)
		}
	})
}

func TestBuildJoinClause(t *testing.T) {
	t.Run("nil QueryOption returns empty string", func(t *testing.T) {
		clause := rkit.BuildJoinClause(nil)
		if clause != "" {
			t.Errorf("expected empty string, got %q", clause)
		}
	})

	t.Run("QueryOption without joins returns empty string", func(t *testing.T) {
		opt := &rkit.QueryOption{Table: "users"}
		clause := rkit.BuildJoinClause(opt)
		if clause != "" {
			t.Errorf("expected empty string, got %q", clause)
		}
	})

	t.Run("single Join with ON columns", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Join: &rkit.Join{
				Table:   "profiles p",
				Columns: [2]rkit.ColumnName{"u.id", "p.user_id"},
			},
		}
		clause := rkit.BuildJoinClause(opt)
		expected := " LEFT JOIN profiles p ON u.id = p.user_id"
		if clause != expected {
			t.Errorf("expected %q, got %q", expected, clause)
		}
	})

	t.Run("single Join without ON columns", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Join: &rkit.Join{
				Table: "profiles p",
			},
		}
		clause := rkit.BuildJoinClause(opt)
		expected := " LEFT JOIN profiles p"
		if clause != expected {
			t.Errorf("expected %q, got %q", expected, clause)
		}
	})

	t.Run("multiple joins combined", func(t *testing.T) {
		opt := &rkit.QueryOption{
			Join: &rkit.Join{
				Table:   "profiles p",
				Columns: [2]rkit.ColumnName{"u.id", "p.user_id"},
			},
			Joins: []rkit.Join{
				{
					Table:   "locations l",
					Columns: [2]rkit.ColumnName{"u.id", "l.user_id"},
				},
			},
		}
		clause := rkit.BuildJoinClause(opt)
		expected := " LEFT JOIN profiles p ON u.id = p.user_id LEFT JOIN locations l ON u.id = l.user_id"
		if clause != expected {
			t.Errorf("expected %q, got %q", expected, clause)
		}
	})
}

func TestStoreUtilInternalHelpers(t *testing.T) {
	t.Run("NamedPlaceHolder", func(t *testing.T) {
		if res := rkit.NamedPlaceHolder(nil); res != "" {
			t.Errorf("expected empty string for nil, got %q", res)
		}
		if res := rkit.NamedPlaceHolder([]rkit.ColumnName{}); res != "" {
			t.Errorf("expected empty string for empty slice, got %q", res)
		}

		cols := []rkit.ColumnName{"name", "", "email"}
		res := rkit.NamedPlaceHolder(cols)
		expected := ":name, :email"
		if res != expected {
			t.Errorf("expected %q, got %q", expected, res)
		}
	})

	t.Run("SetWithPlaceHolder", func(t *testing.T) {
		// Empty fields
		clause, args := rkit.SetWithPlaceHolder(nil)
		if clause != "" || len(args) != 0 {
			t.Errorf("expected empty clause and args, got %q, %v", clause, args)
		}

		fields := rkit.UpdateField{
			"username": "alice",
		}
		clause, args = rkit.SetWithPlaceHolder(fields)
		if clause != "username = ?" {
			t.Errorf("expected username = ?, got %q", clause)
		}
		if len(args) != 1 || args[0] != "alice" {
			t.Errorf("unexpected args: %v", args)
		}
	})

	t.Run("JoinFields", func(t *testing.T) {
		if res := rkit.JoinFields(nil, ", "); res != "" {
			t.Errorf("expected empty string, got %q", res)
		}

		fields := []rkit.ColumnName{"col1", "col2", "col3"}
		if res := rkit.JoinFields(fields, ", "); res != "col1, col2, col3" {
			t.Errorf("expected 'col1, col2, col3', got %q", res)
		}
	})

	t.Run("InvalidateCacheRecord", func(t *testing.T) {
		ctx := context.Background()

		// nil cache should not panic
		rkit.InvalidateCacheRecord(ctx, nil, []string{"k1", "k2"})

		// non-nil cache
		cache := ckit.NewMockCache()
		_ = cache.Set(ctx, "k1", "v1")
		_ = cache.Set(ctx, "k2", "v2")

		rkit.InvalidateCacheRecord(ctx, cache, []string{"k1", "k2"})
		if cache.HasKey("k1") || cache.HasKey("k2") {
			t.Errorf("expected keys to be invalidated")
		}
	})
}

func TestNilOptionsSafety(t *testing.T) {
	dbx, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	t.Run("GetFromStore with nil opt handles safely", func(t *testing.T) {
		var u TestUser
		err := rkit.GetFromStore(ctx, dbx, nil, &u, nil)
		if err == nil {
			t.Fatal("expected error on empty table/query, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})

	t.Run("ListFromStore with nil opt handles safely", func(t *testing.T) {
		var list []TestUser
		err := rkit.ListFromStore(ctx, dbx, &list, nil)
		if err == nil {
			t.Fatal("expected error on empty table/query, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})

	t.Run("RemoveFromStore with nil opt handles safely", func(t *testing.T) {
		_, err := rkit.RemoveFromStore(ctx, dbx, nil, nil)
		if err == nil {
			t.Fatal("expected error on empty table/query, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})

	t.Run("InsertIntoStore with nil opt handles safely", func(t *testing.T) {
		var id int64
		u := TestUser{Name: "test"}
		err := rkit.InsertIntoStore(ctx, dbx, &id, &u, nil)
		if err == nil {
			t.Fatal("expected error on empty table/query, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})

	t.Run("UpdateStoreRecord with nil opt handles safely", func(t *testing.T) {
		_, err := rkit.UpdateStoreRecord(ctx, dbx, nil, nil)
		if err == nil {
			t.Fatal("expected error on empty table/query, got nil")
		}
		if !ekit.Is(err, ekit.ErrInternal) {
			t.Errorf("expected ErrInternal, got %v", err)
		}
	})
}
