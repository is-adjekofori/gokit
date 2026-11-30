package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"testing"
)

type refClient struct{ Name string }

type refUserID int64

// refNode refers to itself, which only compiles because the object is
// stored as *O.
type refNode struct {
	Parent ToOneReference[int64, refNode]
}

// refScannerID is an index type whose pointer implements sql.Scanner,
// like uuid.UUID.
type refScannerID struct{ v string }

func (s *refScannerID) Scan(src any) error {
	b, ok := src.([]byte)
	if !ok {
		return fmt.Errorf("want []byte, got %T", src)
	}
	s.v = "scanned:" + string(b)
	return nil
}

func ptr[T any](v T) *T { return &v }

func TestToOneReference_ScanValueRoundTrip(t *testing.T) {
	tests := []struct {
		name    string
		src     any
		wantID  *int64
		wantVal driver.Value
	}{
		{"null", nil, nil, nil},
		{"int64", int64(7), ptr(int64(7)), int64(7)},
		{"bytes", []byte("42"), ptr(int64(42)), int64(42)},
		{"string", "9", ptr(int64(9)), int64(9)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var r ToOneReference[int64, refClient]
			if err := r.Scan(tt.src); err != nil {
				t.Fatalf("Scan: %v", err)
			}
			got := r.GetValue()
			if (got == nil) != (tt.wantID == nil) || (got != nil && *got != *tt.wantID) {
				t.Fatalf("GetValue = %v, want %v", got, tt.wantID)
			}
			v, err := r.Value()
			if err != nil {
				t.Fatalf("Value after Scan: %v", err)
			}
			if v != tt.wantVal {
				t.Fatalf("Value = %v (%T), want %v", v, v, tt.wantVal)
			}
		})
	}
}

func TestToOneReference_ScanErrors(t *testing.T) {
	tests := []struct {
		name string
		scan func() error
	}{
		{"float into int", func() error { var r ToOneReference[int64, refClient]; return r.Scan(3.5) }},
		{"non-numeric bytes", func() error { var r ToOneReference[int64, refClient]; return r.Scan([]byte(`{"Name":"x"}`)) }},
		{"overflow int8", func() error { var r ToOneReference[int8, refClient]; return r.Scan(int64(300)) }},
		{"negative into uint", func() error { var r ToOneReference[uint32, refClient]; return r.Scan(int64(-1)) }},
		{"int into string", func() error { var r ToOneReference[string, refClient]; return r.Scan(int64(1)) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.scan(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestToOneReference_ScanErrorLeavesValueUnchanged(t *testing.T) {
	r := Ref[int64, refClient]("client_id", ptr(int64(5)))
	if err := r.Scan(3.5); err == nil {
		t.Fatal("expected an error")
	}
	if got := r.GetValue(); got == nil || *got != 5 {
		t.Fatalf("GetValue = %v, want 5", got)
	}
}

func TestToOneReference_ScanErrorUsesLabel(t *testing.T) {
	var r ToOneReference[int64, refClient]
	err := r.Scan(3.5)
	if err == nil || err.Error()[:5] != "value" {
		t.Fatalf("error = %v, want it to start with %q", err, "value")
	}
	r2 := Ref[int64, refClient]("client_id", nil)
	err = r2.Scan(3.5)
	if err == nil || err.Error()[:9] != "client_id" {
		t.Fatalf("error = %v, want it to start with %q", err, "client_id")
	}
}

func TestToOneReference_ScanConvertsKinds(t *testing.T) {
	var named ToOneReference[refUserID, refClient]
	if err := named.Scan(int64(5)); err != nil || *named.GetValue() != 5 {
		t.Fatalf("named int: got %v, err %v", named.GetValue(), err)
	}
	var i32 ToOneReference[int32, refClient]
	if err := i32.Scan(int64(math.MaxInt32)); err != nil || *i32.GetValue() != math.MaxInt32 {
		t.Fatalf("int32: got %v, err %v", i32.GetValue(), err)
	}
	var u ToOneReference[uint64, refClient]
	if err := u.Scan([]byte("18446744073709551615")); err != nil || *u.GetValue() != math.MaxUint64 {
		t.Fatalf("uint64: got %v, err %v", u.GetValue(), err)
	}
	var s ToOneReference[string, refClient]
	if err := s.Scan([]byte("abc")); err != nil || *s.GetValue() != "abc" {
		t.Fatalf("string: got %v, err %v", s.GetValue(), err)
	}
	var sc ToOneReference[refScannerID, refClient]
	if err := sc.Scan([]byte("x")); err != nil || sc.GetValue().v != "scanned:x" {
		t.Fatalf("scanner: got %v, err %v", sc.GetValue(), err)
	}
}

func TestToOneReference_ValueNotSet(t *testing.T) {
	var r ToOneReference[int64, refClient]
	if _, err := r.Value(); err == nil {
		t.Fatal("expected an error for an unset reference")
	}
	r.SetNull()
	if v, err := r.Value(); err != nil || v != nil {
		t.Fatalf("Value = %v, %v; want nil, nil", v, err)
	}
}

func TestToOneReference_MarshalJSON(t *testing.T) {
	type job struct {
		Client ToOneReference[int64, refClient]
	}
	j := job{}
	j.Client.Set(int64(7))
	j.Client.SetObject(&refClient{Name: "ignored"})

	for name, v := range map[string]any{"by value": j, "by pointer": &j} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(b) != `{"Client":7}` {
			t.Fatalf("%s: got %s, want {\"Client\":7}", name, b)
		}
	}

	var empty job
	b, _ := json.Marshal(empty)
	if string(b) != `{"Client":null}` {
		t.Fatalf("nil index: got %s", b)
	}
}

func TestToOneReference_UnmarshalJSON(t *testing.T) {
	var r ToOneReference[int64, refClient]
	r.SetObject(&refClient{})
	if err := json.Unmarshal([]byte(`12`), &r); err != nil || *r.GetValue() != 12 {
		t.Fatalf("got %v, err %v", r.GetValue(), err)
	}
	if _, ok := r.Object(); ok {
		t.Fatal("object should be cleared after UnmarshalJSON")
	}
	if err := json.Unmarshal([]byte(`null`), &r); err != nil || r.GetValue() != nil {
		t.Fatalf("null: got %v, err %v", r.GetValue(), err)
	}
	if _, err := r.Value(); err != nil {
		t.Fatalf("null should count as set: %v", err)
	}
	if err := json.Unmarshal([]byte(`"x"`), &r); err == nil {
		t.Fatal("expected an error for a string")
	}
}

func TestToOneReference_Object(t *testing.T) {
	r := Ref[int64, refClient]("client_id", ptr(int64(1)))
	if obj, ok := r.Object(); ok || obj != nil {
		t.Fatal("no object should be loaded yet")
	}
	r.SetObject(&refClient{Name: "Ama"})
	if obj, ok := r.Object(); !ok || obj.Name != "Ama" {
		t.Fatalf("Object = %v, %v", obj, ok)
	}
	// Loading an object never changes the index.
	if *r.GetValue() != 1 {
		t.Fatal("SetObject changed the index")
	}
	// Changing the index or scanning clears the stale object.
	r.Set(int64(2))
	if _, ok := r.Object(); ok {
		t.Fatal("SetValue should clear the object")
	}
	r.SetObject(&refClient{})
	_ = r.Scan(int64(3))
	if _, ok := r.Object(); ok {
		t.Fatal("Scan should clear the object")
	}
}

func TestToOneReference_SelfReference(t *testing.T) {
	var n refNode
	n.Parent.Set(int64(1))
	n.Parent.SetObject(&refNode{})
	if _, ok := n.Parent.Object(); !ok {
		t.Fatal("expected loaded parent")
	}
}

func TestToOneReference_GetValueReturnsCopy(t *testing.T) {
	r := Ref[int64, refClient]("client_id", ptr(int64(1)))
	*r.GetValue() = 99
	if *r.GetValue() != 1 {
		t.Fatal("GetValue must return a copy")
	}
}

func TestToOneReference_SetDefault(t *testing.T) {
	var r ToOneReference[int64, refClient]
	r.SetDefault(4)
	if *r.GetValue() != 4 {
		t.Fatal("SetDefault on unset reference")
	}
	r.SetDefault(8)
	if *r.GetValue() != 4 {
		t.Fatal("SetDefault must not overwrite a set value")
	}
}

func TestToOneReference_Validate(t *testing.T) {
	tests := []struct {
		name    string
		id      *int64
		set     bool
		tag     string
		wantErr bool
	}{
		{"required ok", ptr(int64(3)), true, "required,gt=0", false},
		{"required zero", ptr(int64(0)), true, "required", true},
		{"required nil", nil, true, "required", true},
		{"gt fail", ptr(int64(0)), true, "notnull,gt=0", true},
		{"notnull nil", nil, true, "notnull", true},
		{"omitempty nil", nil, true, "omitempty,gt=5", false},
		{"omitempty set fails", ptr(int64(2)), true, "omitempty,gt=5", true},
		{"skip", nil, false, "-", false},
		{"bad tag", ptr(int64(1)), true, "gt", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var r ToOneReference[int64, refClient]
			if tt.set {
				r.SetValue(tt.id)
			}
			err := r.Validate(tt.tag, "client_id")
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate(%q) err = %v, wantErr %v", tt.tag, err, tt.wantErr)
			}
		})
	}
}

func TestToOneReference_ValidateUUID(t *testing.T) {
	var r ToOneReference[string, refClient]
	r.Set("not-a-uuid")
	if err := r.Validate("uuid", "id"); err == nil {
		t.Fatal("expected uuid failure")
	}
	r.Set("123e4567-e89b-12d3-a456-426614174000")
	if err := r.Validate("uuid", "id"); err != nil {
		t.Fatalf("valid uuid: %v", err)
	}
}

// Other fields must also marshal correctly when the parent is passed by value.
func TestFields_MarshalByValue(t *testing.T) {
	type row struct {
		I Int64Field
		S StringField
		B BoolField
		F Float64Field
	}
	r := row{}
	r.I.Set(int64(1))
	r.S.Set("a")
	r.B.Set(true)
	r.F.Set(1.5)
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"I":1,"S":"a","B":true,"F":1.5}`
	if string(b) != want {
		t.Fatalf("got %s, want %s", b, want)
	}
}

func TestFields_DriverValuerByValue(t *testing.T) {
	var (
		_ driver.Valuer = Int64Field{}
		_ driver.Valuer = StringField{}
		_ driver.Valuer = BoolField{}
		_ driver.Valuer = Float64Field{}
		_ driver.Valuer = DateTimeField{}
		_ driver.Valuer = PasswordField{}
		_ driver.Valuer = EnumStringField[testRole]{}
		_ driver.Valuer = ToOneReference[int64, refClient]{}
	)
}
