package hkit

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/is-adjekofori/gokit/ekit"
	"github.com/is-adjekofori/gokit/lkit"
)

var DefualtMaxReadSize = 1 << 20 // 1mb

type HttpReadWriter struct {
	log lkit.Logger
}

func NewHttpReadWriter(log lkit.Logger) *HttpReadWriter {
	return &HttpReadWriter{log: log}
}

func (rw *HttpReadWriter) DomainError2HTTPResponse(w http.ResponseWriter, r *http.Request, err error) {
	if de, ok := errors.AsType[*ekit.DomainError](err); ok {
		switch de.Type() {
		case ekit.ErrBadData:
			rw.BadRequestResponse(w, r, de)
		case ekit.ErrUnauthorized:
			rw.UnauthorizedErrorResponse(w, r, de)
		case ekit.ErrForbidden:
			rw.ForbiddenErrorResponse(w, r, de)
		case ekit.ErrNotFound:
			rw.NotFoundResponse(w, r, de)
		case ekit.ErrDataConflict:
			rw.ConflictResponse(w, r, de)
		case ekit.ErrNotImplemented:
			rw.NotImplementedResponse(w, r, de)
		case ekit.ErrInternal:
			rw.InternalServerError(w, r, de)
		default:
			rw.InternalServerError(w, r, errors.New("invalid domain error type"))
		}
	} else {
		rw.InternalServerError(w, r, errors.New("invalid domain error"))
	}
}

func (rw *HttpReadWriter) InternalServerError(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Error(r.Context(), "internal error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusInternalServerError, "the server encountered a problem", nil)
}

func (rw *HttpReadWriter) NotImplementedResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "not implemented", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusNotImplemented, "not implemented", err)
}

func (rw *HttpReadWriter) ForbiddenResponse(w http.ResponseWriter, r *http.Request) {
	rw.log.Warn(r.Context(), "forbidden", "method", r.Method, "path", r.URL.Path)
	rw.WriteJSONError(w, http.StatusForbidden, "forbidden", nil)
}

func (rw *HttpReadWriter) ForbiddenErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "forbidden", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusForbidden, "forbidden", err)
}

func (rw *HttpReadWriter) BadRequestResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "bad request", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusBadRequest, "Invalid request", err)
}

func (rw *HttpReadWriter) Invalid(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "bad request", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusUnprocessableEntity, "Invalid request", err)
}

func (rw *HttpReadWriter) ConflictResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "conflict response", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusConflict, "conflict", err)
}

func (rw *HttpReadWriter) NotFoundResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "not found error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusNotFound, "not found", err)
}

func (rw *HttpReadWriter) UnauthorizedErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "unauthorized error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	rw.WriteJSONError(w, http.StatusUnauthorized, "unauthorized", err)
}

func (rw *HttpReadWriter) UnauthorizedBasicErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	rw.log.Warn(r.Context(), "unauthorized basic error", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	w.Header().Set("WWW-Authenticate", `Basic realm="restricted", charset="UTF-8"`)
	rw.WriteJSONError(w, http.StatusUnauthorized, "unauthorized", nil)
}

func (rw *HttpReadWriter) RateLimitExceededResponse(w http.ResponseWriter, r *http.Request, retryAfter string) {
	rw.log.Warn(r.Context(), "rate limit exceeded", "method", r.Method, "path", r.URL.Path, "retry_after", retryAfter)
	w.Header().Set("Retry-After", retryAfter)
	rw.WriteJSONError(w, http.StatusTooManyRequests, "rate limit exceeded, retry after: "+retryAfter, nil)
}

func (rw *HttpReadWriter) ReadJSON(w http.ResponseWriter, r *http.Request, data any) error {
	r.Body = http.MaxBytesReader(w, r.Body, int64(DefualtMaxReadSize))
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(data)
}

type JsonErrorResponse struct {
	Error   string   `json:"error"`
	Details []string `json:"details,omitempty"`
}

func (rw *HttpReadWriter) WriteJSONError(w http.ResponseWriter, status int, message string, err error) error {
	if err, ok := errors.AsType[*ekit.DomainError](err); ok {
		return rw.WriteJSON(w, status, &JsonErrorResponse{Error: message, Details: err.Details()})
	}
	return rw.WriteJSON(w, status, &JsonErrorResponse{Error: message, Details: nil})
}

func (rw *HttpReadWriter) WriteJSON(w http.ResponseWriter, status int, data any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(data)
}
