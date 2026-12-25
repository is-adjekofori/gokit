package mwkit

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/lkit"
)

func parseJSONLogLines(t *testing.T, raw string) []map[string]any {
	t.Helper()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestLogger_StatusLevelsAndFields(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		writeHdr   bool
		wantLevel  string
		wantStatus float64
		wantBytes  float64
	}{
		{name: "implicit 200 empty body", writeHdr: false, body: "", wantLevel: "INFO", wantStatus: 200, wantBytes: 0},
		{name: "explicit 201 with body", writeHdr: true, status: http.StatusCreated, body: "created", wantLevel: "INFO", wantStatus: 201, wantBytes: 7},
		{name: "404 warn", writeHdr: true, status: http.StatusNotFound, body: "nope", wantLevel: "WARN", wantStatus: 404, wantBytes: 4},
		{name: "503 error", writeHdr: true, status: http.StatusServiceUnavailable, body: "down", wantLevel: "ERROR", wantStatus: 503, wantBytes: 4},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := lkit.New(&lkit.LogConfig{Level: "debug", Format: "json", Output: &buf})
			mw := New(log, nil)

			h := mw.Logger()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.writeHdr {
					w.WriteHeader(tc.status)
				}
				if tc.body != "" {
					_, _ = w.Write([]byte(tc.body))
				}
			}))

			req := httptest.NewRequest(http.MethodPost, "/api/items", nil)
			req.RemoteAddr = "192.0.2.10:54321"
			h.ServeHTTP(httptest.NewRecorder(), req)

			entries := parseJSONLogLines(t, buf.String())
			if len(entries) != 1 {
				t.Fatalf("got %d log lines, want 1: %s", len(entries), buf.String())
			}
			e := entries[0]
			if e["level"] != tc.wantLevel {
				t.Errorf("level = %v, want %q", e["level"], tc.wantLevel)
			}
			if e["msg"] != "http request" {
				t.Errorf("msg = %v, want %q", e["msg"], "http request")
			}
			if e["method"] != http.MethodPost {
				t.Errorf("method = %v, want POST", e["method"])
			}
			if e["path"] != "/api/items" {
				t.Errorf("path = %v, want /api/items", e["path"])
			}
			if e["status"] != tc.wantStatus {
				t.Errorf("status = %v, want %v", e["status"], tc.wantStatus)
			}
			if e["bytes"] != tc.wantBytes {
				t.Errorf("bytes = %v, want %v", e["bytes"], tc.wantBytes)
			}
			if e["remote_addr"] != "192.0.2.10:54321" {
				t.Errorf("remote_addr = %v, want 192.0.2.10:54321", e["remote_addr"])
			}
			if _, ok := e["duration"]; !ok {
				t.Errorf("expected duration field in log entry: %v", e)
			}
		})
	}
}

func TestLogger_QueryLoggingDefaultOffAndOptIn(t *testing.T) {
	t.Run("omits query by default", func(t *testing.T) {
		var buf bytes.Buffer
		log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
		mw := New(log, nil)

		h := mw.Logger()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/search?token=secret", nil))

		entries := parseJSONLogLines(t, buf.String())
		if _, exists := entries[0]["query"]; exists {
			t.Fatalf("expected query to be omitted by default, got %v", entries[0])
		}
	})

	t.Run("includes query when LogQuery is true", func(t *testing.T) {
		var buf bytes.Buffer
		log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
		mw := New(log, nil)

		h := mw.Logger(LoggerConfig{LogQuery: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/search?q=go&page=2", nil))

		entries := parseJSONLogLines(t, buf.String())
		if entries[0]["query"] != "q=go&page=2" {
			t.Fatalf("query = %v, want %q", entries[0]["query"], "q=go&page=2")
		}
	})
}

func TestLogger_SkipPathsAndSkipFunc(t *testing.T) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
	mw := New(log, nil)

	h := mw.Logger(LoggerConfig{
		SkipPaths: []string{"/healthz"},
		SkipFunc: func(r *http.Request) bool {
			return r.Method == http.MethodOptions
		},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodOptions, "/api", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api", nil))

	entries := parseJSONLogLines(t, buf.String())
	if len(entries) != 1 {
		t.Fatalf("got %d log entries, want 1: %s", len(entries), buf.String())
	}
	if entries[0]["path"] != "/api" {
		t.Errorf("logged path = %v, want /api", entries[0]["path"])
	}
}

func TestLogger_WithRequestIDCorrelation(t *testing.T) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
	mw := New(log, nil)

	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}),
		mw.RequestID(RequestIDConfig{Generator: func() string { return "req-correlated" }}),
		mw.Logger(),
	)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/users", nil))

	entries := parseJSONLogLines(t, buf.String())
	if len(entries) != 1 {
		t.Fatalf("got %d log entries, want 1", len(entries))
	}
	if entries[0]["request_id"] != "req-correlated" {
		t.Errorf("request_id = %v, want %q", entries[0]["request_id"], "req-correlated")
	}
}
