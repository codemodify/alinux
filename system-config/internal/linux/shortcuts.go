package linux

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// keys are the shortcuts changed here: other keys for the desktop's own, by the keys
// they came with ("" for none; several separated by commas), and the person's own,
// which start a program. The desktop checks them, and refuses two on the same keys.
type keys struct {
	Changed map[string]string `json:"changed,omitempty"`
	Own     []ownKey          `json:"own,omitempty"`
}

type ownKey struct {
	Title   string   `json:"title"`
	Keys    string   `json:"keys"`
	Command []string `json:"command"`
}

// binding is one of the desktop's shortcuts as it tells of it.
type binding struct{ Name, Title, Group, Keys string }

// keyer is a desktop whose shortcuts can be changed.
type keyer interface {
	shortcuts(ctx context.Context) ([]binding, error)
}

func (d direct) shortcuts(ctx context.Context) ([]binding, error) {
	a, err := d.talk(ctx, map[string]bool{"ask": true})
	return a.Shortcuts, err
}

func (r running) shortcuts(ctx context.Context) ([]binding, error) {
	if k, ok := r.now().(keyer); ok {
		return k.shortcuts(ctx)
	}
	return nil, nil
}

// shortcuts is every shortcut of the desktop in one place, and the person's own.
type shortcuts struct {
	h *Host
	d desktop
}

func (shortcuts) About() Area {
	return Area{ID: "shortcuts", Title: "Keyboard shortcuts", Help: "Every shortcut of the desktop, and your own"}
}

const keysHelp = "Such as Super+E or Ctrl+Alt+T; several separated by commas; empty for none"

func (p shortcuts) Read(ctx context.Context) ([]Section, error) {
	k, ok := p.d.(keyer)
	if !ok {
		return nil, nil
	}
	all, err := k.shortcuts(ctx)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	desktop := Section{ID: "keys", Title: "The desktop's", List: true, Export: true,
		Help: "Two things never share keys: the desktop says which has them already",
		Fields: []Field{
			{ID: "group", Title: "Group", Kind: Text, ReadOnly: true},
			{ID: "keys", Title: "Keys", Help: keysHelp, Kind: Text},
			{ID: "came", Title: "As it came", Kind: Text, ReadOnly: true},
		},
		Actions: []Action{{ID: "defaults", Title: "All as they came", Confirm: "Give every shortcut of the desktop the keys it came with?"}}}
	for _, b := range all {
		desktop.Records = append(desktop.Records, Record{Key: b.Name, Title: b.Title, Values: Values{"group": b.Group, "keys": b.Keys, "came": b.Name}})
	}
	own := Section{ID: "own", Title: "Your own", List: true, Export: true, Add: "add", KeyField: "title",
		None: "None yet. Add one to start a program with keys of your choice.",
		Fields: []Field{
			{ID: "keys", Title: "Keys", Help: keysHelp, Kind: Text, Required: true},
			{ID: "command", Title: "Command", Help: "The program and what it is given, as in a terminal: firefox --private-window", Kind: Text, Required: true},
		},
		Actions: []Action{{ID: "add", Title: "Add a shortcut", Fields: []Field{
			{ID: "title", Title: "Name", Help: "What it does, such as Notes", Kind: Text, Required: true},
			{ID: "keys", Title: "Keys", Help: "Such as Super+Shift+N", Kind: Text, Required: true},
			{ID: "command", Title: "Command", Help: "The program and what it is given, as in a terminal", Kind: Text, Required: true},
		}}}}
	saved, _ := p.h.wanted()
	if saved.Keys != nil {
		for _, o := range saved.Keys.Own {
			own.Records = append(own.Records, Record{Key: o.Title, Title: o.Title, Values: Values{"keys": o.Keys, "command": joinCommand(o.Command)},
				Actions: []Action{{ID: "remove", Title: "Remove"}}})
		}
	}
	return []Section{desktop, own}, nil
}

func (p shortcuts) Apply(ctx context.Context, c Change) (*Request, error) {
	saved, err := p.h.wanted()
	if err != nil {
		return nil, err
	}
	now := keys{Changed: map[string]string{}}
	if saved.Keys != nil {
		now.Changed, now.Own = maps.Clone(saved.Keys.Changed), slices.Clone(saved.Keys.Own)
		if now.Changed == nil {
			now.Changed = map[string]string{}
		}
	}
	var undo *Request
	switch c.Section + "/" + c.Action {
	case "keys/":
		if v := strings.TrimSpace(c.Values["keys"]); v == c.Key {
			delete(now.Changed, c.Key) // as it came
		} else {
			now.Changed[c.Key] = v
		}
	case "keys/defaults":
		now.Changed = nil
	case "own/add":
		title := strings.TrimSpace(c.Values["title"])
		if slices.ContainsFunc(now.Own, func(o ownKey) bool { return o.Title == title }) {
			return nil, Errorf("title", "there is a shortcut called %s already", title)
		}
		command, err := splitCommand(c.Values["command"])
		if err != nil {
			return nil, err
		}
		now.Own = append(now.Own, ownKey{Title: title, Keys: strings.TrimSpace(c.Values["keys"]), Command: command})
		undo = &Request{Area: "shortcuts", Section: "own", Key: title, Action: "remove"}
	case "own/", "own/remove":
		i := slices.IndexFunc(now.Own, func(o ownKey) bool { return o.Title == c.Key })
		if i < 0 {
			return nil, wrongRequest(c)
		}
		if c.Action == "remove" {
			o := now.Own[i]
			now.Own = slices.Delete(now.Own, i, i+1)
			undo = &Request{Area: "shortcuts", Section: "own", Action: "add", Values: Values{"title": o.Title, "keys": o.Keys, "command": joinCommand(o.Command)}}
			break
		}
		command, err := splitCommand(c.Values["command"])
		if err != nil {
			return nil, err
		}
		now.Own[i] = ownKey{Title: c.Key, Keys: strings.TrimSpace(c.Values["keys"]), Command: command}
	default:
		return nil, wrongRequest(c)
	}
	err = p.h.want(ctx, p.d, c.Replace, wanted{Keys: &now})
	var known *Error
	if errors.As(err, &known) && strings.HasPrefix(known.Message, refusedPrefix) && known.Code == "" {
		// What the desktop says of keys is about the keys asked for.
		field := "keys"
		if c.Action == "defaults" {
			field = ""
		}
		return nil, Errorf(field, "%s", strings.TrimPrefix(known.Message, refusedPrefix))
	}
	return undo, err
}

// refusedPrefix starts what a desktop says when it refuses settings.
const refusedPrefix = "the desktop refused this: "

// splitCommand reads a command as a terminal would, with its quotes, but runs nothing
// a terminal would: no variables, no pipes.
func splitCommand(line string) ([]string, error) {
	var out []string
	var word strings.Builder
	in, quote, escaped := false, rune(0), false
	for _, r := range line {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped, in = false, true
		case r == '\\' && quote != '\'':
			escaped = true
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				out, in = append(out, word.String()), false
				word.Reset()
			}
		default:
			word.WriteRune(r)
			in = true
		}
	}
	if quote != 0 || escaped {
		return nil, Errorf("command", "a quote is not closed")
	}
	if in {
		out = append(out, word.String())
	}
	if len(out) == 0 {
		return nil, Errorf("command", "the command is empty")
	}
	return out, nil
}

// joinCommand writes a command back as splitCommand reads it.
func joinCommand(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		if w != "" && !strings.ContainsAny(w, " \t'\"\\") {
			out[i] = w
		} else {
			out[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}
