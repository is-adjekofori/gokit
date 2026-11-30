package fkit

import (
	"testing"
	"time"
)

func TestField_StatesAndAccessors(t *testing.T) {
	var f StringField

	// Unset state
	if f.IsSet() {
		t.Fatal("new field should not be set")
	}
	if !f.IsNull() {
		t.Fatal("unset field should report IsNull() == true")
	}
	if v, ok := f.Get(); ok || v != "" {
		t.Fatalf("Get() = (%q, %v), want (\"\", false)", v, ok)
	}
	if f.Val() != "" {
		t.Fatalf("Val() = %q, want \"\"", f.Val())
	}
	if f.Or("fallback") != "fallback" {
		t.Fatalf("Or() = %q, want \"fallback\"", f.Or("fallback"))
	}
	if f.Ptr() != nil || f.GetValue() != nil {
		t.Fatal("Ptr()/GetValue() should be nil when unset")
	}

	// Set concrete value
	f.Set("hello")
	if !f.IsSet() || f.IsNull() {
		t.Fatal("after Set: IsSet should be true and IsNull should be false")
	}
	if v, ok := f.Get(); !ok || v != "hello" {
		t.Fatalf("Get() = (%q, %v), want (\"hello\", true)", v, ok)
	}
	if f.Val() != "hello" {
		t.Fatalf("Val() = %q, want \"hello\"", f.Val())
	}
	if f.Or("fallback") != "hello" {
		t.Fatalf("Or() = %q, want \"hello\"", f.Or("fallback"))
	}
	if p := f.Ptr(); p == nil || *p != "hello" {
		t.Fatalf("Ptr() = %v, want \"hello\"", p)
	}
	// Ptr returns a copy
	*f.Ptr() = "mutated"
	if f.Val() != "hello" {
		t.Fatal("Ptr() must return a copy")
	}

	// SetNull
	f.SetNull()
	if !f.IsSet() {
		t.Fatal("after SetNull: IsSet should be true")
	}
	if !f.IsNull() {
		t.Fatal("after SetNull: IsNull should be true")
	}
	if v, ok := f.Get(); ok || v != "" {
		t.Fatalf("Get() after SetNull = (%q, %v), want (\"\", false)", v, ok)
	}
	if f.Or("fallback") != "fallback" {
		t.Fatalf("Or() after SetNull = %q, want \"fallback\"", f.Or("fallback"))
	}
	if v, err := f.Value(); err != nil || v != nil {
		t.Fatalf("Value() after SetNull = (%v, %v), want (nil, nil)", v, err)
	}

	// SetDefault must not overwrite an explicitly NULL field
	f.SetDefault("default")
	if !f.IsNull() {
		t.Fatal("SetDefault must not overwrite stateNull")
	}
}

func TestField_ValueReceiversOnNonAddressable(t *testing.T) {
	makeString := func() StringField {
		var f StringField
		f.Set("ok")
		return f
	}
	if v, ok := makeString().Get(); !ok || v != "ok" {
		t.Fatalf("Get on non-addressable = (%q, %v)", v, ok)
	}
	if makeString().Val() != "ok" {
		t.Fatalf("Val on non-addressable = %q", makeString().Val())
	}
	if makeString().Or("x") != "ok" {
		t.Fatalf("Or on non-addressable = %q", makeString().Or("x"))
	}
	if *makeString().GetValue() != "ok" {
		t.Fatalf("GetValue on non-addressable = %v", makeString().GetValue())
	}
}

func TestField_AllTypesEmbedded(t *testing.T) {
	var i Int64Field
	i.Set(42)
	if v, ok := i.Get(); !ok || v != 42 {
		t.Fatalf("Int64Field.Get = (%d, %v)", v, ok)
	}

	var fl Float64Field
	fl.SetDefault(3.14)
	if v, ok := fl.Get(); !ok || v != 3.14 {
		t.Fatalf("Float64Field.Get = (%f, %v)", v, ok)
	}

	var b BoolField
	b.Set(true)
	if v, ok := b.Get(); !ok || !v {
		t.Fatalf("BoolField.Get = (%v, %v)", v, ok)
	}

	now := time.Now().UTC().Truncate(time.Second)
	var dt DateTimeField
	dt.Set(now)
	if v, ok := dt.Get(); !ok || !v.Equal(now) {
		t.Fatalf("DateTimeField.Get = (%v, %v)", v, ok)
	}

	var en EnumStringField[testRole]
	en.Set(roleArtisan)
	if v, ok := en.Get(); !ok || v != roleArtisan {
		t.Fatalf("EnumStringField.Get = (%v, %v)", v, ok)
	}

	// String(nil) should not panic and should create a NULL field.
	sn := String(nil)
	if !sn.IsSet() || !sn.IsNull() {
		t.Fatal("String(nil) should be set and null")
	}
}

func TestToOneReference_SetClearsObject(t *testing.T) {
	var r ToOneReference[int64, refClient]
	r.Set(1)
	r.SetObject(&refClient{Name: "Ama"})
	if _, ok := r.Object(); !ok {
		t.Fatal("expected object to be set")
	}

	r.Set(2)
	if _, ok := r.Object(); ok {
		t.Fatal("Set must clear loaded object")
	}
	if v, ok := r.Get(); !ok || v != 2 {
		t.Fatalf("Get = (%d, %v), want (2, true)", v, ok)
	}

	r.SetObject(&refClient{Name: "Kojo"})
	r.SetNull()
	if _, ok := r.Object(); ok {
		t.Fatal("SetNull must clear loaded object")
	}
	if !r.IsSet() || !r.IsNull() {
		t.Fatal("expected stateNull after SetNull")
	}
}

func TestPasswordField_SetClearsHash(t *testing.T) {
	var p PasswordField
	if err := p.Scan("$2a$10$dummyhash"); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	p.Set("new-secret")
	if p.Compare("anything") {
		t.Fatal("hash should be cleared after Set")
	}
	v, err := p.Value()
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if v == "$2a$10$dummyhash" {
		t.Fatal("Value returned stale hash after Set")
	}
}
