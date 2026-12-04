package fkit

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"math"
	"reflect"
	"strconv"
	"strings"
)

// ToOneReference is a reference to another record by its index (id),
// for example a foreign key column like client_id.
//
// I is the type of the index (int64, a named type like `type UserID int64`,
// string, or any type whose pointer implements sql.Scanner such as
// uuid.UUID). O is the type of the referenced record.
//
// The database and JSON representation is always the index only: Scan,
// Value, MarshalJSON and UnmarshalJSON never touch the referenced object.
// The object is an optional slot that the caller fills explicitly after
// loading it (see SetObject), for example:
//
//	job, _ := FindJobByID(ctx, db, cache, 42) // job.Client holds only the id
//	if id := job.Client.GetValue(); id != nil {
//		client, _ := FindClientByID(ctx, db, cache, *id)
//		job.Client.SetObject(client)
//	}
type ToOneReference[I, O any] struct {
	field[I]
	object *O
}

// Ref creates a ToOneReference with the given field name and index.
// A nil id creates a reference that is set to NULL.
func Ref[I, O any](name string, id *I) *ToOneReference[I, O] {
	r := &ToOneReference[I, O]{}
	r.name = name
	r.SetPtr(id)
	return r
}

// ---------- setter/getter ----------

// Set assigns the reference index to v and clears any loaded object, because
// the previously loaded record may no longer match the new index.
func (r *ToOneReference[I, O]) Set(v I) {
	r.object = nil
	r.field.Set(v)
}

// SetNull explicitly sets the reference index to NULL and clears any loaded object.
func (r *ToOneReference[I, O]) SetNull() {
	r.object = nil
	r.field.SetNull()
}

// SetNullDefault sets the reference index to NULL and clears any loaded object
// if no value (or NULL) has been set yet.
func (r *ToOneReference[I, O]) SetNullDefault() {
	if r.state == stateUnset {
		r.SetNull()
	}
}

// SetPtr assigns the reference index from a pointer (nil sets NULL) and clears
// any loaded object, because it may no longer match the new index.
func (r *ToOneReference[I, O]) SetPtr(val *I) {
	r.object = nil
	r.field.SetPtr(val)
}

// SetValue assigns the reference index from a pointer (nil sets NULL) and clears
// any loaded object.
//
// Deprecated: Use Set, SetNull, or SetPtr instead.
func (r *ToOneReference[I, O]) SetValue(val *I) {
	r.SetPtr(val)
}

// SetObject stores the loaded referenced record. It does not change the
// index; the caller is responsible for loading the record that matches it.
// Passing nil clears the loaded object.
func (r *ToOneReference[I, O]) SetObject(obj *O) {
	r.object = obj
}

// Object returns the loaded referenced record and true, or nil and false
// if no record has been loaded.
func (r ToOneReference[I, O]) Object() (*O, bool) {
	return r.object, r.object != nil
}

// ---------- encoding/json ----------

// UnmarshalJSON implements json.Unmarshaler. It accepts a JSON value of
// type I, or null. Any loaded object is cleared.
func (r *ToOneReference[I, O]) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		r.SetNull()
		return nil
	}
	var n I
	if err := json.Unmarshal(data, &n); err != nil {
		return fmt.Errorf("%s must be of type %T", label(r.name), n)
	}
	r.Set(n)
	return nil
}

// ---------- database/sql ----------

// Scan implements sql.Scanner. It reads the index only. Integer, string
// and []byte driver values are converted to I (including named types such
// as `type UserID int64`); if *I implements sql.Scanner, it is used
// instead. A NULL sets the reference to NULL. Any loaded object is cleared.
// On error the reference is left unchanged.
func (r *ToOneReference[I, O]) Scan(src any) error {
	if src == nil {
		r.SetNull()
		return nil
	}
	id, err := convertIndex[I](src)
	if err != nil {
		return fmt.Errorf("%s cannot scan %T: %w", label(r.name), src, err)
	}
	r.Set(id)
	return nil
}

// convertIndex converts a driver value to I.
func convertIndex[I any](src any) (I, error) {
	var id I
	if v, ok := src.(I); ok {
		return v, nil
	}
	if s, ok := any(&id).(sql.Scanner); ok {
		err := s.Scan(src)
		return id, err
	}

	dst := reflect.ValueOf(&id).Elem()
	switch dst.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		var n int64
		switch v := src.(type) {
		case int64:
			n = v
		case []byte:
			p, err := strconv.ParseInt(string(v), 10, 64)
			if err != nil {
				return id, fmt.Errorf("%q is not an integer", v)
			}
			n = p
		case string:
			p, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return id, fmt.Errorf("%q is not an integer", v)
			}
			n = p
		default:
			return id, fmt.Errorf("unsupported type for %T", id)
		}
		if dst.OverflowInt(n) {
			return id, fmt.Errorf("%d overflows %T", n, id)
		}
		dst.SetInt(n)
		return id, nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		var n uint64
		switch v := src.(type) {
		case int64:
			if v < 0 {
				return id, fmt.Errorf("%d is negative", v)
			}
			n = uint64(v)
		case []byte:
			p, err := strconv.ParseUint(string(v), 10, 64)
			if err != nil {
				return id, fmt.Errorf("%q is not an unsigned integer", v)
			}
			n = p
		case string:
			p, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return id, fmt.Errorf("%q is not an unsigned integer", v)
			}
			n = p
		default:
			return id, fmt.Errorf("unsupported type for %T", id)
		}
		if dst.OverflowUint(n) {
			return id, fmt.Errorf("%d overflows %T", n, id)
		}
		dst.SetUint(n)
		return id, nil

	case reflect.String:
		switch v := src.(type) {
		case string:
			dst.SetString(v)
		case []byte:
			dst.SetString(string(v))
		default:
			return id, fmt.Errorf("unsupported type for %T", id)
		}
		return id, nil
	}
	return id, fmt.Errorf("unsupported type for %T", id)
}

// Value implements driver.Valuer. It returns the index, or nil for a NULL.
// It returns an error if no value was ever set, so a forgotten reference
// is not silently written as NULL.
func (r ToOneReference[I, O]) Value() (driver.Value, error) {
	if !r.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(r.name))
	}
	if r.IsNull() {
		return nil, nil
	}
	return driver.DefaultParameterConverter.ConvertValue(r.value)
}

// ---------- validation ----------

// refKind is what kind of index I is, which decides the applicable rules.
type refKind int

const (
	refOther refKind = iota
	refInt
	refString
)

// indexKind reports the kind of I using its underlying type, so named
// types like `type UserID int64` work too.
func indexKind[I any]() refKind {
	switch reflect.TypeOf((*I)(nil)).Elem().Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return refInt
	case reflect.String:
		return refString
	}
	return refOther
}

// refRule is a compiled rule. n holds the parameter for gt.
type refRule struct {
	name string
	n    int64
}

// refGroup is a set of rules joined by "|", or an omitempty marker.
type refGroup struct {
	omitempty bool
	rules     []refRule
}

// parseRefTag compiles the rules that apply to the index kind and drops
// the rest.
func parseRefTag(tag string, kind refKind) ([]refGroup, error) {
	groups, err := splitTag(tag)
	if err != nil {
		return nil, err
	}

	var out []refGroup
	for _, g := range groups {
		if len(g) == 1 && g[0].name == "omitempty" {
			out = append(out, refGroup{omitempty: true})
			continue
		}

		var rg refGroup
		for _, r := range g {
			rule := refRule{name: r.name}
			switch r.name {
			case "notnull", "required":
				// valid for every index kind
			case "gt":
				if kind != refInt {
					continue // gt only means something for integer indexes
				}
				if !r.hasParam {
					return nil, fmt.Errorf("rule %q requires a parameter", r.name)
				}
				n, err := strconv.ParseInt(r.param, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("rule %q has non-integer parameter %q", r.name, r.param)
				}
				rule.n = n
			case "uuid":
				if kind != refString {
					continue // uuid only means something for string indexes
				}
			default:
				continue // not supported on references
			}
			rg.rules = append(rg.rules, rule)
		}
		if len(rg.rules) > 0 {
			out = append(out, rg)
		}
	}
	return out, nil
}

// Validate checks the reference's index (never the loaded object) against
// a validator style tag, for example "notnull,gt=0" or "omitempty,uuid".
//
// Supported rules:
//   - notnull:  the index must not be nil.
//   - required: the index must be non-nil and not the zero value
//     (0 for integers, "" for strings).
//   - omitempty: if the index is nil or the zero value, stop and pass;
//     only rules after it are skipped.
//   - gt=N:     integer indexes only. The index must be greater than N.
//   - uuid:     string indexes only. The index must be a UUID.
//
// Rules outside this list, and gt or uuid on an index type they don't fit
// (uuid on an int, gt on a string), are ignored. Unless an earlier
// omitempty has already stopped the checks, a nil index fails every rule
// other than notnull with "must have a value", so nil can't pass a check
// by accident. Rules joined with "|" pass if any one passes. Unsigned
// values above math.MaxInt64 are compared as math.MaxInt64.
//
// It returns nil, an ErrInvalidTag error for a malformed tag (such as
// "gt" with no number), or an ErrorD holding every failure.
func (r *ToOneReference[I, O]) Validate(tag, fieldName string) error {
	if tag == "-" {
		return nil
	}
	if r.name == "" {
		r.name = fieldName
	}
	groups, err := parseRefTag(tag, indexKind[I]())
	if err != nil {
		return ekit.ErrorD(
			fmt.Sprintf("invalid validation tag for %s", label(r.name)),
			ekit.ErrInternal,
			err,
		)
	}

	var msgs []string
	for _, g := range groups {
		// omitempty: stop checking when the index is nil or zero.
		if g.omitempty {
			if r.isEmpty() {
				break
			}
			continue
		}

		msg := r.checkGroup(g)
		if msg == "" {
			continue
		}
		msgs = append(msgs, msg)

		// A null index already failed notnull, so more messages would be noise.
		if r.IsNull() && g.rules[0].name == "notnull" {
			break
		}
	}

	if len(msgs) == 0 {
		return nil
	}
	return ekit.ErrorD(
		fmt.Sprintf("validation failed for %s", label(r.name)),
		ekit.ErrBadData,
		nil,
		msgs...,
	)
}

// checkGroup returns "" if any rule in the group passes, otherwise the
// combined failure message.
func (r *ToOneReference[I, O]) checkGroup(g refGroup) string {
	var failed []string
	for _, rule := range g.rules {
		var err error
		if r.IsNull() && rule.name != "notnull" {
			err = fmt.Errorf("%s must have a value", label(r.name))
		} else {
			err = r.check(rule)
		}
		if err == nil {
			return ""
		}
		failed = append(failed, err.Error())
	}
	return strings.Join(failed, " or ")
}

// check runs one rule against the index.
func (r *ToOneReference[I, O]) check(rule refRule) error {
	name := label(r.name)
	n, s := r.indexValue()

	switch rule.name {
	case "notnull":
		if r.IsNull() {
			return fmt.Errorf("%s must not be null", name)
		}
	case "required":
		if r.isEmpty() {
			return fmt.Errorf("%s is required", name)
		}
	case "gt":
		if n <= rule.n {
			return fmt.Errorf("%s must be greater than %d", name, rule.n)
		}
	case "uuid":
		if !reUUID.MatchString(s) {
			return fmt.Errorf("%s must be a valid UUID", name)
		}
	}
	return nil
}

// isEmpty reports whether the index is nil or the zero value of I.
func (r *ToOneReference[I, O]) isEmpty() bool {
	return r.IsNull() || reflect.ValueOf(r.value).IsZero()
}

// indexValue returns the index as an int64 (integer kinds) or a string
// (string kinds). It returns zero values when the index is nil.
func (r *ToOneReference[I, O]) indexValue() (int64, string) {
	if r.IsNull() {
		return 0, ""
	}
	v := reflect.ValueOf(r.value)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), ""
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u := v.Uint(); u <= math.MaxInt64 {
			return int64(u), ""
		}
		return math.MaxInt64, ""
	case reflect.String:
		return 0, v.String()
	}
	return 0, ""
}
