package services

import (
	"bufio"
	"bytes"
	"errors"
	"io"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	redactionReaderBufSize = 64 * 1024
	redactionCarryWindow   = 512
)

func RedactSensitiveText(s string) string { return utils.RedactSensitiveText(s) }

// RedactionReader wraps an io.Reader, sanitizing line by line on the fly.
// Lines longer than 64 KB are redacted in bounded 64 KB chunks without
// returning bufio.ErrTooLong or growing memory unboundedly, shifting chunk
// boundaries to the last delimiter within a bounded tail window so secrets
// crossing the 64 KB boundary are still redacted intact.
type RedactionReader struct {
	reader *bufio.Reader
	buf    bytes.Buffer
	carry  []byte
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
		rr.fillNextChunk()
	}
	return rr.buf.Read(p)
}

func (rr *RedactionReader) fillNextChunk() {
	chunk, err := rr.reader.ReadSlice('\n')
	combined := rr.joinCarry(chunk)
	if errors.Is(err, bufio.ErrBufferFull) {
		emit, tail := splitLongChunk(combined)
		rr.carry = append(rr.carry[:0], tail...)
		if len(emit) > 0 {
			rr.writeRedactedChunk(emit)
		}
		return
	}
	rr.carry = rr.carry[:0]
	if len(combined) > 0 {
		rr.writeRedactedChunk(combined)
	}
	if err != nil {
		rr.err = err
	}
}

func (rr *RedactionReader) joinCarry(chunk []byte) []byte {
	if len(rr.carry) == 0 {
		return chunk
	}
	combined := make([]byte, len(rr.carry)+len(chunk))
	copy(combined, rr.carry)
	copy(combined[len(rr.carry):], chunk)
	return combined
}

func splitLongChunk(data []byte) (emit, tail []byte) {
	if len(data) <= redactionCarryWindow {
		return data, nil
	}
	start := len(data) - redactionCarryWindow
	for i := len(data) - 1; i >= start; i-- {
		if isChunkDelimiter(data[i]) {
			return data[:i+1], data[i+1:]
		}
	}
	return data, nil
}

func isChunkDelimiter(b byte) bool {
	switch b {
	case ' ', '\t', ',', ';', '{', '}', '[', ']', '\n':
		return true
	default:
		return false
	}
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
