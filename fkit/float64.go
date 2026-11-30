package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"strconv"
	"strings"
)

// Float64Field is a nullable Float64 with validation and sql support.
type Float64Field struct {
	field[float64]
}

// Float64 creates an Float64Field with the given name and value.
func Float64(value *float64) *Float64Field {
	f := &Float64Field{}
	f.SetPtr(value)
	return f
}

// ---------- encoding/json ----------

// UnmarshalJSON implements json.Unmarshaler. It accepts a JSON number or null.
func (i *Float64Field) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		i.SetNull()
		return nil
	}

	var n float64
	if err := json.Unmarshal(data, &n); err != nil {
		return fmt.Errorf("%s must be a number", label(i.name))
	}
	i.Set(n)
	return nil
}

// ---------- database/sql ----------

// Scan implements sql.Scanner.
func (i *Float64Field) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		i.SetNull()
	case float64:
		i.Set(v)
	case []byte: // some drivers (e.g. mysql text protocol) return numbers as bytes
		n, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return fmt.Errorf("%s cannot scan %q as Float64", label(i.name), v)
		}
		i.Set(n)
	case string:
		n, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Errorf("%s cannot scan %q as Float64", label(i.name), v)
		}
		i.Set(n)
	default:
		return fmt.Errorf("%s cannot scan %T", label(i.name), src)
	}
	return nil
}

// Value implements driver.Valuer. It returns an Float64, or nil for a NULL.
func (i Float64Field) Value() (driver.Value, error) {
	if !i.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(i.name))
	}
	if i.IsNull() {
		return nil, nil
	}
	return i.value, nil
}

// ---------- tag compiling ----------

// floatArg holds a rule's parsed parameter.
type floatArg struct {
	n   float64   // single numeric param (min, max, eq, ...)
	set []float64 // oneof values
	raw string    // original param text, used in messages
}

// floatRule is a rule ready to run.
type floatRule struct {
	name string
	fn   func(*Float64Field, float64, floatArg) error
	arg  floatArg
}

// floatGroup is a set of rules joined by "|", or an omitempty marker.
type floatGroup struct {
	omitempty bool
	rules     []floatRule
}

// parseFloatTag parses the tag and compiles the rules that apply to integers.
// Rules that don't apply to integers are dropped.
func parseFloatTag(tag string) ([]floatGroup, error) {
	groups, err := parseTag(tag)
	if err != nil {
		return nil, err
	}

	var out []floatGroup
	for _, g := range groups {
		if len(g) == 1 && g[0].name == "omitempty" {
			out = append(out, floatGroup{omitempty: true})
			continue
		}

		var ig floatGroup
		for _, r := range g {
			fn, ok := floatRules[r.name]
			if !ok {
				continue // not meaningful for an int
			}
			rule := floatRule{name: r.name, fn: fn, arg: floatArg{raw: r.param}}

			switch r.name {
			case "min", "gte", "max", "lte", "gt", "lt", "eq", "ne":
				n, err := strconv.ParseFloat(r.param, 64)
				if err != nil {
					return nil, fmt.Errorf("rule %q has non-integer parameter %q", r.name, r.param)
				}
				rule.arg.n = n
			case "oneof":
				for _, f := range strings.Fields(r.param) {
					n, err := strconv.ParseFloat(f, 64)
					if err != nil {
						return nil, fmt.Errorf("rule %q has non-integer value %q", r.name, f)
					}
					rule.arg.set = append(rule.arg.set, n)
				}
			}
			ig.rules = append(ig.rules, rule)
		}
		if len(ig.rules) > 0 {
			out = append(out, ig)
		}
	}
	return out, nil
}

// ---------- validation ----------

// Validate checks the value against a validator style tag, for example
// "required,min=1,max=100". Rules that don't apply to integers are ignored.
// It returns nil, an invalid tag error, or an ErrorD holding every failure.
func (i *Float64Field) Validate(tag, fieldName string) error {

	if tag == "-" {
		return nil
	}

	if i.name == "" {
		i.name = fieldName
	}

	groups, err := parseFloatTag(tag)
	if err != nil {
		return ekit.ErrorD(
			fmt.Sprintf("invalid validation tag for %s", i.name),
			ekit.ErrInternal,
			err,
		)
	}

	var msgs []string
	for _, g := range groups {
		// omitempty: stop checking when the value is nil or zero.
		if g.omitempty {
			if i.IsNull() || i.value == 0 {
				break
			}
			continue
		}

		msg := i.checkGroup(g)
		if msg == "" {
			continue
		}
		msgs = append(msgs, msg)

		// A null value already failed notnull, so more messages would be noise.
		if i.IsNull() && g.rules[0].name == "notnull" {
			break
		}
	}

	if len(msgs) == 0 {
		return nil
	}
	return ekit.ErrorD(fmt.Sprintf("validation failed for %s", i.name), ekit.ErrBadData, nil, msgs...)
}

// checkGroup returns "" if any rule in the group passes, otherwise the
// combined failure message.
func (i *Float64Field) checkGroup(g floatGroup) string {
	v := i.Val()

	var failed []string
	for _, r := range g.rules {
		var err error
		if i.IsNull() && r.name != "notnull" {
			// Every rule except notnull needs a value, so nil is a failure.
			err = fmt.Errorf("%s must have a value", i.name)
		} else {
			err = r.fn(i, v, r.arg)
		}
		if err == nil {
			return ""
		}
		failed = append(failed, err.Error())
	}
	return strings.Join(failed, " or ")
}

// floatRules maps tag names to their checks.
var floatRules = map[string]func(*Float64Field, float64, floatArg) error{
	"notnull":  (*Float64Field).ruleNotNull,
	"required": (*Float64Field).ruleRequired,
	"min":      (*Float64Field).ruleMin,
	"gte":      (*Float64Field).ruleMin,
	"max":      (*Float64Field).ruleMax,
	"lte":      (*Float64Field).ruleMax,
	"gt":       (*Float64Field).ruleGt,
	"lt":       (*Float64Field).ruleLt,
	"eq":       (*Float64Field).ruleEq,
	"ne":       (*Float64Field).ruleNe,
	"oneof":    (*Float64Field).ruleOneOf,
}

// ruleNotNull fails when the value is nil.
func (i *Float64Field) ruleNotNull(float64, floatArg) error {
	if i.IsNull() {
		return fmt.Errorf("%s must not be null", i.name)
	}
	return nil
}

// ruleRequired fails on nil or zero.
func (i *Float64Field) ruleRequired(v float64, _ floatArg) error {
	if v == 0 {
		return fmt.Errorf("%s is required", i.name)
	}
	return nil
}

// ruleMin checks v >= param (also used for gte).
func (i *Float64Field) ruleMin(v float64, a floatArg) error {
	if v < a.n {
		return fmt.Errorf("%s must be at least %f", i.name, a.n)
	}
	return nil
}

// ruleMax checks v <= param (also used for lte).
func (i *Float64Field) ruleMax(v float64, a floatArg) error {
	if v > a.n {
		return fmt.Errorf("%s must be at most %f", i.name, a.n)
	}
	return nil
}

// ruleGt checks v > param.
func (i *Float64Field) ruleGt(v float64, a floatArg) error {
	if v <= a.n {
		return fmt.Errorf("%s must be greater than %f", i.name, a.n)
	}
	return nil
}

// ruleLt checks v < param.
func (i *Float64Field) ruleLt(v float64, a floatArg) error {
	if v >= a.n {
		return fmt.Errorf("%s must be less than %f", i.name, a.n)
	}
	return nil
}

// ruleEq checks v == param.
func (i *Float64Field) ruleEq(v float64, a floatArg) error {
	if v != a.n {
		return fmt.Errorf("%s must be equal to %f", i.name, a.n)
	}
	return nil
}

// ruleNe checks v != param.
func (i *Float64Field) ruleNe(v float64, a floatArg) error {
	if v == a.n {
		return fmt.Errorf("%s must not be equal to %f", i.name, a.n)
	}
	return nil
}

// ruleOneOf checks v is one of the space separated values.
func (i *Float64Field) ruleOneOf(v float64, a floatArg) error {
	for _, n := range a.set {
		if v == n {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of: %s", i.name, a.raw)
}
