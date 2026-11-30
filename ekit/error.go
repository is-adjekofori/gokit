// Package ekit defines structured domain errors that separate internal
// server-side context (msg and wrapped cause, intended for logs and traces)
// from user-facing explanations (details, safe to return to API clients).
package ekit

import "errors"

// ErrorDetailer augments the standard [error] interface with Details,
// returning user-friendly messages suitable for API responses.
type ErrorDetailer interface {
	error
	// Details returns user-facing messages explaining the error.
	Details() []string
}

// ErrorD creates a [*DomainError] with a server-side message (text) for logs,
// a domain category (t), an optional underlying cause (err), and optional
// user-facing explanations (details) safe to expose to callers.
//
// Check the category with [Is].
func ErrorD(text string, t DomainErrorType, err error, details ...string) error {
	return &DomainError{msg: text, cause: err, _type: t, detail: details}
}

// DomainErrorType classifies a [DomainError] into a transport-agnostic
// category that adapters (such as hkit) map to status codes.
type DomainErrorType int

const (
	// ErrBadData indicates invalid input, validation failure, or a disallowed state transition.
	ErrBadData DomainErrorType = iota + 1
	// ErrInternal indicates an unexpected server or infrastructure failure.
	ErrInternal
	// ErrNotFound indicates a requested resource does not exist.
	ErrNotFound
	// ErrDataConflict indicates a uniqueness, concurrency, or referential conflict.
	ErrDataConflict
	// ErrUnauthorized indicates missing, invalid, or expired authentication.
	ErrUnauthorized
	// ErrForbidden indicates an authenticated caller lacks permission for the operation.
	ErrForbidden
	// ErrNotImplemented indicates an endpoint or operation is intentionally unimplemented.
	ErrNotImplemented
)

// DomainError carries a domain error category alongside internal context
// (msg, cause) for logging and optional user-facing messages (detail).
type DomainError struct {
	cause  error
	_type  DomainErrorType
	msg    string
	detail []string
}

// Error returns the server-side error string (msg plus cause, if present) for logging.
func (d *DomainError) Error() string {
	if d.cause != nil {
		return d.msg + ": " + d.cause.Error()
	}
	return d.msg
}

// Unwrap returns the underlying cause error for [errors.Is] and [errors.As].
func (d *DomainError) Unwrap() error { return d.cause }

// Details returns the user-facing error explanations safe to expose to clients.
func (d *DomainError) Details() []string {
	return d.detail
}

// Type returns the [DomainErrorType] category of the error.
func (d *DomainError) Type() DomainErrorType {
	return d._type
}

// Is reports whether err wraps a [*DomainError] whose category equals target.
func Is(err error, target DomainErrorType) bool {
	if de, ok := errors.AsType[*DomainError](err); ok {
		return de._type == target
	}
	return false
}

// MergeErrors combines the user-facing Details from all [*DomainError] values
// in errs into a single [*DomainError] with server-side msg and category t.
// It returns nil if no details were collected.
func MergeErrors(msg string, t DomainErrorType, errs []error) error {
	var res []string
	for _, err := range errs {
		if err, ok := errors.AsType[*DomainError](err); err != nil && ok {
			res = append(res, err.Details()...)
		}
	}
	if len(res) == 0 {
		return nil
	}
	return ErrorD(msg, t, nil, res...)
}
