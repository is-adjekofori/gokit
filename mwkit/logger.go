package mwkit

import (
	"net/http"
	"time"
)

// LoggerConfig configures [Middlewares.Logger].
type LoggerConfig struct {
	// SkipPaths lists exact URL paths (such as "/healthz" or "/readyz") for
	// which access logging is skipped.
	SkipPaths []string

	// SkipFunc is an optional predicate; when it returns true, access logging
	// is skipped for that request.
	SkipFunc func(r *http.Request) bool

	// LogQuery includes the raw URL query string under the "query" log field
	// when non-empty. Disabled by default so query tokens or PII are not
	// accidentally logged.
	LogQuery bool
}

// Logger returns a middleware that writes a structured access log entry for
// each completed HTTP request using the [lkit.Logger] configured on m.
//
// Log level escalates automatically by response status:
//   - status >= 500: Error
//   - status >= 400: Warn
//   - otherwise: Info
//
// Any fields attached to the request context via [lkit.WithFields] (such as
// request_id from [Middlewares.RequestID]) are automatically included.
func (m *Middlewares) Logger(cfg ...LoggerConfig) Middleware {
	var c LoggerConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}

	var skipSet map[string]struct{}
	if len(c.SkipPaths) > 0 {
		skipSet = make(map[string]struct{}, len(c.SkipPaths))
		for _, p := range c.SkipPaths {
			skipSet[p] = struct{}{}
		}
	}

	log := m.log

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if len(skipSet) > 0 {
				if _, skip := skipSet[r.URL.Path]; skip {
					next.ServeHTTP(w, r)
					return
				}
			}
			if c.SkipFunc != nil && c.SkipFunc(r) {
				next.ServeHTTP(w, r)
				return
			}

			start := time.Now()
			rw := newResponseWriter(w)
			next.ServeHTTP(rw, r)

			status := rw.statusCode()
			args := make([]any, 0, 14)
			args = append(args,
				"method", r.Method,
				"path", r.URL.Path,
			)
			if c.LogQuery && r.URL.RawQuery != "" {
				args = append(args, "query", r.URL.RawQuery)
			}
			args = append(args,
				"status", status,
				"bytes", rw.bytes,
				"duration", time.Since(start),
				"remote_addr", r.RemoteAddr,
			)

			ctx := r.Context()
			switch {
			case status >= http.StatusInternalServerError:
				log.Error(ctx, "http request", args...)
			case status >= http.StatusBadRequest:
				log.Warn(ctx, "http request", args...)
			default:
				log.Info(ctx, "http request", args...)
			}
		})
	}
}
