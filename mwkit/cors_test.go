package mwkit

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCORS_WildcardWithCredentialsPanics(t *testing.T) {
	mw := New(nil, nil)
	defer func() {
		if rec := recover(); rec == nil {
			t.Fatal("expected panic when AllowCredentials is true with AllowedOrigins \"*\"")
		}
	}()
	_ = mw.CORS(CORSConfig{
		AllowedOrigins:   []string{"*"},
		AllowCredentials: true,
	})
}

func TestCORS_ExactOriginAndTrailingSlash(t *testing.T) {
	mw := New(nil, nil)
	h := mw.CORS(CORSConfig{
		AllowedOrigins: []string{"https://app.example.com/"},
		ExposedHeaders: []string{"X-Request-ID", "X-Total-Count"},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("allowed origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/items", nil)
		req.Header.Set("Origin", "https://app.example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
			t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, "https://app.example.com")
		}
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "X-Request-ID, X-Total-Count" {
			t.Errorf("Access-Control-Expose-Headers = %q, want %q", got, "X-Request-ID, X-Total-Count")
		}
		if got := rec.Header().Get("Vary"); got != "Origin" {
			t.Errorf("Vary = %q, want Origin", got)
		}
	})

	t.Run("disallowed origin still sets Vary Origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/items", nil)
		req.Header.Set("Origin", "https://evil.example.net")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("expected empty Access-Control-Allow-Origin, got %q", got)
		}
		if got := rec.Header().Get("Vary"); got != "Origin" {
			t.Errorf("Vary = %q, want Origin", got)
		}
	})
}

func TestCORS_WildcardOrigin(t *testing.T) {
	mw := New(nil, nil)
	h := mw.CORS(CORSConfig{
		AllowedOrigins: []string{"*"},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/public", nil)
	req.Header.Set("Origin", "https://anywhere.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want *", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("expected no Access-Control-Allow-Credentials, got %q", got)
	}
}

func TestCORS_SubdomainWildcard(t *testing.T) {
	mw := New(nil, nil)
	h := mw.CORS(CORSConfig{
		AllowedOrigins:   []string{"https://*.example.com"},
		AllowCredentials: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	tests := []struct {
		origin string
		allow  bool
	}{
		{"https://app.example.com", true},
		{"https://a.b.example.com", true},
		{"https://APP.Example.COM", true},
		{"https://example.com", false},
		{"https://.example.com", false},
		{"https://..example.com", false},
		{"https://evil-example.com", false},
		{"http://app.example.com", false},
		{"https://evil.com@.example.com", false},
		{"https://evil.com/.example.com", false},
		{"https://app.example.com:8443", false},
	}

	for _, tc := range tests {
		t.Run(tc.origin, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Origin", tc.origin)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			got := rec.Header().Get("Access-Control-Allow-Origin")
			if tc.allow {
				if got != tc.origin {
					t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, tc.origin)
				}
				if cred := rec.Header().Get("Access-Control-Allow-Credentials"); cred != "true" {
					t.Errorf("Access-Control-Allow-Credentials = %q, want true", cred)
				}
			} else if got != "" {
				t.Errorf("origin %q should be rejected, got Access-Control-Allow-Origin=%q", tc.origin, got)
			}
		})
	}
}

func TestCORS_AllowOriginFunc(t *testing.T) {
	mw := New(nil, nil)
	h := mw.CORS(CORSConfig{
		AllowOriginFunc: func(r *http.Request, origin string) bool {
			return strings.HasPrefix(origin, "https://tenant-")
		},
		AllowCredentials: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Origin", "https://tenant-acme.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://tenant-acme.test" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want %q", got, "https://tenant-acme.test")
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("Access-Control-Allow-Credentials = %q, want true", got)
	}
}

func TestCORS_PreflightAllowedAndDenied(t *testing.T) {
	mw := New(nil, nil)
	nextCalled := false
	h := mw.CORS(CORSConfig{
		AllowedOrigins:   []string{"https://app.example.com"},
		AllowedMethods:   []string{"GET", "POST", "DELETE"},
		AllowedHeaders:   []string{"Authorization", "Content-Type", "X-Custom"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("valid preflight returns 204 without calling next", func(t *testing.T) {
		nextCalled = false
		req := httptest.NewRequest(http.MethodOptions, "/items", nil)
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Access-Control-Request-Method", "delete")
		req.Header.Set("Access-Control-Request-Headers", "content-type, X-Custom")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if nextCalled {
			t.Fatal("expected preflight OPTIONS not to invoke next handler")
		}
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
			t.Errorf("Allow-Origin = %q, want %q", got, "https://app.example.com")
		}
		if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "GET, POST, DELETE" {
			t.Errorf("Allow-Methods = %q, want %q", got, "GET, POST, DELETE")
		}
		if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "Authorization, Content-Type, X-Custom" {
			t.Errorf("Allow-Headers = %q, want %q", got, "Authorization, Content-Type, X-Custom")
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Errorf("Allow-Credentials = %q, want true", got)
		}
		if got := rec.Header().Get("Access-Control-Max-Age"); got != "43200" {
			t.Errorf("Max-Age = %q, want 43200", got)
		}
		vary := strings.Join(rec.Header().Values("Vary"), ", ")
		for _, want := range []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers"} {
			if !strings.Contains(vary, want) {
				t.Errorf("Vary %q missing %q", vary, want)
			}
		}
	})

	t.Run("disallowed method omits CORS headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/items", nil)
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Access-Control-Request-Method", "PATCH")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("expected no Allow-Origin for disallowed method, got %q", got)
		}
	})

	t.Run("disallowed header omits CORS headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/items", nil)
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "X-Forbidden")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("expected no Allow-Origin for disallowed header, got %q", got)
		}
	})
}

func TestCORS_WildcardHeadersWithCredentials(t *testing.T) {
	mw := New(nil, nil)
	h := mw.CORS(CORSConfig{
		AllowedOrigins:   []string{"https://app.example.com"},
		AllowedHeaders:   []string{"*"},
		AllowCredentials: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	req := httptest.NewRequest(http.MethodOptions, "/items", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "X-Foo, X-Bar")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "X-Foo, X-Bar" {
		t.Fatalf("Allow-Headers = %q, want echoed %q", got, "X-Foo, X-Bar")
	}
}

func TestCORS_OptionsPassthroughAndNonPreflightOptions(t *testing.T) {
	mw := New(nil, nil)

	t.Run("non-preflight OPTIONS passes through to next", func(t *testing.T) {
		called := false
		h := mw.CORS(CORSConfig{
			AllowedOrigins: []string{"https://app.example.com"},
		})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodOptions, "/items", nil)
		req.Header.Set("Origin", "https://app.example.com")
		// No Access-Control-Request-Method -> not a CORS preflight.
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if !called {
			t.Fatal("expected non-preflight OPTIONS to call next handler")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("OptionsPassthrough forwards preflight to next", func(t *testing.T) {
		called := false
		h := mw.CORS(CORSConfig{
			AllowedOrigins:     []string{"https://app.example.com"},
			OptionsPassthrough: true,
		})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusAccepted)
		}))

		req := httptest.NewRequest(http.MethodOptions, "/items", nil)
		req.Header.Set("Origin", "https://app.example.com")
		req.Header.Set("Access-Control-Request-Method", "GET")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if !called || rec.Code != http.StatusAccepted {
			t.Fatalf("called=%v status=%d, want true / 202", called, rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
			t.Errorf("Allow-Origin = %q, want %q", got, "https://app.example.com")
		}
	})
}

func TestCORS_PreservesExistingVaryHeader(t *testing.T) {
	mw := New(nil, nil)
	h := mw.CORS(CORSConfig{
		AllowedOrigins: []string{"https://app.example.com"},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	rec.Header().Set("Vary", "Accept-Encoding")
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Origin", "https://app.example.com")
	h.ServeHTTP(rec, req)

	vary := strings.Join(rec.Header().Values("Vary"), ", ")
	if !strings.Contains(vary, "Accept-Encoding") || !strings.Contains(vary, "Origin") {
		t.Fatalf("Vary = %q, expected both Accept-Encoding and Origin", vary)
	}
}
