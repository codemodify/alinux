package linux

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"

	. "github.com/codemodify/alinux/system-config/settings"
)

// widgets are what clinux shows besides the panel: on the lock screen, and on the desktop
// (at the top right, under every window). The choice is kept in the file clinux's shell and lock screen read (clinux's
// window-manager/internal/board is the other end).
type widgets struct {
	h      *Host
	config string // XDG_CONFIG_HOME
	data   string // XDG_DATA_HOME, where the person's applets are
}

// widgetPrefs keep every field the other end has, so that none is lost here.
type widgetPrefs struct {
	Desktop []string `json:"desktop,omitempty"`
	LockOff []string `json:"lockOff,omitempty"`
}

var lockWidgets = []string{"media", "battery"}

// deskWidgets are the desktop's own widgets; each applet's card can be there too, as
// "applet.NAME".
var deskWidgets = []Option{{Value: "clock", Title: "Clock"}, {Value: "calendar", Title: "Calendar"}, {Value: "media", Title: "What plays"}}

// deskChoices are the widgets that can be on the desktop: its own, then the applets
// installed.
func (p widgets) deskChoices() []Option {
	out := slices.Clone(deskWidgets)
	for _, m := range (applets{h: p.h, config: p.config, data: p.data}).installed() {
		out = append(out, Option{Value: "applet." + m.name, Title: m.Title})
	}
	return out
}

func (widgets) About() Area {
	return Area{ID: "widgets", Title: "Widgets", Help: "What shows besides the panel: on the desktop, on the lock screen, and on the board at the side (Super+B)"}
}

func (p widgets) file() string { return filepath.Join(p.config, "clinux", "widgets.json") }

func (p widgets) prefs() widgetPrefs {
	var w widgetPrefs
	json.Unmarshal([]byte(p.h.read(p.file())), &w)
	return w
}

func (p widgets) Read(context.Context) ([]Section, error) {
	w := p.prefs()
	on := func(name string) string { return SwitchValue(!slices.Contains(w.LockOff, name)) }
	desk := Section{ID: "desktop", Title: "On the desktop", List: true,
		Help:   "At the top right, under every window, in the order they were turned on. An add-on's card shows while it is on the panel too (Panel add-ons)",
		Fields: []Field{{ID: "on", Title: "On the desktop", Kind: Switch}}}
	for _, o := range p.deskChoices() {
		desk.Records = append(desk.Records, Record{Key: o.Value, Title: o.Title, Values: Values{"on": SwitchValue(slices.Contains(w.Desktop, o.Value))}})
	}
	return []Section{desk, {ID: "lock", Title: "On the lock screen",
		Help: "Shown under the password while the screen is locked; nothing of them unlocks it",
		Fields: []Field{
			{ID: "media", Title: "What plays", Kind: Switch, Help: "Its title, with play, pause, next and the one before"},
			{ID: "battery", Title: "Battery", Kind: Switch, Help: "How full it is, where there is one"},
		},
		Records: single(Values{"media": on("media"), "battery": on("battery")})}}, nil
}

func (p widgets) Apply(_ context.Context, c Change) (*Request, error) {
	w := p.prefs()
	switch c.Section {
	case "desktop":
		if !slices.ContainsFunc(p.deskChoices(), func(o Option) bool { return o.Value == c.Key }) {
			return nil, wrongRequest(c)
		}
		v := c.Values["on"]
		if v != On && v != Off {
			return nil, Errorf("on", "on or off")
		}
		w.Desktop = slices.DeleteFunc(w.Desktop, func(n string) bool { return n == c.Key })
		if v == On {
			w.Desktop = append(w.Desktop, c.Key)
		}
		return nil, p.save(w)
	case "lock":
	default:
		return nil, wrongRequest(c)
	}
	for _, name := range lockWidgets {
		v, ok := c.Values[name]
		if !ok {
			continue
		}
		if v != On && v != Off {
			return nil, Errorf(name, "on or off")
		}
		w.LockOff = slices.DeleteFunc(w.LockOff, func(n string) bool { return n == name })
		if v == Off {
			w.LockOff = append(w.LockOff, name)
		}
	}
	return nil, p.save(w)
}

func (p widgets) save(w widgetPrefs) error {
	text, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return p.h.write(p.file(), string(text)+"\n", 0o600)
}
