package linux

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// dock is clinux's dock: whether there is one, its edge (never the panel's: on that one it
// goes across from it), when it hides, its size and its parts. The shell follows the file.
type dock struct {
	h      *Host
	config string // XDG_CONFIG_HOME
}

// dockPrefs keep every field clinux-shell has.
type dockPrefs struct {
	Off     bool              `json:"off,omitempty"`
	Edge    string            `json:"edge,omitempty"`
	Hide    string            `json:"hide,omitempty"`
	Size    int               `json:"size,omitempty"`
	Parts   []string          `json:"partsOff,omitempty"`
	Magnify bool              `json:"magnify,omitempty"`
	Recent  int               `json:"recent,omitempty"`
	Screens string            `json:"screens,omitempty"`
	Labels  bool              `json:"labels,omitempty"`
	Bar     bool              `json:"bar,omitempty"`
	Spaces  string            `json:"spaces,omitempty"`
	Buttons map[string]string `json:"buttons,omitempty"`
	// Groups are the sub-docks, set on the dock itself; kept as they are.
	Groups json.RawMessage `json:"groups,omitempty"`
	Looks  struct {
		Reflect bool   `json:"reflect,omitempty"`
		Glow    bool   `json:"glow,omitempty"`
		Tint    string `json:"tint,omitempty"`
	} `json:"looks,omitempty"`
}

// dockButtons are what each button can do on an app on the dock, the first as at first,
// as clinux-shell has them.
var dockButtons = []struct {
	id, title string
	options   []Option
}{
	{"click", "Click", Titled("auto", "Start it, bring it forward or put it away; list several windows", "list", "List its windows", "expose", "Show its windows side by side", "new", "A new window")},
	{"middle", "Middle click", Titled("new", "A new window", "close", "Close the window in front", "away", "Put its windows away", "expose", "Show its windows side by side", "none", "Nothing")},
	{"shift", "Shift and a click", Titled("new", "A new window", "close", "Close the window in front", "away", "Put its windows away", "expose", "Show its windows side by side", "none", "Nothing")},
	{"wheel", "The wheel", Titled("cycle", "Go through its windows", "none", "Nothing")},
}

var dockParts = []struct{ id, title string }{{"launcher", "Apps button"}, {"downloads", "Downloads"}, {"trash", "Trash"}}

func (dock) About() Area {
	return Area{ID: "dock", Title: "Dock", Help: "The apps kept and those open, on an edge of their own"}
}

func (p dock) file() string { return filepath.Join(p.config, "clinux", "dock.json") }

func (p dock) prefs() dockPrefs {
	var dp dockPrefs
	json.Unmarshal([]byte(p.h.read(p.file())), &dp)
	return dp
}

func (p dock) Read(context.Context) ([]Section, error) {
	dp := p.prefs()
	edge, hide, size := dp.Edge, dp.Hide, dp.Size
	if edge == "" {
		edge = "left"
	}
	if hide != "never" {
		hide = "covered"
	}
	if size < 24 || size > 128 {
		size = 48
	}
	screens := "all"
	if dp.Screens == "main" {
		screens = "main"
	}
	spaces := "all"
	if dp.Spaces == "this" {
		spaces = "this"
	}
	recent := strconv.Itoa(dp.Recent)
	switch {
	case dp.Recent == 0:
		recent = "3"
	case dp.Recent < 0:
		recent = "0"
	}
	where := Section{ID: "where", Title: "Dock", Export: true,
		Help: "While there is a dock, the panel does not show the apps, unless chosen below: the dock does. On the panel's edge, it goes across from it",
		Fields: []Field{
			{ID: "on", Title: "Dock", Kind: Switch},
			{ID: "edge", Title: "Edge of the screen", Kind: Choice, Required: true,
				Options: Titled("left", "Left", "right", "Right", "bottom", "Bottom", "top", "Top")},
			{ID: "hide", Title: "When a window covers it", Kind: Choice, Required: true,
				Options: Titled("covered", "It goes, and comes back at its edge", "never", "Windows leave it room")},
			{ID: "size", Title: "Size of the pictures", Kind: Choice, Required: true,
				Options: Titled("32", "Small", "48", "Medium", "64", "Large", "80", "Larger")},
			{ID: "magnify", Title: "Magnify", Help: "The pictures grow in a wave under the pointer", Kind: Switch},
			{ID: "recent", Title: "Apps used lately", Help: "Kept on the dock a while after their windows close", Kind: Choice, Required: true,
				Options: Titled("0", "None", "1", "One", "3", "Three", "5", "Five")},
			{ID: "screens", Title: "Screens", Kind: Choice, Required: true,
				Options: Titled("all", "On each, with its own windows", "main", "On the first, with every window")},
			{ID: "spaces", Title: "Workspaces", Kind: Choice, Required: true,
				Options: Titled("all", "Windows of every workspace", "this", "Only the workspace shown")},
			{ID: "glow", Title: "Glow", Help: "An open app lit in its picture's own colour", Kind: Switch},
			{ID: "reflect", Title: "Reflections", Help: "The pictures mirrored below them, on a dock at the bottom", Kind: Switch},
			{ID: "tint", Title: "Pictures", Kind: Choice, Required: true,
				Options: Titled("none", "As they are", "accent", "In the accent colour", "grey", "Grey")},
			{ID: "labels", Title: "Names beside the pictures", Help: "As a taskbar has them, on a dock at the bottom or the top", Kind: Switch},
			{ID: "bar", Title: "Open apps on the panel too", Help: "At first only the dock shows them", Kind: Switch},
		}, Records: single(Values{"recent": recent, "screens": screens, "spaces": spaces, "glow": SwitchValue(dp.Looks.Glow), "reflect": SwitchValue(dp.Looks.Reflect), "tint": cmp.Or(dp.Looks.Tint, "none"), "labels": SwitchValue(dp.Labels), "bar": SwitchValue(dp.Bar), "on": SwitchValue(!dp.Off), "edge": edge, "hide": hide, "size": strconv.Itoa(size), "magnify": SwitchValue(dp.Magnify)})}
	parts := Section{ID: "parts", Title: "Parts", List: true, Export: true, Fields: []Field{{ID: "shown", Title: "Shown", Kind: Switch}}}
	for _, part := range dockParts {
		parts.Records = append(parts.Records, Record{Key: part.id, Title: part.title,
			Values: Values{"shown": SwitchValue(!slices.Contains(dp.Parts, part.id))}})
	}
	buttons := Section{ID: "buttons", Title: "Buttons", Help: "What each does on an app", Export: true}
	now := Values{}
	for _, b := range dockButtons {
		buttons.Fields = append(buttons.Fields, Field{ID: b.id, Title: b.title, Kind: Choice, Required: true, Options: b.options})
		now[b.id] = b.options[0].Value
		if v := dp.Buttons[b.id]; slices.ContainsFunc(b.options, func(o Option) bool { return o.Value == v }) {
			now[b.id] = v
		}
	}
	buttons.Records = single(now)
	return []Section{where, buttons, parts}, nil
}

func (p dock) Apply(_ context.Context, c Change) (*Request, error) {
	dp := p.prefs()
	switch c.Section {
	case "where":
		if v, ok := c.Values["on"]; ok {
			dp.Off = v == Off
		}
		if v, ok := c.Values["edge"]; ok {
			if !slices.Contains([]string{"top", "bottom", "left", "right"}, v) {
				return nil, Errorf("edge", "the dock goes at the left, the right, the bottom or the top")
			}
			dp.Edge = v
		}
		if v, ok := c.Values["hide"]; ok {
			switch v {
			case "covered":
				dp.Hide = ""
			case "never":
				dp.Hide = "never"
			default:
				return nil, Errorf("hide", "it goes when covered, or never")
			}
		}
		if v, ok := c.Values["recent"]; ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 5 {
				return nil, Errorf("recent", "from none to five")
			}
			switch n {
			case 0:
				dp.Recent = -1
			case 3:
				dp.Recent = 0
			default:
				dp.Recent = n
			}
		}
		if v, ok := c.Values["screens"]; ok {
			switch v {
			case "all":
				dp.Screens = ""
			case "main":
				dp.Screens = "main"
			default:
				return nil, Errorf("screens", "on each screen, or the first")
			}
		}
		if v, ok := c.Values["spaces"]; ok {
			switch v {
			case "all":
				dp.Spaces = ""
			case "this":
				dp.Spaces = "this"
			default:
				return nil, Errorf("spaces", "every workspace, or the one shown")
			}
		}
		if v, ok := c.Values["glow"]; ok {
			dp.Looks.Glow = v == On
		}
		if v, ok := c.Values["reflect"]; ok {
			dp.Looks.Reflect = v == On
		}
		if v, ok := c.Values["tint"]; ok {
			if !slices.Contains([]string{"none", "accent", "grey"}, v) {
				return nil, Errorf("tint", "as they are, in the accent colour, or grey")
			}
			dp.Looks.Tint = v
			if v == "none" {
				dp.Looks.Tint = ""
			}
		}
		if v, ok := c.Values["labels"]; ok {
			dp.Labels = v == On
		}
		if v, ok := c.Values["bar"]; ok {
			dp.Bar = v == On
		}
		if v, ok := c.Values["magnify"]; ok {
			dp.Magnify = v == On
		}
		if v, ok := c.Values["size"]; ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 24 || n > 128 {
				return nil, Errorf("size", "a size from 24 to 128")
			}
			dp.Size = n
		}
	case "buttons":
		for _, b := range dockButtons {
			v, ok := c.Values[b.id]
			if !ok {
				continue
			}
			if !slices.ContainsFunc(b.options, func(o Option) bool { return o.Value == v }) {
				return nil, Errorf(b.id, "not something %s can do", strings.ToLower(b.title))
			}
			if dp.Buttons == nil {
				dp.Buttons = map[string]string{}
			}
			if v == b.options[0].Value {
				delete(dp.Buttons, b.id)
			} else {
				dp.Buttons[b.id] = v
			}
		}
		if len(dp.Buttons) == 0 {
			dp.Buttons = nil
		}
	case "parts":
		if !slices.ContainsFunc(dockParts, func(x struct{ id, title string }) bool { return x.id == c.Key }) {
			return nil, wrongRequest(c)
		}
		dp.Parts = slices.DeleteFunc(dp.Parts, func(o string) bool { return o == c.Key })
		if c.Values["shown"] == Off {
			dp.Parts = append(dp.Parts, c.Key)
		}
	default:
		return nil, wrongRequest(c)
	}
	if dp.Edge == "left" {
		dp.Edge = ""
	}
	if dp.Size == 48 {
		dp.Size = 0
	}
	return nil, p.write(dp)
}

func (p dock) write(dp dockPrefs) error {
	text, err := json.MarshalIndent(dp, "", "  ")
	if err != nil {
		return err
	}
	return p.h.write(p.file(), string(text)+"\n", 0o600)
}
