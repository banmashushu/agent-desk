package jsonrpc

import (
	"bufio"
	"errors"
	"io"
)

// ErrLineTooLong is returned for a line longer than the reader's limit.
var ErrLineTooLong = errors.New("jsonrpc: line too long")

// lineReader reads lines that end in LF. It splits on LF alone: a CR or a
// raw U+2028 inside JSON stays part of the line, as JSON allows them.
type lineReader struct {
	r   *bufio.Reader
	max int
}

func newLineReader(r io.Reader, max int) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64<<10), max: max}
}

// next returns the next line without its LF, in a slice of its own. The last
// line of the stream may lack an LF. At the end it returns io.EOF.
func (l *lineReader) next() ([]byte, error) {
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
