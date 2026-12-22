package linux

import (
	"context"
	"encoding/json"
	"path/filepath"

	. "github.com/codemodify/alinux/system-config/settings"
)

// seeing is how the desktop is easier to see and to use. clinux's shell is the desktop
// portal, and serves what is kept here to every app, sandboxed ones too, as the keys
// "contrast" and "reduced-motion" of org.freedesktop.appearance: goframework, GTK and Qt
// programs and browsers all follow them. Less motion goes to the look of goframework
// programs too, for one that does not ask the portal.
type seeing struct {
	h      *Host
	config string // XDG_CONFIG_HOME
}

type accessPrefs struct {
	Contrast     bool `json:"contrast,omitempty"`
	ReduceMotion bool `json:"reduceMotion,omitempty"`
}

func (p seeing) file() string { return filepath.Join(p.config, "clinux", "accessibility.json") }

func (p seeing) prefs() accessPrefs {
	var a accessPrefs
	json.Unmarshal([]byte(p.h.read(p.file())), &a)
	return a
}

func (seeing) About() Area {
	return Area{ID: "accessibility", Title: "Accessibility", Help: "High contrast, and less motion"}
}

func (p seeing) Read(context.Context) ([]Section, error) {
	a := p.prefs()
	return []Section{{ID: "seeing", Title: "Seeing", Export: true, Fields: []Field{
		{ID: "contrast", Title: "High contrast", Help: "Stronger edges and colours in apps that offer it", Kind: Switch},
		{ID: "motion", Title: "Reduce motion", Help: "Apps move and fade less", Kind: Switch},
	}, Records: single(Values{"contrast": SwitchValue(a.Contrast), "motion": SwitchValue(a.ReduceMotion)})}}, nil
}

func (p seeing) Apply(_ context.Context, c Change) (*Request, error) {
	if c.Section != "seeing" {
		return nil, wrongRequest(c)
	}
	a := p.prefs()
	if v, ok := c.Values["contrast"]; ok {
		a.Contrast = v == On
	}
	if v, ok := c.Values["motion"]; ok {
		a.ReduceMotion = v == On
	}
	text, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = p.h.write(p.file(), string(text)+"\n", 0o600); err != nil {
		return nil, err
	}
	return nil, p.lookMotion(a.ReduceMotion)
}

// lookMotion keeps less motion in the look of goframework programs, the rest of it kept.
func (p seeing) lookMotion(less bool) error {
	l := look{h: p.h, config: p.config}
	all := l.lookValues()
	if !less && all["reduceMotion"] == nil {
		return nil
	}
	if less {
		all["reduceMotion"] = json.RawMessage("true")
	} else {
		delete(all, "reduceMotion")
	}
	if _, ok := all["theme"]; !ok { // a file of its own must name a theme
		all["theme"] = json.RawMessage(`"breeze6"`)
		all["followDesktop"] = json.RawMessage("true")
	}
	text, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return p.h.write(l.lookFile(), string(text)+"\n", 0o600)
}
