package install

import (
	"strings"
	"sync"
)

// shownLines gives output each finished line of what a command writes, as a terminal
// would show it: programs that draw progress (mkfs, for one) step back over what they
// wrote with backspaces and carriage returns, and a log shows those bytes as ^H.
type shownLines struct {
	mu     sync.Mutex
	output func(string)
	rest   string
}

func (l *shownLines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	text := l.rest + string(b)
	for {
		line, after, found := strings.Cut(text, "\n")
		if !found {
			l.rest = text
			return len(b), nil
		}
		l.output(shown(line))
		text = after
	}
}

// Close gives the last line, when the command did not end it.
func (l *shownLines) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rest != "" {
		l.output(shown(l.rest))
		l.rest = ""
	}
}

// shown is a line as a terminal shows it: a backspace steps back one character, a
// carriage return goes back to the line's start, and what comes after writes over
// what was there. Colour codes (ESC [ ... letter) and other control characters are
// left out.
func shown(line string) string {
	var screen []rune
	at := 0
	text := []rune(line)
	for i := 0; i < len(text); i++ {
		r := text[i]
		switch {
		case r == 0x1b && i+1 < len(text) && text[i+1] == '[':
			for i += 2; i < len(text) && (text[i] < '@' || text[i] > '~'); i++ {
			}
		case r == '\b':
			if at > 0 {
				at--
			}
		case r == '\r':
			at = 0
		case r == '\t':
			for {
				put(&screen, at, ' ')
				at++
				if at%8 == 0 {
					break
				}
			}
		case r < ' ' || r == 0x7f:
		default:
			put(&screen, at, r)
			at++
		}
	}
	return strings.TrimRight(string(screen), " ")
}

func put(screen *[]rune, at int, r rune) {
	if at < len(*screen) {
		(*screen)[at] = r
		return
	}
	*screen = append(*screen, r)
}
