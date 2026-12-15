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
	defaultMaxBodyBytes        = 2 * 1024 * 1024
	snapshotUploadMaxBodyBytes = 10 * 1024 * 1024
	kernelUploadMaxBodyBytes   = 100 * 1024 * 1024
)

type maxBytesResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
	statusCode  int
}

func (w *maxBytesResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *maxBytesResponseWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.statusCode = code
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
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
func (w *maxBytesResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.statusCode == http.StatusRequestEntityTooLarge {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func (w *maxBytesResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *maxBytesResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("underlying ResponseWriter does not implement http.Hijacker")
	}
	return hijacker.Hijack()
}

type maxBytesReader struct {
	rc       io.ReadCloser
	w        *maxBytesResponseWriter
	reported bool
}

func (m *maxBytesReader) Read(p []byte) (n int, err error) {
	n, err = m.rc.Read(p)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) && !m.reported {
			m.reported = true
			if !m.w.wroteHeader {
				m.w.Header().Set("Content-Type", "application/json")
				m.w.WriteHeader(http.StatusRequestEntityTooLarge)
				_ = json.NewEncoder(m.w.ResponseWriter).Encode(map[string]string{
					"error": "request body too large",
				})
			}
		}
	}
	return n, err
}

func (m *maxBytesReader) Close() error {
	return m.rc.Close()
}

func requestBodyLimit(r *http.Request) int64 {
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/api/kernels/xray/upload", "/api/kernels/mihomo/upload":
			return kernelUploadMaxBodyBytes
		case "/api/snapshots/upload":
			return snapshotUploadMaxBodyBytes
		}
	}
	return defaultMaxBodyBytes
}

// MaxBytes returns a middleware that limits the request body size.
// The default limit is 2 MB.
// Specific endpoints have higher limits:
// - POST /api/snapshots/upload: 10 MB
// - POST /api/kernels/xray/upload, POST /api/kernels/mihomo/upload: 100 MB
func MaxBytes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := requestBodyLimit(r)

		wrappedWriter := &maxBytesResponseWriter{ResponseWriter: w}
		r.Body = &maxBytesReader{
			rc: http.MaxBytesReader(wrappedWriter, r.Body, limit),
			w:  wrappedWriter,
		}

		next.ServeHTTP(wrappedWriter, r)
	})
}
