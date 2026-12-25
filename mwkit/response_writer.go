package mwkit

import "net/http"

// responseWriter wraps an [http.ResponseWriter] to capture the final HTTP
// status code, bytes written, and whether headers have already been committed.
//
// It intentionally holds the underlying writer as a named field (rather than
// embedding it) so optional interfaces like io.ReaderFrom cannot bypass byte
// counting, while implementing Unwrap() for [http.ResponseController].
type responseWriter struct {
	w           http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
}

func newResponseWriter(w http.ResponseWriter) *responseWriter {
	return &responseWriter{w: w}
}

func (rw *responseWriter) Header() http.Header {
	return rw.w.Header()
}

func (rw *responseWriter) WriteHeader(code int) {
	// 1xx informational responses (such as 100 Continue or 103 Early Hints)
	// may precede the final response status and must not lock wroteHeader.
	if code >= 100 && code < 200 {
		rw.w.WriteHeader(code)
		return
	}
	if rw.wroteHeader {
		return
	}
	rw.status = code
	rw.wroteHeader = true
	rw.w.WriteHeader(code)
}

func (rw *responseWriter) Write(p []byte) (int, error) {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	n, err := rw.w.Write(p)
	rw.bytes += n
	return n, err
}

// Unwrap returns the underlying [http.ResponseWriter] so
// [http.NewResponseController] can access Flush, Hijack, and deadline methods.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.w
}

func (rw *responseWriter) statusCode() int {
	if !rw.wroteHeader {
		return http.StatusOK
	}
	return rw.status
}
