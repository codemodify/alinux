package linux

import (
	"context"
	"slices"

	. "github.com/codemodify/alinux/system-config/settings"
)

// graphics are the servers that show the desktop on another machine (the owner,
// 2026-12-22): VNC is the desktop's own (clinux-display), RDP and ScreenView are to come.
// The machine's owner lets them through the firewall; each person turns them on for
// their own desktop, with their own password (showing, below).
type graphics struct{ h *Host }

func (graphics) About() Area {
	return Area{ID: "graphics", Title: "Remote Shell Graphics", Help: "See and use this machine's desktop from another machine"}
}

// graphicsServers are opened in the firewall as remoteServers are.
var graphicsServers = []server{
	{"vnc", "VNC", "", "", "tcp", "5900", false, "Shows the desktop to VNC viewers: TigerVNC, RealVNC, Remmina and the like"},
	{"rdp", "RDP", "", "", "tcp", "3389", true, "Remote Desktop: Windows' own Remote Desktop Connection, FreeRDP, Remmina and the like. Encrypted by TLS with this machine's own certificate, which a viewer asks to trust the first time"},
	{"screenview", "ScreenView", "", "", "", "", true, "ScreenView's own viewer"},
}

// ready are those that can be turned on now.
var ready = []string{"vnc", "rdp"}

func (p graphics) Read(context.Context) ([]Section, error) {
	rules, err := firewall{p.h}.rules()
	s := Section{ID: "servers", Title: "Servers", Help: "Turned on, other machines may connect; each person then shares their own desktop below, with a password",
		List: true, Export: true, Fields: []Field{
			{ID: "on", Title: "Other machines may connect", Kind: Switch},
			{ID: "security", Title: "Security", Kind: Text, ReadOnly: true},
			{ID: "port", Title: "Port", Kind: Text, ReadOnly: true},
			{ID: "state", Title: "Available", Kind: Text, ReadOnly: true},
			{ID: "about", Title: "What it is", Kind: Text, ReadOnly: true}}}
	for _, sv := range graphicsServers {
		v := Values{"about": sv.about, "on": SwitchValue(slices.Contains(rules.Remote, sv.id)), "security": "Encrypted", "state": "Yes, built into the desktop", "port": "Its own"}
		if sv.port != "" {
			v["port"] = sv.port + " (TCP)"
		}
		if !sv.secure {
			v["security"] = "Not encrypted: what is on the screen and all that is typed cross the network as they are, and only the first 8 letters of the password count. Only on a network you trust, or through an SSH tunnel"
		}
		r := Record{Key: sv.id, Title: sv.title, Values: v}
		if !slices.Contains(ready, sv.id) && v["on"] == Off {
			// Told of, with no switch that could only say no.
			v["state"], r.Lacks = "Not yet", []string{"on"}
		}
		s.Records = append(s.Records, r)
	}
	return []Section{s}, err
}

func (p graphics) Apply(ctx context.Context, c Change) (*Request, error) {
	i := slices.IndexFunc(graphicsServers, func(s server) bool { return s.id == c.Key })
	if i < 0 || c.Section != "servers" || c.Action != "" {
		return nil, wrongRequest(c)
	}
	if !c.Changed("on") {
		return nil, nil
	}
	sv, on := graphicsServers[i], c.Values["on"] == On
	if on && !slices.Contains(ready, sv.id) {
		return nil, Errorf("on", "%s is not available yet", sv.title)
	}
	fw := firewall{p.h}
	rules, err := fw.rules()
	if err != nil {
		return nil, err
	}
	rules.Remote = slices.DeleteFunc(rules.Remote, func(id string) bool { return id == sv.id })
	if on {
		rules.Remote = append(rules.Remote, sv.id)
	}
	return nil, fw.put(ctx, rules)
}

// showing is a person's own desktop shown over VNC, by clinux-display.
type showing struct {
	h *Host
	d desktop
}

func (showing) About() Area {
	return Area{ID: "showing", Title: "Your desktop", Help: "Your desktop shown to viewers on other machines"}
}

func (p showing) Read(context.Context) ([]Section, error) {
	saved, err := p.h.wanted()
	v := Values{"vnc": Off, "rdp": Off, "password": ""}
	if r := saved.Remote; r != nil {
		v["vnc"], v["rdp"] = SwitchValue(r.VNC), SwitchValue(r.RDP)
	}
	return []Section{{ID: "desktop", Title: "Your desktop", Help: "Viewers see your main screen and can use it, also while it is locked. From another machine only if its server may connect, above",
		Fields: []Field{
			{ID: "vnc", Title: "Show my desktop over VNC", Kind: Switch},
			{ID: "rdp", Title: "Show my desktop over RDP", Kind: Switch},
			{ID: "password", Title: "Password", Help: "Asked by both. VNC counts only its first 8 letters. Left empty, the one set before stays", Kind: Secret},
		}, Records: single(v)}}, err
}

func (p showing) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section != "desktop" {
		return nil, wrongRequest(c)
	}
	if p.d == nil || !p.d.draws() {
		return nil, Errorf("", "this desktop can not be shown to other machines")
	}
	saved, err := p.h.wanted()
	if err != nil {
		return nil, err
	}
	r := remoteDesk{VNC: c.Values["vnc"] == On, RDP: c.Values["rdp"] == On, Password: c.Values["password"]}
	if r.Password == "" && saved.Remote != nil {
		r.Password = saved.Remote.Password
	}
	if (r.VNC || r.RDP) && r.Password == "" {
		return nil, Errorf("password", "give a password: without one nobody can connect")
	}
	if !r.VNC && !r.RDP {
		r.Password = "" // nothing is kept that is not used
	}
	return nil, p.h.want(ctx, p.d, c.Replace, wanted{Remote: &r})
}
