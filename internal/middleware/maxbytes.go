package middleware

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
)

const (
	defaultMaxBodyBytes    = 2 << 20   // 2 MB
	maxSnapshotUploadBytes = 10 << 20  // 10 MB
	maxKernelUploadBytes   = 100 << 20 // 100 MB
)

type maxBytesResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
	reported    bool
}

func (mw *maxBytesResponseWriter) WriteHeader(code int) {
	if mw.wroteHeader || mw.reported {
		return
	}
	mw.wroteHeader = true
	mw.ResponseWriter.WriteHeader(code)
}

// Write forwards to the underlying ResponseWriter for every handler in the
// chain, so CodeQL's go/reflected-xss (#126) flags it as a generic sink
// reachable from the JSON-decode-error paths in internal/handlers/outbound.go
// (any []byte written here is treated as tainted once it derives from request
// data). This is a false positive: every handler behind this middleware
// writes exclusively through JSONSuccess/JSONError (internal/handlers/response.go),
// which always set Content-Type: application/json and encode via
// encoding/json (auto-escapes '<', '>', '&'); JSONError additionally runs
// html.EscapeString on the message. auth.SecurityHeaders further sets
// X-Content-Type-Options: nosniff and a strict CSP on every response, so a
// browser will never interpret this body as HTML/JS regardless of content.
func (mw *maxBytesResponseWriter) Write(b []byte) (int, error) {
	if mw.reported {
		return len(b), nil
	}
	if !mw.wroteHeader {
		mw.WriteHeader(http.StatusOK)
	}
	return mw.ResponseWriter.Write(b)
}

func (mw *maxBytesResponseWriter) reportTooLarge() {
	if mw.reported || mw.wroteHeader {
		return
	}
	mw.reported = true
	mw.wroteHeader = true
	mw.ResponseWriter.Header().Set("Content-Type", "application/json")
	mw.ResponseWriter.WriteHeader(http.StatusRequestEntityTooLarge)
	_ = json.NewEncoder(mw.ResponseWriter).Encode(map[string]string{
		"error": "request body too large",
	})
}

func (mw *maxBytesResponseWriter) Unwrap() http.ResponseWriter {
	return mw.ResponseWriter
}

func (mw *maxBytesResponseWriter) Flush() {
	if flusher, ok := mw.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (mw *maxBytesResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := mw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("underlying ResponseWriter does not implement http.Hijacker")
	}
	return hijacker.Hijack()
}

type maxBytesReader struct {
	rc io.ReadCloser
	w  *maxBytesResponseWriter
}

func (m *maxBytesReader) Read(p []byte) (n int, err error) {
	n, err = m.rc.Read(p)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			m.w.reportTooLarge()
		}
	}
	return n, err
}

func (m *maxBytesReader) Close() error {
	return m.rc.Close()
}

func bodyLimitForRequest(r *http.Request) int64 {
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/api/snapshots/upload":
			return maxSnapshotUploadBytes
		case "/api/kernels/xray/upload", "/api/kernels/mihomo/upload":
			return maxKernelUploadBytes
		}
	}
	return defaultMaxBodyBytes
}

// MaxBytes returns a middleware that limits the request body size.
// The default limit is 2 MB.
// Endpoint-specific limits:
// - POST /api/snapshots/upload: 10 MB
// - POST /api/kernels/xray/upload, POST /api/kernels/mihomo/upload: 100 MB
func MaxBytes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := bodyLimitForRequest(r)

		mw := &maxBytesResponseWriter{ResponseWriter: w}
		r.Body = &maxBytesReader{
			rc: http.MaxBytesReader(mw, r.Body, limit),
			w:  mw,
		}

		next.ServeHTTP(mw, r)
	})
}
