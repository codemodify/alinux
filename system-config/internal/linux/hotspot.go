package linux

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	. "github.com/codemodify/alinux/system-config/settings"
	dbus "goframework.io/system-dbus"
)

// The hotspot shares this machine's other connection (a cable, a phone's USB) over its
// Wi-Fi: iwd makes the Wi-Fi an access point and hands out addresses, and the machine
// passes what comes in on to its other connection. It lasts until it is turned off or
// the machine stops, as a phone's does; its name and password are kept for next time.
const (
	hotspotFile    = "etc/system-config/hotspot.json" // the name last used
	hotspotNow     = "run/system-config/hotspot"      // the Wi-Fi device sharing, while it does
	hotspotAddress = "10.42.0.1"
	hotspotNet     = "10.42.0.0/24"
)

type hotspotPrefs struct {
	Name string `json:"name"`
}

// hotspotProfile is iwd's file for an access point of that name.
func hotspotProfile(name string) string { return filepath.Join("var/lib/iwd/ap", name+".ap") }

// hotspotDevice is the Wi-Fi device that can be an access point, if there is one.
func hotspotDevice(all objects) (dbus.ObjectPath, string, bool) {
	device, _ := station(all)
	if device == "" {
		return "", "", false
	}
	d := all[device][iwd+".Device"]
	adapter := all[value[dbus.ObjectPath](d, "Adapter")][iwd+".Adapter"]
	for _, mode := range value[[]string](adapter, "SupportedModes") {
		if mode == "ap" {
			return device, value[string](d, "Name"), true
		}
	}
	return "", "", false
}

func (p network) hotspot(ctx context.Context) (Section, bool) {
	all, err := p.h.objects(ctx, iwd)
	if err != nil {
		return Section{}, false
	}
	device, _, ok := hotspotDevice(all)
	if !ok {
		return Section{}, false
	}
	var prefs hotspotPrefs
	json.Unmarshal([]byte(p.h.read(hotspotFile)), &prefs)
	if prefs.Name == "" {
		prefs.Name = "clinux"
		if host := p.h.line("etc/hostname"); host != "" {
			prefs.Name = host
		}
	}
	on := value[bool](all[device][iwd+".AccessPoint"], "Started")
	return Section{ID: "hotspot", Title: "Hotspot", Help: "Shares this machine's other connection over its Wi-Fi. While it is on, the Wi-Fi joins no network", Fields: []Field{
		{ID: "on", Title: "Hotspot", Kind: Switch},
		{ID: "name", Title: "Network name", Kind: Text, Required: true},
		{ID: "password", Title: "Password", Help: "8 to 63 letters; empty keeps the one set before", Kind: Secret},
		{ID: "sharing", Title: "Shares", Kind: Text, ReadOnly: true},
	}, Records: single(Values{"on": SwitchValue(on), "name": prefs.Name, "sharing": p.uplink()})}, true
}

// uplink says which connection the hotspot shares.
func (p network) uplink() string {
	names, _ := p.links()
	var up []string
	for _, name := range names {
		if state, _ := p.state(name); state == "connected" || state == "routable" {
			up = append(up, name)
		}
	}
	if len(up) == 0 {
		return "Nothing: no other connection is on"
	}
	return "The connection of " + strings.Join(up, ", ")
}

func (p network) applyHotspot(ctx context.Context, c Change) error {
	all, err := p.h.objects(ctx, iwd)
	if err != nil {
		return err
	}
	device, name, ok := hotspotDevice(all)
	if !ok || c.Action != "" {
		return wrongRequest(c)
	}
	ssid, password := c.Values["name"], c.Values["password"]
	if n := len(ssid); n == 0 || n > 32 || !utf8.ValidString(ssid) || strings.ContainsAny(ssid, "/\n\r") || ssid[0] == '.' {
		return Errorf("name", "a name of 1 to 32 letters, without /")
	}
	if password != "" && (len(password) < 8 || len(password) > 63 || strings.ContainsAny(password, "\n\r")) {
		return Errorf("password", "a password of 8 to 63 letters")
	}
	if password == "" && c.Values["on"] == On && !p.h.exists(hotspotProfile(ssid)) {
		return Errorf("password", "give the hotspot a password")
	}
	started := value[bool](all[device][iwd+".AccessPoint"], "Started")
	if started { // stopped first, for a new name or password too
		if err := p.stopHotspot(ctx, device); err != nil {
			return err
		}
	}
	if password != "" {
		profile := "[Security]\nPassphrase=" + password + "\n\n[IPv4]\nAddress=" + hotspotAddress + "\nNetmask=255.255.255.0\nDNSList=" + p.nameServers(ctx) + "\n"
		if err := p.h.write(hotspotProfile(ssid), profile, 0o600); err != nil {
			return err
		}
	}
	text, _ := json.Marshal(hotspotPrefs{Name: ssid})
	if err := p.h.write(hotspotFile, string(text)+"\n", 0o644); err != nil {
		return err
	}
	if c.Values["on"] != On {
		return nil
	}
	if err := p.h.setProperty(ctx, iwd, device, iwd+".Device.Mode", "ap"); err != nil {
		return err
	}
	if err := p.h.call(ctx, iwd, device, iwd+".AccessPoint.StartProfile", []any{ssid}); err != nil {
		p.h.setProperty(ctx, iwd, device, iwd+".Device.Mode", "station")
		return err
	}
	// What comes in on the hotspot goes on through the other connections.
	nat := fmt.Sprintf("table ip system_config_hotspot\ndelete table ip system_config_hotspot\ntable ip system_config_hotspot {\n\tchain out {\n\t\ttype nat hook postrouting priority srcnat;\n\t\tip saddr %s oifname != %q masquerade\n\t}\n}\n", hotspotNet, name)
	if _, err := p.h.Run(ctx, nat, "nft", "--file", "-"); err != nil {
		p.stopHotspot(ctx, device)
		return err
	}
	before := p.h.line(ipForward)
	if err := p.forward("1"); err != nil {
		p.stopHotspot(ctx, device)
		return err
	}
	// The device, then whether forwarding was on before: so it stays on, if it was.
	if err := p.h.write(hotspotNow, name+"\n"+before+"\n", 0o644); err != nil {
		return err
	}
	return LoadFirewall(ctx, p.h)
}

const ipForward = "proc/sys/net/ipv4/ip_forward"

// forward turns the passing on of what comes in on or off.
func (p network) forward(on string) error {
	if err := os.MkdirAll(filepath.Dir(p.h.path(ipForward)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p.h.path(ipForward), []byte(on+"\n"), 0o644)
}

// stopHotspot ends the access point, and the sharing with it.
func (p network) stopHotspot(ctx context.Context, device dbus.ObjectPath) error {
	err := p.h.call(ctx, iwd, device, iwd+".AccessPoint.Stop", nil)
	if err == nil {
		err = p.h.setProperty(ctx, iwd, device, iwd+".Device.Mode", "station")
	}
	p.h.Run(ctx, "table ip system_config_hotspot\ndelete table ip system_config_hotspot\n", "nft", "--file", "-")
	if _, before, _ := strings.Cut(p.h.read(hotspotNow), "\n"); strings.TrimSpace(before) != "1" {
		p.forward("0")
	}
	os.Remove(p.h.path(hotspotNow))
	if loadErr := LoadFirewall(ctx, p.h); err == nil {
		err = loadErr
	}
	return err
}

// nameServers are those the machine uses now, for the hotspot's guests; a public one
// where it knows none.
func (p network) nameServers(ctx context.Context) string {
	out, _ := p.h.Run(ctx, "", "resolvectl", "dns")
	var found []string
	for _, line := range strings.Split(out, "\n") {
		_, list, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		for _, word := range strings.Fields(list) {
			if a, err := netip.ParseAddr(word); err == nil && a.Is4() && !a.IsLoopback() {
				found = append(found, a.String())
			}
		}
	}
	if len(found) == 0 {
		return "9.9.9.9"
	}
	return strings.Join(found, ",")
}
