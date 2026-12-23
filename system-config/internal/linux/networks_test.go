package linux

import (
	"slices"
	"strings"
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
