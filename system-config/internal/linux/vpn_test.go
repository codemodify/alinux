package linux

import (
	"errors"
	"slices"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

// Keys made for the test, of the right length; no real machine's.
const (
	testPrivate = "YAnz7XgSNA2QH6OzM5XuqM6LwjL7oAH9kDdCaNdRF2Y="
	testPublic  = "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg="
	testShared  = "FpCyhws9cxwWoV4xELtfJvjJN+zQVRPISllRWgeopVE="
)

const officeFile = `# from the provider
[Interface]
PrivateKey = ` + testPrivate + `
Address = 10.8.0.2/32, fd00:8::2/128
DNS = 10.8.0.1, corp.example
PostUp = echo not run

[Peer]
PublicKey = ` + testPublic + `
PresharedKey = ` + testShared + `
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = vpn.example.com:51820
PersistentKeepalive = 25
`

func TestWireGuard(t *testing.T) {
	h, calls := host(t, nil, nil)
	p := vpn{h}
	if err := apply(t, p, Request{Section: "connections", Action: "wireguard", Values: Values{"name": "Office", "config": officeFile}}); err != nil {
		t.Fatal(err)
	}
	netdev, network := h.read(vpnFile("wg-office", ".netdev")), h.read(vpnFile("wg-office", ".network"))
	for _, want := range []string{vpnMark + "Office\n", "Name=wg-office", "Kind=wireguard", "PrivateKeyFile=/etc/systemd/network/60-wg-office.key",
		"FirewallMark=51820", "RouteTable=51820", "PublicKey=" + testPublic, "AllowedIPs=0.0.0.0/0, ::/0", "Endpoint=vpn.example.com:51820",
		"PersistentKeepalive=25", "PresharedKeyFile=/etc/systemd/network/60-wg-office.psk"} {
		if !strings.Contains(netdev, want) {
			t.Errorf("the .netdev has no %q:\n%s", want, netdev)
		}
	}
	for _, want := range []string{"Name=wg-office", "ActivationPolicy=manual", "Address=10.8.0.2/32", "Address=fd00:8::2/128", "DNS=10.8.0.1",
		"Domains=corp.example ~.", "DNSDefaultRoute=yes", "SuppressPrefixLength=0", "InvertRule=yes"} {
		if !strings.Contains(network, want) {
			t.Errorf("the .network has no %q:\n%s", want, network)
		}
	}
	if strings.Contains(netdev+network, testPrivate) || strings.Contains(netdev+network, "echo") {
		t.Error("a key or a script is in the open files")
	}
	if h.read(vpnFile("wg-office", ".key")) != testPrivate+"\n" || h.read(vpnFile("wg-office", ".psk")) != testShared+"\n" {
		t.Error("the keys are not kept")
	}
	if !slices.Contains(*calls, "chgrp systemd-network "+h.path(vpnFile("wg-office", ".key"))) || !slices.Contains(*calls, "networkctl reload") {
		t.Errorf("calls %q", *calls)
	}

	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := Area{Sections: sections}.Section("connections")
	if !ok || len(r.Records) != 1 || r.Records[0].Title != "Office" || r.Records[0].Values["server"] != "vpn.example.com:51820" ||
		r.Records[0].Values["state"] != "not connected" || r.Records[0].Values["start"] != Off {
		t.Fatalf("%+v", r.Records)
	}

	*calls = nil
	if err = apply(t, p, Request{Section: "connections", Key: "wg-office", Action: "connect"}); err != nil || !slices.Contains(*calls, "networkctl up wg-office") {
		t.Fatal(err, *calls)
	}
	if err = h.write("sys/class/net/wg-office/flags", "0x1091\n", 0o644); err != nil {
		t.Fatal(err)
	}
	sections, _ = p.Read(ctx)
	r, _ = Area{Sections: sections}.Section("connections")
	if r.Records[0].Values["state"] != "connected" || r.Records[0].Actions[0].ID != "disconnect" {
		t.Fatalf("%+v", r.Records[0])
	}

	if err = apply(t, p, Request{Section: "connections", Key: "wg-office", Values: Values{"start": On}}); err != nil ||
		!strings.Contains(h.read(vpnFile("wg-office", ".network")), "ActivationPolicy=up") {
		t.Fatal(err)
	}

	// A second one that takes only its own network has its own name and no mark.
	split := strings.Replace(strings.Replace(officeFile, "0.0.0.0/0, ::/0", "10.9.0.0/16", 1), "PresharedKey = "+testShared+"\n", "", 1)
	if err = apply(t, p, Request{Section: "connections", Action: "wireguard", Values: Values{"name": "Office", "config": split}}); err != nil {
		t.Fatal(err)
	}
	if text := h.read(vpnFile("wg-office2", ".netdev")); !strings.Contains(text, "RouteTable=main") || strings.Contains(text, "FirewallMark") {
		t.Fatal(text)
	}
	if text := h.read(vpnFile("wg-office2", ".network")); strings.Contains(text, "~.") || strings.Contains(text, "RoutingPolicyRule") {
		t.Fatal(text)
	}

	*calls = nil
	if err = apply(t, p, Request{Section: "connections", Key: "wg-office", Action: "remove"}); err != nil {
		t.Fatal(err)
	}
	if h.exists(vpnFile("wg-office", ".key")) || h.exists(vpnFile("wg-office", ".netdev")) || !slices.Contains(*calls, "networkctl down wg-office") {
		t.Fatal("not removed", *calls)
	}

	// A connection somebody made by hand is not ours to change.
	if err = h.write(vpnFile("wg-mine", ".netdev"), "[NetDev]\nName=wg-mine\n", 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Apply(ctx, Change{Request: Request{Section: "connections", Key: "wg-mine", Action: "remove"}}); err == nil || !h.exists(vpnFile("wg-mine", ".netdev")) {
		t.Fatal("removed one made by hand")
	}
}

func TestWireGuardFiles(t *testing.T) {
	for _, bad := range []struct{ text, says string }{
		{"[Peer]\nPublicKey=" + testPublic + "\nAllowedIPs=0.0.0.0/0\n", "no PrivateKey"},
		{"[Interface]\nPrivateKey=short\n", "not a WireGuard key"},
		{"[Interface]\nPrivateKey=" + testPrivate + "\nAddress=10.0.0.2/32\n", "no [Peer]"},
		{"[Interface]\nPrivateKey=" + testPrivate + "\nAddress=nowhere\n[Peer]\nPublicKey=" + testPublic + "\nAllowedIPs=0.0.0.0/0\n", "not an address"},
		{"[Interface]\nPrivateKey=" + testPrivate + "\nAddress=10.0.0.2/32\n[Peer]\nPublicKey=" + testPublic + "\nAllowedIPs=0.0.0.0/0\nEndpoint=nohost\n", "not a server and port"},
		{"[Wrong]\n", "unknown part"},
	} {
		_, err := parseWireGuard(bad.text)
		var known *Error
		if !errors.As(err, &known) || known.Field != "config" || !strings.Contains(known.Message, bad.says) {
			t.Errorf("%q: %v", bad.text, err)
		}
	}
}
