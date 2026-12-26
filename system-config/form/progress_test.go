package form

import (
	"strings"
	"testing"
)

func TestLogTakesWholeLinesAsATerminalShowsThem(t *testing.T) {
	p := &Log{}
	var got []string
	for _, chunk := range []string{"one\ntw", "o\n", "50%\r100%\ntables:   0/444\b\b\b\b\b\b\b       \b\b\b\b\b\b\b\x1b[0;1mdone\nthree"} {
		got = append(got, p.take(chunk)...)
	}
	if strings.Join(got, "|") != "one|two|100%|tables: done" || p.rest != "three" {
		t.Errorf("lines %q, rest %q", got, p.rest)
	}
}
