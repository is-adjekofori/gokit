package mwkit

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestNew_NilDefaults(t *testing.T) {
	mw := New(nil, nil)

	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if RequestIDFromContext(r.Context()) == "" {
			t.Error("expected non-empty request ID in context")
		}
		panic("boom")
	}),
		mw.RequestID(),
		mw.Logger(),
		mw.CORS(CORSConfig{AllowedOrigins: []string{"https://example.com"}}),
		mw.Recover(),
	)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Origin", "https://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if rec.Header().Get(DefaultRequestIDHeader) == "" {
		t.Error("expected X-Request-ID header on response")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://example.com" {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, "https://example.com")
	}
}

func TestChain_ExecutionOrderAndNilSkip(t *testing.T) {
	var order []string
	makeMW := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, "before:"+name)
				next.ServeHTTP(w, r)
				order = append(order, "after:"+name)
			})
		}
	}

	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order = append(order, "handler")
		w.WriteHeader(http.StatusOK)
	}),
		makeMW("first"),
		nil,
		makeMW("second"),
	)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	want := []string{
		"before:first",
		"before:second",
		"handler",
		"after:second",
		"after:first",
	}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("execution order = %v, want %v", order, want)
	}
}

func TestCompose_ReusableAndImmutable(t *testing.T) {
	var order []string
	m1 := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "m1")
			next.ServeHTTP(w, r)
		})
	}
	m2 := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "m2")
			next.ServeHTTP(w, r)
		})
	}

	mws := []Middleware{m1, m2}
	composed := Compose(mws...)
	// Mutating the caller's slice must not affect the composed middleware.
	mws[0] = nil

	h := composed(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order = append(order, "handler")
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	want := []string{"m1", "m2", "handler"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

type stubResponseWriter struct {
	header http.Header
	codes  []int
	body   []byte
}

func (s *stubResponseWriter) Header() http.Header {
	if s.header == nil {
		s.header = make(http.Header)
	}
	return s.header
}

func (s *stubResponseWriter) WriteHeader(code int) {
	s.codes = append(s.codes, code)
}

func (s *stubResponseWriter) Write(p []byte) (int, error) {
	s.body = append(s.body, p...)
	return len(p), nil
}

func TestResponseWriter_StatusBytes1xxAndUnwrap(t *testing.T) {
	t.Run("tracks 1xx without locking final status and guards duplicate WriteHeader", func(t *testing.T) {
		stub := &stubResponseWriter{}
		rw := newResponseWriter(stub)

		rw.WriteHeader(http.StatusEarlyHints) // 103 informational
		if rw.wroteHeader {
			t.Fatal("1xx status must not mark wroteHeader true")
		}

		rw.WriteHeader(http.StatusCreated)
		rw.WriteHeader(http.StatusTeapot) // ignored duplicate

		n1, err := rw.Write([]byte("hello "))
		if err != nil || n1 != 6 {
			t.Fatalf("first Write = (%d, %v), want (6, nil)", n1, err)
		}
		n2, err := rw.Write([]byte("world"))
		if err != nil || n2 != 5 {
			t.Fatalf("second Write = (%d, %v), want (5, nil)", n2, err)
		}

		if wantCodes := []int{http.StatusEarlyHints, http.StatusCreated}; !reflect.DeepEqual(stub.codes, wantCodes) {
			t.Errorf("forwarded status codes = %v, want %v", stub.codes, wantCodes)
		}
		if rw.statusCode() != http.StatusCreated {
			t.Errorf("statusCode = %d, want %d", rw.statusCode(), http.StatusCreated)
		}
		if rw.bytes != 11 {
			t.Errorf("bytes = %d, want 11", rw.bytes)
		}
		if string(stub.body) != "hello world" {
			t.Errorf("body = %q, want %q", string(stub.body), "hello world")
		}
	})

	t.Run("defaults to 200 OK when nothing written", func(t *testing.T) {
		rec := httptest.NewRecorder()
		rw := newResponseWriter(rec)
		if rw.statusCode() != http.StatusOK {
			t.Errorf("statusCode = %d, want %d", rw.statusCode(), http.StatusOK)
		}
	})

	t.Run("supports http.ResponseController Flush via Unwrap", func(t *testing.T) {
		rec := httptest.NewRecorder()
		rw := newResponseWriter(rec)

		rc := http.NewResponseController(rw)
		if err := rc.Flush(); err != nil {
			t.Fatalf("ResponseController.Flush() error = %v", err)
		}
		if !rec.Flushed {
			t.Error("expected underlying ResponseRecorder to be flushed")
		}
	})
}
