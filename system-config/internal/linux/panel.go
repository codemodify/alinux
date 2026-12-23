package linux

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"

	. "github.com/codemodify/alinux/system-config/settings"
)

// panel is clinux's panel: the edge it is on, how it shows, and which of its parts.
// The shell follows the file; its own edit menu, a right click on the panel, writes it
// too.
type panel struct {
	h      *Host
	config string // XDG_CONFIG_HOME
}

type panelPrefs struct {
	Edge       string   `json:"edge,omitempty"`
	Floating   bool     `json:"floating,omitempty"`
	Hide       bool     `json:"hide,omitempty"`
	Off        []string `json:"off,omitempty"`
	Fold       bool     `json:"fold,omitempty"`
	Spaces     string   `json:"spaces,omitempty"`
	Quick      []string `json:"quick"`
	Pinned     []string `json:"pinned,omitempty"`     // kept as the shell left them
	Experience string   `json:"experience,omitempty"` // the one chosen last, in Experience
	Order      []string `json:"order,omitempty"`      // the parts at the end, as dragged on the panel
}

// The panel's parts that can be turned off, as clinux-shell names them.
var panelParts = []struct{ id, title string }{
	{"apps", "Apps"}, {"menus", "Menus of the app in use"}, {"workspaces", "Workspaces"}, {"windows", "Windows"}, {"clock", "Clock"},
	{"media", "What plays"}, {"tray", "Icons of apps"}, {"language", "Language"}, {"network", "Network"}, {"bluetooth", "Bluetooth"},
	{"sound", "Sound"}, {"battery", "Battery"}, {"notifications", "Notifications"}, {"quick", "Quick settings"},
}

func (panel) About() Area {
	return Area{ID: "panel", Title: "Panel", Help: "Where the panel is, how it shows, and what is on it"}
}

func (p panel) file() string { return filepath.Join(p.config, "clinux", "panel.json") }

func (p panel) prefs() panelPrefs {
	var pp panelPrefs
	json.Unmarshal([]byte(p.h.read(p.file())), &pp)
	if pp.Edge == "" {
		pp.Edge = "top"
	}
	return pp
}

func (p panel) Read(context.Context) ([]Section, error) {
	pp := p.prefs()
	spaces := pp.Spaces
	if spaces == "" {
		spaces = "numbers"
	}
	where := Section{ID: "where", Title: "Panel", Export: true, Fields: []Field{
		{ID: "edge", Title: "Edge of the screen", Kind: Choice, Required: true,
			Options: Titled("top", "Top", "bottom", "Bottom", "left", "Left", "right", "Right")},
		{ID: "floating", Title: "Floating", Help: "Off the edge, with round corners", Kind: Switch},
		{ID: "hide", Title: "Hide when a window covers it", Help: "It comes back when the pointer goes to its edge", Kind: Switch},
		{ID: "fold", Title: "Icons of apps behind one button", Kind: Switch},
		{ID: "spaces", Title: "Workspaces", Kind: Choice, Required: true, Options: Titled("numbers", "Numbers", "dots", "Dots")},
	}, Records: single(Values{"edge": pp.Edge, "floating": SwitchValue(pp.Floating), "hide": SwitchValue(pp.Hide),
		"fold": SwitchValue(pp.Fold), "spaces": spaces})}
	parts := Section{ID: "parts", Title: "Parts", Help: "What shows that the screen is shared, or the microphone or a camera in use, is always there",
		List: true, Export: true, Fields: []Field{{ID: "shown", Title: "Shown", Kind: Switch}}}
	for _, part := range panelParts {
		parts.Records = append(parts.Records, Record{Key: part.id, Title: part.title,
			Values: Values{"shown": SwitchValue(!slices.Contains(pp.Off, part.id))}})
	}
	return []Section{where, parts}, nil
}

func (p panel) Apply(_ context.Context, c Change) (*Request, error) {
	pp := p.prefs()
	switch c.Section {
	case "where":
		if !slices.Contains([]string{"top", "bottom", "left", "right"}, c.Values["edge"]) {
			return nil, Errorf("edge", "the panel goes at the top, the bottom, the left or the right")
		}
		pp.Edge, pp.Floating, pp.Hide, pp.Fold = c.Values["edge"], c.Values["floating"] == On, c.Values["hide"] == On, c.Values["fold"] == On
		switch c.Values["spaces"] {
		case "dots":
			pp.Spaces = "dots"
		case "numbers", "":
			pp.Spaces = ""
		default:
			return nil, Errorf("spaces", "workspaces show as numbers or dots")
		}
	case "parts":
		if !slices.ContainsFunc(panelParts, func(x struct{ id, title string }) bool { return x.id == c.Key }) {
			return nil, wrongRequest(c)
		}
		pp.Off = slices.DeleteFunc(pp.Off, func(o string) bool { return o == c.Key })
		if c.Values["shown"] == Off {
			pp.Off = append(pp.Off, c.Key)
		}
	default:
		return nil, wrongRequest(c)
	}
	if pp.Edge == "top" {
		pp.Edge = ""
	}
	text, err := json.MarshalIndent(pp, "", "  ")
	if err != nil {
		return nil, err
	}
	return nil, p.h.write(p.file(), string(text)+"\n", 0o600)
}
