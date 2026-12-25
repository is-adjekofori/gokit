package mwkit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/lkit"
)

var uuidV4Re = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestRequestID_GeneratesUUIDv4AndContext(t *testing.T) {
	if got := RequestIDFromContext(context.TODO()); got != "" {
		t.Fatalf("RequestIDFromContext(nil) = %q, want empty", got)
	}
	if got := RequestIDFromContext(context.Background()); got != "" {
		t.Fatalf("RequestIDFromContext(background) = %q, want empty", got)
	}

	mw := New(nil, nil)
	var seen []string

	h := mw.RequestID()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := RequestIDFromContext(r.Context())
		seen = append(seen, id)
		w.WriteHeader(http.StatusOK)
	}))

	for range 2 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		hdr := rec.Header().Get(DefaultRequestIDHeader)
		if !uuidV4Re.MatchString(hdr) {
			t.Fatalf("generated request ID %q does not match UUID v4", hdr)
		}
		if hdr != seen[len(seen)-1] {
			t.Fatalf("header ID %q != context ID %q", hdr, seen[len(seen)-1])
		}
	}

	if seen[0] == seen[1] {
		t.Fatalf("expected unique request IDs across requests, both were %q", seen[0])
	}
}

func TestRequestID_IncomingValidation(t *testing.T) {
	mw := New(nil, nil)

	tests := []struct {
		name      string
		incoming  string
		wantReuse bool
	}{
		{name: "valid uuid", incoming: "550e8400-e29b-41d4-a716-446655440000", wantReuse: true},
		{name: "valid trace token", incoming: "req_01J9XYZ:abc/123.4", wantReuse: true},
		{name: "max length 128", incoming: strings.Repeat("a", 128), wantReuse: true},
		{name: "too long 129", incoming: strings.Repeat("a", 129), wantReuse: false},
		{name: "contains newline log injection", incoming: "abc\nlevel=ERROR", wantReuse: false},
		{name: "contains carriage return", incoming: "abc\rdef", wantReuse: false},
		{name: "contains space", incoming: "abc def", wantReuse: false},
		{name: "contains null byte", incoming: "abc\x00def", wantReuse: false},
		{name: "contains non-ascii", incoming: "req-é", wantReuse: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var ctxID string
			h := mw.RequestID()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctxID = RequestIDFromContext(r.Context())
			}))

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set(DefaultRequestIDHeader, tc.incoming)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			hdrID := rec.Header().Get(DefaultRequestIDHeader)
			if hdrID != ctxID {
				t.Fatalf("header ID %q != context ID %q", hdrID, ctxID)
			}
			if tc.wantReuse {
				if hdrID != tc.incoming {
					t.Fatalf("got %q, want incoming %q", hdrID, tc.incoming)
				}
			} else {
				if hdrID == tc.incoming {
					t.Fatalf("expected invalid incoming ID %q to be rejected", tc.incoming)
				}
				if !uuidV4Re.MatchString(hdrID) {
					t.Fatalf("replacement ID %q is not a UUID v4", hdrID)
				}
			}
		})
	}
}

func TestRequestID_ConfigOptionsAndLkitPropagation(t *testing.T) {
	t.Run("attaches request_id to lkit.WithFields automatically", func(t *testing.T) {
		var buf bytes.Buffer
		log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
		mw := New(log, nil)

		h := mw.RequestID()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.Info(r.Context(), "inside handler")
		}))

		req := httptest.NewRequest(http.MethodGet, "/orders", nil)
		req.Header.Set("X-Request-ID", "trace-42")
		h.ServeHTTP(httptest.NewRecorder(), req)

		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("unmarshal log json: %v (raw: %s)", err, buf.String())
		}
		if entry["request_id"] != "trace-42" {
			t.Errorf("log request_id = %v, want %q", entry["request_id"], "trace-42")
		}
	})

	t.Run("IgnoreIncoming, custom Header, custom Generator, custom LogField", func(t *testing.T) {
		var buf bytes.Buffer
		log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
		mw := New(log, nil)

		h := mw.RequestID(RequestIDConfig{
			Header:         "X-Correlation-ID",
			Generator:      func() string { return "gen-99" },
			IgnoreIncoming: true,
			LogField:       "corr_id",
		})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.Info(r.Context(), "custom")
		}))

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Correlation-ID", "client-supplied")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Correlation-ID"); got != "gen-99" {
			t.Fatalf("X-Correlation-ID = %q, want %q", got, "gen-99")
		}

		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("unmarshal log json: %v", err)
		}
		if entry["corr_id"] != "gen-99" {
			t.Errorf("log corr_id = %v, want %q", entry["corr_id"], "gen-99")
		}
	})

	t.Run("DisableLogField skips lkit.WithFields", func(t *testing.T) {
		var buf bytes.Buffer
		log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
		mw := New(log, nil)

		h := mw.RequestID(RequestIDConfig{
			Generator:       func() string { return "id-1" },
			DisableLogField: true,
		})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if RequestIDFromContext(r.Context()) != "id-1" {
				t.Errorf("context ID = %q, want %q", RequestIDFromContext(r.Context()), "id-1")
			}
			log.Info(r.Context(), "no field")
		}))

		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("unmarshal log json: %v", err)
		}
		if _, exists := entry["request_id"]; exists {
			t.Errorf("did not expect request_id in log entry when DisableLogField is true: %v", entry)
		}
	})
}
