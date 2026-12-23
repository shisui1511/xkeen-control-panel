package services

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	// redactionChunkSize is the bufio.Reader buffer size (64 KB) used for
	// streaming redaction without bufio.Scanner's ErrTooLong failure.
	redactionChunkSize = 64 * 1024

	// redactionCarryWindow is the trailing window (512 bytes) inspected when a
	// line exceeds redactionChunkSize without a newline, so any secret crossing
	// a 64 KB boundary is carried intact into the next chunk and redacted.
	redactionCarryWindow = 512
)

func RedactSensitiveText(s string) string { return utils.RedactSensitiveText(s) }

// RedactionReader wraps an io.Reader, sanitizing content on the fly in bounded
// 64 KB chunks without failing on arbitrarily long lines.
type RedactionReader struct {
	reader *bufio.Reader
	carry  []byte
	buf    bytes.Buffer
	eof    bool
	err    error
}

// NewRedactionReader creates an io.Reader that streams redacted content.
func NewRedactionReader(r io.Reader) io.Reader {
	return &RedactionReader{
		reader: bufio.NewReaderSize(r, redactionChunkSize),
	}
}

func (rr *RedactionReader) Read(p []byte) (int, error) {
	for rr.buf.Len() == 0 {
		if err := rr.fill(); err != nil {
			return 0, err
		}
	}
	return rr.buf.Read(p)
}

func (rr *RedactionReader) fill() error {
	if rr.eof {
		if len(rr.carry) > 0 {
			rr.buf.WriteString(RedactSensitiveText(string(rr.carry)))
			rr.carry = nil
			return nil
		}
		if rr.err != nil {
			return rr.err
		}
		return io.EOF
	}

	slice, err := rr.reader.ReadSlice('\n')
	switch {
	case err == nil:
		rr.writeCombined(slice)
		return nil

	case errors.Is(err, bufio.ErrBufferFull):
		combined := rr.combine(slice)
		splitAt := findRedactionSplit(combined)
		rr.buf.WriteString(RedactSensitiveText(string(combined[:splitAt])))
		rr.carry = append(rr.carry[:0], combined[splitAt:]...)
		return nil

	case errors.Is(err, io.EOF):
		rr.eof = true
		if len(rr.carry) > 0 || len(slice) > 0 {
			rr.writeCombined(slice)
			return nil
		}
		return io.EOF

	default:
		rr.eof = true
		rr.err = err
		if len(rr.carry) > 0 || len(slice) > 0 {
			rr.writeCombined(slice)
			return nil
		}
		return err
	}
}

func (rr *RedactionReader) combine(slice []byte) []byte {
	if len(rr.carry) == 0 {
		return slice
	}
	combined := make([]byte, len(rr.carry)+len(slice))
	copy(combined, rr.carry)
	copy(combined[len(rr.carry):], slice)
	rr.carry = nil
	return combined
}

func (rr *RedactionReader) writeCombined(slice []byte) {
	if len(rr.carry) == 0 {
		rr.buf.WriteString(RedactSensitiveText(string(slice)))
		return
	}
	combined := rr.combine(slice)
	rr.buf.WriteString(RedactSensitiveText(string(combined)))
}

// findRedactionSplit chooses a split offset within the trailing
// redactionCarryWindow bytes of combined, preferring a structural or whitespace
// separator that does not sit immediately after ':' or '=' (so "key: secret"
// stays intact in the carry buffer). Always returns an index in [1, len(combined)-1].
func findRedactionSplit(combined []byte) int {
	n := len(combined)
	if n <= 1 {
		return n
	}
	start := n - redactionCarryWindow
	if start < 1 {
		start = 1
	}
	for i := n - 1; i >= start; i-- {
		c := combined[i]
		if !isRedactionDelimiter(c) {
			continue
		}
		// Avoid splitting right after a key-value separator ("key: value" / "key = value").
		if (c == ' ' || c == '\t') && precededByKVAssign(combined[:i]) {
			continue
		}
		if i+1 < n {
			return i + 1
		}
		return i
	}
	// No delimiter found in the window: carry the trailing window intact,
	// aligned to a UTF-8 rune boundary.
	splitAt := start
	for splitAt > 1 && !utf8.RuneStart(combined[splitAt]) {
		splitAt--
	}
	return splitAt
}

func isRedactionDelimiter(c byte) bool {
	switch c {
	case ' ', '\t', ',', ';', '&', '{', '}', '[', ']', '\n', '\r':
		return true
	default:
		return false
	}
}

func precededByKVAssign(prefix []byte) bool {
	for i := len(prefix) - 1; i >= 0; i-- {
		c := prefix[i]
		if c == ' ' || c == '\t' {
			continue
		}
		return c == ':' || c == '='
	}
	return false
}
