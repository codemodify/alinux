package form

import (
	"strings"
	"sync"

	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
)

// Progress is a dialog with the output of something that takes minutes.
type Progress struct {
	*widgets.Dialog
	Button *widgets.Button
	log    *widgets.LogView
	mu     sync.Mutex
	rest   string
}

// ShowProgress opens the dialog; button closes it.
func ShowProgress(app *ui.App, title, button string) *Progress {
	p := &Progress{log: widgets.NewLogView()}
	p.log.SetTimestamps(false)
	p.log.SetWrap(true)
	size := app.Size()
	p.log.SetWidth(ui.Cells(min(100, max(30, size.Width-8))))
	p.log.SetHeight(ui.Cells(min(24, max(5, size.Height-8))))
	p.Button = widgets.NewButton(button, nil)
	p.Dialog = widgets.ShowDialog(app, title, p.log, p.Button)
	return p
}

// Add shows more output, line by line as each one ends. Any goroutine may call it.
func (p *Progress) Add(text string) {
	for _, line := range p.take(text) {
		p.log.Append(widgets.GuessLogLevel(line), line)
	}
}

// take gives the lines that text ends, as a terminal shows them, and keeps the rest.
func (p *Progress) take(text string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	lines := strings.Split(p.rest+text, "\n")
	p.rest = lines[len(lines)-1]
	lines = lines[:len(lines)-1]
	for i, line := range lines {
		lines[i] = shown(line)
	}
	return lines
}

// Finish names the outcome.
func (p *Progress) Finish(title string) {
	p.SetTitle(title)
	p.Button.SetTitle("Close")
}

// shown is a line as a terminal shows it: programs that draw progress (mkfs, for
// one) step back over what they wrote, which a log would show as ^H. a backspace steps back one character, a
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
