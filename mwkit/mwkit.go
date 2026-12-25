// Package mwkit provides composable, zero-external-dependency HTTP middlewares
// built on Go's standard [net/http] and integrated with [lkit] structured
// logging and [hkit] JSON error responses.
//
// Construct a [*Middlewares] container once with your application's logger and
// HTTP read/writer, then compose middlewares with [Chain] or [Compose]:
//
//	mw := mwkit.New(log, rw)
//
//	handler := mwkit.Chain(mux,
//		mw.RequestID(),
//		mw.Logger(mwkit.LoggerConfig{SkipPaths: []string{"/healthz"}}),
//		mw.CORS(mwkit.CORSConfig{
//			AllowedOrigins: []string{"https://app.example.com"},
//		}),
//		mw.Recover(),
//	)
//
// Recommended stack order (outermost to innermost):
//  1. RequestID — attaches request_id to the response header, context, and lkit.WithFields.
//  2. Logger — wraps Recover so panics still emit a 500 access log entry.
//  3. CORS — wraps Recover so 500 error responses still include CORS headers.
//  4. Recover — catches panics closest to your application handlers.
package mwkit

import (
	"net/http"
	"slices"

	"github.com/is-adjekofori/gokit/hkit"
	"github.com/is-adjekofori/gokit/lkit"
)

// Middleware is the standard net/http middleware signature. Defining it as a
// type alias keeps mwkit middlewares directly interoperable with stdlib
// net/http, chi, gorilla/mux, and other middleware chains without conversion.
type Middleware = func(http.Handler) http.Handler

// Middlewares holds shared dependencies ([lkit.Logger] and
// [*hkit.HttpReadWriter]) used across HTTP middleware constructors.
type Middlewares struct {
	log lkit.Logger
	rw  *hkit.HttpReadWriter
}

// New creates a [*Middlewares] container backed by log and rw.
//
// If log is nil, [lkit.NewNop] is used. If rw is nil, a default
// [hkit.NewHttpReadWriter] backed by log is created.
func New(log lkit.Logger, rw *hkit.HttpReadWriter) *Middlewares {
	if log == nil {
		log = lkit.NewNop()
	}
	if rw == nil {
		rw = hkit.NewHttpReadWriter(log)
	}
	return &Middlewares{
		log: log,
		rw:  rw,
	}
}

// Chain wraps h with mws so mws[0] is the outermost middleware (runs first on
// incoming requests and finishes last on responses). Nil entries are skipped.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for _, mw := range slices.Backward(mws) {
		if mw != nil {
			h = mw(h)
		}
	}
	return h
}

// Compose combines mws into a single reusable [Middleware] executing in order
// from mws[0] (outermost) to mws[len(mws)-1] (innermost).
func Compose(mws ...Middleware) Middleware {
	stack := slices.Clone(mws)
	return func(next http.Handler) http.Handler {
		return Chain(next, stack...)
	}
}
