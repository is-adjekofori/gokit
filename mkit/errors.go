package mkit

import "errors"

// ErrInvalidSchema is returned when one or more models declare an invalid or
// inconsistent table schema (for example: a missing table name, duplicate
// table or column names, invalid column options, unknown foreign-key targets,
// or circular table dependencies).
var ErrInvalidSchema = errors.New("mkit: invalid schema")
