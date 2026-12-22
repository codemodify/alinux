package linux

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// atLogin are the apps that start with the desktop: the freedesktop autostart entries,
// the system's in /etc/xdg/autostart and the person's own in ~/.config/autostart, which
// systemd starts with the session. One is turned off as the standard says, by a file of
// the person's own of the same name that is Hidden.
type atLogin struct {
	h      *Host
	config string // XDG_CONFIG_HOME
}

const systemAutostart = "/etc/xdg/autostart"

func (atLogin) About() Area {
	return Area{ID: "login", Title: "Apps at login", Help: "The apps that start with the desktop"}
}

func (p atLogin) own() string { return path.Join(p.config, "autostart") }

// entry is an autostart file's keys of [Desktop Entry].
func (p atLogin) entry(file string) map[string]string {
	out, in := map[string]string{}, false
	for _, line := range strings.Split(p.h.read(file), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			in = line == "[Desktop Entry]"
		} else if k, v, ok := strings.Cut(line, "="); in && ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// names are the autostart files' names, the person's and the system's, each once.
func (p atLogin) names() []string {
	var out []string
	for _, dir := range []string{p.own(), systemAutostart} {
		for _, file := range p.h.entries(dir) {
			if name := path.Base(file); strings.HasSuffix(name, ".desktop") && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (p atLogin) Read(context.Context) ([]Section, error) {
	s := Section{ID: "apps", Title: "Apps at login", Help: "Turned off, an app stays installed and does not start by itself",
		List: true, Fields: []Field{{ID: "start", Title: "Starts at login", Kind: Switch}}}
	for _, name := range p.names() {
		own, system := p.entry(path.Join(p.own(), name)), p.entry(path.Join(systemAutostart, name))
		title := system["Name"]
		if own["Name"] != "" {
			title = own["Name"]
		}
		if title == "" {
			title = strings.TrimSuffix(name, ".desktop")
		}
		if own["Type"] == "" && system["Type"] == "" && own["Hidden"] == "" {
			continue // not an entry
		}
		hidden := own["Hidden"] == "true" || own["Hidden"] == "" && system["Hidden"] == "true"
		s.Records = append(s.Records, Record{Key: name, Title: title, Values: Values{"start": SwitchValue(!hidden)}})
	}
	return []Section{s}, nil
}

func (p atLogin) Apply(_ context.Context, c Change) (*Request, error) {
	if c.Section != "apps" || !slices.Contains(p.names(), c.Key) {
		return nil, wrongRequest(c)
	}
	own, system := path.Join(p.own(), c.Key), path.Join(systemAutostart, c.Key)
	start := c.Values["start"] == On
	if !p.h.exists(own) {
		if start {
			return nil, nil
		}
		return nil, p.h.write(own, "[Desktop Entry]\nType=Application\nHidden=true\n", 0o644)
	}
	if start && p.h.exists(system) && p.entry(own)["Exec"] == "" { // only the person's hiding of it
		if err := os.Remove(p.h.path(own)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, nil
	}
	// The person's own entry: Hidden set or taken away, the rest kept.
	var lines []string
	in, done := false, false
	for _, line := range strings.Split(strings.TrimRight(p.h.read(own), "\n"), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			if in && !done && !start {
				lines, done = append(lines, "Hidden=true"), true
			}
			in = t == "[Desktop Entry]"
		} else if k, _, ok := strings.Cut(t, "="); in && ok && strings.TrimSpace(k) == "Hidden" {
			continue
		}
		lines = append(lines, line)
	}
	if !done && !start {
		lines = append(lines, "Hidden=true")
	}
	return nil, p.h.write(own, strings.Join(lines, "\n")+"\n", 0o644)
}
