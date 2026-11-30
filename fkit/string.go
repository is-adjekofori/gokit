package fkit

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/is-adjekofori/gokit/ekit"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// StringField is a nullable string with validation and sql support.
type StringField struct {
	field[string]
}

// String creates a StringField with the given value.
func String(value *string) *StringField {
	f := &StringField{}
	f.SetPtr(value)
	return f
}

// ---------- encoding/json ----------

// UnmarshalJSON implements json.Unmarshaler. It accepts a JSON string or null.
func (sf *StringField) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		sf.SetNull()
		return nil
	}

	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("unmarshal `StringField`: %s must be a string", label(sf.name))
	}
	sf.Set(s)
	return nil
}

// ---------- database/sql ----------

// Scan implements sql.Scanner.
func (sf *StringField) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		sf.SetNull()
	case string:
		sf.Set(v)
	case []byte: // some drivers (e.g. mysql) return text as bytes
		sf.Set(string(v))
	default:
		return fmt.Errorf("%s cannot scan %T", label(sf.name), src)
	}
	return nil
}

// Value implements driver.Valuer. It returns a string, or nil for a NULL.
func (sf StringField) Value() (driver.Value, error) {
	if !sf.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(sf.name))
	}
	if sf.IsNull() {
		return nil, nil
	}
	return sf.value, nil
}

// ---------- validation ----------

// Validate checks the value against a validator style tag, for example
// "required,min=3,max=50,email". Rules that don't apply to strings are ignored.
// It returns nil, an invalid tag error, or an ErrorD holding every failure.
func (sf *StringField) Validate(tag, fieldName string) error {
	if tag == "-" {
		return nil
	}

	if sf.name == "" {
		sf.name = fieldName
	}

	groups, err := parseTag(tag)
	if err != nil {
		return ekit.ErrorD(
			fmt.Sprintf("invalid validation tag for %s", sf.name),
			ekit.ErrInternal,
			err,
		)
	}

	var msgs []string
	for _, g := range groups {
		// omitempty: stop checking when there is nothing to check.
		if len(g) == 1 && g[0].name == "omitempty" {
			if sf.str() == "" {
				break
			}
			continue
		}

		msg := sf.checkGroup(g)
		if msg == "" {
			continue
		}
		msgs = append(msgs, msg)

		// A null value already failed notnull, so more messages would be noise.
		if g[0].name == "notnull" && sf.IsNull() {
			break
		}
	}

	if len(msgs) == 0 {
		return nil
	}
	return ekit.ErrorD(fmt.Sprintf("validation failed for %s", sf.name), ekit.ErrBadData, nil, msgs...)
}

// checkGroup runs the rules in a group and returns "" if any of them pass
// (or none apply to strings), otherwise the combined failure message.
func (sf *StringField) checkGroup(g tagGroup) string {
	var failed []string
	ran := false
	for _, r := range g {
		rule, ok := stringRules[r.name]
		if !ok {
			continue // not meaningful for a string
		}
		ran = true

		err := rule(sf, r.param)
		// Rules that can't fail on an empty string still must fail on nil.
		if err == nil && sf.IsNull() {
			err = fmt.Errorf("%s must have a value", sf.name)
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

// str returns the value, or "" when it is nil.
func (sf *StringField) str() string {
	return sf.Val()
}

// stringRules maps tag names to their checks.
var stringRules = map[string]func(*StringField, string) error{
	"notnull":     (*StringField).ruleNotNull,
	"required":    (*StringField).ruleRequired,
	"len":         (*StringField).ruleLen,
	"min":         (*StringField).ruleMin,
	"gte":         (*StringField).ruleMin,
	"max":         (*StringField).ruleMax,
	"lte":         (*StringField).ruleMax,
	"gt":          (*StringField).ruleGt,
	"lt":          (*StringField).ruleLt,
	"eq":          (*StringField).ruleEq,
	"ne":          (*StringField).ruleNe,
	"oneof":       (*StringField).ruleOneOf,
	"contains":    (*StringField).ruleContains,
	"containsany": (*StringField).ruleContainsAny,
	"excludes":    (*StringField).ruleExcludes,
	"startswith":  (*StringField).ruleStartsWith,
	"endswith":    (*StringField).ruleEndsWith,
	"lowercase":   (*StringField).ruleLowercase,
	"uppercase":   (*StringField).ruleUppercase,
	"alpha":       (*StringField).ruleAlpha,
	"alphanum":    (*StringField).ruleAlphaNum,
	"numeric":     (*StringField).ruleNumeric,
	"number":      (*StringField).ruleNumber,
	"hexadecimal": (*StringField).ruleHex,
	"ascii":       (*StringField).ruleASCII,
	"email":       (*StringField).ruleEmail,
	"url":         (*StringField).ruleURL,
	"uri":         (*StringField).ruleURI,
	"uuid":        (*StringField).ruleUUID,
}

// Patterns follow the validator package.
var (
	reAlpha    = regexp.MustCompile(`^[a-zA-Z]+$`)
	reAlphaNum = regexp.MustCompile(`^[a-zA-Z0-9]+$`)
	reNumeric  = regexp.MustCompile(`^[-+]?[0-9]+(?:\.[0-9]+)?$`)
	reNumber   = regexp.MustCompile(`^[0-9]+$`)
	reHex      = regexp.MustCompile(`^(0[xX])?[0-9a-fA-F]+$`)
	reUUID     = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Lengths are counted in runes, like the validator package.
func (sf *StringField) runes() int { return utf8.RuneCountInString(sf.str()) }

// ruleNotNull fails when the value is nil.
func (sf *StringField) ruleNotNull(string) error {
	if sf.IsNull() {
		return fmt.Errorf("%s must not be null", sf.name)
	}
	return nil
}

// ruleRequired fails on nil or an empty string.
func (sf *StringField) ruleRequired(string) error {
	if sf.str() == "" {
		return fmt.Errorf("%s is required", sf.name)
	}
	return nil
}

// ruleLen checks the exact length.
func (sf *StringField) ruleLen(p string) error {
	n, _ := strconv.Atoi(p)
	if sf.runes() != n {
		return fmt.Errorf("%s must be exactly %d characters long", sf.name, n)
	}
	return nil
}

// ruleMin checks the minimum length (also used for gte).
func (sf *StringField) ruleMin(p string) error {
	n, _ := strconv.Atoi(p)
	if sf.runes() < n {
		return fmt.Errorf("%s must be at least %d characters long", sf.name, n)
	}
	return nil
}

// ruleMax checks the maximum length (also used for lte).
func (sf *StringField) ruleMax(p string) error {
	n, _ := strconv.Atoi(p)
	if sf.runes() > n {
		return fmt.Errorf("%s must be at most %d characters long", sf.name, n)
	}
	return nil
}

// ruleGt checks the length is greater than the param.
func (sf *StringField) ruleGt(p string) error {
	n, _ := strconv.Atoi(p)
	if sf.runes() <= n {
		return fmt.Errorf("%s must be longer than %d characters", sf.name, n)
	}
	return nil
}

// ruleLt checks the length is less than the param.
func (sf *StringField) ruleLt(p string) error {
	n, _ := strconv.Atoi(p)
	if sf.runes() >= n {
		return fmt.Errorf("%s must be shorter than %d characters", sf.name, n)
	}
	return nil
}

// ruleEq checks the value equals the param.
func (sf *StringField) ruleEq(p string) error {
	if sf.str() != p {
		return fmt.Errorf("%s must be equal to %q", sf.name, p)
	}
	return nil
}

// ruleNe checks the value differs from the param.
func (sf *StringField) ruleNe(p string) error {
	if sf.str() == p {
		return fmt.Errorf("%s must not be equal to %q", sf.name, p)
	}
	return nil
}

// ruleOneOf checks the value is one of the space separated options.
func (sf *StringField) ruleOneOf(p string) error {
	for _, opt := range strings.Fields(p) {
		if sf.str() == opt {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of: %s", sf.name, p)
}

// ruleContains checks for a substring.
func (sf *StringField) ruleContains(p string) error {
	if !strings.Contains(sf.str(), p) {
		return fmt.Errorf("%s must contain %q", sf.name, p)
	}
	return nil
}

// ruleContainsAny checks for at least one of the given characters.
func (sf *StringField) ruleContainsAny(p string) error {
	if !strings.ContainsAny(sf.str(), p) {
		return fmt.Errorf("%s must contain at least one of %q", sf.name, p)
	}
	return nil
}

// ruleExcludes checks the substring is absent.
func (sf *StringField) ruleExcludes(p string) error {
	if strings.Contains(sf.str(), p) {
		return fmt.Errorf("%s must not contain %q", sf.name, p)
	}
	return nil
}

// ruleStartsWith checks the prefix.
func (sf *StringField) ruleStartsWith(p string) error {
	if !strings.HasPrefix(sf.str(), p) {
		return fmt.Errorf("%s must start with %q", sf.name, p)
	}
	return nil
}

// ruleEndsWith checks the suffix.
func (sf *StringField) ruleEndsWith(p string) error {
	if !strings.HasSuffix(sf.str(), p) {
		return fmt.Errorf("%s must end with %q", sf.name, p)
	}
	return nil
}

// ruleLowercase fails if the value has any uppercase letters.
func (sf *StringField) ruleLowercase(string) error {
	s := sf.str()
	if s == "" || s != strings.ToLower(s) {
		return fmt.Errorf("%s must be lowercase", sf.name)
	}
	return nil
}

// ruleUppercase fails if the value has any lowercase letters.
func (sf *StringField) ruleUppercase(string) error {
	s := sf.str()
	if s == "" || s != strings.ToUpper(s) {
		return fmt.Errorf("%s must be uppercase", sf.name)
	}
	return nil
}

func (sf *StringField) matches(re *regexp.Regexp, what string) error {
	if !re.MatchString(sf.str()) {
		return fmt.Errorf("%s must be %s", sf.name, what)
	}
	return nil
}

func (sf *StringField) ruleAlpha(string) error { return sf.matches(reAlpha, "letters only") }
func (sf *StringField) ruleAlphaNum(string) error {
	return sf.matches(reAlphaNum, "letters and numbers only")
}
func (sf *StringField) ruleNumeric(string) error { return sf.matches(reNumeric, "a valid number") }
func (sf *StringField) ruleNumber(string) error  { return sf.matches(reNumber, "digits only") }
func (sf *StringField) ruleHex(string) error     { return sf.matches(reHex, "a valid hexadecimal value") }
func (sf *StringField) ruleUUID(string) error    { return sf.matches(reUUID, "a valid UUID") }

// ruleASCII checks every character is ASCII.
func (sf *StringField) ruleASCII(string) error {
	for _, r := range sf.str() {
		if r > unicode.MaxASCII {
			return fmt.Errorf("%s must contain only ASCII characters", sf.name)
		}
	}
	return nil
}

// ruleEmail checks for a plain address (no display name).
func (sf *StringField) ruleEmail(string) error {
	s := sf.str()
	if a, err := mail.ParseAddress(s); err == nil && a.Address == s {
		if i := strings.LastIndex(s, "@"); i >= 0 && strings.Contains(s[i+1:], ".") {
			return nil
		}
	}
	return fmt.Errorf("%s must be a valid email address", sf.name)
}

// ruleURL checks for an absolute URL with a scheme and host.
func (sf *StringField) ruleURL(string) error {
	u, err := url.ParseRequestURI(sf.str())
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s must be a valid URL", sf.name)
	}
	return nil
}

// ruleURI checks the value parses as a URI.
func (sf *StringField) ruleURI(string) error {
	if _, err := url.ParseRequestURI(sf.str()); err != nil {
		return fmt.Errorf("%s must be a valid URI", sf.name)
	}
	return nil
}
