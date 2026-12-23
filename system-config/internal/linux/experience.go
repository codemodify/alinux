package linux

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"

	. "github.com/codemodify/alinux/system-config/settings"
)

// experience is a set of the desktop's settings to choose at once, each like a desktop
// people know: where the panel is and what is on it, the frames of windows, how windows
// are arranged, and some shortcuts. Each can be changed afterwards, one by one.
type experience struct {
	h      *Host
	d      desktop
	config string // XDG_CONFIG_HOME
}

// anExperience is what one sets.
type anExperience struct {
	id, title, about string
	panel            panelPrefs
	dock             dockPrefs
	frames           string            // a goframework look, or "" for clinux's own
	arrange          string            // "" floating, or "tile"
	keys             map[string]string // shortcuts moved: by the keys they came with
}

// familiarKeys put the panel's apps on Super and a number, as Windows has them, and the
// workspaces on Super+Ctrl and a number.
func familiarKeys() map[string]string {
	k := map[string]string{}
	for i := 1; i <= 9; i++ {
		n := strconv.Itoa(i)
		k["Super+Alt+"+n] = "Super+" + n
		k["Super+"+n] = "Super+Ctrl+" + n
	}
	k["Super+0"] = "Super+Ctrl+0"
	return k
}

var experiences = []anExperience{
	{id: "clinux", title: "clinux", about: "The panel at the top, the dock at the left, windows floating, clinux's own frames"},
	{id: "familiar", title: "Familiar", about: "As Windows is: the panel at the bottom with the apps kept on it, Super and a number starts them",
		panel: panelPrefs{Edge: "bottom", Off: []string{"workspaces", "menus"},
			Order: []string{"media", "language", "network", "bluetooth", "sound", "battery", "quick", "clock", "notifications"}}, dock: dockPrefs{Off: true}, frames: "fluent", keys: familiarKeys()},
	{id: "studio", title: "Studio", about: "As macOS is: a floating panel at the top with the app's menus, a dock at the bottom, workspaces as dots, Mac frames",
		panel: panelPrefs{Floating: true, Spaces: "dots", Off: []string{"windows"}}, dock: dockPrefs{Edge: "bottom", Magnify: true}, frames: "macos"},
	{id: "workbench", title: "Workbench", about: "As KDE and GNOME are: the panel at the bottom with workspaces and windows, Breeze frames",
		panel: panelPrefs{Edge: "bottom", Off: []string{"menus"}}, dock: dockPrefs{Off: true}, frames: "breeze6"},
	{id: "keyboard", title: "Keyboard", about: "As Omarchy is: windows tiled, a thin panel of workspaces and status, everything by keys",
		panel: panelPrefs{Off: []string{"apps", "windows", "menus"}, Fold: true}, dock: dockPrefs{Off: true}, arrange: "tile"},
}

func (experience) About() Area {
	return Area{ID: "experience", Title: "Experience", Help: "The desktop as one you know, in one choice"}
}

func (p experience) file() string { return panel{h: p.h, config: p.config}.file() }

func (p experience) Read(context.Context) ([]Section, error) {
	var options []Option
	help := ""
	for _, e := range experiences {
		options = append(options, Option{Value: e.id, Title: e.title})
		help += e.title + ": " + e.about + ". "
	}
	now := panel{h: p.h, config: p.config}.prefs().Experience
	if now == "" {
		now = "clinux"
	}
	return []Section{{ID: "experience", Title: "Experience", Export: true,
		Help:    help + "Shortcuts changed by hand go back to how the experience has them; your own stay",
		Fields:  []Field{{ID: "now", Title: "Experience", Kind: Choice, Required: true, Options: options}},
		Records: single(Values{"now": now})}}, nil
}

func (p experience) Apply(ctx context.Context, c Change) (*Request, error) {
	i := slices.IndexFunc(experiences, func(e anExperience) bool { return e.id == c.Values["now"] })
	if c.Section != "experience" || i < 0 {
		return nil, Errorf("now", "there is no experience %q", c.Values["now"])
	}
	e := experiences[i]
	// The panel: the experience's, with the apps the person kept on it.
	old := panel{h: p.h, config: p.config}.prefs()
	pp := e.panel
	pp.Off = slices.Clone(pp.Off)
	pp.Pinned, pp.Experience = old.Pinned, e.id
	text, err := json.MarshalIndent(pp, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := p.h.write(p.file(), string(text)+"\n", 0o600); err != nil {
		return nil, err
	}
	// The dock: the experience's, with the size the person chose.
	dk := dock{h: p.h, config: p.config}
	dp := e.dock
	dp.Size = dk.prefs().Size
	if err := dk.write(dp); err != nil {
		return nil, err
	}
	if p.d == nil || !p.d.draws() {
		return nil, nil // a desktop other than clinux's keeps its own ways
	}
	saved, _ := p.h.wanted()
	k := keys{Changed: maps.Clone(e.keys)}
	if saved.Keys != nil {
		k.Own = slices.Clone(saved.Keys.Own)
	}
	if k.Changed == nil {
		k.Changed = map[string]string{}
	}
	arrange := e.arrange
	return nil, p.h.want(ctx, p.d, c.Replace, wanted{Frames: &frames{Look: e.frames}, Keys: &k, Arrange: &arrange})
}
