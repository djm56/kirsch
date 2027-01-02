package session

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// lineReader reads a JSONL session log one line at a time with no limit on line
// length.
//
// It replaces bufio.Scanner in the session readers: a Scanner fails with
// bufio.ErrTooLong on a line over 64 KiB, and a tool.completed line is not
// capped (read_file returns up to 2 MiB), so a session that read a large file
// could not be resumed. repairSession already reads this way.
type lineReader struct {
	r *bufio.Reader
}

// newLineReader returns a lineReader over r.
func newLineReader(r io.Reader) *lineReader {
	return &lineReader{r: bufio.NewReader(r)}
}

// Next returns the next line without its line terminator ("\n" or "\r\n"), the
// same shape bufio.ScanLines gives. The slice is a fresh copy, valid after the
// next call. A final line with no terminator is returned like any other. It
// returns io.EOF, with no line, once the input is exhausted; any other error is
// an underlying read error.
func (l *lineReader) Next() ([]byte, error) {
	line, err := l.r.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(line) == 0 {
		// err is io.EOF here: ReadBytes only returns an empty line at the end.
		return nil, io.EOF
	}
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	return line, nil
}
