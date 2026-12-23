package linux

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
	dbus "goframework.io/system-dbus"
)

// A cable card signs in to a company network: the file system-wired-auth reads, root's
// alone, and its service started; stopped, both go. Wi-Fi cards have none of it.
func TestWiredSignin(t *testing.T) {
	h, calls := host(t, map[string]string{"sys/class/net/eth0/device/x": "", "sys/class/net/wlan0/device/x": "", "sys/class/net/wlan0/wireless/x": ""}, nil)
	h.Connect = func(context.Context) (*dbus.Conn, error) { return nil, errors.New("no bus") }
	p := network{h}
	sections, _ := p.Read(ctx)
	links := sections[len(sections)-1]
	eth, _ := links.Record("eth0")
	wlan, _ := links.Record("wlan0")
	if eth.Values["signin"] != "None" || len(eth.Actions) != 1 || len(wlan.Actions) != 0 {
		t.Fatal(eth, wlan)
	}
	if err := apply(t, p, Request{Section: "links", Key: "eth0", Action: "signin", Values: Values{"method": "peap", "identity": "ann"}}); err == nil {
		t.Error("PEAP without a password")
	}
	if err := apply(t, p, Request{Section: "links", Key: "eth0", Action: "signin", Values: Values{"method": "peap", "identity": "ann", "password": "pw", "domain": "radius.example.com"}}); err != nil {
		t.Fatal(err)
	}
	name := h.path(wiredFolder + "/eth0.json")
	if st, err := os.Stat(name); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("not root's alone", err)
	}
	var f map[string]string
	json.Unmarshal([]byte(h.read(wiredFolder+"/eth0.json")), &f)
	if f["method"] != "peap" || f["password"] != "pw" || f["domain"] != "radius.example.com" {
		t.Fatal(f)
	}
	h.write(wiredStatus+"/eth0.json", `{"authorized":true,"text":"Signed in"}`, 0o644)
	sections, _ = p.Read(ctx)
	eth, _ = sections[len(sections)-1].Record("eth0")
	if eth.Values["signin"] != "Signed in" || len(eth.Actions) != 2 {
		t.Fatal(eth)
	}
	if err := apply(t, p, Request{Section: "links", Key: "eth0", Action: "signout"}); err != nil {
		t.Fatal(err)
	}
	if h.exists(wiredFolder + "/eth0.json") {
		t.Error("the file stayed")
	}
	for _, want := range []string{"systemctl enable system-wired-auth@eth0.service", "systemctl restart system-wired-auth@eth0.service", "systemctl disable --now system-wired-auth@eth0.service"} {
		if !slices.Contains(*calls, want) {
			t.Error("not asked:", want)
		}
	}
}
