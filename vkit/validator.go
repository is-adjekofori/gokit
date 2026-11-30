// Package vkit provides an input validator that wraps [fkit] fields, collects
// validation errors across multiple fields, and returns them as a single
// structured [ekit.ErrBadData] domain error.
package vkit

import (
	"github.com/is-adjekofori/gokit/ekit"
	"github.com/is-adjekofori/gokit/fkit"
	"time"
)

type validator struct {
	errs []error
}

// Validator creates a new input validator for collecting field validation errors.
func Validator() *validator {
	return &validator{}
}

// ValidateString wraps value in an [*fkit.StringField], validates it against
// tag using fieldName in error messages, and records any validation error.
func (v *validator) ValidateString(fieldName string, value *string, tag string) *fkit.StringField {
	f := fkit.String(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return f
}

// ValidateInt64 wraps value in an [*fkit.Int64Field], validates it against
// tag using fieldName in error messages, and records any validation error.
func (v *validator) ValidateInt64(fieldName string, value *int64, tag string) *fkit.Int64Field {
	f := fkit.Int64(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return f
}

// ValidateBool wraps value in an [*fkit.BoolField], validates it against
// tag using fieldName in error messages, and records any validation error.
func (v *validator) ValidateBool(fieldName string, value *bool, tag string) *fkit.BoolField {
	f := fkit.Bool(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return &f
}

// ValidateDateTime wraps value in an [*fkit.DateTimeField], validates it
// against tag using fieldName in error messages, and records any validation error.
func (v *validator) ValidateDateTime(fieldName string, value *time.Time, tag string) *fkit.DateTimeField {
	f := fkit.DateTime(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return &f
}

// Err returns an [ekit.ErrBadData] domain error containing all collected
// user-facing validation details, or nil if every validated field passed.
func (v *validator) Err() error {
	details := []string{}
	for _, err := range v.errs {
		if err, ok := err.(ekit.ErrorDetailer); ok {
			details = append(details, err.Details()...)
		}
	}
	if len(details) > 0 {
		return ekit.ErrorD("invalid input data", ekit.ErrBadData, nil, details...)
	}
	return nil
}
