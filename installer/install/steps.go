package install

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Event is one line of system-install's --progress-fd, see
// updater/internal/engine/progress.go: the two must agree.
type Event struct {
	Steps []struct {
		ID     string `json:"id"`
		Title  string `json:"title"`
		Weight int    `json:"weight"`
		Parent string `json:"parent"`
	} `json:"steps,omitempty"`
	Step  string `json:"step,omitempty"`
	Parts []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Total int    `json:"total"`
	} `json:"parts,omitempty"`
	Part  string `json:"part,omitempty"`
	Done  int    `json:"done,omitempty"`
	Total int    `json:"total,omitempty"`
	Item  string `json:"item,omitempty"`
}

// ParseEvent reads one line; ok is false for a line that is not an event.
func ParseEvent(line []byte) (e Event, ok bool) {
	return e, json.Unmarshal(line, &e) == nil
}

// State is where a step or a part is.
type State int

const (
	Waiting State = iota
	Running
	Done
	Failed
)

// Mark is the state's sign on the screen. The running and failed marks are in Noto
// Sans itself (› and ×), which the installers draw with: ▸ and ✗ are not, and showed
// as empty boxes.
func (s State) Mark() string { return [...]string{"·", "›", "✓", "×"}[s] }

// TextMark is the state's sign on a text console, whose fonts (the kernel's own, and
// Terminus on the installer image) have √ but not ✓.
func (s State) TextMark() string { return [...]string{"·", "›", "√", "×"}[s] }

// Steps is what both installers show while one installs: the steps, the parts the
// system is made of, and one bar. Not safe for concurrent use: the screen's
// goroutine applies the events.
type Steps struct {
	List    []*Step
	started time.Time
}

// Step is one step of the installation.
type Step struct {
	// A step without a title shows only its parts; one with a Parent is shown under
	// that step, whose own state comes from the steps under it.
	ID, Title   string
	Parent      string
	Weight      int
	State       State
	Done, Total int
	Item        string
	Parts       []*Part
}

// Part is a part of the system the "system" step installs.
type Part struct {
	ID, Title   string
	State       State
	Done, Total int
}

// Apply takes one event in, at time now.
func (s *Steps) Apply(e Event, now time.Time) {
	if s.started.IsZero() {
		s.started = now
	}
	if len(e.Steps) > 0 {
		s.List = nil
		for _, p := range e.Steps {
			s.List = append(s.List, &Step{ID: p.ID, Title: p.Title, Weight: p.Weight, Parent: p.Parent})
		}
		return
	}
	step := s.find(e.Step)
	if step == nil {
		return
	}
	// Naming a step's parts is said before the step begins, and does not begin it.
	if step.State == Waiting && len(e.Parts) == 0 {
		// A step begins: the ones before it are done.
		for _, before := range s.List {
			if before == step {
				break
			}
			if !s.group(before) {
				before.finish()
			}
		}
		step.State = Running
	}
	if len(e.Parts) > 0 {
		step.Parts = nil
		for _, p := range e.Parts {
			step.Parts = append(step.Parts, &Part{ID: p.ID, Title: p.Title, Total: p.Total})
			step.Total += p.Total
		}
	}
	if e.Part != "" {
		for _, p := range step.Parts {
			if p.ID == e.Part {
				step.Done += e.Done - p.Done
				p.Done, p.Total = e.Done, max(e.Total, p.Total)
				p.State = Running
				if p.Done >= p.Total {
					p.State = Done
				}
			}
		}
		step.Item = e.Item
	} else if e.Total > 0 {
		step.Done, step.Total, step.Item = e.Done, e.Total, e.Item
	}
}

// group tells whether other steps are under step.
func (s *Steps) group(step *Step) bool {
	for _, other := range s.List {
		if other.Parent == step.ID {
			return true
		}
	}
	return false
}

// state is a step's, or for a group the one its steps add up to.
func (s *Steps) state(step *Step) State {
	if !s.group(step) {
		return step.State
	}
	all, done, started := 0, 0, false
	for _, other := range s.List {
		if other.Parent != step.ID {
			continue
		}
		all++
		switch other.State {
		case Failed:
			return Failed
		case Done:
			done++
			started = true
		case Running:
			started = true
		}
	}
	switch {
	case done == all:
		return Done
	case started:
		return Running
	}
	return Waiting
}

func (s *Steps) find(id string) *Step {
	for _, step := range s.List {
		if step.ID == id {
			return step
		}
	}
	return nil
}

func (step *Step) finish() {
	step.State, step.Item = Done, ""
	if step.Total > 0 {
		step.Done = step.Total
	}
	for _, p := range step.Parts {
		p.State, p.Done = Done, p.Total
	}
}

// Finish marks every step done, when the installation ended well.
func (s *Steps) Finish() {
	for _, step := range s.List {
		step.finish()
	}
}

// Fail marks the running step failed, and its running part, and names it: the
// part's title for a step that has none of its own. It is "" when no step ran.
func (s *Steps) Fail() string {
	for _, step := range s.List {
		if step.State != Running || s.group(step) {
			continue
		}
		step.State = Failed
		name := step.Title
		for _, p := range step.Parts {
			if p.State == Running || (name == "" && p.State == Waiting) {
				p.State = Failed
				if name == "" {
					name = p.Title
				}
				break
			}
		}
		return name
	}
	return ""
}

// Fraction is how much of the whole is done, from 0 to 1, by the steps' weights.
func (s *Steps) Fraction() float64 {
	var all, done float64
	for _, step := range s.List {
		w := float64(step.Weight)
		all += w
		switch {
		case step.State == Done:
			done += w
		case (step.State == Running || step.State == Failed) && step.Total > 0:
			done += w * min(1, float64(step.Done)/float64(step.Total))
		}
	}
	if all == 0 {
		return 0
	}
	return done / all
}

// Left guesses the time left from the pace so far, once there is enough to go on.
func (s *Steps) Left(now time.Time) (time.Duration, bool) {
	f := s.Fraction()
	if f < 0.15 || f >= 1 || s.started.IsZero() {
		return 0, false
	}
	for _, step := range s.List {
		if step.State == Failed {
			return 0, false
		}
	}
	spent := now.Sub(s.started)
	return time.Duration(float64(spent) * (1 - f) / f), true
}

// LeftText says the time left in words, or "" before there is a guess.
func (s *Steps) LeftText(now time.Time) string {
	left, ok := s.Left(now)
	switch {
	case !ok:
		return ""
	case left < time.Minute:
		return "less than a minute left"
	case left < 2*time.Minute:
		return "about a minute left"
	}
	return fmt.Sprintf("about %d minutes left", int(left.Round(time.Minute)/time.Minute))
}

// Row is one line of the list: a step, or a part under it.
type Row struct {
	Indent int
	State  State
	Title  string
	Count  string // "84 of 334", or ""
}

// Rows are the lines to show, in order: each step, under its group; the parts of a
// step without a title in its place; and the running step's item, when it has one.
func (s *Steps) Rows() []Row {
	var rows []Row
	for _, step := range s.List {
		indent := 0
		if step.Parent != "" {
			indent = 1
		}
		if step.Title == "" {
			for _, p := range step.Parts {
				rows = append(rows, Row{Indent: indent, State: p.State, Title: p.Title, Count: count(p.State, p.Done, p.Total)})
			}
			continue
		}
		state := s.state(step)
		rows = append(rows, Row{Indent: indent, State: state, Title: step.Title, Count: count(state, step.Done, step.Total)})
		for _, p := range step.Parts {
			rows = append(rows, Row{Indent: indent + 1, State: p.State, Title: p.Title, Count: count(p.State, p.Done, p.Total)})
		}
		if state == Running && step.Item != "" && len(step.Parts) == 0 {
			rows = append(rows, Row{Indent: indent + 1, State: Running, Title: step.Item})
		}
	}
	return rows
}

// count is "12 of 334" once a step with a total begins.
func count(state State, done, total int) string {
	if total == 0 || state == Waiting {
		return ""
	}
	return fmt.Sprintf("%d of %d", done, total)
}

// RowsText lays rows out as lines of width cells, the counts on the right.
func RowsText(rows []Row, width int) string {
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		left := strings.Repeat("    ", r.Indent) + " " + r.State.TextMark() + " " + r.Title
		b.WriteString(left)
		if r.Count != "" {
			gap := width - utf8.RuneCountInString(left) - utf8.RuneCountInString(r.Count)
			b.WriteString(strings.Repeat(" ", max(gap, 1)) + r.Count)
		}
	}
	return b.String()
}

// BarText is what follows the bar: the percent, and the time left once known.
func (s *Steps) BarText(now time.Time) string {
	text := fmt.Sprintf("%d%%", int(s.Fraction()*100))
	if left := s.LeftText(now); left != "" {
		text += ", " + left
	}
	return text
}
