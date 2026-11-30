package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"strconv"
	"strings"
)

// BoolField is a nullable bool with validation and sql support.
type BoolField struct {
	field[bool]
}

// Bool creates a BoolField with the given name and value.
func Bool(value *bool) BoolField {
	var f BoolField
	f.SetPtr(value)
	return f
}

// ---------- encoding/json ----------

// UnmarshalJSON implements json.Unmarshaler. It accepts true, false or null.
func (b *BoolField) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		b.SetNull()
		return nil
	}

	var v bool
	if err := json.Unmarshal(data, &v); err != nil {
		return fmt.Errorf("%s must be true or false", label(b.name))
	}
	b.Set(v)
	return nil
}

// ---------- database/sql ----------

// Scan implements sql.Scanner. It accepts bool, 0/1 integers and text
// such as "t", "true" or "1".
func (b *BoolField) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		b.SetNull()
	case bool:
		b.Set(v)
	case int64: // mysql and sqlite store bools as integers
		if v != 0 && v != 1 {
			return fmt.Errorf("%s cannot scan %d as bool", label(b.name), v)
		}
		b.Set(v == 1)
	case []byte:
		return b.setText(string(v))
	case string:
		return b.setText(v)
	default:
		return fmt.Errorf("%s cannot scan %T", label(b.name), src)
	}
	return nil
}

func (b *BoolField) setText(s string) error {
	t, err := strconv.ParseBool(s)
	if err != nil {
		return fmt.Errorf("%s cannot scan %q as bool", label(b.name), s)
	}
	b.Set(t)
	return nil
}

// Value implements driver.Valuer. It returns a bool, or nil for a NULL.
func (b BoolField) Value() (driver.Value, error) {
	if !b.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(b.name))
	}
	if b.IsNull() {
		return nil, nil
	}
	return b.value, nil
}

// ---------- tag compiling ----------

// boolRule is a rule ready to run.
type boolRule struct {
	name string
	fn   func(*BoolField, bool, bool) error
	arg  bool
}

// boolGroup is a set of rules joined by "|", or an omitempty marker.
type boolGroup struct {
	omitempty bool
	rules     []boolRule
}

// parseBoolTag compiles the rules that apply to bools and drops the rest.
func parseBoolTag(tag string) ([]boolGroup, error) {
	groups, err := splitTag(tag)
	if err != nil {
		return nil, err
	}

	var out []boolGroup
	for _, g := range groups {
		if len(g) == 1 && g[0].name == "omitempty" {
			out = append(out, boolGroup{omitempty: true})
			continue
		}

		var bg boolGroup
		for _, r := range g {
			fn, ok := boolRules[r.name]
			if !ok {
				continue // not meaningful for a bool
			}
			rule := boolRule{name: r.name, fn: fn}
			if r.name == "eq" || r.name == "ne" {
				if !r.hasParam {
					return nil, fmt.Errorf("rule %q requires a parameter", r.name)
				}
				v, err := strconv.ParseBool(r.param)
				if err != nil {
					return nil, fmt.Errorf("rule %q has non-boolean parameter %q", r.name, r.param)
				}
				rule.arg = v
			}
			bg.rules = append(bg.rules, rule)
		}
		if len(bg.rules) > 0 {
			out = append(out, bg)
		}
	}
	return out, nil
}

// ---------- validation ----------

// Validate checks the value against a validator style tag, for example
// "notnull,eq=true". Rules that don't apply to bools are ignored.
// It returns nil, an invalid tag error, or an ErrorD holding every failure.
// omitempty treats false as an empty value, avoid omitempty and use notnull instead.
func (b *BoolField) Validate(tag, fieldName string) error {

	if tag == "-" {
		return nil
	}

	if b.name == "" {
		b.name = fieldName
	}

	groups, err := parseBoolTag(tag)
	if err != nil {
		return ekit.ErrorD(
			fmt.Sprintf("invalid validation tag for %s", b.name),
			ekit.ErrInternal,
			err,
		)
	}

	var msgs []string
	for _, g := range groups {
		// omitempty: stop checking when the value is nil or false.
		if g.omitempty {
			if b.IsNull() || !b.value {
				break
			}
			continue
		}

		msg := b.checkGroup(g)
		if msg == "" {
			continue
		}
		msgs = append(msgs, msg)

		// A null value already failed notnull, so more messages would be noise.
		if b.IsNull() && g.rules[0].name == "notnull" {
			break
		}
	}

	if len(msgs) == 0 {
		return nil
	}
	return ekit.ErrorD(fmt.Sprintf("validation failed for %s", b.name), ekit.ErrBadData, nil, msgs...)
}

// checkGroup returns "" if any rule in the group passes, otherwise the
// combined failure message.
func (b *BoolField) checkGroup(g boolGroup) string {
	v := b.Val()

	var failed []string
	for _, r := range g.rules {
		var err error
		if b.IsNull() && r.name != "notnull" {
			err = fmt.Errorf("%s must have a value", b.name)
		} else {
			err = r.fn(b, v, r.arg)
		}
		if err == nil {
			return ""
		}
		failed = append(failed, err.Error())
	}
	return strings.Join(failed, " or ")
}

// boolRules maps tag names to their checks.
var boolRules = map[string]func(*BoolField, bool, bool) error{
	"notnull":  (*BoolField).ruleNotNull,
	"required": (*BoolField).ruleRequired,
	"eq":       (*BoolField).ruleEq,
	"ne":       (*BoolField).ruleNe,
}

// ruleNotNull fails when the value is nil.
func (b *BoolField) ruleNotNull(bool, bool) error {
	if b.IsNull() {
		return fmt.Errorf("%s must not be null", b.name)
	}
	return nil
}

// ruleRequired fails on nil or false.
func (b *BoolField) ruleRequired(v, _ bool) error {
	if !v {
		return fmt.Errorf("%s is required", b.name)
	}
	return nil
}

// ruleEq checks v == param.
func (b *BoolField) ruleEq(v, want bool) error {
	if v != want {
		return fmt.Errorf("%s must be %t", b.name, want)
	}
	return nil
}

// ruleNe checks v != param.
func (b *BoolField) ruleNe(v, not bool) error {
	if v == not {
		return fmt.Errorf("%s must not be %t", b.name, not)
	}
	return nil
}
