package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"testing"
)

type testRole string

const (
	roleClient  testRole = "client"
	roleArtisan testRole = "artisan"
)

func TestEnumStringField_ScanValueRoundTrip(t *testing.T) {
	tests := []struct {
		name    string
		src     any
		want    *testRole
		wantVal driver.Value
	}{
		{"null", nil, nil, nil},
		{"string", "client", ptr(roleClient), "client"},
		{"bytes", []byte("artisan"), ptr(roleArtisan), "artisan"},
		{"typed", roleClient, ptr(roleClient), "client"},
		{"unvalidated string", "unknown", ptr(testRole("unknown")), "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var f EnumStringField[testRole]
			if err := f.Scan(tt.src); err != nil {
				t.Fatalf("Scan: %v", err)
			}
			got := f.GetValue()
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Fatalf("GetValue = %v, want %v", got, tt.want)
			}
			v, err := f.Value()
			if err != nil {
				t.Fatalf("Value after Scan: %v", err)
			}
			if v != tt.wantVal {
				t.Fatalf("Value = %v (%T), want %v", v, v, tt.wantVal)
			}
		})
	}
}

func TestEnumStringField_ScanError(t *testing.T) {
	f := EnumString(ptr(roleClient))
	if err := f.Scan(123); err == nil {
		t.Fatal("expected error scanning int into EnumStringField")
	}
	// Original value remains intact on scan error.
	if got := f.GetValue(); got == nil || *got != roleClient {
		t.Fatalf("GetValue = %v, want %v", got, roleClient)
	}
}

func TestEnumStringField_ValueNotSet(t *testing.T) {
	var f EnumStringField[testRole]
	if _, err := f.Value(); err == nil {
		t.Fatal("expected error for unset EnumStringField")
	}
	f.SetNull()
	if v, err := f.Value(); err != nil || v != nil {
		t.Fatalf("Value = %v, %v; want nil, nil", v, err)
	}
}

func TestEnumStringField_JSON(t *testing.T) {
	type user struct {
		Role EnumStringField[testRole]
	}

	u := user{}
	u.Role.Set(roleArtisan)

	for name, v := range map[string]any{"by value": u, "by pointer": &u} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(b) != `{"Role":"artisan"}` {
			t.Fatalf("%s: got %s, want {\"Role\":\"artisan\"}", name, b)
		}
	}

	var empty user
	b, _ := json.Marshal(empty)
	if string(b) != `{"Role":null}` {
		t.Fatalf("nil value: got %s", b)
	}

	// Unmarshal leaves unknown enum values for Validate().
	var u2 user
	if err := json.Unmarshal([]byte(`{"Role":"unknown"}`), &u2); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if got := u2.Role.GetValue(); got == nil || *got != "unknown" {
		t.Fatalf("GetValue = %v, want unknown", got)
	}

	// Unmarshal null sets isset=true and value=nil.
	if err := json.Unmarshal([]byte(`{"Role":null}`), &u2); err != nil {
		t.Fatalf("UnmarshalJSON null: %v", err)
	}
	if u2.Role.GetValue() != nil {
		t.Fatalf("expected nil after null unmarshal")
	}
	if _, err := u2.Role.Value(); err != nil {
		t.Fatalf("null should count as set: %v", err)
	}

	// Unmarshal non-string fails.
	if err := json.Unmarshal([]byte(`{"Role":123}`), &u2); err == nil {
		t.Fatal("expected error unmarshaling number into EnumStringField")
	}
}

func TestEnumStringField_SetDefaultAndCopy(t *testing.T) {
	var f EnumStringField[testRole]
	f.SetDefault(roleClient)
	if got := f.GetValue(); got == nil || *got != roleClient {
		t.Fatalf("SetDefault on unset field: got %v", got)
	}
	f.SetDefault(roleArtisan)
	if got := f.GetValue(); got == nil || *got != roleClient {
		t.Fatalf("SetDefault must not overwrite a set value: got %v", got)
	}

	// GetValue returns a defensive copy.
	*f.GetValue() = roleArtisan
	if *f.GetValue() != roleClient {
		t.Fatal("GetValue must return a copy")
	}
}

func TestEnumStringField_Validate(t *testing.T) {
	tests := []struct {
		name    string
		val     testRole
		set     bool
		tag     string
		wantErr bool
	}{
		{"oneof ok", (roleClient), true, "notnull,required,oneof=client artisan", false},
		{"oneof invalid", (testRole("admin")), true, "notnull,required,oneof=client artisan", true},
		{"required empty", (testRole("")), true, "required,oneof=client artisan", true},
		{"omitempty empty", (testRole("")), true, "omitempty,oneof=client artisan", false},
		{"omitempty invalid", (testRole("admin")), true, "omitempty,oneof=client artisan", true},
		{"eq ok", (roleClient), true, "eq=client", false},
		{"eq fail", (roleArtisan), true, "eq=client", true},
		{"ne ok", (roleArtisan), true, "ne=client", false},
		{"ne fail", (roleClient), true, "ne=client", true},
		{"or group ok", (roleArtisan), true, "eq=client|eq=artisan", false},
		{"or group fail", (testRole("admin")), true, "eq=client|eq=artisan", true},
		{"bad tag", (roleClient), true, "oneof", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var f EnumStringField[testRole]
			if tt.set {
				f.Set(tt.val)
			}
			err := f.Validate(tt.tag, "role")
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate(%q) err = %v, wantErr %v", tt.tag, err, tt.wantErr)
			}
		})
	}
}
