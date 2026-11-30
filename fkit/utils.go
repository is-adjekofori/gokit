package fkit

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// ---------- tag parsing ----------

// tagRule is a single rule such as "min=3".
type tagRule struct {
	name     string
	param    string
	hasParam bool
}

// tagGroup is a set of rules joined by "|". The group passes if any rule passes.
type tagGroup []tagRule

// Rules that need a numeric parameter.
var numericParam = map[string]bool{
	"len": true, "min": true, "max": true,
	"gt": true, "gte": true, "lt": true, "lte": true,
}

// Rules that need a non-empty text parameter.
var textParam = map[string]bool{
	"eq": true, "ne": true, "oneof": true,
	"contains": true, "containsany": true, "excludes": true,
	"startswith": true, "endswith": true,
}

// paramEscaper decodes the validator escapes for "," and "|" in params.
var paramEscaper = strings.NewReplacer("0x2C", ",", "0x7C", "|")

// parseTag splits a validator style tag into rule groups.
// parseTag is splitTag plus the param checks used by string and int fields.
func parseTag(tag string) ([]tagGroup, error) {
	groups, err := splitTag(tag)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		for _, r := range g {
			if err := checkRuleParam(r); err != nil {
				return nil, err
			}
		}
	}
	return groups, nil
}

// splitTag does the syntax-only pass: groups, rule names and unescaped params.
func splitTag(tag string) ([]tagGroup, error) {
	if strings.TrimSpace(tag) == "" {
		return nil, nil
	}
	var groups []tagGroup
	for _, part := range strings.Split(tag, ",") {
		if part == "" {
			return nil, fmt.Errorf("empty rule in tag %q", tag)
		}
		var g tagGroup
		for _, alt := range strings.Split(part, "|") {
			name, param, hasParam := strings.Cut(alt, "=")
			name = strings.TrimSpace(name)
			if name == "" {
				return nil, fmt.Errorf("rule %q has no name", alt)
			}
			g = append(g, tagRule{name: name, param: paramEscaper.Replace(param), hasParam: hasParam})
		}
		groups = append(groups, g)
	}
	return groups, nil
}

func checkRuleParam(r tagRule) error {
	switch {
	case numericParam[r.name]:
		if !r.hasParam {
			return fmt.Errorf("rule %q requires a numeric parameter", r.name)
		}
		if _, err := strconv.Atoi(r.param); err != nil {
			return fmt.Errorf("rule %q has non-numeric parameter %q", r.name, r.param)
		}
	case textParam[r.name]:
		if !r.hasParam || r.param == "" {
			return fmt.Errorf("rule %q requires a parameter", r.name)
		}
		if r.name == "oneof" && len(strings.Fields(r.param)) == 0 {
			return fmt.Errorf("rule %q requires at least one value", r.name)
		}
	}
	return nil
}

// isJSONNull reports whether data is the JSON literal null.
func isJSONNull(data []byte) bool {
	return bytes.Equal(bytes.TrimSpace(data), []byte("null"))
}

// label returns the field name for messages, with a fallback for unnamed fields.
func label(name string) string {
	if name == "" {
		return "value"
	}
	return name
}
