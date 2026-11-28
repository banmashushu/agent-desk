package jsonrpc

import (
	"bufio"
	"errors"
	"io"
)

// ErrLineTooLong is returned for a line longer than the reader's limit.
var ErrLineTooLong = errors.New("jsonrpc: line too long")

// LineReader reads JSON Lines: lines that end in LF. It splits on LF alone: a CR or a
// raw U+2028 inside JSON stays part of the line, as JSON allows them.
type LineReader struct {
	r   *bufio.Reader
	max int
}

// NewLineReader reads lines of at most max bytes from r.
func NewLineReader(r io.Reader, max int) *LineReader {
	return &LineReader{r: bufio.NewReaderSize(r, 64<<10), max: max}
}

// Next returns the next line without its LF, in a slice of its own. The last
// line of the stream may lack an LF. At the end it returns io.EOF.
func (l *LineReader) Next() ([]byte, error) {
	var line []byte
	for {
		chunk, err := l.r.ReadSlice('\n')
		line = append(line, chunk...)
		size := len(line)
		if err == nil {
			size--
		}
		if size > l.max {
			return nil, ErrLineTooLong
		}
		switch {
		case err == nil:
			return line[:len(line)-1], nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(line) > 0:
			return line, nil
		default:
			return nil, err
		}
	}
}
