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
	*Log
}

// ShowProgress opens the dialog; button closes it.
func ShowProgress(app *ui.App, title, button string) *Progress {
	p := &Progress{Log: NewLog(app)}
	p.Button = widgets.NewButton(button, nil)
	p.Dialog = widgets.ShowDialog(app, title, p.View, p.Button)
	return p
}

// Finish names the outcome.
func (p *Progress) Finish(title string) {
	p.SetTitle(title)
	p.Button.SetTitle("Close")
}

// Log shows a command's output, sized for app's screen.
type Log struct {
	View *widgets.LogView
	mu   sync.Mutex
	rest string
}

// NewLog makes an empty log.
func NewLog(app *ui.App) *Log {
	l := &Log{View: widgets.NewLogView()}
	l.View.SetTimestamps(false)
	l.View.SetWrap(true)
	size := app.Size()
	l.View.SetWidth(ui.Cells(min(100, max(30, size.Width-8))))
	l.View.SetHeight(ui.Cells(min(24, max(5, size.Height-8))))
	return l
}

// Add shows more output, line by line as each one ends. Any goroutine may call it.
func (l *Log) Add(text string) {
	for _, line := range l.take(text) {
		l.View.Append(widgets.GuessLogLevel(line), line)
	}
}

// take gives the lines that text ends, as a terminal shows them, and keeps the rest.
func (l *Log) take(text string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines := strings.Split(l.rest+text, "\n")
	l.rest = lines[len(lines)-1]
	lines = lines[:len(lines)-1]
	for i, line := range lines {
		lines[i] = widgets.TerminalLine(line) // R925
	}
	return lines
}
