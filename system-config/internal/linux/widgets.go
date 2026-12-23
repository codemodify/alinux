package linux

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"

	. "github.com/codemodify/alinux/system-config/settings"
)

// widgets are what clinux shows besides the panel: on the lock screen now, on the desktop
// next. The choice is kept in the file clinux's shell and lock screen read (clinux's
// window-manager/internal/board is the other end).
type widgets struct {
	h      *Host
	config string // XDG_CONFIG_HOME
}

// widgetPrefs keep every field the other end has, so that none is lost here.
type widgetPrefs struct {
	Desktop []string `json:"desktop,omitempty"`
	LockOff []string `json:"lockOff,omitempty"`
}

var lockWidgets = []string{"media", "battery"}

func (widgets) About() Area {
	return Area{ID: "widgets", Title: "Widgets", Help: "What shows besides the panel: on the lock screen, and on the board at the side (Super+B)"}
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
	return []Section{{ID: "lock", Title: "On the lock screen",
		Help: "Shown under the password while the screen is locked; nothing of them unlocks it",
		Fields: []Field{
			{ID: "media", Title: "What plays", Kind: Switch, Help: "Its title, with play, pause, next and the one before"},
			{ID: "battery", Title: "Battery", Kind: Switch, Help: "How full it is, where there is one"},
		},
		Records: single(Values{"media": on("media"), "battery": on("battery")})}}, nil
}

func (p widgets) Apply(_ context.Context, c Change) (*Request, error) {
	if c.Section != "lock" {
		return nil, wrongRequest(c)
	}
	w := p.prefs()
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
	text, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return nil, err
	}
	return nil, p.h.write(p.file(), string(text)+"\n", 0o600)
}
