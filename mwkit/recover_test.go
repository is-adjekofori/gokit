package mwkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/is-adjekofori/gokit/hkit"
	"github.com/is-adjekofori/gokit/lkit"
)

func TestRecover_CatchesPanicAndWritesJSON500(t *testing.T) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "debug", Format: "json", Output: &buf})
	rw := hkit.NewHttpReadWriter(log)
	mw := New(log, rw)

	h := mw.Recover()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(errors.New("nil pointer boom"))
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/crash", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var payload hkit.JsonErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal 500 body: %v (raw: %s)", err, rec.Body.String())
	}
	if payload.Error != "the server encountered a problem" {
		t.Errorf("error message = %q, want %q", payload.Error, "the server encountered a problem")
	}

	// Recover must emit exactly ONE error log entry (no duplicate log from hkit).
	entries := parseJSONLogLines(t, buf.String())
	if len(entries) != 1 {
		t.Fatalf("got %d log lines, want 1: %s", len(entries), buf.String())
	}
	if entries[0]["level"] != "ERROR" {
		t.Errorf("level = %v, want ERROR", entries[0]["level"])
	}
	if entries[0]["msg"] != "panic recovered" {
		t.Errorf("msg = %v, want %q", entries[0]["msg"], "panic recovered")
	}
	stackStr, _ := entries[0]["stack"].(string)
	if !strings.Contains(stackStr, "TestRecover_CatchesPanicAndWritesJSON500") {
		t.Errorf("expected stack trace to mention test function, got: %q", stackStr)
	}
}

func TestRecover_DisableStackAndOnPanicHook(t *testing.T) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "error", Format: "json", Output: &buf})
	mw := New(log, nil)

	var hookCalled bool
	var hookRec any
	h := mw.Recover(RecoverConfig{
		DisableStack: true,
		OnPanic: func(w http.ResponseWriter, r *http.Request, rec any, stack []byte) {
			hookCalled = true
			hookRec = rec
			if len(stack) != 0 {
				t.Errorf("expected nil/empty stack when DisableStack is true, got %d bytes", len(stack))
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("custom"))
		},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("custom panic")
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hook", nil))

	if !hookCalled || hookRec != "custom panic" {
		t.Fatalf("OnPanic called=%v rec=%v, want true / %q", hookCalled, hookRec, "custom panic")
	}
	// OnPanic already wrote a response, so Recover must not overwrite it.
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != "custom" {
		t.Fatalf("response = (%d, %q), want (503, %q)", rec.Code, rec.Body.String(), "custom")
	}

	entries := parseJSONLogLines(t, buf.String())
	if len(entries) != 1 {
		t.Fatalf("got %d log lines, want 1", len(entries))
	}
	if _, exists := entries[0]["stack"]; exists {
		t.Errorf("did not expect stack field when DisableStack is true")
	}
}

func TestRecover_RePanicsErrAbortHandler(t *testing.T) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "debug", Format: "json", Output: &buf})
	mw := New(log, nil)

	h := mw.Recover()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	}))

	defer func() {
		rec := recover()
		if rec != http.ErrAbortHandler {
			t.Fatalf("recovered %v, want http.ErrAbortHandler", rec)
		}
		if buf.Len() != 0 {
			t.Errorf("expected zero logs for ErrAbortHandler, got: %s", buf.String())
		}
	}()

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/abort", nil))
}

func TestRecover_DoesNotDoubleWriteCommittedResponse(t *testing.T) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "error", Format: "json", Output: &buf})
	mw := New(log, nil)

	h := mw.Recover()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial-body"))
		panic("late panic")
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stream", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "partial-body" {
		t.Fatalf("body = %q, want %q (must not append 500 JSON after committed response)", rec.Body.String(), "partial-body")
	}
	if len(parseJSONLogLines(t, buf.String())) != 1 {
		t.Fatalf("expected 1 panic log line, got: %s", buf.String())
	}
}

func TestFullStack_IntegrationAndConcurrency(t *testing.T) {
	var buf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "info", Format: "json", Output: &buf})
	rw := hkit.NewHttpReadWriter(log)
	mw := New(log, rw)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ok", func(w http.ResponseWriter, r *http.Request) {
		_ = rw.WriteJSON(w, http.StatusOK, map[string]string{"id": RequestIDFromContext(r.Context())})
	})
	mux.HandleFunc("GET /panic", func(w http.ResponseWriter, r *http.Request) {
		panic("unexpected failure")
	})

	handler := Chain(mux,
		mw.RequestID(),
		mw.Logger(),
		mw.CORS(CORSConfig{
			AllowedOrigins: []string{"https://app.example.com"},
			ExposedHeaders: []string{DefaultRequestIDHeader},
		}),
		mw.Recover(RecoverConfig{DisableStack: true}),
	)

	// 1. Verify full stack on a panicking request: CORS + RequestID + 500 JSON + correlated logs.
	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("X-Request-ID", "stack-trace-1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if got := rec.Header().Get("X-Request-ID"); got != "stack-trace-1" {
		t.Errorf("X-Request-ID = %q, want %q", got, "stack-trace-1")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, "https://app.example.com")
	}

	entries := parseJSONLogLines(t, buf.String())
	if len(entries) != 2 {
		t.Fatalf("expected 2 log entries (panic recovered + http request), got %d: %s", len(entries), buf.String())
	}
	for i, e := range entries {
		if e["request_id"] != "stack-trace-1" {
			t.Errorf("entry[%d] request_id = %v, want %q", i, e["request_id"], "stack-trace-1")
		}
	}
	if entries[0]["msg"] != "panic recovered" {
		t.Errorf("entry[0] msg = %v, want %q", entries[0]["msg"], "panic recovered")
	}
	if entries[1]["msg"] != "http request" || entries[1]["status"] != float64(500) {
		t.Errorf("entry[1] = %v, want http request with status 500", entries[1])
	}

	// 2. Hammer the shared middleware chain concurrently under -race.
	concurrentMW := New(lkit.NewNop(), nil)
	concurrentHandler := Chain(mux,
		concurrentMW.RequestID(),
		concurrentMW.Logger(),
		concurrentMW.CORS(CORSConfig{
			AllowedOrigins: []string{"https://*.example.com"},
		}),
		concurrentMW.Recover(RecoverConfig{DisableStack: true}),
	)

	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			var r *http.Request
			switch n % 3 {
			case 0:
				r = httptest.NewRequest(http.MethodGet, "/ok", nil)
				r.Header.Set("Origin", "https://sub.example.com")
			case 1:
				r = httptest.NewRequest(http.MethodOptions, "/ok", nil)
				r.Header.Set("Origin", "https://sub.example.com")
				r.Header.Set("Access-Control-Request-Method", "GET")
			default:
				r = httptest.NewRequest(http.MethodGet, "/panic", nil)
				r.Header.Set("Origin", "https://sub.example.com")
			}
			w := httptest.NewRecorder()
			concurrentHandler.ServeHTTP(w, r)
		}(i)
	}
	wg.Wait()
}
