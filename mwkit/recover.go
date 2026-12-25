package mwkit

import (
	"net/http"
	"runtime/debug"
)

// RecoverConfig configures [Middlewares.Recover].
type RecoverConfig struct {
	// DisableStack omits the goroutine stack trace from the error log entry.
	DisableStack bool

	// OnPanic is an optional hook called after the panic is logged (for
	// example, to record metrics or forward errors to an APM service). If
	// OnPanic writes a response to w, Recover will not write a second 500
	// response.
	OnPanic func(w http.ResponseWriter, r *http.Request, rec any, stack []byte)
}

// Recover returns a middleware that catches panics from downstream handlers,
// logs the recovered value and stack trace via the configured [lkit.Logger],
// and writes a 500 Internal Server Error JSON response via
// [hkit.HttpReadWriter.WriteJSONError] if headers have not already been sent.
//
// Per [net/http] conventions, [http.ErrAbortHandler] is never swallowed and is
// re-panicked immediately.
func (m *Middlewares) Recover(cfg ...RecoverConfig) Middleware {
	var c RecoverConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}

	log := m.log
	httpRW := m.rw

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw := newResponseWriter(w)
			defer func() {
				if rec := recover(); rec != nil {
					if rec == http.ErrAbortHandler {
						panic(http.ErrAbortHandler)
					}

					var stack []byte
					if !c.DisableStack {
						stack = debug.Stack()
					}

					args := make([]any, 0, 8)
					args = append(args,
						"method", r.Method,
						"path", r.URL.Path,
						"panic", rec,
					)
					if len(stack) > 0 {
						args = append(args, "stack", string(stack))
					}
					log.Error(r.Context(), "panic recovered", args...)

					if c.OnPanic != nil {
						c.OnPanic(rw, r, rec, stack)
					}

					if !rw.wroteHeader {
						_ = httpRW.WriteJSONError(
							rw,
							http.StatusInternalServerError,
							"the server encountered a problem",
							nil,
						)
					}
				}
			}()

			next.ServeHTTP(rw, r)
		})
	}
}
