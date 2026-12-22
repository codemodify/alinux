package linux

import (
	"context"
	"slices"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// remote are the servers that let people use this machine's shell from another one
// (the owner, 2026-12-22): each is installed as extra system software, turned on or
// off, and its port is opened in the firewall while it is on.
type remote struct{ h *Host }

func (remote) About() Area {
	return Area{ID: "remote", Title: "Remote Shell Terminal", Help: "Log in to this machine's terminal from another machine"}
}

// server is a remote shell, as Arch packages it.
type server struct {
	id, title, unit, pkg, protocol, port string
	secure                               bool
	about                                string
}

// remoteServers are the mainstream ones. Mosh is left out: it brings Perl and Python.
var remoteServers = []server{
	{"openssh", "OpenSSH", "sshd.service", "openssh", "tcp", "22", true, "The usual SSH server. Logins by password or key"},
	{"dropbear", "Dropbear", "dropbear.service", "dropbear", "tcp", "22", true, "A small SSH server. Logins by password or key"},
	{"telnet", "Telnet", "telnet.socket", "inetutils", "tcp", "23", false, "The old terminal login, for old devices"},
	{"rlogin", "rlogin", "rlogin.socket", "inetutils", "tcp", "513", false, "The old BSD remote login"},
}

// remoteServer is one of remoteServers or graphicsServers.
func remoteServer(id string) (server, bool) {
	all := append(slices.Clip(remoteServers), graphicsServers...)
	i := slices.IndexFunc(all, func(s server) bool { return s.id == id && s.port != "" })
	if i < 0 {
		return server{}, false
	}
	return all[i], true
}

// extras are the packages that come with the next update (updates.go).
func (h *Host) extras() []string {
	var out []string
	for _, line := range strings.Split(h.read(extraFile), "\n") {
		if name := extraName(line); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func (h *Host) addExtra(name string) error {
	if slices.Contains(h.extras(), name) {
		return nil
	}
	text := h.read(extraFile)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return h.write(extraFile, text+name+"\n", 0o644)
}

func (p remote) Read(ctx context.Context) ([]Section, error) {
	extras := p.h.extras()
	s := Section{ID: "terminal", Title: "Servers", Help: "Turned on, a server starts with the machine and its port opens in the firewall",
		List: true, Export: true, Fields: []Field{
			{ID: "on", Title: "On", Kind: Switch},
			{ID: "security", Title: "Security", Kind: Text, ReadOnly: true},
			{ID: "port", Title: "Port", Kind: Text, ReadOnly: true},
			{ID: "state", Title: "Installed", Kind: Text, ReadOnly: true},
			{ID: "about", Title: "What it is", Kind: Text, ReadOnly: true}}}
	for _, sv := range remoteServers {
		v := Values{"port": sv.port + " (" + strings.ToUpper(sv.protocol) + ")", "about": sv.about, "on": Off}
		v["security"] = "Encrypted"
		if !sv.secure {
			v["security"] = "Not encrypted: passwords and all that is typed cross the network as plain text. Only on a network you trust"
		}
		r := Record{Key: sv.id, Title: sv.title, Values: v}
		switch {
		case p.h.exists("usr/lib/systemd/system/" + sv.unit):
			v["state"] = "Yes"
			out, _ := p.h.Run(ctx, "", "systemctl", "is-enabled", sv.unit)
			v["on"] = SwitchValue(strings.TrimSpace(out) == "enabled")
		case slices.Contains(extras, sv.pkg):
			v["state"] = "With the next update: prepare it in Updates, then restart"
		default:
			v["state"] = "No"
			r.Actions = []Action{{ID: "install", Title: "Install", Long: true,
				Confirm: "Add " + sv.title + " to the system? It is installed by an update, used from the next restart."}}
		}
		s.Records = append(s.Records, r)
	}
	return []Section{s}, nil
}

func (p remote) Apply(ctx context.Context, c Change) (*Request, error) {
	sv, ok := remoteServer(c.Key)
	if !ok || c.Section != "terminal" {
		return nil, wrongRequest(c)
	}
	if c.Action == "install" {
		if err := p.h.addExtra(sv.pkg); err != nil {
			return nil, err
		}
		return nil, p.h.Stream(ctx, c.Output, "system-update", "--yes")
	}
	if c.Action != "" || !c.Changed("on") {
		return nil, nil
	}
	on := c.Values["on"] == On
	if !p.h.exists("usr/lib/systemd/system/" + sv.unit) {
		return nil, Errorf("on", "%s is not installed yet", sv.title)
	}
	fw := firewall{p.h}
	rules, err := fw.rules()
	if err != nil {
		return nil, err
	}
	if on {
		for _, other := range rules.Remote {
			if o, ok := remoteServer(other); ok && o.id != sv.id && o.port == sv.port {
				return nil, Errorf("on", "%s already answers on port %s: turn it off first", o.title, o.port)
			}
		}
	}
	change := "disable"
	if on {
		change = "enable"
	}
	if _, err := p.h.Run(ctx, "", "systemctl", change, "--now", sv.unit); err != nil {
		return nil, err
	}
	rules.Remote = slices.DeleteFunc(rules.Remote, func(id string) bool { return id == sv.id })
	if on {
		rules.Remote = append(rules.Remote, sv.id)
	}
	return nil, fw.put(ctx, rules)
}
