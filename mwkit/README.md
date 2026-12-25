# mwkit (Middleware Kit)

`mwkit` provides composable, zero-external-dependency HTTP middlewares built on Go's standard `net/http` and integrated natively with [`lkit`](../lkit) structured logging and [`hkit`](../hkit) JSON error responses.

Inject your logger and HTTP read/writer once into `mwkit.New(log, rw)`, then compose middlewares cleanly with `mwkit.Chain` or `mwkit.Compose`. Because `mwkit.Middleware` is a type alias for `func(http.Handler) http.Handler`, every middleware works directly with `http.ServeMux`, `chi`, `gorilla/mux`, or any stdlib HTTP stack with zero conversions.

## Installation

```bash
go get github.com/is-adjekofori/gokit
```

## Quick Start

```go
package main

import (
	"net/http"
	"time"

	"github.com/is-adjekofori/gokit/hkit"
	"github.com/is-adjekofori/gokit/lkit"
	"github.com/is-adjekofori/gokit/mwkit"
)

func main() {
	log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json"})
	rw := hkit.NewHttpReadWriter(log)
	mw := mwkit.New(log, rw)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) {
		// Request ID is available from context AND attached automatically to lkit logs.
		log.Info(r.Context(), "handling hello")
		_ = rw.WriteJSON(w, http.StatusOK, map[string]string{
			"request_id": mwkit.RequestIDFromContext(r.Context()),
		})
	})

	// Recommended stack order (outermost -> innermost):
	//   1. RequestID: enriches context & lkit logs before anything else runs.
	//   2. Logger:    wraps Recover so panics still produce a 500 access log.
	//   3. CORS:      wraps Recover so 500 error responses still include CORS headers.
	//   4. Recover:   catches panics closest to your application handlers.
	handler := mwkit.Chain(mux,
		mw.RequestID(),
		mw.Logger(mwkit.LoggerConfig{
			SkipPaths: []string{"/healthz"},
		}),
		mw.CORS(mwkit.CORSConfig{
			AllowedOrigins:   []string{"https://app.example.com"},
			ExposedHeaders:   []string{mwkit.DefaultRequestIDHeader},
			AllowCredentials: true,
			MaxAge:           12 * time.Hour,
		}),
		mw.Recover(),
	)

	_ = http.ListenAndServe(":8080", handler)
}
```

> **Nil-safe construction:** Passing `nil` for `log` defaults to `lkit.NewNop()`. Passing `nil` for `rw` creates a default `hkit.NewHttpReadWriter(log)`.

---

## Composition Helpers

### `Chain`

Wraps an `http.Handler` so the first middleware in the list is outermost (runs first on incoming requests and finishes last on responses). `nil` entries are safely skipped.

```go
handler := mwkit.Chain(mux, mw.RequestID(), mw.Logger(), mw.Recover())
```

### `Compose`

Combines multiple middlewares into a single reusable `mwkit.Middleware` (useful for route groups or passing into third-party routers):

```go
baseStack := mwkit.Compose(mw.RequestID(), mw.Logger(), mw.Recover())
mux.Handle("/api/", baseStack(apiMux))
```

---

## Middlewares

### `RequestID`

Resolves or generates a per-request ID, sets it on the response header, stores it in `r.Context()` (read via `mwkit.RequestIDFromContext(ctx)`), and attaches it to `lkit.WithFields` so every downstream log entry includes it automatically.

```go
// Default: X-Request-ID header, crypto/rand UUID v4, lkit field "request_id"
mw.RequestID()

// Customized:
mw.RequestID(mwkit.RequestIDConfig{
	Header:          "X-Correlation-ID",
	Generator:       myIDGenerator,
	IgnoreIncoming:  true, // always generate fresh ID (recommended on public edge)
	LogField:        "correlation_id",
	DisableLogField: false,
})
```

**Security default:** Incoming header values are validated as printable non-whitespace ASCII up to 128 bytes to prevent log injection. Malformed values are discarded and replaced with a newly generated UUID v4.

---

### `Logger`

Logs a structured `"http request"` entry on completion with `"method"`, `"path"`, `"status"`, `"bytes"`, `"duration"`, and `"remote_addr"` (plus any fields attached via `lkit.WithFields`, such as `request_id`).

Log level escalates automatically by HTTP status code:

- `status >= 500` → `Error`
- `status >= 400` → `Warn`
- otherwise → `Info`

```go
// Default: logs all paths, omits query strings
mw.Logger()

// Customized:
mw.Logger(mwkit.LoggerConfig{
	SkipPaths: []string{"/healthz", "/readyz"},
	SkipFunc: func(r *http.Request) bool {
		return r.Method == http.MethodOptions
	},
	LogQuery: true, // opt-in; disabled by default to avoid logging query tokens/PII
})
```

The internal response wrapper implements `Unwrap() http.ResponseWriter`, preserving `http.NewResponseController(w)` support for streaming (`Flush`), deadlines, and `Hijack`.

---

### `Recover`

Catches panics from downstream handlers, logs the panic value and goroutine stack trace once at `Error` level via `lkit.Logger`, and writes a `500 Internal Server Error` JSON response (`{"error":"the server encountered a problem"}`) via `hkit.HttpReadWriter.WriteJSONError` if headers have not already been committed.

```go
// Default: logs stack trace + writes 500 JSON
mw.Recover()

// Customized:
mw.Recover(mwkit.RecoverConfig{
	DisableStack: false,
	OnPanic: func(w http.ResponseWriter, r *http.Request, rec any, stack []byte) {
		// Report panic to metrics / Sentry, or write a custom response to w.
	},
})
```

- Per Go's `net/http` contract, `http.ErrAbortHandler` is never swallowed and is re-panicked immediately.
- If headers were already committed before the panic (or written by `OnPanic`), `Recover` will not attempt a duplicate write.

---

### `CORS`

Spec-compliant Cross-Origin Resource Sharing middleware supporting exact origins, scheme+subdomain wildcards (`https://*.example.com`), literal wildcard (`*`), dynamic `AllowOriginFunc`, preflight `OPTIONS` handling, and proper `Vary` header hygiene.

```go
mw.CORS(mwkit.CORSConfig{
	AllowedOrigins: []string{
		"https://app.example.com",
		"https://*.staging.example.com",
	},
	AllowOriginFunc: func(r *http.Request, origin string) bool {
		return false
	},
	AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
	AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
	ExposedHeaders:   []string{"X-Request-ID"},
	AllowCredentials: true,
	MaxAge:           12 * time.Hour,
})
```

| Field                | Default                               | Notes                                                                                                                     |
| -------------------- | ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `AllowedOrigins`     | _(empty — deny all)_                  | Supports exact origins, `https://*.example.com` (scheme + dot boundary enforced), or `"*"`. Trailing slashes are trimmed. |
| `AllowOriginFunc`    | `nil`                                 | Dynamic matcher consulted if `AllowedOrigins` didn't match.                                                               |
| `AllowedMethods`     | `GET, HEAD, POST, PUT, PATCH, DELETE` | Matched case-insensitively on preflight.                                                                                  |
| `AllowedHeaders`     | `Accept, Authorization, Content-Type` | Pass `"*"` to allow any requested header (echoes requested headers safely even with `AllowCredentials: true`).            |
| `ExposedHeaders`     | _(none)_                              | Emitted in `Access-Control-Expose-Headers` on allowed actual requests.                                                    |
| `AllowCredentials`   | `false`                               | **Panics at setup time** if combined with literal `"*"` in `AllowedOrigins`.                                              |
| `MaxAge`             | `0` _(omitted)_                       | Positive durations (`>= 1s`) emitted in `Access-Control-Max-Age` as integer seconds.                                      |
| `OptionsPassthrough` | `false`                               | Preflight `OPTIONS` ends with `204 No Content` unless `true`. Non-preflight `OPTIONS` always passes through to `next`.    |
