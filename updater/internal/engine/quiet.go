package engine

import (
	"bytes"
	"io"
	"strings"
)

// withoutOptional passes pacman's output on without its lists of optional
// dependencies: "Optional dependencies for gtk3" and the indented lines under it name
// packages that are not installed, and seeing Qt or Python there misleads.
type withoutOptional struct {
	w        io.Writer
	line     []byte
	skipping bool
}

func (q *withoutOptional) Write(b []byte) (int, error) {
	for _, c := range b {
		q.line = append(q.line, c)
		if c == '\n' {
			if err := q.flush(); err != nil {
				return 0, err
			}
		}
	}
	return len(b), nil
}

func (q *withoutOptional) flush() error {
	line := q.line
	q.line = q.line[:0]
	if len(line) == 0 {
		return nil
	}
	text := string(bytes.TrimRight(line, "\n"))
	switch {
	case strings.HasPrefix(text, "Optional dependencies for "):
		q.skipping = true
		return nil
	case q.skipping && (strings.HasPrefix(text, " ") || strings.HasPrefix(text, "\t")):
		return nil
	}
	q.skipping = false
	_, err := q.w.Write(line)
	return err
}

// Close writes a last line that had no line break.
func (q *withoutOptional) Close() error { return q.flush() }
