package linux

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// applets are the parts of clinux's panel that are programs of their own: each describes
// what it shows, and the shell draws it. They are installed with a file in an applets
// folder (by App Katalog, or a package); here each one is turned on or off, in the file
// the shell follows. clinux's window-manager/internal/applet is the other end.
type applets struct {
	h      *Host
	config string // XDG_CONFIG_HOME
	data   string // XDG_DATA_HOME
}

type appletManifest struct {
	name    string
	Title   string   `json:"title"`
	About   string   `json:"about"`
	Command []string `json:"command"`
	Sandbox string   `json:"sandbox"`
	Place   string   `json:"place"`
}

type appletPrefs struct {
	On []string `json:"on"`
}

func (applets) About() Area {
	return Area{ID: "applets", Title: "Panel add-ons", Help: "Programs that show something on the panel, drawn as the desktop draws its own"}
}

func (p applets) file() string { return filepath.Join(p.config, "clinux", "applets.json") }

func (p applets) prefs() appletPrefs {
	var a appletPrefs
	json.Unmarshal([]byte(p.h.read(p.file())), &a)
	return a
}

// installed are those in the person's folder, then the system's; the person's hides a
// system one of the same name.
func (p applets) installed() []appletManifest {
	var out []appletManifest
	for _, dir := range []string{filepath.Join(p.data, "clinux/applets"), "usr/local/share/clinux/applets", "usr/share/clinux/applets"} {
		for _, f := range p.h.entries(dir) {
			name, ok := strings.CutSuffix(filepath.Base(f), ".json")
			if !ok || slices.ContainsFunc(out, func(m appletManifest) bool { return m.name == name }) {
				continue
			}
			var m appletManifest
			if json.Unmarshal([]byte(p.h.read(f)), &m) != nil || m.Title == "" || len(m.Command) == 0 {
				continue
			}
			m.name = name
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b appletManifest) int {
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	return out
}

var appletPlaces = map[string]string{"": "At the right", "end": "At the right", "start": "At the left", "middle": "Beside the clock", "dock": "In the dock"}

func (p applets) Read(context.Context) ([]Section, error) {
	on := p.prefs().On
	s := Section{ID: "applets", Title: "Panel add-ons", List: true, Export: true,
		Help: "Each runs as a program of its own and only describes what it shows; those from App Katalog run in their sandbox, with what they were allowed at install",
		None: "No add-on is installed. App Katalog has them",
		Fields: []Field{
			{ID: "on", Title: "On the panel", Kind: Switch},
			{ID: "about", Title: "What it does", Kind: Text, ReadOnly: true},
			{ID: "place", Title: "Where", Kind: Text, ReadOnly: true},
			{ID: "sandbox", Title: "Runs in", Kind: Text, ReadOnly: true},
		}}
	for _, m := range p.installed() {
		runs := "The system, as a part of it"
		if m.Sandbox != "" {
			runs = "Its sandbox, " + m.Sandbox
		}
		s.Records = append(s.Records, Record{Key: m.name, Title: m.Title, Values: Values{
			"on": SwitchValue(slices.Contains(on, m.name)), "about": m.About, "place": appletPlaces[m.Place], "sandbox": runs}})
	}
	return []Section{s}, nil
}

func (p applets) Apply(_ context.Context, c Change) (*Request, error) {
	if c.Section != "applets" || !slices.ContainsFunc(p.installed(), func(m appletManifest) bool { return m.name == c.Key }) {
		return nil, wrongRequest(c)
	}
	a := p.prefs()
	a.On = slices.DeleteFunc(a.On, func(n string) bool { return n == c.Key })
	if c.Values["on"] == On {
		a.On = append(a.On, c.Key)
	}
	text, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return nil, err
	}
	return nil, p.h.write(p.file(), string(text)+"\n", 0o600)
}
