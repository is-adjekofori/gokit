package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"strings"
)

// EnumStringField is a nullable string-backed enum with validation and sql support.
type EnumStringField[T ~string] struct {
	field[T]
}

// EnumString creates an EnumStringField with the given value.
func EnumString[T ~string](value *T) *EnumStringField[T] {
	f := &EnumStringField[T]{}
	f.SetPtr(value)
	return f
}

// Is reports whether the field holds a concrete value equal to v.
// Returns false if the field is unset or NULL, even when v is the empty string.
func (e EnumStringField[T]) Is(v T) bool {
	return e.state == stateSet && e.value == v
}

// ---------- encoding/json ----------

// UnmarshalJSON implements json.Unmarshaler. It accepts a JSON string or null.
func (e *EnumStringField[T]) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		e.SetNull()
		return nil
	}

	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("unmarshal `EnumStringField`: %s must be a string", label(e.name))
	}
	e.Set(T(s))
	return nil
}

// ---------- database/sql ----------

// Scan implements sql.Scanner.
func (e *EnumStringField[T]) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		e.SetNull()
	case T:
		e.Set(v)
	case string:
		e.Set(T(v))
	case []byte: // some drivers (e.g. mysql) return text as bytes
		e.Set(T(string(v)))
	default:
		return fmt.Errorf("%s cannot scan %T", label(e.name), src)
	}
	return nil
}

// Value implements driver.Valuer. It returns a string, or nil for a NULL.
func (e EnumStringField[T]) Value() (driver.Value, error) {
	if !e.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(e.name))
	}
	if e.IsNull() {
		return nil, nil
	}
	return string(e.value), nil
}

// ---------- validation ----------

// Validate checks the value against a validator style tag, for example
// "notnull,required,oneof=client artisan". Rules that don't apply to
// string enums are ignored.
// It returns nil, an invalid tag error, or an ErrorD holding every failure.
func (e *EnumStringField[T]) Validate(tag, fieldName string) error {
	if tag == "-" {
		return nil
	}

	if e.name == "" {
		e.name = fieldName
	}

	groups, err := parseTag(tag)
	if err != nil {
		return ekit.ErrorD(
			fmt.Sprintf("invalid validation tag for %s", label(e.name)),
			ekit.ErrInternal,
			err,
		)
	}

	var msgs []string
	for _, g := range groups {
		// omitempty: stop checking when there is nothing to check.
		if len(g) == 1 && g[0].name == "omitempty" {
			if e.str() == "" {
				break
			}
			continue
		}

		msg := e.checkGroup(g)
		if msg == "" {
			continue
		}
		msgs = append(msgs, msg)

		// A null value already failed notnull, so more messages would be noise.
		if g[0].name == "notnull" && e.IsNull() {
			break
		}
	}

	if len(msgs) == 0 {
		return nil
	}
	return ekit.ErrorD(fmt.Sprintf("validation failed for %s", label(e.name)), ekit.ErrBadData, nil, msgs...)
}

// checkGroup runs the rules in a group and returns "" if any of them pass
// (or none apply to string enums), otherwise the combined failure message.
func (e *EnumStringField[T]) checkGroup(g tagGroup) string {
	var failed []string
	ran := false
	for _, r := range g {
		if !enumStringRules[r.name] {
			continue // not meaningful for a string enum
		}
		ran = true

		err := e.checkRule(r)
		// Rules that can't fail on an empty string still must fail on nil.
		if err == nil && e.IsNull() {
			err = fmt.Errorf("%s must have a value", label(e.name))
		}
		if err == nil {
			return ""
		}
		failed = append(failed, err.Error())
	}
	if !ran {
		return ""
	}
	return strings.Join(failed, " or ")
}

var enumStringRules = map[string]bool{
	"notnull":  true,
	"required": true,
	"eq":       true,
	"ne":       true,
	"oneof":    true,
}

func (e *EnumStringField[T]) checkRule(r tagRule) error {
	name := label(e.name)
	switch r.name {
	case "notnull":
		if e.IsNull() {
			return fmt.Errorf("%s must not be null", name)
		}
	case "required":
		if e.str() == "" {
			return fmt.Errorf("%s is required", name)
		}
	case "eq":
		if e.str() != r.param {
			return fmt.Errorf("%s must be equal to %q", name, r.param)
		}
	case "ne":
		if e.str() == r.param {
			return fmt.Errorf("%s must not be equal to %q", name, r.param)
		}
	case "oneof":
		for _, opt := range strings.Fields(r.param) {
			if e.str() == opt {
				return nil
			}
		}
		return fmt.Errorf("%s must be one of: %s", name, r.param)
	}
	return nil
}

// str returns the value as a string, or "" when it is nil.
func (e *EnumStringField[T]) str() string {
	return string(e.Val())
}
