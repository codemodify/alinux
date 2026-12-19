package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codemodify/alinux/system-config/devices"
	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/rpc"
	. "github.com/codemodify/alinux/system-config/settings"
)

type part struct {
	zone  string
	names []string
	pass  string
}

func (*part) About() Area { return Area{ID: "net", Title: "Network", Help: "Connections"} }
func (p *part) Read(context.Context) ([]Section, error) {
	list := Section{ID: "wifi", Title: "Networks", List: true, Export: true, Add: "add", KeyField: "name", Fields: []Field{{ID: "signal", Title: "Signal", Kind: Text, ReadOnly: true}},
		Actions: []Action{{ID: "add", Title: "Add", Fields: []Field{{ID: "name", Title: "Name", Kind: Text, Required: true}}}}}
	for _, n := range p.names {
		list.Records = append(list.Records, Record{Key: n, Title: n, Values: Values{"signal": "strong"}, Actions: []Action{
			{ID: "join", Title: "Connect", Fields: []Field{{ID: "password", Title: "Password", Kind: Secret, Required: true}}},
			{ID: "forget", Title: "Forget", Confirm: "Forget it?"}}})
	}
	return []Section{{ID: "main", Title: "Main", KeepWithin: 60, Export: true, Fields: []Field{{ID: "zone", Title: "Zone", Kind: Choice, Options: Options("a", "b")}},
		Records: []Record{{Values: Values{"zone": p.zone}}}}, list}, nil
}
func (p *part) Apply(_ context.Context, c Change) (*Request, error) {
	switch c.Action {
	case "":
		p.zone = c.Values["zone"]
	case "join":
		p.pass = c.Values["password"]
	case "add":
		p.names = append(p.names, c.Values["name"])
	case "forget":
		p.names = nil
	}
	return nil, nil
}

func start(t *testing.T, p *part, input string, terminal bool) (*cli, *bytes.Buffer) {
	e, err := engine.New(t.TempDir(), p)
	if err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	return &cli{ctx: context.Background(), service: rpc.Local{Engine: e}, in: bufio.NewReader(strings.NewReader(input)), out: out, terminal: terminal,
		secret: func(string) ([]byte, error) { return []byte("typed"), nil }}, out
}

func TestRiskyChangeIsKeptOrReversed(t *testing.T) {
	for answer, want := range map[string]string{"y\n": "b", "n\n": "a", "": "a"} {
		p := &part{zone: "a"}
		c, out := start(t, p, answer, true)
		if err := c.change("net", "", []string{"zone=b"}); err != nil || p.zone != want {
			t.Errorf("%q: %v, zone %s\n%s", answer, err, p.zone, out)
		}
	}
	p := &part{zone: "a"}
	c, out := start(t, p, "", false)
	if err := c.change("net", "", []string{"zone=b"}); err != nil || !strings.Contains(out.String(), "system-config keep") {
		t.Error(err, out)
	}
}

func TestPasswords(t *testing.T) {
	p := &part{names: []string{"Home/Attic"}}
	c, _ := start(t, p, "piped\n", true)
	if err := c.change("net/wifi/Home/Attic", "join", []string{"password=visible"}); err == nil || p.pass != "" {
		t.Error("took a password from the command line")
	}
	if err := c.change("net/wifi/Home/Attic", "join", []string{"password=-"}); err != nil || p.pass != "piped" {
		t.Error(err, p.pass)
	}
	if err := c.change("net/wifi/Home/Attic", "join", nil); err != nil || p.pass != "typed" {
		t.Error(err, p.pass)
	}
}

func TestConfirmations(t *testing.T) {
	p := &part{names: []string{"x"}}
	c, _ := start(t, p, "", false)
	if err := c.change("net/wifi/x", "forget", nil); err == nil || len(p.names) != 1 {
		t.Error("did it without being confirmed")
	}
	c.flags.Yes = true
	if err := c.change("net/wifi/x", "forget", nil); err != nil || len(p.names) != 0 {
		t.Error(err)
	}
}

func TestNamesCanNotActOnTheTerminal(t *testing.T) {
	c, out := start(t, &part{zone: "a", names: []string{"evil\x1b]0;x\a‮"}}, "", true)
	if err := c.show("net"); err != nil || strings.ContainsAny(out.String(), "\x1b\a‮") || !strings.Contains(out.String(), "do add: Add name=…") {
		t.Errorf("%v %q", err, out)
	}
}

func TestExportAndImport(t *testing.T) {
	file := filepath.Join(t.TempDir(), "setup.json")
	c, _ := start(t, &part{zone: "b", names: []string{"Home"}}, "", false)
	if err := c.export(file); err != nil {
		t.Fatal(err)
	}
	if err := c.export(file); err == nil {
		t.Error("overwrote a file")
	}
	p := &part{zone: "a"}
	c, out := start(t, p, "", false)
	if err := c.load(file); err == nil || p.zone != "a" {
		t.Error("imported without being confirmed")
	}
	c.flags.Yes = true
	if err := c.load(file); err != nil || p.zone != "b" || len(p.names) != 1 {
		t.Error(err, p, out)
	}
	b, _ := os.ReadFile(file)
	if strings.Contains(string(b), "signal") {
		t.Error("exported what can not be set", string(b))
	}
}

func TestDrivers(t *testing.T) {
	root, rules := t.TempDir(), t.TempDir()
	for name, text := range map[string]string{"proc/cpuinfo": "vendor_id\t: AuthenticAMD\n", "proc/modules": "",
		rules + "/10.rules": "cpu AuthenticAMD amd-ucode\ncpu GenuineIntel intel-ucode\n"} {
		path := name
		if !filepath.IsAbs(name) {
			path = filepath.Join(root, name)
		}
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o644)
	}
	var out strings.Builder
	if err := drivers(&out, devices.Root(root), rules, false, true); err != nil || out.String() != "{\"packages\":[\"amd-ucode\"],\"firmware\":null}\n" {
		t.Fatalf("%v %q", err, out.String())
	}
	out.Reset()
	if err := drivers(&out, devices.Root(root), rules, true, false); err != nil || out.String() != "amd-ucode\nintel-ucode\n" {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestListDevices(t *testing.T) {
	root, files := t.TempDir(), t.TempDir()
	usb := "sys/bus/usb/devices/1-2/"
	for name, text := range map[string]string{"proc/cpuinfo": "vendor_id\t: AuthenticAMD\n", "proc/modules": "",
		usb + "idVendor": "0781", usb + "idProduct": "5567", usb + "bDeviceClass": "00", usb + "bDeviceSubClass": "00", usb + "bDeviceProtocol": "00",
		usb + "manufacturer": "SanDisk", usb + "product": "Cruzer Blade", usb + "1-2:1.0/bInterfaceClass": "08", usb + "1-2:1.0/bInterfaceSubClass": "06", usb + "1-2:1.0/bInterfaceProtocol": "50",
		files + "/sticks.device": "[Match]\nKind=storage\nMaker=SanDisk\n[Device]\nNote=hello\n",
		files + "/other.device":  "[Match]\nKind=display\n[Device]\nNote=no\n"} {
		path := name
		if !filepath.IsAbs(name) {
			path = filepath.Join(root, name)
		}
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o644)
	}
	sound = func(context.Context) []map[string]string { return nil }
	var out strings.Builder
	if err := listDevices(&out, devices.Root(root), []string{files}, false); err != nil {
		t.Fatal(err)
	}
	want := "storage usb 1-2 (SanDisk Cruzer Blade)\n    Bus=usb\n    Kind=storage\n    Maker=SanDisk\n    Model=Cruzer Blade\n    Product=5567\n    Slot=1-2\n    Vendor=0781\n  files: sticks\n    Note=hello\n"
	if out.String() != want {
		t.Fatalf("%q", out.String())
	}
}
