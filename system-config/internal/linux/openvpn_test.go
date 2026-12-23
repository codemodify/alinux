package linux

import (
	"errors"
	"slices"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

const officeOpen = `client
dev tun
proto udp
remote vpn.example.com 1194
auth-user-pass
script-security 2
up /etc/openvpn/update-resolv-conf
<ca>
-----BEGIN CERTIFICATE-----
up not a line to drop
-----END CERTIFICATE-----
</ca>
`

func TestOpenVPN(t *testing.T) {
	h, calls := host(t, map[string]string{"usr/bin/openvpn": ""}, map[string]string{
		"systemctl show --property=ActiveState,UnitFileState openvpn-client@ovpn-office.service": "ActiveState=active\nUnitFileState=enabled\n",
	})
	p := vpn{h}
	add := Request{Section: "connections", Action: "openvpn", Values: Values{"name": "Office", "config": officeOpen}}
	var known *Error
	if err := apply(t, p, add); !errors.As(err, &known) || known.Field != "user" {
		t.Fatal("no user name and password, yet:", err)
	}
	add.Values["user"], add.Values["password"] = "ann", "pw"
	if err := apply(t, p, add); err != nil {
		t.Fatal(err)
	}
	conf := h.read(openFile("ovpn-office", ".conf"))
	for _, want := range []string{vpnMark + "Office\n", "remote vpn.example.com 1194", "auth-user-pass /etc/openvpn/client/ovpn-office.auth",
		"# system-config left out: up /etc/openvpn/update-resolv-conf", "# system-config left out: script-security 2", "up not a line to drop"} {
		if !strings.Contains(conf, want) {
			t.Errorf("the file has no %q:\n%s", want, conf)
		}
	}
	if h.read(openFile("ovpn-office", ".auth")) != "ann\npw\n" {
		t.Fatal("the password is not kept")
	}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := Area{Sections: sections}.Section("connections")
	if len(s.Records) != 1 || s.Records[0].Values["kind"] != "OpenVPN" || s.Records[0].Values["state"] != "connected" ||
		s.Records[0].Values["start"] != On || s.Records[0].Values["server"] != "vpn.example.com:1194" {
		t.Fatalf("%+v", s.Records)
	}
	*calls = nil
	for _, r := range []Request{{Section: "connections", Key: "ovpn-office", Action: "disconnect"}, {Section: "connections", Key: "ovpn-office", Values: Values{"start": Off}}} {
		if err = apply(t, p, r); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Contains(*calls, "systemctl stop openvpn-client@ovpn-office.service") || !slices.Contains(*calls, "systemctl disable openvpn-client@ovpn-office.service") {
		t.Fatal(*calls)
	}
	if err = apply(t, p, Request{Section: "connections", Key: "ovpn-office", Action: "remove"}); err != nil || h.exists(openFile("ovpn-office", ".auth")) {
		t.Fatal(err)
	}
}

func TestOpenVPNFiles(t *testing.T) {
	for _, bad := range []struct{ text, field, says string }{
		{"client\nremote a 1\nca ca.crt\n", "config", "names the file ca.crt"},
		{"client\ndev tun\n", "config", "no server"},
		{"remote a 1\n<ca>\nx\n", "config", "has no end"},
	} {
		_, err := openConfig(bad.text, "x", "")
		var known *Error
		if !errors.As(err, &known) || known.Field != bad.field || !strings.Contains(known.Message, bad.says) {
			t.Errorf("%q: %v", bad.text, err)
		}
	}
	text, err := openConfig("remote a 1\n", "x", "/etc/openvpn/client/x.auth")
	if err != nil || !strings.HasSuffix(text, "auth-user-pass /etc/openvpn/client/x.auth\n") {
		t.Fatal(text, err)
	}
}
