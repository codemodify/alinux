// Package settings is the description every interface draws from: areas of
// settings, their fields and actions, and the current values. It knows no
// operating system, file or program.
package settings

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type Kind string

const (
	Text   Kind = "text"
	Secret Kind = "secret" // never shown, recorded or exported
	Number Kind = "number"
	Switch Kind = "switch" // On or Off
	Choice Kind = "choice"
	// Try is a box to try the section's settings out in, as typing to feel the key
	// repeat. It holds no value: nothing is read from it or sent.
	Try Kind = "try"
	// File is what a file the person picks holds, as a VPN provider's settings: the
	// interface reads the file, with the person's own rights, and sends what it holds.
	// Like a secret it is never shown, recorded or exported, for it may hold keys.
	File Kind = "file"
)

// MaxFile is the most a File value may hold.
const MaxFile = 64 << 10

// Private tells whether values of the kind are never shown, recorded or exported.
func (k Kind) Private() bool { return k == Secret || k == File }

const (
	On  = "on"
	Off = "off"
)

// SwitchValue writes a boolean as a Switch value.
func SwitchValue(on bool) string {
	if on {
		return On
	}
	return Off
}

type Option struct {
	Value string `json:"value"`
	Title string `json:"title,omitempty"`
}

func (o Option) Label() string {
	if o.Title != "" {
		return o.Title
	}
	return o.Value
}

// Options makes choices whose titles are their values.
func Options(values ...string) []Option {
	out := make([]Option, len(values))
	for i, v := range values {
		out[i].Value = v
	}
	return out
}

// Titled makes choices from pairs of a value and its title.
func Titled(pairs ...string) []Option {
	var out []Option
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, Option{Value: pairs[i], Title: pairs[i+1]})
	}
	return out
}

type Field struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Help     string   `json:"help,omitempty"`
	Kind     Kind     `json:"kind"`
	ReadOnly bool     `json:"read_only,omitempty"`
	Required bool     `json:"required,omitempty"`
	Options  []Option `json:"options,omitempty"`
	Min      int64    `json:"min,omitempty"`
	Max      int64    `json:"max,omitempty"`
	// Default is what a form begins with where there is no value yet, as in an
	// action's. It is only a proposal: a request without the field stays without.
	Default string `json:"default,omitempty"`
	// Unit follows a number wherever it is shown: "ms".
	Unit string `json:"unit,omitempty"`
	// Slide shows a number as a level along a slider, as a volume or a speed, where a
	// window can draw one.
	Slide bool `json:"slide,omitempty"`
	// Beside puts it on the line of the field before it: parts of one setting, as the
	// key repeat's switch, its delay and its rate.
	Beside bool `json:"beside,omitempty"`
	// Hidden is a value of the record that changes with it, but that no form shows:
	// a window sets it from what it draws, as a screen's place in an arrangement.
	Hidden bool `json:"hidden,omitempty"`
	// When is what must hold for it to count, as the time of slow keys counts only
	// while slow keys are on: "id", a switch that is on, or "id=value", a field
	// holding that value; several are separated by commas, and all must hold. A
	// window greys it while it does not count, and a change to it alone is refused.
	When string `json:"when,omitempty"`
}

// Waits says what must hold first for f to count among values, as "slow keys on";
// "" when it counts. fields are the record's, to name what it waits for.
func Waits(fields []Field, f Field, values Values) string {
	for _, cond := range strings.Split(f.When, ",") {
		id, want, choice := strings.Cut(strings.TrimSpace(cond), "=")
		if id == "" {
			continue
		}
		if !choice {
			want = On
		}
		if values[id] == want {
			continue
		}
		need, _ := FindField(fields, id)
		name := strings.ToLower(cmp.Or(need.Title, id))
		if !choice {
			return name + " on"
		}
		if o, ok := FindOption(need.Options, want); ok {
			want = strings.ToLower(o.Label())
		}
		return name + ": " + want
	}
	return ""
}

// Holds tells whether it holds a value that can be changed.
func (f Field) Holds() bool { return !f.ReadOnly && f.Kind != Try }

// Start is the value a form shows first.
func (f Field) Start(values Values) string {
	if v, ok := values[f.ID]; ok {
		return v
	}
	return f.Default
}

// FindOption finds a choice by its value.
func FindOption(options []Option, value string) (Option, bool) {
	for _, o := range options {
		if o.Value == value {
			return o, true
		}
	}
	return Option{}, false
}

// Show is a value as a person reads it.
func (f Field) Show(value string) string {
	if o, ok := FindOption(f.Options, value); ok {
		return o.Label()
	}
	if f.Unit != "" && value != "" {
		return value + " " + f.Unit
	}
	return value
}

type Values map[string]string

// Action is something to do that is not a value to set, such as joining a network.
type Action struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Help   string  `json:"help,omitempty"`
	Fields []Field `json:"fields,omitempty"`
	// Confirm is the question to ask first, for what cannot be undone.
	Confirm string `json:"confirm,omitempty"`
	// Long actions take minutes and tell their progress.
	Long bool `json:"long,omitempty"`
	// Shows actions change nothing: they show what they find, as a log, in their
	// output. They are not recorded, and reading is all they ask leave for.
	Shows bool `json:"shows,omitempty"`
	// Admin is set by the service for a caller the action asks an administrator's
	// password of, so that an interface can mark it before it is clicked.
	Admin bool `json:"admin,omitempty"`
}

type Record struct {
	Key     string   `json:"key,omitempty"`
	Title   string   `json:"title,omitempty"`
	Values  Values   `json:"values"`
	Actions []Action `json:"actions,omitempty"`
	// Lacks are the section's fields this record does not have, as a mouse without a
	// wheel has no scrolling: they are not shown for it, nor taken.
	Lacks []string `json:"lacks,omitempty"`
	// Defaults are the values it goes back to, where it has its own: a device's.
	Defaults Values `json:"defaults,omitempty"`
	// Options are this record's own choices for a field, where they differ from one
	// record to the next, as each sound card's profiles do.
	Options map[string][]Option `json:"options,omitempty"`
}

// Fields are the section's fields as this record has them: its own choices put in.
func (r Record) Fields(fields []Field) []Field {
	if len(r.Options) == 0 {
		return fields
	}
	out := slices.Clone(fields)
	for i, f := range out {
		if o, ok := r.Options[f.ID]; ok {
			out[i].Options = o
		}
	}
	return out
}

// Has tells whether the record has a field.
func (r Record) Has(field string) bool { return !slices.Contains(r.Lacks, field) }

// Section holds one record, or a list of records with the same fields.
type Section struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Help  string `json:"help,omitempty"`
	List  bool   `json:"list,omitempty"`
	// Pick makes a list one of devices, shown one at a time: chosen at the top, then
	// all its fields, ready to be changed. A list it is too.
	Pick bool `json:"pick,omitempty"`
	// Each makes a list one whose records are all shown, one after another, each with
	// its fields ready to be changed: for a few changed often, as apps playing sound.
	Each bool `json:"each,omitempty"`
	// Instant sections take each change as it is made, with no Apply: sound, as
	// people expect a volume to.
	Instant bool `json:"instant,omitempty"`
	// Arrange shows a list's records as boxes that stand together, as screens do: each
	// at its values x and y, as large as its values width and height. A box dragged to
	// another place has its x and y changed. Windows that can not draw it go without.
	Arrange bool `json:"arrange,omitempty"`
	// None is what to say when a list has no records: "No touchpad found".
	None    string   `json:"none,omitempty"`
	Fields  []Field  `json:"fields"`
	Actions []Action `json:"actions,omitempty"`
	Records []Record `json:"records"`
	// KeepWithin is the number of seconds in which a change must be confirmed
	// before it is reversed, for changes that can cut off access. 0 for none.
	KeepWithin int `json:"keep_within,omitempty"`
	// Export includes the section in a saved setup. For a list, Add names the
	// action that creates a record and KeyField the action's field for its key.
	Export   bool   `json:"export,omitempty"`
	Add      string `json:"add,omitempty"`
	KeyField string `json:"key_field,omitempty"`
	// Admin is set by the service for a caller whose changes here ask an
	// administrator's password, so that an interface can mark them before Apply.
	Admin bool `json:"admin,omitempty"`
}

type Area struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Help  string `json:"help,omitempty"`
	// Group is the heading it is shown under, from Layout; "" for none.
	Group      string `json:"group,omitempty"`
	GroupTitle string `json:"group_title,omitempty"`
	// Absent is a page about devices this machine has none of now, as a drawing
	// tablet: it says so if opened, and an interface may leave it out of its list.
	Absent   bool      `json:"absent,omitempty"`
	Sections []Section `json:"sections,omitempty"`
	// Related are pages people look for next, as links at the page's end.
	Related []Related `json:"related,omitempty"`
}

// Related is a link to another page.
type Related struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Request changes the values of a record, or runs an action when Action is set.
type Request struct {
	Area    string `json:"area"`
	Section string `json:"section"`
	Key     string `json:"key,omitempty"`
	Action  string `json:"action,omitempty"`
	Values  Values `json:"values,omitempty"`
	// Replace overwrites what someone changed by hand outside this tool.
	Replace bool `json:"replace,omitempty"`
	// Try makes a change of values for now: it is reversed when the service that made it
	// stops, as at the end of the session or a restart, unless it is kept first.
	Try bool `json:"try,omitempty"`
}

// Change is a checked request handed to a part.
type Change struct {
	Request
	// Before holds the record's values now. For a change of values, Values
	// holds all of the record's settable values, the unchanged ones included.
	Before Values
	// Output takes the progress of long actions.
	Output io.Writer
	// User is who asked, by account name.
	User string
}

func (c Change) Changed(field string) bool { return c.Values[field] != c.Before[field] }

// Part provides the settings of one area on one operating system or desktop.
type Part interface {
	// About describes the area without its sections.
	About() Area
	Read(ctx context.Context) ([]Section, error)
	// Apply makes a change. For an action it may return the request that
	// reverses it; a change of values is reversed from Before.
	Apply(ctx context.Context, change Change) (undo *Request, err error)
}

// Error codes that interfaces act on.
const (
	ByHand  = "changed-by-hand" // ask, then repeat with Replace
	Waiting = "waiting"         // another change waits to be kept
	Denied  = "denied"
)

type Error struct {
	Code    string `json:"code,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// Errorf returns an error about a field, or about the whole request for "".
func Errorf(field, format string, args ...any) error {
	return &Error{Field: field, Message: fmt.Sprintf(format, args...)}
}

func (a Area) Section(id string) (Section, bool) {
	i := slices.IndexFunc(a.Sections, func(s Section) bool { return s.ID == id })
	if i < 0 {
		return Section{}, false
	}
	return a.Sections[i], true
}

func (s Section) Record(key string) (Record, bool) {
	i := slices.IndexFunc(s.Records, func(r Record) bool { return r.Key == key })
	if i < 0 {
		return Record{}, false
	}
	return s.Records[i], true
}

func (s Section) Field(id string) (Field, bool) { return FindField(s.Fields, id) }

// Settable tells whether anything in the section can be changed.
func (s Section) Settable() bool {
	return slices.ContainsFunc(s.Fields, Field.Holds)
}

func FindField(fields []Field, id string) (Field, bool) {
	i := slices.IndexFunc(fields, func(f Field) bool { return f.ID == id })
	if i < 0 {
		return Field{}, false
	}
	return fields[i], true
}

// Action finds an action of the section (key "") or of one of its records. A
// single section's actions are found either way.
func (s Section) Action(key, id string) (Action, bool) {
	match := func(a Action) bool { return a.ID == id }
	if key == "" {
		if i := slices.IndexFunc(s.Actions, match); i >= 0 {
			return s.Actions[i], true
		}
	}
	if r, ok := s.Record(key); ok {
		if i := slices.IndexFunc(r.Actions, match); i >= 0 {
			return r.Actions[i], true
		}
	}
	return Action{}, false
}

// Check rejects a value its field does not allow. Control characters are never
// allowed, so a value can not add lines to a file it ends up in.
func (f Field) Check(value string) error {
	if f.Kind == File {
		// A text file, with its lines.
		switch {
		case value == "" && f.Required:
			return Errorf(f.ID, "%s is required", f.Title)
		case len(value) > MaxFile:
			return Errorf(f.ID, "%s is too large for a settings file", f.Title)
		case !validText(value) || strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }):
			return Errorf(f.ID, "%s must be a text file", f.Title)
		}
		return nil
	}
	if strings.ContainsFunc(value, unicode.IsControl) || !validText(value) {
		return Errorf(f.ID, "%s must not contain line breaks or control characters", f.Title)
	}
	if value == "" {
		if f.Required {
			return Errorf(f.ID, "%s is required", f.Title)
		}
		if f.Kind == Text || f.Kind == Secret {
			return nil
		}
	}
	switch f.Kind {
	case Switch:
		if value != On && value != Off {
			return Errorf(f.ID, "%s must be on or off", f.Title)
		}
	case Number:
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < f.Min || (f.Max != 0 && n > f.Max) {
			return Errorf(f.ID, "%s must be a number from %d to %d", f.Title, f.Min, f.Max)
		}
	case Choice:
		if !slices.ContainsFunc(f.Options, func(o Option) bool { return o.Value == value }) {
			return Errorf(f.ID, "%q is not one of the choices for %s", value, f.Title)
		}
	}
	return nil
}

func validText(s string) bool { return strings.ToValidUTF8(s, "") == s }

// Check checks values against fields: each is known, settable and allowed, and
// with complete set, every required field is there.
func Check(fields []Field, values Values, complete bool) error {
	for id := range values {
		f, ok := FindField(fields, id)
		if !ok {
			return Errorf(id, "there is no setting %q here", id)
		}
		if !f.Holds() {
			return Errorf(id, "%s can not be changed", f.Title)
		}
	}
	for _, f := range fields {
		value, given := values[f.ID]
		if !given && (!complete || !f.Required) {
			continue
		}
		if err := f.Check(value); err != nil {
			return err
		}
	}
	return nil
}

// DevicesChanged tells which devices came and which went between two readings of the same
// sections: the records of their sections of devices (Pick), by title. A window says
// so, as KDE does, while the page is open.
func DevicesChanged(before, now []Section) (came, went []string) {
	for _, s := range now {
		if !s.Pick {
			continue
		}
		i := slices.IndexFunc(before, func(b Section) bool { return b.ID == s.ID })
		if i < 0 {
			continue
		}
		had := map[string]bool{}
		for _, r := range before[i].Records {
			had[r.Key] = true
		}
		has := map[string]bool{}
		for _, r := range s.Records {
			has[r.Key] = true
			if !had[r.Key] {
				came = append(came, r.Title)
			}
		}
		for _, r := range before[i].Records {
			if !has[r.Key] {
				went = append(went, r.Title)
			}
		}
	}
	return came, went
}
