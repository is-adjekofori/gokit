package fkit

import (
	"database/sql/driver"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// type EnumField[T any] = T

type PasswordField struct {
	StringField
	hash []byte
}

func Password(fieldName string, value *string) *PasswordField {
	if fieldName == "" {
		fieldName = "password"
	}
	sf := String(value)
	sf.name = fieldName
	return &PasswordField{
		StringField: *sf,
	}
}

// Set assigns a new plaintext password, transitions the field to the set state,
// and clears any previously scanned bcrypt hash so Value() will hash the new password.
func (p *PasswordField) Set(v string) {
	p.hash = nil
	p.StringField.Set(v)
}

// SetNull explicitly sets the password to NULL and clears any previously scanned hash.
func (p *PasswordField) SetNull() {
	p.hash = nil
	p.StringField.SetNull()
}

// SetPtr assigns the plaintext password from a pointer (nil sets NULL) and
// clears any previously scanned hash.
func (p *PasswordField) SetPtr(v *string) {
	p.hash = nil
	p.StringField.SetPtr(v)
}

// SetValue assigns the plaintext password from a pointer (nil sets NULL) and
// clears any previously scanned hash.
//
// Deprecated: Use Set, SetNull, or SetPtr instead.
func (p *PasswordField) SetValue(val *string) {
	p.SetPtr(val)
}

// Scan implements sql.Scanner.
func (p *PasswordField) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		p.SetNull()
	case string:
		p.hash = []byte(v)
		p.state = stateSet
	case []byte: // some drivers (e.g. mysql) return text as bytes
		p.hash = v
		p.state = stateSet
	default:
		return fmt.Errorf("%s cannot scan %T", label(p.name), src)
	}
	return nil
}

// Value implements driver.Valuer. It returns a string, or nil for a NULL.
func (p PasswordField) Value() (driver.Value, error) {
	if !p.IsSet() {
		return nil, fmt.Errorf("%s value was not set", label(p.name))
	}
	if len(p.hash) > 0 {
		return string(p.hash), nil
	}
	if p.IsNull() {
		return nil, nil
	}
	b, err := bcrypt.GenerateFromPassword([]byte(p.value), bcrypt.DefaultCost)
	return string(b), err
}

func (p *PasswordField) Compare(password string) bool {
	if len(p.hash) > 0 {
		if err := bcrypt.CompareHashAndPassword(p.hash, []byte(password)); err == nil {
			return true
		}
	}
	return false
}
