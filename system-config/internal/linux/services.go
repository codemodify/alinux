package linux

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// services are the background programs that can be switched on and off.
type services struct{ h *Host }

func (services) About() Area {
	return Area{ID: "services", Title: "Services", Help: "Background programs that start with the machine"}
}

// essential services keep the machine running, reachable and recoverable. Those
// with settings of their own are changed there.
func essential(name string) bool {
	for _, prefix := range []string{"systemd-", "dbus", "polkit", "system-config", "system-update", "getty", "autovt", "serial-getty",
		"console-getty", "container-getty", "avahi-daemon", "iwd", "bluetooth", "nftables", "iptables", "ip6tables", "emergency", "rescue", "user@", "debug-shell"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return strings.Contains(name, "@")
}

func (p services) Read(ctx context.Context) ([]Section, error) {
	var files []struct {
		Name  string `json:"unit_file"`
		State string `json:"state"`
	}
	var loaded []struct {
		Name        string `json:"unit"`
		Active      string `json:"active"`
		Description string `json:"description"`
	}
	for command, result := range map[string]any{"list-unit-files": &files, "list-units": &loaded} {
		args := []string{command, "--type=service", "--output=json"}
		if command == "list-units" {
			args = append(args, "--all")
		}
		out, err := p.h.Run(ctx, "", "systemctl", args...)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(out), result); err != nil {
			return nil, err
		}
	}
	state, about := map[string]string{}, map[string]string{}
	for _, u := range loaded {
		state[u.Name], about[u.Name] = u.Active, u.Description
	}
	s := Section{ID: "services", Title: "Services", List: true, Fields: []Field{
		{ID: "about", Title: "What it is", Kind: Text, ReadOnly: true},
		{ID: "state", Title: "Now", Kind: Text, ReadOnly: true},
		{ID: "start", Title: "Start with the machine", Kind: Switch}}}
	for _, f := range files {
		if strings.HasPrefix(f.Name, ownPrefix) || essential(f.Name) || f.State != "enabled" && f.State != "disabled" {
			continue
		}
		r := Record{Key: f.Name, Title: strings.TrimSuffix(f.Name, ".service"),
			Values: Values{"about": about[f.Name], "start": SwitchValue(f.State == "enabled")}}
		switch state[f.Name] {
		case "active", "activating", "reloading":
			r.Values["state"] = "running"
			r.Actions = []Action{{ID: "stop", Title: "Stop"}, {ID: "restart", Title: "Restart"}}
		case "failed":
			r.Values["state"] = "failed"
			r.Actions = []Action{{ID: "start", Title: "Start"}}
		default:
			r.Values["state"] = "not running"
			r.Actions = []Action{{ID: "start", Title: "Start"}}
		}
		r.Actions = append(r.Actions, logAction)
		s.Records = append(s.Records, r)
	}
	return []Section{s, p.own(state)}, nil
}

// The person's own services (the owner, 2026-12-22): a command that starts with the
// machine, as a user or as the system, and starts again if it stops.
const ownPrefix, ownDir = "system-config-own-", "etc/systemd/system"

var validService = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

func (p services) own(state map[string]string) Section {
	users := Options("root")
	users[0].Title = "The system (root)"
	for _, line := range strings.Split(p.h.read("etc/passwd"), "\n") {
		if f := strings.Split(line, ":"); len(f) == 7 {
			if uid, err := strconv.Atoi(f[2]); err == nil && uid >= 1000 && uid < 60000 {
				addOption(&users, f[0], "")
			}
		}
	}
	command := Field{ID: "command", Title: "Command", Help: "The program's full path, then its arguments, such as /usr/bin/python3 -m http.server", Kind: Text, Required: true}
	as := Field{ID: "user", Title: "Runs as", Kind: Choice, Required: true, Options: users}
	s := Section{ID: "own", Title: "Your own services", Help: "Commands that start with the machine, and start again if they stop", List: true, Export: true, Add: "add", KeyField: "name",
		Fields: []Field{command, as, {ID: "state", Title: "Now", Kind: Text, ReadOnly: true}},
		Actions: []Action{{ID: "add", Title: "Add a service", Fields: []Field{
			{ID: "name", Title: "Name", Help: "Lowercase letters, digits and -", Kind: Text, Required: true}, command, as}}}}
	for _, entry := range p.h.entries(ownDir) {
		file := path.Base(entry)
		name, ok := strings.CutPrefix(file, ownPrefix)
		if !ok || !strings.HasSuffix(name, ".service") {
			continue
		}
		name = strings.TrimSuffix(name, ".service")
		v := Values{"user": "root", "state": "not running"}
		for _, line := range strings.Split(p.h.read(path.Join(ownDir, file)), "\n") {
			if c, ok := strings.CutPrefix(line, "ExecStart="); ok {
				v["command"] = c
			} else if u, ok := strings.CutPrefix(line, "User="); ok {
				v["user"] = u
			}
		}
		if state[file] == "active" {
			v["state"] = "running"
		} else if state[file] == "failed" {
			v["state"] = "failed"
		}
		s.Records = append(s.Records, Record{Key: name, Title: name, Values: v, Actions: []Action{
			logAction, {ID: "remove", Title: "Remove", Confirm: "Stop and remove the service " + name + "?"}}})
	}
	return s
}

// ownUnit is the unit of one, checked.
func ownUnit(name, command, user string) (string, error) {
	if !validService.MatchString(name) {
		return "", Errorf("name", "a name has lowercase letters, digits and -")
	}
	words := strings.Fields(command)
	if len(words) == 0 || !path.IsAbs(words[0]) || strings.ContainsAny(command, "\n\r") {
		return "", Errorf("command", "start with the program's full path, such as /usr/bin/python3")
	}
	if !validUser.MatchString(user) {
		return "", Errorf("user", "%q is not a user", user)
	}
	unit := fmt.Sprintf("# Added in Settings, Services. Changed there too.\n[Unit]\nDescription=%s (your own service)\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nExecStart=%s\n", name, command)
	if user != "root" {
		unit += "User=" + user + "\n"
	}
	return unit + "Restart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=multi-user.target\n", nil
}

// logAction shows what a service wrote last.
var logAction = Action{ID: "log", Title: "Its log", Help: "The last 300 lines it wrote, the newest last", Long: true, Shows: true}

func (p services) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Action == "log" {
		unit := c.Key
		if c.Section == "own" {
			unit = ownPrefix + c.Key + ".service"
		}
		return nil, p.h.Stream(ctx, c.Output, "journalctl", "--unit="+unit, "--lines=300", "--no-pager", "--output=short-iso", "--quiet")
	}
	if c.Section == "own" {
		return p.applyOwn(ctx, c)
	}
	command, undo := c.Action, (*Request)(nil)
	switch c.Action {
	case "":
		command = "disable"
		if c.Values["start"] == On {
			command = "enable"
		}
	case "start", "stop":
		opposite := map[string]string{"start": "stop", "stop": "start"}[c.Action]
		undo = &Request{Area: "services", Section: "services", Key: c.Key, Action: opposite}
	}
	_, err := p.h.Run(ctx, "", "systemctl", command, "--", c.Key)
	return undo, err
}

func (p services) applyOwn(ctx context.Context, c Change) (*Request, error) {
	systemctl := func(args ...string) error {
		_, err := p.h.Run(ctx, "", "systemctl", args...)
		return err
	}
	name := c.Key
	if c.Action == "add" {
		name = c.Values["name"]
		if p.h.exists(path.Join(ownDir, ownPrefix+name+".service")) {
			return nil, Errorf("name", "%s is already there", name)
		}
	}
	file := path.Join(ownDir, ownPrefix+name+".service")
	unit := ownPrefix + name + ".service"
	if c.Action == "remove" {
		if err := systemctl("disable", "--now", unit); err != nil {
			return nil, err
		}
		if err := os.Remove(p.h.path(file)); err != nil {
			return nil, err
		}
		return &Request{Area: "services", Section: "own", Action: "add",
			Values: Values{"name": name, "command": c.Before["command"], "user": c.Before["user"]}}, systemctl("daemon-reload")
	}
	text, err := ownUnit(name, c.Values["command"], c.Values["user"])
	if err != nil {
		return nil, err
	}
	if err = p.h.write(file, text, 0o644); err != nil {
		return nil, err
	}
	if err = systemctl("daemon-reload"); err != nil {
		return nil, err
	}
	if c.Action == "add" {
		return &Request{Area: "services", Section: "own", Key: name, Action: "remove"}, systemctl("enable", "--now", unit)
	}
	return nil, systemctl("restart", unit)
}
