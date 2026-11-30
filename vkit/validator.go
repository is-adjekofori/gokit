package vkit

import (
	"github.com/is-adjekofori/gokit/ekit"
	"github.com/is-adjekofori/gokit/fkit"
	"time"
)

type validator struct {
	errs []error
}

func Validator() *validator {
	return &validator{}
}

func (v *validator) ValidateString(fieldName string, value *string, tag string) *fkit.StringField {
	f := fkit.String(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return f
}

func (v *validator) ValidateInt64(fieldName string, value *int64, tag string) *fkit.Int64Field {
	f := fkit.Int64(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return f
}

func (v *validator) ValidateBool(fieldName string, value *bool, tag string) *fkit.BoolField {
	f := fkit.Bool(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return &f
}

func (v *validator) ValidateDateTime(fieldName string, value *time.Time, tag string) *fkit.DateTimeField {
	f := fkit.DateTime(value)
	if err := f.Validate(tag, fieldName); err != nil {
		v.errs = append(v.errs, err)
	}
	return &f
}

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
