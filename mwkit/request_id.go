package mwkit

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"strings"

	"github.com/is-adjekofori/gokit/lkit"
)

const (
	// DefaultRequestIDHeader is the HTTP header used by [Middlewares.RequestID]
	// when [RequestIDConfig.Header] is empty.
	DefaultRequestIDHeader = "X-Request-ID"

	// DefaultRequestIDLogField is the structured log field name attached via
	// [lkit.WithFields] when [RequestIDConfig.LogField] is empty.
	DefaultRequestIDLogField = "request_id"

	maxIncomingRequestIDLen = 128
)

type requestIDCtxKey struct{}

// RequestIDConfig configures [Middlewares.RequestID].
type RequestIDConfig struct {
	// Header is the HTTP header inspected on incoming requests and echoed back
	// on responses. Defaults to [DefaultRequestIDHeader] ("X-Request-ID").
	Header string

	// Generator creates a new request ID whenever the incoming header is
	// missing, rejected, or ignored. Defaults to a crypto/rand UUID v4.
	Generator func() string

	// IgnoreIncoming always generates a fresh request ID instead of reusing an
	// incoming request header. Enable this when the service is directly
	// internet-facing without a trusted proxy setting the header.
	IgnoreIncoming bool

	// LogField is the key attached via [lkit.WithFields]. Defaults to
	// [DefaultRequestIDLogField] ("request_id").
	LogField string

	// DisableLogField prevents attaching the request ID to [lkit.WithFields].
	DisableLogField bool
}

// RequestIDFromContext extracts the request ID stored in ctx by
// [Middlewares.RequestID], returning an empty string if none is present.
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDCtxKey{}).(string)
	return id
}

// RequestID returns a middleware that resolves or generates a request ID,
// writes it to the response header, stores it in the request context (retrievable
// via [RequestIDFromContext]), and attaches it to [lkit.WithFields] so all
// downstream log calls automatically include it.
//
// Incoming header values are validated as printable non-whitespace ASCII up to
// 128 bytes to prevent log injection; malformed values are replaced with a
// newly generated ID.
func (m *Middlewares) RequestID(cfg ...RequestIDConfig) Middleware {
	var c RequestIDConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}

	header := strings.TrimSpace(c.Header)
	if header == "" {
		header = DefaultRequestIDHeader
	}
	gen := c.Generator
	if gen == nil {
		gen = defaultRequestIDGenerator
	}
	logField := strings.TrimSpace(c.LogField)
	if logField == "" {
		logField = DefaultRequestIDLogField
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var id string
			if !c.IgnoreIncoming {
				if incoming := r.Header.Get(header); isValidRequestID(incoming) {
					id = incoming
				}
			}
			if id == "" {
				id = gen()
			}
			if id == "" {
				id = defaultRequestIDGenerator()
			}

			w.Header().Set(header, id)

			ctx := context.WithValue(r.Context(), requestIDCtxKey{}, id)
			if !c.DisableLogField {
				ctx = lkit.WithFields(ctx, logField, id)
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isValidRequestID(s string) bool {
	if len(s) == 0 || len(s) > maxIncomingRequestIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

func defaultRequestIDGenerator() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // UUID version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
