// Package hkit provides HTTP server configuration types and JSON request/response
// helpers that integrate with [ekit] domain errors and [lkit] structured logging.
package hkit

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/is-adjekofori/gokit/ekit"
	"github.com/is-adjekofori/gokit/lkit"
)

// DefaultMaxReadSize is the maximum request body size accepted by
// [HttpReadWriter.ReadJSON] (1 MiB by default).
var DefaultMaxReadSize = 1 << 20 // 1mb

// HttpReadWriter reads JSON request bodies, writes JSON responses, and maps
// [ekit.DomainError] values to HTTP status codes while logging failures.
type HttpReadWriter struct {
	log lkit.Logger
}

// NewHttpReadWriter returns an [HttpReadWriter] that logs error responses
// using log.
func NewHttpReadWriter(log lkit.Logger) *HttpReadWriter {
	return &HttpReadWriter{log: log}
}

// DomainError2HTTPResponse inspects err for an [*ekit.DomainError] and writes
// the corresponding HTTP error response. Non-domain errors or unknown error
// types are logged and returned as 500 Internal Server Error.
func (rw *HttpReadWriter) DomainError2HTTPResponse(w http.ResponseWriter, r *http.Request, err error) {
	if de, ok := errors.AsType[*ekit.DomainError](err); ok {
		switch de.Type() {
		case ekit.ErrBadData:
			rw.BadRequestResponse(w, r, err)
		case ekit.ErrUnauthorized:
			rw.UnauthorizedErrorResponse(w, r, err)
		case ekit.ErrForbidden:
			rw.ForbiddenErrorResponse(w, r, err)
		case ekit.ErrNotFound:
			rw.NotFoundResponse(w, r, err)
		case ekit.ErrDataConflict:
			rw.ConflictResponse(w, r, err)
		case ekit.ErrNotImplemented:
			rw.NotImplementedResponse(w, r, err)
		case ekit.ErrInternal:
			rw.InternalServerError(w, r, err)
		default:
			rw.InternalServerError(w, r, errors.New("invalid domain error type"))
		}
	} else {
		rw.InternalServerError(w, r, errors.New("invalid domain error"))
	}
}

// InternalServerError logs err at error level and writes a 500 JSON error
// response without exposing internal error details to the client.
func (rw *HttpReadWriter) InternalServerError(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Error(r.Context(), "internal error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusInternalServerError, "the server encountered a problem", nil)
}

// NotImplementedResponse logs err at warn level and writes a 501 JSON error response.
func (rw *HttpReadWriter) NotImplementedResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "not implemented", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusNotImplemented, "not implemented", err)
}

// ForbiddenResponse logs the request at warn level and writes a 403 JSON error response.
func (rw *HttpReadWriter) ForbiddenResponse(w http.ResponseWriter, r *http.Request) {
	rw.log.Warn(r.Context(), "forbidden", "method", r.Method, "path", r.URL.Path)
	rw.WriteJSONError(w, http.StatusForbidden, "forbidden", nil)
}

// ForbiddenErrorResponse logs err at warn level and writes a 403 JSON error
// response, including any safe user-facing details from err.
func (rw *HttpReadWriter) ForbiddenErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "forbidden", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusForbidden, "forbidden", err)
}

// BadRequestResponse logs err at warn level and writes a 400 JSON error response.
func (rw *HttpReadWriter) BadRequestResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "bad request", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusBadRequest, "Invalid request", err)
}

// Invalid logs err at warn level and writes a 422 Unprocessable Entity JSON error response.
func (rw *HttpReadWriter) Invalid(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "bad request", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusUnprocessableEntity, "Invalid request", err)
}

// ConflictResponse logs err at warn level and writes a 409 JSON error response.
func (rw *HttpReadWriter) ConflictResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "conflict response", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusConflict, "conflict", err)
}

// NotFoundResponse logs err at warn level and writes a 404 JSON error response.
func (rw *HttpReadWriter) NotFoundResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "not found error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusNotFound, "not found", err)
}

// UnauthorizedErrorResponse logs err at warn level and writes a 401 JSON error response.
func (rw *HttpReadWriter) UnauthorizedErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "unauthorized error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusUnauthorized, "unauthorized", err)
}

// UnauthorizedBasicErrorResponse logs err at warn level, sets the
// WWW-Authenticate Basic challenge header, and writes a 401 JSON error response.
func (rw *HttpReadWriter) UnauthorizedBasicErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "unauthorized basic error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	w.Header().Set("WWW-Authenticate", `Basic realm="restricted", charset="UTF-8"`)
	rw.WriteJSONError(w, http.StatusUnauthorized, "unauthorized", nil)
}

// RateLimitExceededResponse logs the rate limit event, sets the Retry-After
// header, and writes a 429 Too Many Requests JSON error response.
func (rw *HttpReadWriter) RateLimitExceededResponse(w http.ResponseWriter, r *http.Request, retryAfter string) {
	rw.log.Warn(r.Context(), "rate limit exceeded", "method", r.Method, "path", r.URL.Path, "retry_after", retryAfter)
	w.Header().Set("Retry-After", retryAfter)
	rw.WriteJSONError(w, http.StatusTooManyRequests, "rate limit exceeded, retry after: "+retryAfter, nil)
}

// ReadJSON decodes the JSON request body into data, enforcing [DefaultMaxReadSize]
// and rejecting unknown fields.
func (rw *HttpReadWriter) ReadJSON(w http.ResponseWriter, r *http.Request, data any) error {
	r.Body = http.MaxBytesReader(w, r.Body, int64(DefaultMaxReadSize))
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(data)
}

// JsonErrorResponse is the JSON payload written for HTTP error responses.
type JsonErrorResponse struct {
	Error   string   `json:"error"`
	Details []string `json:"details,omitempty"`
}

// WriteJSONError writes a [JsonErrorResponse] with the given HTTP status and
// message. If err wraps an [*ekit.DomainError], its safe user-facing details
// are included in the response.
func (rw *HttpReadWriter) WriteJSONError(w http.ResponseWriter, status int, message string, err error) error {
	if err, ok := errors.AsType[*ekit.DomainError](err); ok {
		return rw.WriteJSON(w, status, &JsonErrorResponse{Error: message, Details: err.Details()})
	}
	return rw.WriteJSON(w, status, &JsonErrorResponse{Error: message, Details: nil})
}

// WriteJSON sets the Content-Type header to application/json, writes status,
// and JSON-encodes data to w.
func (rw *HttpReadWriter) WriteJSON(w http.ResponseWriter, status int, data any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(data)
}
