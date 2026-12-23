package linux

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
	dbus "goframework.io/system-dbus"
)

func TestPublicNetworks(t *testing.T) {
	h, calls := host(t, map[string]string{"sys/class/net/wlan0/device/x": ""}, nil)
	service := bus(t, h, iwd)
	const device, cafe = dbus.ObjectPath("/w/0"), dbus.ObjectPath("/w/0/cafe")
	export(t, service, "/", dbus.Interface{Name: "org.freedesktop.DBus.ObjectManager", Methods: map[string]any{"GetManagedObjects": func() objects {
		v := dbus.MakeVariant
		return objects{device: {iwd + ".Device": {"Powered": v(true), "Name": v("wlan0")}, iwd + ".Station": {"State": v("connected"), "ConnectedNetwork": v(cafe)}},
			cafe: {iwd + ".Network": {"Name": v("Café"), "Type": v("open"), "Connected": v(true), "Device": v(device), "KnownNetwork": v(dbus.ObjectPath("/k"))}},
			"/k": {iwd + ".KnownNetwork": {"Name": v("Café"), "Type": v("open")}}}
	}}})
	export(t, service, device, dbus.Interface{Name: iwd + ".Station", Methods: map[string]any{"GetOrderedNetworks": func() []seen { return []seen{{cafe, -5000}} }}})

	if public, metered := h.shield(ctx); !slices.Equal(public, []string{"wlan0"}) || metered {
		t.Fatalf("public %v, metered %v", public, metered)
	}
	if err := LoadFirewall(ctx, h); err != nil || !strings.Contains((*calls)[len(*calls)-1], `iifname "wlan0" drop`) {
		t.Fatal("a café lets in what is opened", err, *calls)
	}
	p := network{h}
	sections, _ := p.Read(ctx)
	list, _ := Area{Sections: sections}.Section("wifi")
	if r, _ := list.Record("Café"); r.Values["public"] != On || r.Values["metered"] != Off {
		t.Fatal(r)
	}
	if err := apply(t, p, Request{Section: "wifi", Key: "Café", Values: Values{"public": Off, "metered": On}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*calls)[len(*calls)-1], "iifname") {
		t.Error("a network said to be private is still shut:", (*calls)[len(*calls)-1])
	}
	if !h.exists(meteredFile) {
		t.Error("no word of a network paid by the amount")
	}
	if _, err := (firewallRules{Enabled: true}).ruleset("wlan0; drop table"); err == nil {
		t.Error("a device's name went into the rules unchecked")
	}
}

func TestHotspot(t *testing.T) {
	h, calls := host(t, map[string]string{"sys/class/net/wlan0/device/x": "", "etc/hostname": "desk\n"},
		map[string]string{"resolvectl dns": "Global:\nLink 2 (enp1s0): 192.168.1.1 fe80::1\n"})
	service := bus(t, h, iwd)
	const device, adapter = dbus.ObjectPath("/w/0"), dbus.ObjectPath("/a/0")
	var started atomic.Bool
	var mode atomic.Value
	mode.Store("station")
	export(t, service, "/", dbus.Interface{Name: "org.freedesktop.DBus.ObjectManager", Methods: map[string]any{"GetManagedObjects": func() objects {
		v := dbus.MakeVariant
		return objects{device: {iwd + ".Device": {"Powered": v(true), "Name": v("wlan0"), "Adapter": v(adapter), "Mode": v(mode.Load().(string))},
			iwd + ".AccessPoint": {"Started": v(started.Load())}},
			adapter: {iwd + ".Adapter": {"SupportedModes": v([]string{"station", "ap"})}}}
	}}})
	export(t, service, device, dbus.Interface{Name: iwd + ".AccessPoint", Methods: map[string]any{
		"StartProfile": func(ssid string) error {
			if mode.Load() != "ap" {
				return &dbus.Error{Name: iwd + ".NotAvailable"}
			}
			started.Store(true)
			return nil
		},
		"Stop": func() { started.Store(false) }}})
	export(t, service, device, dbus.Interface{Name: "org.freedesktop.DBus.Properties", Methods: map[string]any{
		"Set": func(_, name string, value dbus.Variant) {
			var m string
			if value.Store(&m) == nil && name == "Mode" {
				mode.Store(m)
			}
		}}})
	p := network{h}
	sections, _ := p.Read(ctx)
	spot, ok := Area{Sections: sections}.Section("hotspot")
	if !ok || spot.Records[0].Values["name"] != "desk" || spot.Records[0].Values["on"] != Off {
		t.Fatal(sections)
	}
	if apply(t, p, Request{Section: "hotspot", Values: Values{"on": On, "name": "desk", "password": "short"}}) == nil {
		t.Error("a password of 5 letters was taken")
	}
	if err := apply(t, p, Request{Section: "hotspot", Values: Values{"on": On, "name": "desk", "password": "long enough"}}); err != nil {
		t.Fatal(err)
	}
	profile := h.read("var/lib/iwd/ap/desk.ap")
	if !started.Load() || !strings.Contains(profile, "Passphrase=long enough\n") || !strings.Contains(profile, "DNSList=192.168.1.1\n") {
		t.Fatal(started.Load(), profile)
	}
	if h.line(ipForward) != "1" || !strings.Contains(strings.Join(*calls, "\n"), "masquerade") || !strings.Contains((*calls)[len(*calls)-1], `iifname "wlan0" udp dport 67 accept`) {
		t.Fatal(*calls)
	}
	if err := apply(t, p, Request{Section: "hotspot", Values: Values{"on": Off, "name": "desk"}}); err != nil {
		t.Fatal(err)
	}
	if started.Load() || mode.Load() != "station" || h.line(ipForward) != "0" || h.exists(hotspotNow) {
		t.Error("the hotspot goes on", started.Load(), mode.Load(), h.line(ipForward))
	}
}
