package hkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/is-adjekofori/gokit/ekit"
	"github.com/is-adjekofori/gokit/lkit"
)

func TestDomainError2HTTPResponse(t *testing.T) {
	rw := NewHttpReadWriter(lkit.NewNop())

	cases := []struct {
		name        string
		err         error
		wantStatus  int
		wantError   string
		wantDetails []string
	}{
		{
			name:        "bad data surfaces details only",
			err:         ekit.ErrorD("service: reopen failed", ekit.ErrBadData, errors.New("internal detail"), "only a paused job can be reopened"),
			wantStatus:  http.StatusBadRequest,
			wantError:   "Invalid request",
			wantDetails: []string{"only a paused job can be reopened"},
		},
		{
			name:        "unauthorized",
			err:         ekit.ErrorD("auth: password mismatch", ekit.ErrUnauthorized, nil, "invalid email or password"),
			wantStatus:  http.StatusUnauthorized,
			wantError:   "unauthorized",
			wantDetails: []string{"invalid email or password"},
		},
		{
			name:        "forbidden",
			err:         ekit.ErrorD("job: client mismatch", ekit.ErrForbidden, nil, "you do not own this resource"),
			wantStatus:  http.StatusForbidden,
			wantError:   "forbidden",
			wantDetails: []string{"you do not own this resource"},
		},
		{
			name:        "not found",
			err:         ekit.ErrorD("store: sql.ErrNoRows", ekit.ErrNotFound, nil, "job not found"),
			wantStatus:  http.StatusNotFound,
			wantError:   "not found",
			wantDetails: []string{"job not found"},
		},
		{
			name:        "conflict",
			err:         ekit.ErrorD("repo: unique violation", ekit.ErrDataConflict, nil, "email already exists"),
			wantStatus:  http.StatusConflict,
			wantError:   "conflict",
			wantDetails: []string{"email already exists"},
		},
		{
			name:        "not implemented",
			err:         ekit.ErrorD("job: expand stub", ekit.ErrNotImplemented, nil, "job search expansion is not yet available"),
			wantStatus:  http.StatusNotImplemented,
			wantError:   "not implemented",
			wantDetails: []string{"job search expansion is not yet available"},
		},
		{
			name:        "internal hides msg and details",
			err:         ekit.ErrorD("db password leaked", ekit.ErrInternal, errors.New("pq: secret"), "should not appear"),
			wantStatus:  http.StatusInternalServerError,
			wantError:   "the server encountered a problem",
			wantDetails: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			rw.DomainError2HTTPResponse(rec, req, tc.err)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			var got JsonErrorResponse
			if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if got.Error != tc.wantError {
				t.Fatalf("error = %q, want %q", got.Error, tc.wantError)
			}
			if !slices.Equal(got.Details, tc.wantDetails) {
				t.Fatalf("details = %v, want %v", got.Details, tc.wantDetails)
			}
		})
	}
}

func TestDomainError2HTTPResponse_PreservesWrappedErrorInLogs(t *testing.T) {
	var logBuf bytes.Buffer
	log := lkit.New(&lkit.LogConfig{Level: "debug", Format: "text", Output: &logBuf})
	rw := NewHttpReadWriter(log)

	base := ekit.ErrorD("store: no rows", ekit.ErrNotFound, nil, "user not found")
	wrapped := fmt.Errorf("handler: fetch user 42: %w", base)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/42", nil)
	rw.DomainError2HTTPResponse(rec, req, wrapped)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	var got JsonErrorResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if !slices.Equal(got.Details, []string{"user not found"}) {
		t.Fatalf("details = %v, want [user not found]", got.Details)
	}
	if !strings.Contains(logBuf.String(), "handler: fetch user 42") {
		t.Fatalf("expected wrapped error context in logs, got %q", logBuf.String())
	}
}
