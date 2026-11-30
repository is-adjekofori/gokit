package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"strings"
	"time"
)

// now is the clock used by validation. Tests can replace it.
var now = time.Now

// DateTimeField is a nullable time with validation and sql support.
type DateTimeField struct {
	field[time.Time]
}

// DateTime creates a DateTimeField with the given name and value.
func DateTime(value *time.Time) DateTimeField {
	var f DateTimeField
	f.SetPtr(value)
	return f
}

// ---------- encoding/json ----------

// UnmarshalJSON implements json.Unmarshaler. It accepts an RFC 3339 string
// or null. A plain date like 2026-01-31 or an empty string "" is rejected
func (d *DateTimeField) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		d.SetNull()
		return nil
	}

	var t time.Time
	if err := json.Unmarshal(data, &t); err != nil {
		return fmt.Errorf("%s must be an RFC 3339 timestamp, e.g. 2026-01-31T09:30:00Z", label(d.name))
	}
	d.Set(t)
	return nil
}

// ---------- database/sql ----------

// Layouts tried when a driver hands back time as text or bytes.
var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02",
}

func parseTimeText(s string) (time.Time, error) {
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognised time format %q", s)
}

// Scan implements sql.Scanner. It accepts time.Time, and text or bytes
// in the common timestamp layouts.
func (d *DateTimeField) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		d.SetNull()
	case time.Time:
		d.Set(v)
	case []byte: // drivers without parseTime return timestamps as bytes
		t, err := parseTimeText(string(v))
		if err != nil {
			return fmt.Errorf("%s cannot scan %q as time", label(d.name), v)
		}
		d.Set(t)
	case string:
		t, err := parseTimeText(v)
		if err != nil {
			return fmt.Errorf("%s cannot scan %q as time", label(d.name), v)
		}
		d.Set(t)
	default:
		return fmt.Errorf("%s cannot scan %T", label(d.name), src)
	}
	return nil
}

// Value implements driver.Valuer. It returns a time.Time, or nil for a NULL.
func (d DateTimeField) Value() (driver.Value, error) {
	if !d.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(d.name))
	}
	if d.IsNull() {
		return nil, nil
	}
	return d.value, nil
}

// ---------- tag compiling ----------

// timeArg is a rule's parsed parameter: a fixed time, or an offset from now.
type timeArg struct {
	abs time.Time
	off time.Duration
	rel bool // when true the target is now()+off, resolved at validation time
}

func (a timeArg) target() time.Time {
	if a.rel {
		return now().Add(a.off)
	}
	return a.abs
}

func (a timeArg) String() string {
	if a.rel && a.off == 0 {
		return "now"
	}
	return a.target().UTC().Format(time.RFC3339)
}

// parseTimeParam reads a timestamp, a date, a duration offset, or "" for now.
func parseTimeParam(p string) (timeArg, error) {
	if p == "" {
		return timeArg{rel: true}, nil
	}
	for _, l := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(l, p); err == nil {
			return timeArg{abs: t}, nil
		}
	}
	if d, err := time.ParseDuration(p); err == nil {
		return timeArg{off: d, rel: true}, nil
	}
	return timeArg{}, fmt.Errorf("parameter %q is not an RFC 3339 time, a date, or a duration", p)
}

// timeRule is a rule ready to run.
type timeRule struct {
	name string
	fn   func(*DateTimeField, time.Time, timeArg) error
	arg  timeArg
}

// timeGroup is a set of rules joined by "|", or an omitempty marker.
type timeGroup struct {
	omitempty bool
	rules     []timeRule
}

// parseTimeTag compiles the rules that apply to times and drops the rest.
func parseTimeTag(tag string) ([]timeGroup, error) {
	groups, err := splitTag(tag)
	if err != nil {
		return nil, err
	}

	var out []timeGroup
	for _, g := range groups {
		if len(g) == 1 && g[0].name == "omitempty" {
			out = append(out, timeGroup{omitempty: true})
			continue
		}

		var tg timeGroup
		for _, r := range g {
			fn, ok := timeRules[r.name]
			if !ok {
				continue // not meaningful for a time
			}
			rule := timeRule{name: r.name, fn: fn}

			switch r.name {
			case "eq", "ne":
				if r.param == "" {
					return nil, fmt.Errorf("rule %q requires a parameter", r.name)
				}
				fallthrough
			case "gt", "gte", "lt", "lte":
				a, err := parseTimeParam(r.param)
				if err != nil {
					return nil, fmt.Errorf("rule %q: %v", r.name, err)
				}
				rule.arg = a
			}
			tg.rules = append(tg.rules, rule)
		}
		if len(tg.rules) > 0 {
			out = append(out, tg)
		}
	}
	return out, nil
}

// ---------- validation ----------

// Validate checks the value against a validator style tag, for example
// "notnull,gt=2020-01-01,lte". Rules that don't apply to times are ignored.
// It returns nil, an invalid tag error, or an ErrorD holding every failure.
func (d *DateTimeField) Validate(tag, fieldName string) error {
	if tag == "-" {
		return nil
	}

	if d.name == "" {
		d.name = fieldName
	}
	groups, err := parseTimeTag(tag)
	if err != nil {
		return ekit.ErrorD(
			fmt.Sprintf("invalid validation tag for %s", d.name),
			ekit.ErrInternal,
			err,
		)
	}

	var msgs []string
	for _, g := range groups {
		// omitempty: stop checking when the value is nil or the zero time.
		if g.omitempty {
			if d.IsNull() || d.value.IsZero() {
				break
			}
			continue
		}

		msg := d.checkGroup(g)
		if msg == "" {
			continue
		}
		msgs = append(msgs, msg)

		// A null value already failed notnull, so more messages would be noise.
		if d.IsNull() && g.rules[0].name == "notnull" {
			break
		}
	}

	if len(msgs) == 0 {
		return nil
	}
	return ekit.ErrorD(fmt.Sprintf("validation failed for %s", d.name), ekit.ErrBadData, nil, msgs...)
}

// checkGroup returns "" if any rule in the group passes, otherwise the
// combined failure message.
func (d *DateTimeField) checkGroup(g timeGroup) string {
	v := d.Val()

	var failed []string
	for _, r := range g.rules {
		var err error
		if d.IsNull() && r.name != "notnull" {
			err = fmt.Errorf("%s must have a value", d.name)
		} else {
			err = r.fn(d, v, r.arg)
		}
		if err == nil {
			return ""
		}
		failed = append(failed, err.Error())
	}
	return strings.Join(failed, " or ")
}

// timeRules maps tag names to their checks.
var timeRules = map[string]func(*DateTimeField, time.Time, timeArg) error{
	"notnull":  (*DateTimeField).ruleNotNull,
	"required": (*DateTimeField).ruleRequired,
	"eq":       (*DateTimeField).ruleEq,
	"ne":       (*DateTimeField).ruleNe,
	"gt":       (*DateTimeField).ruleGt,
	"gte":      (*DateTimeField).ruleGte,
	"lt":       (*DateTimeField).ruleLt,
	"lte":      (*DateTimeField).ruleLte,
}

// ruleNotNull fails when the value is nil.
func (d *DateTimeField) ruleNotNull(time.Time, timeArg) error {
	if d.IsNull() {
		return fmt.Errorf("%s must not be null", d.name)
	}
	return nil
}

// ruleRequired fails on nil or the zero time.
func (d *DateTimeField) ruleRequired(v time.Time, _ timeArg) error {
	if v.IsZero() {
		return fmt.Errorf("%s is required", d.name)
	}
	return nil
}

// ruleEq checks v is the same instant as the param.
func (d *DateTimeField) ruleEq(v time.Time, a timeArg) error {
	if !v.Equal(a.target()) {
		return fmt.Errorf("%s must be equal to %s", d.name, a)
	}
	return nil
}

// ruleNe checks v is a different instant from the param.
func (d *DateTimeField) ruleNe(v time.Time, a timeArg) error {
	if v.Equal(a.target()) {
		return fmt.Errorf("%s must not be equal to %s", d.name, a)
	}
	return nil
}

// ruleGt checks v is after the target.
func (d *DateTimeField) ruleGt(v time.Time, a timeArg) error {
	if !v.After(a.target()) {
		return fmt.Errorf("%s must be after %s", d.name, a)
	}
	return nil
}

// ruleGte checks v is at or after the target.
func (d *DateTimeField) ruleGte(v time.Time, a timeArg) error {
	if v.Before(a.target()) {
		return fmt.Errorf("%s must be at or after %s", d.name, a)
	}
	return nil
}

// ruleLt checks v is before the target.
func (d *DateTimeField) ruleLt(v time.Time, a timeArg) error {
	if !v.Before(a.target()) {
		return fmt.Errorf("%s must be before %s", d.name, a)
	}
	return nil
}

// ruleLte checks v is at or before the target.
func (d *DateTimeField) ruleLte(v time.Time, a timeArg) error {
	if v.After(a.target()) {
		return fmt.Errorf("%s must be at or before %s", d.name, a)
	}
	return nil
}

type TimeRange int
