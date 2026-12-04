package dkit_test

import (
	"testing"
	"time"

	"github.com/is-adjekofori/gokit/dkit"
	_ "github.com/mattn/go-sqlite3"
)

func TestOpen_ValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		cfg  *dkit.DatabaseConfig
	}{
		{name: "nil config", cfg: nil},
		{name: "empty driver", cfg: &dkit.DatabaseConfig{DSN: ":memory:"}},
		{name: "empty dsn", cfg: &dkit.DatabaseConfig{Driver: "sqlite3"}},
		{name: "unknown driver", cfg: &dkit.DatabaseConfig{Driver: "nonexistent_driver", DSN: ":memory:"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := dkit.Open(tt.cfg)
			if err == nil {
				_ = db.Close()
				t.Fatalf("Open(%s) succeeded, want error", tt.name)
			}
		})
	}
}

func TestOpen_SQLiteWithInitQueries(t *testing.T) {
	db, err := dkit.Open(&dkit.DatabaseConfig{
		Driver:          "sqlite3",
		DSN:             ":memory:",
		MaxOpenConns:    1,
		MaxIdleConns:    1,
		ConnMaxLifetime: time.Minute,
		InitQueries: []string{
			dkit.SQLiteForeignKeysOn,
			dkit.SQLiteJournalModeWAL,
		},
	})
	if err != nil {
		t.Fatalf("Open() unexpected error: %v", err)
	}
	defer db.Close()

	var fk int
	if err := db.QueryRow("PRAGMA foreign_keys;").Scan(&fk); err != nil {
		t.Fatalf("query PRAGMA foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Errorf("PRAGMA foreign_keys = %d, want 1", fk)
	}
}

func TestOpen_InitQueryErrorClosesDB(t *testing.T) {
	db, err := dkit.Open(&dkit.DatabaseConfig{
		Driver:      "sqlite3",
		DSN:         ":memory:",
		InitQueries: []string{"THIS IS NOT VALID SQL"},
	})
	if err == nil {
		_ = db.Close()
		t.Fatal("Open() with invalid InitQuery succeeded, want error")
	}
}
