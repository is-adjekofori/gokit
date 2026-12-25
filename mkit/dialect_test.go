package mkit_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/mkit"
)

type stubDialect struct {
	name string
}

func (d stubDialect) Name() string                                               { return d.name }
func (d stubDialect) RenderUp(*mkit.Changelog, *mkit.Schema) ([]string, error)   { return nil, nil }
func (d stubDialect) RenderDown(*mkit.Changelog, *mkit.Schema) ([]string, error) { return nil, nil }

type stubProvider struct {
	stubDialect
}

func (stubProvider) LoadApplied(context.Context) ([]mkit.AppliedRecord, error) { return nil, nil }
func (stubProvider) ApplyUp(context.Context, *mkit.Changelog, *mkit.Schema, mkit.AppliedRecord) ([]string, error) {
	return nil, nil
}
func (stubProvider) ApplyDown(context.Context, *mkit.Changelog, *mkit.Schema, string) ([]string, error) {
	return nil, nil
}

func TestDialectRegistryAndAliases(t *testing.T) {
	if _, err := mkit.DialectByName(""); !errors.Is(err, mkit.ErrUnknownDialect) {
		t.Fatalf("DialectByName(empty) = %v, want ErrUnknownDialect", err)
	}
	if _, err := mkit.DialectByName("nonexistent"); !errors.Is(err, mkit.ErrUnknownDialect) {
		t.Fatalf("DialectByName(nonexistent) = %v, want ErrUnknownDialect", err)
	}
	if err := mkit.RegisterDialect(nil); !errors.Is(err, mkit.ErrUnknownDialect) {
		t.Fatalf("RegisterDialect(nil) = %v, want ErrUnknownDialect", err)
	}
	if err := mkit.RegisterDialect(stubDialect{name: "   "}); !errors.Is(err, mkit.ErrUnknownDialect) {
		t.Fatalf("RegisterDialect(empty) = %v, want ErrUnknownDialect", err)
	}

	if err := mkit.RegisterDialect(stubDialect{name: "CustomDB"}, "cdb", "CUSTOM_ALIAS"); err != nil {
		t.Fatalf("RegisterDialect failed: %v", err)
	}
	for _, query := range []string{"customdb", "CustomDB", "cdb", "custom_alias"} {
		got, err := mkit.DialectByName(query)
		if err != nil || got.Name() != "CustomDB" {
			t.Fatalf("DialectByName(%q) = (%v, %v), want CustomDB", query, got, err)
		}
	}
}

func TestProviderRegistryAndOpenProvider(t *testing.T) {
	ctx := context.Background()

	if err := mkit.RegisterProvider("", func(context.Context, string) (mkit.Provider, func() error, error) {
		return stubProvider{stubDialect{name: "x"}}, nil, nil
	}); !errors.Is(err, mkit.ErrUnknownProvider) {
		t.Fatalf("RegisterProvider(empty) = %v, want ErrUnknownProvider", err)
	}
	if err := mkit.RegisterProvider("x", nil); !errors.Is(err, mkit.ErrUnknownProvider) {
		t.Fatalf("RegisterProvider(nil opener) = %v, want ErrUnknownProvider", err)
	}
	if mkit.HasProvider("   ") || mkit.HasProvider("does_not_exist_provider") {
		t.Fatal("expected HasProvider to return false for unknown providers")
	}
	if _, _, err := mkit.OpenProvider(ctx, "", "dsn"); !errors.Is(err, mkit.ErrUnknownProvider) {
		t.Fatalf("OpenProvider(empty) = %v, want ErrUnknownProvider", err)
	}
	if _, _, err := mkit.OpenProvider(ctx, "does_not_exist_provider", "dsn"); !errors.Is(err, mkit.ErrUnknownProvider) {
		t.Fatalf("OpenProvider(unknown) = %v, want ErrUnknownProvider", err)
	}

	closed := false
	var gotDSN string
	opener := func(_ context.Context, dsn string) (mkit.Provider, func() error, error) {
		gotDSN = dsn
		return stubProvider{stubDialect{name: "CustomProvider"}}, func() error {
			closed = true
			return nil
		}, nil
	}
	if err := mkit.RegisterProvider("CustomProvider", opener, "cp", "CUSTOM_PROV"); err != nil {
		t.Fatalf("RegisterProvider failed: %v", err)
	}

	for _, name := range []string{"customprovider", "CustomProvider", "cp", "custom_prov"} {
		if !mkit.HasProvider(name) {
			t.Fatalf("HasProvider(%q) = false, want true", name)
		}
	}

	p, closeFn, err := mkit.OpenProvider(ctx, "CP", "custom://host/db")
	if err != nil {
		t.Fatalf("OpenProvider(CP) failed: %v", err)
	}
	if p.Name() != "CustomProvider" || gotDSN != "custom://host/db" {
		t.Fatalf("unexpected provider/dsn: name=%q dsn=%q", p.Name(), gotDSN)
	}
	if err := closeFn(); err != nil || !closed {
		t.Fatalf("expected closeFn to invoke cleanup: err=%v closed=%v", err, closed)
	}

	// Opener returning nil closeFn still yields a safe non-nil cleanup func.
	if err := mkit.RegisterProvider("nilclose", func(context.Context, string) (mkit.Provider, func() error, error) {
		return stubProvider{stubDialect{name: "nilclose"}}, nil, nil
	}); err != nil {
		t.Fatalf("RegisterProvider(nilclose): %v", err)
	}
	_, nilClose, err := mkit.OpenProvider(ctx, "nilclose", "dsn")
	if err != nil || nilClose == nil {
		t.Fatalf("OpenProvider(nilclose) = (closeFn==nil: %v, err=%v), want non-nil closeFn", nilClose == nil, err)
	}
	if err := nilClose(); err != nil {
		t.Fatalf("nilClose() = %v, want nil", err)
	}
}

func TestInferDialectFromDSN(t *testing.T) {
	tests := []struct {
		name string
		dsn  string
		want string
	}{
		{"postgres url", "postgres://user:secret@localhost:5432/app?sslmode=disable", "postgres"},
		{"postgresql url", "POSTGRESQL://localhost/app", "postgres"},
		{"sqlite url", "sqlite:///tmp/app.db", "sqlite"},
		{"sqlite3 url", "sqlite3:///tmp/app.db", "sqlite"},
		{"sqlite file uri", "file:app.db?cache=shared", "sqlite"},
		{"sqlite memory", ":memory:", "sqlite"},
		{"sqlite .db path", "./data/app.db?_foreign_keys=on", "sqlite"},
		{"sqlite .sqlite path", "/var/lib/data.sqlite", "sqlite"},
		{"sqlite .sqlite3 path", "local.sqlite3", "sqlite"},
		{"mysql url", "mysql://root:pass@localhost:3306/app", "mysql"},
		{"mysql go dsn tcp", "user:pass@tcp(127.0.0.1:3306)/dbname?parseTime=true", "mysql"},
		{"mysql go dsn unix", "user:pass@unix(/var/run/mysqld/mysqld.sock)/dbname", "mysql"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mkit.InferDialectFromDSN(tc.dsn)
			if err != nil {
				t.Fatalf("InferDialectFromDSN(%q) failed: %v", tc.dsn, err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	// Unrecognized or empty DSNs must fail with ErrUnknownDialect AND must never leak secrets.
	secretDSN := "host=localhost password=super_secret_pw dbname=app"
	_, err := mkit.InferDialectFromDSN(secretDSN)
	if !errors.Is(err, mkit.ErrUnknownDialect) {
		t.Fatalf("expected ErrUnknownDialect, got %v", err)
	}
	if strings.Contains(err.Error(), "super_secret_pw") {
		t.Fatalf("error leaked raw DSN credentials: %v", err)
	}

	if _, err := mkit.InferDialectFromDSN("   "); !errors.Is(err, mkit.ErrUnknownDialect) {
		t.Fatalf("empty DSN err = %v, want ErrUnknownDialect", err)
	}
}

func TestDialectFromDSN(t *testing.T) {
	if err := mkit.RegisterDialect(stubDialect{name: "mysql"}); err != nil {
		t.Fatalf("register mysql stub: %v", err)
	}
	d, err := mkit.DialectFromDSN("mysql://user:pw@localhost/app")
	if err != nil || d.Name() != "mysql" {
		t.Fatalf("DialectFromDSN(mysql) = (%v, %v)", d, err)
	}
}
