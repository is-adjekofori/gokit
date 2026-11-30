package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"strconv"
	"strings"
)

// Int64Field is a nullable int64 with validation and sql support.
type Int64Field struct {
	field[int64]
}

// Int64 creates an Int64Field with the given name and value.
func Int64(value *int64) *Int64Field {
	f := &Int64Field{}
	f.SetPtr(value)
	return f
}

// ---------- encoding/json ----------

// UnmarshalJSON implements json.Unmarshaler. It accepts a JSON integer or null.
func (i *Int64Field) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		i.SetNull()
		return nil
	}

	var n int64
	if err := json.Unmarshal(data, &n); err != nil {
		return fmt.Errorf("%s must be an integer", label(i.name))
	}
	i.Set(n)
	return nil
}

// ---------- database/sql ----------

// Scan implements sql.Scanner.
func (i *Int64Field) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		i.SetNull()
	case int64:
		i.Set(v)
	case []byte: // some drivers (e.g. mysql text protocol) return numbers as bytes
		n, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			return fmt.Errorf("%s cannot scan %q as int64", label(i.name), v)
		}
		i.Set(n)
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("%s cannot scan %q as int64", label(i.name), v)
		}
		i.Set(n)
	default:
		return fmt.Errorf("%s cannot scan %T", label(i.name), src)
	}
	return nil
}

// Value implements driver.Valuer. It returns an int64, or nil for a NULL.
func (i Int64Field) Value() (driver.Value, error) {
	if !i.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(i.name))
	}
	if i.IsNull() {
		return nil, nil
	}
	return i.value, nil
}

// ---------- tag compiling ----------

// intArg holds a rule's parsed parameter.
type intArg struct {
	n   int64   // single numeric param (min, max, eq, ...)
	set []int64 // oneof values
	raw string  // original param text, used in messages
}

// intRule is a rule ready to run.
type intRule struct {
	name string
	fn   func(*Int64Field, int64, intArg) error
	arg  intArg
}

// intGroup is a set of rules joined by "|", or an omitempty marker.
type intGroup struct {
	omitempty bool
	rules     []intRule
}

// parseIntTag parses the tag and compiles the rules that apply to integers.
// Rules that don't apply to integers are dropped.
func parseIntTag(tag string) ([]intGroup, error) {
	groups, err := parseTag(tag)
	if err != nil {
		return nil, err
	}

	var out []intGroup
	for _, g := range groups {
		if len(g) == 1 && g[0].name == "omitempty" {
			out = append(out, intGroup{omitempty: true})
			continue
		}

		var ig intGroup
		for _, r := range g {
			fn, ok := intRules[r.name]
			if !ok {
				continue // not meaningful for an int
			}
			rule := intRule{name: r.name, fn: fn, arg: intArg{raw: r.param}}

			switch r.name {
			case "min", "gte", "max", "lte", "gt", "lt", "eq", "ne":
				n, err := strconv.ParseInt(r.param, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("rule %q has non-integer parameter %q", r.name, r.param)
				}
				rule.arg.n = n
			case "oneof":
				for _, f := range strings.Fields(r.param) {
					n, err := strconv.ParseInt(f, 10, 64)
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
func (i *Int64Field) Validate(tag, fieldName string) error {

	if tag == "-" {
		return nil
	}

	if i.name == "" {
		i.name = fieldName
	}

	groups, err := parseIntTag(tag)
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
func (i *Int64Field) checkGroup(g intGroup) string {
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

// intRules maps tag names to their checks.
var intRules = map[string]func(*Int64Field, int64, intArg) error{
	"notnull":  (*Int64Field).ruleNotNull,
	"required": (*Int64Field).ruleRequired,
	"min":      (*Int64Field).ruleMin,
	"gte":      (*Int64Field).ruleMin,
	"max":      (*Int64Field).ruleMax,
	"lte":      (*Int64Field).ruleMax,
	"gt":       (*Int64Field).ruleGt,
	"lt":       (*Int64Field).ruleLt,
	"eq":       (*Int64Field).ruleEq,
	"ne":       (*Int64Field).ruleNe,
	"oneof":    (*Int64Field).ruleOneOf,
}

// ruleNotNull fails when the value is nil.
func (i *Int64Field) ruleNotNull(int64, intArg) error {
	if i.IsNull() {
		return fmt.Errorf("%s must not be null", i.name)
	}
	return nil
}

// ruleRequired fails on nil or zero.
func (i *Int64Field) ruleRequired(v int64, _ intArg) error {
	if v == 0 {
		return fmt.Errorf("%s is required", i.name)
	}
	return nil
}

// ruleMin checks v >= param (also used for gte).
func (i *Int64Field) ruleMin(v int64, a intArg) error {
	if v < a.n {
		return fmt.Errorf("%s must be at least %d", i.name, a.n)
	}
	return nil
}

// ruleMax checks v <= param (also used for lte).
func (i *Int64Field) ruleMax(v int64, a intArg) error {
	if v > a.n {
		return fmt.Errorf("%s must be at most %d", i.name, a.n)
	}
	return nil
}

// ruleGt checks v > param.
func (i *Int64Field) ruleGt(v int64, a intArg) error {
	if v <= a.n {
		return fmt.Errorf("%s must be greater than %d", i.name, a.n)
	}
	return nil
}

// ruleLt checks v < param.
func (i *Int64Field) ruleLt(v int64, a intArg) error {
	if v >= a.n {
		return fmt.Errorf("%s must be less than %d", i.name, a.n)
	}
	return nil
}

// ruleEq checks v == param.
func (i *Int64Field) ruleEq(v int64, a intArg) error {
	if v != a.n {
		return fmt.Errorf("%s must be equal to %d", i.name, a.n)
	}
	return nil
}

// ruleNe checks v != param.
func (i *Int64Field) ruleNe(v int64, a intArg) error {
	if v == a.n {
		return fmt.Errorf("%s must not be equal to %d", i.name, a.n)
	}
	return nil
}

// ruleOneOf checks v is one of the space separated values.
func (i *Int64Field) ruleOneOf(v int64, a intArg) error {
	for _, n := range a.set {
		if v == n {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of: %s", i.name, a.raw)
}
