package linux

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
	dbus "goframework.io/system-dbus"
)

const testCA = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"

func TestCompanyWifi(t *testing.T) {
	h, _ := host(t, map[string]string{"sys/class/net/wlan0/device/x": ""}, nil)
	service := bus(t, h, iwd)
	const device, corp = dbus.ObjectPath("/w/0"), dbus.ObjectPath("/w/0/corp")
	var connected atomic.Bool
	export(t, service, "/", dbus.Interface{Name: "org.freedesktop.DBus.ObjectManager", Methods: map[string]any{"GetManagedObjects": func() objects {
		v := dbus.MakeVariant
		return objects{device: {iwd + ".Device": {"Powered": v(true)}, iwd + ".Station": {"State": v("disconnected")}},
			corp: {iwd + ".Network": {"Name": v("Corp Net"), "Type": v("8021x"), "Connected": v(connected.Load())}}}
	}}})
	export(t, service, device, dbus.Interface{Name: iwd + ".Station", Methods: map[string]any{"GetOrderedNetworks": func() []seen { return []seen{{corp, -5000}} }}})
	export(t, service, "/net/connman/iwd", dbus.Interface{Name: iwd + ".AgentManager", Methods: map[string]any{
		"RegisterAgent": func(dbus.ObjectPath) {}, "UnregisterAgent": func(dbus.ObjectPath) {}}})
	file := filepath.Join(iwdFolder, "Corp Net.8021x")
	export(t, service, corp, dbus.Interface{Name: iwd + ".Network", Methods: map[string]any{"Connect": func(context.Context) error {
		if !strings.Contains(h.read(file), "EAP-PEAP-Phase2-Password=p\\\\w") {
			return &dbus.Error{Name: iwd + ".Failed", Body: []any{"Operation failed"}}
		}
		connected.Store(true)
		return nil
	}}})
	p := network{h}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := sections[1].Records[0]
	if r.Title != "Corp Net" || len(r.Actions) != 1 || len(r.Actions[0].Fields) < 5 {
		t.Fatalf("%+v", r)
	}
	join := Request{Section: "wifi", Key: "Corp Net", Action: "join", Values: Values{"method": "peap", "identity": "ann", "password": "wrong",
		"ca": testCA, "domain": "radius.example.com"}}
	var known *Error
	if err = apply(t, p, join); !errors.As(err, &known) || connected.Load() || h.exists(file) {
		t.Fatal("a wrong password left its file", err)
	}
	join.Values["password"] = `p\w`
	if err = apply(t, p, join); err != nil || !connected.Load() {
		t.Fatal(err)
	}
	text := h.read(file)
	for _, want := range []string{"EAP-Method=PEAP", "EAP-Identity=ann", "EAP-PEAP-CACert=/var/lib/iwd/certs/Corp Net-ca.pem",
		"EAP-PEAP-ServerDomainMask=radius.example.com", "EAP-PEAP-Phase2-Method=MSCHAPV2", "AutoConnect=true"} {
		if !strings.Contains(text, want) {
			t.Errorf("the file has no %q:\n%s", want, text)
		}
	}
	if h.read(filepath.Join(iwdFolder, "certs/Corp Net-ca.pem")) != testCA {
		t.Error("the certificate is not kept")
	}
}

func TestProvisioning(t *testing.T) {
	if n := iwdName("Café"); n != "="+"436166c3a9" {
		t.Fatal(n)
	}
	if n := iwdName("Corp_Net-2 5G"); n != "Corp_Net-2 5G" {
		t.Fatal(n)
	}
	h, _ := host(t, nil, nil)
	p := network{h}
	var known *Error
	if err := p.provision("X", Values{"method": "tls", "identity": "ann"}); !errors.As(err, &known) || known.Field != "cert" {
		t.Fatal(err)
	}
	if err := p.provision("X", Values{"method": "tls", "identity": "ann", "cert": "not pem", "key": testCA}); !errors.As(err, &known) || known.Field != "cert" {
		t.Fatal(err)
	}
	if err := p.provision("X", Values{"method": "tls", "identity": "ann", "cert": testCA, "key": testCA, "passphrase": " k"}); err != nil {
		t.Fatal(err)
	}
	if text := h.read(filepath.Join(iwdFolder, "X.8021x")); !strings.Contains(text, "EAP-TLS-ClientKey=/var/lib/iwd/certs/X-key.pem") ||
		!strings.Contains(text, `EAP-TLS-ClientKeyPassphrase=\sk`) {
		t.Fatal(text)
	}
	p.unprovision("X")
	if h.exists(filepath.Join(iwdFolder, "X.8021x")) || h.exists(filepath.Join(iwdFolder, "certs/X-key.pem")) {
		t.Fatal("not removed")
	}
}
