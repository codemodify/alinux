package form

import (
	"strings"
	"testing"
)

func TestShownLikeATerminal(t *testing.T) {
	for in, want := range map[string]string{
		"Allocating group tables:   0/444\b\b\b\b\b\b\b       \b\b\b\b\b\b\bdone": "Allocating group tables: done",
		"50%\r100%":    "100%",
		"a\x1b[0;1mb":  "ab",
		"plain":        "plain",
		"\b\bat start": "at start",
		"tab\there   ": "tab     here",
	} {
		if got := shown(in); got != want {
			t.Errorf("shown(%q) = %q, want %q", in, got, want)
		}
	}
	p := &Progress{}
	var got []string
	for _, chunk := range []string{"one\ntw", "o\n", "50%\r100%\nthree"} {
		got = append(got, p.take(chunk)...)
	}
	if strings.Join(got, "|") != "one|two|100%" || p.rest != "three" {
		t.Errorf("lines %q, rest %q", got, p.rest)
	}
}
