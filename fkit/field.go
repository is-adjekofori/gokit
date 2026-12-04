package fkit

import "encoding/json"

// fieldState tracks the three-state lifecycle of an fkit field.
type fieldState uint8

const (
	stateUnset fieldState = iota // never assigned; Value() returns an error
	stateNull                    // explicitly set to NULL
	stateSet                     // holds a concrete value
)

// field is the shared generic base embedded by all fkit field types.
type field[T any] struct {
	name  string
	value T
	state fieldState
}

// ---------- setter/getter ----------

// Set sets the field to v and marks it as set.
func (f *field[T]) Set(v T) {
	f.value = v
	f.state = stateSet
}

// SetNull explicitly sets the field to NULL.
func (f *field[T]) SetNull() {
	var zero T
	f.value = zero
	f.state = stateNull
}

// SetPtr sets the field from a pointer: nil sets NULL, non-nil sets *v.
func (f *field[T]) SetPtr(v *T) {
	if v == nil {
		f.SetNull()
		return
	}
	f.Set(*v)
}

// SetDefault sets the field to defaultVal if no value (or NULL) has been set yet.
func (f *field[T]) SetDefault(defaultVal T) {
	if f.state == stateUnset {
		f.Set(defaultVal)
	}
}

// SetNullDefault sets the field to NULL if no value (or NULL) has been set yet.
func (f *field[T]) SetNullDefault() {
	if f.state == stateUnset {
		f.SetNull()
	}
}

// Get returns the value and true if the field holds a non-null value,
// or the zero value of T and false if the field is unset or NULL.
func (f field[T]) Get() (T, bool) {
	if f.state != stateSet {
		var zero T
		return zero, false
	}
	return f.value, true
}

// Val returns the value if set, or the zero value of T if unset or NULL.
func (f field[T]) Val() T {
	if f.state != stateSet {
		var zero T
		return zero
	}
	return f.value
}

// Or returns the value if set, otherwise fallback.
func (f field[T]) Or(fallback T) T {
	if f.state == stateSet {
		return f.value
	}
	return fallback
}

// Ptr returns a pointer to a copy of the value, or nil if unset or NULL.
func (f field[T]) Ptr() *T {
	if f.state != stateSet {
		return nil
	}
	v := f.value
	return &v
}

// IsNull reports whether the field has no concrete value (either unset or NULL).
func (f field[T]) IsNull() bool {
	return f.state != stateSet
}

// IsSet reports whether the field has been explicitly assigned (to a value or NULL).
func (f field[T]) IsSet() bool {
	return f.state != stateUnset
}

// ---------- legacy setter/getter ----------

// SetValue sets the field from a pointer. Kept for backwards compatibility;
// prefer Set, SetNull, or SetPtr.
func (f *field[T]) SetValue(val *T) {
	f.SetPtr(val)
}

// GetValue returns a pointer to a copy of the value, or nil if unset or NULL.
// Kept for backwards compatibility; prefer Get, Val, Or, or Ptr.
func (f field[T]) GetValue() *T {
	return f.Ptr()
}

// ---------- encoding/json ----------

// MarshalJSON implements json.Marshaler. An unset or NULL field becomes null.
func (f field[T]) MarshalJSON() ([]byte, error) {
	if f.state != stateSet {
		return []byte("null"), nil
	}
	return json.Marshal(f.value)
}
