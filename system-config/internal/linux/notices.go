package linux

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"

	. "github.com/codemodify/alinux/system-config/settings"
)

// notices are how the desktop shows notifications. clinux's shell keeps them in a file of
// the person's, which it follows, and fills in the apps that have sent one.
type notices struct {
	h      *Host
	config string // XDG_CONFIG_HOME
}

type noticePrefs struct {
	Quiet    bool     `json:"quiet"`
	Silenced []string `json:"silenced,omitempty"`
	Seen     []string `json:"seen,omitempty"`
}

func (p notices) file() string { return filepath.Join(p.config, "clinux", "notifications.json") }

func (p notices) prefs() noticePrefs {
	var n noticePrefs
	json.Unmarshal([]byte(p.h.read(p.file())), &n)
	return n
}

func (notices) About() Area {
	return Area{ID: "notifications", Title: "Notifications", Help: "Do not disturb, and which apps may show theirs"}
}

func (p notices) Read(context.Context) ([]Section, error) {
	n := p.prefs()
	apps := Section{ID: "apps", Title: "Apps", Help: "Those that have sent a notification. One that is off keeps them in the list of the day, without showing them",
		List: true, Fields: []Field{{ID: "show", Title: "Show its notifications", Kind: Switch}}}
	seen := slices.Clone(n.Seen)
	slices.Sort(seen)
	for _, app := range seen {
		apps.Records = append(apps.Records, Record{Key: app, Title: app, Values: Values{"show": SwitchValue(!slices.Contains(n.Silenced, app))}})
	}
	return []Section{{ID: "quiet", Title: "Do not disturb", Export: true, Fields: []Field{
		{ID: "on", Title: "Do not disturb", Help: "Notifications are kept for later; urgent ones still show", Kind: Switch}},
		Records: single(Values{"on": SwitchValue(n.Quiet)})}, apps}, nil
}

func (p notices) Apply(_ context.Context, c Change) (*Request, error) {
	n := p.prefs()
	switch c.Section {
	case "quiet":
		n.Quiet = c.Values["on"] == On
	case "apps":
		if !slices.Contains(n.Seen, c.Key) {
			return nil, wrongRequest(c)
		}
		n.Silenced = slices.DeleteFunc(n.Silenced, func(a string) bool { return a == c.Key })
		if c.Values["show"] == Off {
			n.Silenced = append(n.Silenced, c.Key)
		}
	default:
		return nil, wrongRequest(c)
	}
	text, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return nil, err
	}
	return nil, p.h.write(p.file(), string(text)+"\n", 0o600)
}
