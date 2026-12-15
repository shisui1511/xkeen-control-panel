package services

import (
	"bufio"
	"bytes"
	"errors"
	"io"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const redactionReaderBufSize = 64 * 1024

func RedactSensitiveText(s string) string { return utils.RedactSensitiveText(s) }

// RedactionReader wraps an io.Reader, sanitizing line by line on the fly.
// Lines longer than 64 KB are redacted in bounded 64 KB chunks without
// returning bufio.ErrTooLong or growing memory unboundedly.
type RedactionReader struct {
	reader *bufio.Reader
	buf    bytes.Buffer
	err    error
}

// NewRedactionReader creates an io.Reader that streams redacted content.
func NewRedactionReader(r io.Reader) io.Reader {
	return &RedactionReader{
		reader: bufio.NewReaderSize(r, redactionReaderBufSize),
	}
}

func (rr *RedactionReader) Read(p []byte) (int, error) {
	for rr.buf.Len() == 0 {
		if rr.err != nil {
			return 0, rr.err
		}
		chunk, err := rr.reader.ReadSlice('\n')
		if len(chunk) > 0 {
			rr.writeRedactedChunk(chunk)
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			rr.err = err
		}
	}
	return rr.buf.Read(p)
}

func (rr *RedactionReader) writeRedactedChunk(chunk []byte) {
	hasNewline := chunk[len(chunk)-1] == '\n'
	if hasNewline {
		chunk = chunk[:len(chunk)-1]
	}
	rr.buf.WriteString(utils.RedactSensitiveText(string(chunk)))
	if hasNewline {
		rr.buf.WriteByte('\n')
	}
}
