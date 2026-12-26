package linux

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
	dbus "goframework.io/system-dbus"
	"goframework.io/system-dbus/dbustest"
)

var ctx = context.Background()

// host is a machine in a folder. Programs are recorded, and answer from answers.
func host(t *testing.T, files map[string]string, answers map[string]string) (*Host, *[]string) {
	h := &Host{Root: t.TempDir(), State: t.TempDir()}
	for name, content := range files {
		if err := h.write(name, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	calls := &[]string{}
	h.Run = func(_ context.Context, input, name string, args ...string) (string, error) {
		line := strings.Join(append([]string{name}, args...), " ")
		*calls = append(*calls, strings.TrimSpace(line+" "+input))
		return answers[line], nil
	}
	h.Stream = func(ctx context.Context, _ io.Writer, name string, args ...string) error {
		_, err := h.Run(ctx, "", name, args...)
		return err
	}
	return h, calls
}

// apply makes a change the way the engine does.
func apply(t *testing.T, p Part, r Request) error {
	t.Helper()
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := Area{Sections: sections}.Section(r.Section)
	if !ok {
		t.Fatalf("no section %s", r.Section)
	}
	record, _ := s.Record(r.Key)
	c := Change{Request: r, Before: record.Values, Output: io.Discard}
	if me, err := user.Current(); err == nil {
		c.User = me.Username
	}
	if c.Values == nil {
		c.Values = Values{}
	}
	if r.Action == "" {
		c.Values = Values{}
		for _, f := range s.Fields {
			if !f.ReadOnly {
				c.Values[f.ID] = record.Values[f.ID]
			}
		}
		for id, v := range r.Values {
			c.Values[id] = v
		}
	} else if _, ok := s.Action(r.Key, r.Action); !ok {
		t.Fatalf("no action %s", r.Action)
	}
	_, err = p.Apply(ctx, c)
	return err
}

func TestNetworkFile(t *testing.T) {
	const status = "networkctl status eth0 --json=short"
	answers := map[string]string{status: `{"NetworkFile":"/etc/systemd/network/20-installer.network"}`}
	h, calls := host(t, map[string]string{"sys/class/net/eth0/device/x": "", "sys/class/net/br0/x": "",
		"etc/systemd/network/20-installer.network": defaultMark + "\n"}, answers)
	p := network{h}
	h.Connect = func(context.Context) (*dbus.Conn, error) { return nil, errors.New("no bus") }
	manual := Request{Area: "network", Section: "links", Key: "eth0", Values: Values{"method": "manual", "address": "192.0.2.5/24 2001:db8::5/64", "gateway": "192.0.2.1", "dns": "192.0.2.53"}}
	if err := apply(t, p, manual); err != nil {
		t.Fatal(err)
	}
	sections, _ := p.Read(ctx)
	if len(sections) != 1 || len(sections[0].Records) != 1 {
		t.Fatal("a bridge is not a connection", sections)
	}
	for id, v := range manual.Values {
		if got := sections[0].Records[0].Values[id]; got != v {
			t.Errorf("%s reads back as %q, not %q", id, got, v)
		}
	}
	if !slices.Contains(*calls, "networkctl reconfigure eth0") {
		t.Error(*calls)
	}
	// An edit by hand is noticed, and replaced only on request.
	file := filepath.Join(h.Root, networkFile("eth0"))
	if err := os.WriteFile(file, []byte("[Match]\nName=eth0\n[Network]\nDHCP=yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var known *Error
	if err := apply(t, p, manual); !errors.As(err, &known) || known.Code != ByHand {
		t.Fatal("an edit by hand was overwritten", err)
	}
	manual.Replace = true
	if err := apply(t, p, manual); err != nil {
		t.Fatal(err)
	}
	automatic := Request{Area: "network", Section: "links", Key: "eth0", Values: Values{"method": "automatic"}}
	if err := apply(t, p, automatic); err != nil || strings.Contains(h.read(networkFile("eth0")), "Address=") {
		t.Fatal(err, h.read(networkFile("eth0")))
	}
	// So is somebody's own file for the connection.
	answers[status] = `{"NetworkFile":"/etc/systemd/network/10-mine.network"}`
	if err := apply(t, p, Request{Area: "network", Section: "links", Key: "eth0", Values: Values{"dns": "192.0.2.7"}}); !errors.As(err, &known) || known.Code != ByHand {
		t.Fatal("somebody's own file was overridden", err)
	}
	for _, bad := range []Values{{"method": "manual", "address": ""}, {"method": "manual", "address": "192.0.2.5"}, {"method": "manual", "address": "192.0.2.5/24", "gateway": "router"}, {"method": "automatic", "dns": "x"}} {
		if _, err := writeNetwork("eth0", bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestUsers(t *testing.T) {
	h, calls := host(t, map[string]string{
		"etc/passwd": "root:x:0:0::/root:/bin/bash\nann:x:1000:1000:Ann A,,,:/home/ann:/bin/bash\nbob:x:1001:1001::/home/bob:/bin/bash\nnobody:x:65534:65534::/:/bin/false\n",
		"etc/group":  "wheel:x:998:ann\n", "etc/shadow": "ann:$y$abc:1::::::\nbob:!:1::::::\n"}, nil)
	p := users{h}
	sections, _ := p.Read(ctx)
	if r := sections[0].Records; len(r) != 2 || r[0].Values["full_name"] != "Ann A" || r[0].Values["admin"] != On || r[1].Values["login"] != Off {
		t.Fatal(r)
	}
	for _, r := range []Request{{Section: "users", Key: "ann", Values: Values{"admin": Off}}, {Section: "users", Key: "ann", Action: "remove"},
		{Section: "users", Action: "add", Values: Values{"name": "-x"}}, {Section: "users", Action: "add", Values: Values{"name": "Root"}},
		{Section: "users", Action: "add", Values: Values{"name": "eve", "full_name": "x:0:0"}}} {
		if err := apply(t, p, r); err == nil {
			t.Errorf("allowed %+v", r)
		}
	}
	if len(*calls) != 0 {
		t.Fatal(*calls)
	}
	if err := apply(t, p, Request{Section: "users", Action: "add", Values: Values{"name": "eve", "admin": On, "password": "pw"}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"useradd --create-home --shell /bin/bash --comment  --groups wheel eve", "chpasswd eve:pw"}; !slices.Equal(*calls, want) {
		t.Errorf("%q", *calls)
	}
}

// A user's programs may keep running after logout (lingering); where the Terminal keeps
// sessions, a new user's do unless the switch says otherwise.
func TestUsersLinger(t *testing.T) {
	h, calls := host(t, map[string]string{terminalDaemon: "", lingerFolder + "ann": "",
		"etc/passwd": "ann:x:1000:1000::/home/ann:/bin/bash\nbob:x:1001:1001::/home/bob:/bin/bash\n",
		"etc/group":  "wheel:x:998:ann\n", "etc/shadow": "ann:$y$abc:1::::::\nbob:$y$abc:1::::::\n"}, nil)
	p := users{h}
	sections, _ := p.Read(ctx)
	if r := sections[0].Records; r[0].Values["linger"] != On || r[1].Values["linger"] != Off {
		t.Fatal(r)
	}
	for _, r := range []Request{{Section: "users", Key: "bob", Values: Values{"linger": On}}, {Section: "users", Key: "ann", Values: Values{"linger": Off}},
		{Section: "users", Action: "add", Values: Values{"name": "eve"}}, {Section: "users", Action: "add", Values: Values{"name": "dan", "linger": Off}}} {
		if err := apply(t, p, r); err != nil {
			t.Fatal(r, err)
		}
	}
	want := []string{"loginctl enable-linger bob", "loginctl disable-linger ann",
		"useradd --create-home --shell /bin/bash --comment  eve", "loginctl enable-linger eve", "useradd --create-home --shell /bin/bash --comment  dan"}
	if !slices.Equal(*calls, want) {
		t.Errorf("%q", *calls)
	}
}

func TestGroups(t *testing.T) {
	h, calls := host(t, map[string]string{
		"etc/passwd": "root:x:0:0::/root:/bin/bash\nann:x:1000:1000::/home/ann:/bin/bash\nbob:x:1001:1001::/home/bob:/bin/bash\n",
		"etc/group":  "wheel:x:998:ann\nann:x:1000:\nbob:x:1001:\nfamily:x:1002:ann,bob\n"}, nil)
	p := groups{h}
	sections, _ := p.Read(ctx)
	r := sections[0].Records
	if len(r) != 3 || r[0].Values["own"] != On || r[2].Key != "family" || r[2].Values["members"] != "ann bob" || r[2].Values["own"] != Off {
		t.Fatal(r)
	}
	if len(r[0].Actions) != 0 {
		t.Fatal("a user's own group can be removed")
	}
	for _, r := range []Request{{Section: "groups", Action: "add", Values: Values{"name": "-x"}},
		{Section: "groups", Action: "add", Values: Values{"name": "pals", "members": "eve"}},
		{Section: "groups", Key: "family", Values: Values{"members": "ann root"}}} {
		if err := apply(t, p, r); err == nil {
			t.Errorf("allowed %+v", r)
		}
	}
	if len(*calls) != 0 {
		t.Fatal(*calls)
	}
	if err := apply(t, p, Request{Section: "groups", Action: "add", Values: Values{"name": "pals", "members": "bob, ann"}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "groups", Key: "family", Values: Values{"members": "bob"}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"groupadd pals", "gpasswd --members ann,bob pals", "gpasswd --members bob family"}; !slices.Equal(*calls, want) {
		t.Errorf("%q", *calls)
	}
}

// A remote shell turned on starts, and its port opens; two on one port are refused.
func TestRemote(t *testing.T) {
	h, calls := host(t, map[string]string{"usr/lib/systemd/system/sshd.service": "", "usr/lib/systemd/system/dropbear.service": "",
		firewallFile: `{"enabled":true,"remote_login":true}`}, map[string]string{"systemctl is-enabled sshd.service": "enabled\n"})
	p := remote{h}
	sections, _ := p.Read(ctx)
	r := sections[0].Records
	if r[0].Values["on"] != On || r[1].Values["on"] != Off || r[2].Values["state"] != "No" || len(r[2].Actions) != 1 || !strings.HasPrefix(r[2].Values["security"], "Not encrypted") {
		t.Fatal(r)
	}
	if err := apply(t, p, Request{Section: "terminal", Key: "dropbear", Values: Values{"on": On}}); err == nil {
		t.Fatal("two servers on port 22")
	}
	if err := apply(t, p, Request{Section: "terminal", Key: "telnet", Values: Values{"on": On}}); err == nil {
		t.Fatal("turned on what is not installed")
	}
	if err := apply(t, p, Request{Section: "terminal", Key: "openssh", Values: Values{"on": Off}}); err != nil {
		t.Fatal(err)
	}
	if n := len(*calls); (*calls)[n-2] != "systemctl disable --now sshd.service" || strings.Contains((*calls)[n-1], "dport 22") {
		t.Fatal(*calls)
	}
	if err := apply(t, p, Request{Section: "terminal", Key: "dropbear", Values: Values{"on": On}}); err != nil {
		t.Fatal(err)
	}
	if n := len(*calls); (*calls)[n-2] != "systemctl enable --now dropbear.service" || !strings.Contains((*calls)[n-1], "tcp dport 22 accept") {
		t.Fatal(*calls)
	}
	if err := apply(t, p, Request{Section: "terminal", Key: "telnet", Action: "install"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.read(extraFile), "inetutils") || (*calls)[len(*calls)-1] != "system-update --yes" {
		t.Fatal(h.read(extraFile), *calls)
	}
}

// VNC is let through the firewall by the machine, and turned on by each person with a
// password; what is not built yet can not be turned on.
func TestGraphics(t *testing.T) {
	h, calls := host(t, map[string]string{firewallFile: `{"enabled":true}`}, nil)
	p := graphics{h}
	if err := apply(t, p, Request{Section: "servers", Key: "screenview", Values: Values{"on": On}}); err == nil {
		t.Fatal("ScreenView turned on")
	}
	if err := apply(t, p, Request{Section: "servers", Key: "vnc", Values: Values{"on": On}}); err != nil {
		t.Fatal(err)
	}
	sections, _ := p.Read(ctx)
	if r := sections[0].Records; r[2].Has("on") || r[2].Values["state"] != "Not yet" {
		t.Fatal("ScreenView has a switch", r[2])
	}
	if r := sections[0].Records; r[0].Values["on"] != On || r[1].Values["on"] != Off || !strings.HasPrefix(r[0].Values["security"], "Not encrypted") || !strings.Contains((*calls)[len(*calls)-1], "tcp dport 5900 accept") {
		t.Fatal(r, *calls)
	}
	d := &fakeDesktop{}
	s := showing{h, d}
	if err := apply(t, s, Request{Section: "desktop", Values: Values{"rdp": On}}); err == nil {
		t.Fatal("RDP without a password")
	}
	if err := apply(t, s, Request{Section: "desktop", Values: Values{"vnc": On, "rdp": On, "password": "secret"}}); err != nil || d.saved.Remote == nil || d.saved.Remote.Password != "secret" || !d.saved.Remote.RDP {
		t.Fatal(err, d.saved)
	}
	if err := apply(t, s, Request{Section: "desktop", Values: Values{"vnc": Off, "rdp": Off}}); err != nil || d.saved.Remote != nil {
		t.Fatal(err, d.saved)
	}
	if text, err := os.ReadFile(h.wantedFile()); err != nil || strings.Contains(string(text), "secret") {
		t.Fatal("a password kept that is not used")
	}
}

// Another language is made for the person alone, and their session told; English undoes it.
func TestSpeech(t *testing.T) {
	h, calls := host(t, map[string]string{"usr/share/i18n/SUPPORTED": "en_US.UTF-8 UTF-8\nde_DE.UTF-8 UTF-8\nde_DE ISO-8859-1\n",
		"home/a/.local/share/system-config/locales/de_DE.UTF-8/LC_CTYPE": "", "home/a/.local/share/system-config/locales/en_US.UTF-8/LC_CTYPE": ""}, nil)
	p := speech{h: h, config: "/home/a/.config", data: "/home/a/.local/share"}
	sections, _ := p.Read(ctx)
	f, _ := FindField(sections[0].Fields, "language")
	if len(f.Options) != 2 || sections[0].Records[0].Values["language"] != "en_US.UTF-8" {
		t.Fatal(f.Options, sections[0].Records)
	}
	if err := apply(t, p, Request{Section: "desktop", Values: Values{"language": "de_DE.UTF-8"}}); err != nil {
		t.Fatal(err)
	}
	env := h.read("home/a/.config/environment.d/60-system-config-language.conf")
	if !strings.Contains(env, "LANG=de_DE.UTF-8\n") || !strings.Contains(env, "LOCPATH=/home/a/.local/share/system-config/locales\n") || !strings.Contains(env, "LANGUAGE=de_DE:de:en\n") ||
		(*calls)[0] != "localedef --quiet -i de_DE -f UTF-8 /home/a/.local/share/system-config/locales/de_DE.UTF-8" {
		t.Fatal(env, *calls)
	}
	// Formats of another country.
	if err := apply(t, p, Request{Section: "formats", Values: Values{"region": "en_US.UTF-8"}}); err != nil {
		t.Fatal(err)
	}
	env = h.read("home/a/.config/environment.d/60-system-config-language.conf")
	if !strings.Contains(env, "LANG=de_DE.UTF-8\n") || !strings.Contains(env, "LC_TIME=en_US.UTF-8\n") || !strings.Contains(env, "LC_MONETARY=en_US.UTF-8\n") {
		t.Fatal(env)
	}
	if err := apply(t, p, Request{Section: "desktop", Values: Values{"language": "en_US.UTF-8"}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "formats", Values: Values{"region": asLanguage}}); err != nil || h.exists("home/a/.config/environment.d/60-system-config-language.conf") {
		t.Fatal(err, h.read("home/a/.config/environment.d/60-system-config-language.conf"))
	}
}

func TestFormatsExample(t *testing.T) {
	h, _ := host(t, map[string]string{
		"usr/share/i18n/locales/de_DE": "LC_NUMERIC\ndecimal_point   \"<U002C>\"\nthousands_sep   \".\"\nEND LC_NUMERIC\nLC_TIME\nd_fmt   \"%d.%m.%Y\"\nEND LC_TIME\n",
		"usr/share/i18n/locales/de_AT": "LC_NUMERIC\ncopy \"de_DE\"\nEND LC_NUMERIC\nLC_TIME\ncopy \"de_DE\"\nEND LC_TIME\n",
	}, nil)
	p := speech{h: h}
	if e := p.example("de_AT.UTF-8"); e != "31.12.2026, 1.234,5" {
		t.Errorf("%q", e)
	}
}

func TestFirewall(t *testing.T) {
	h, calls := host(t, nil, map[string]string{"systemctl show sshd.service --property=UnitFileState,ActiveState": "UnitFileState=disabled\nActiveState=inactive\n"})
	p := firewall{h}
	sections, _ := p.Read(ctx)
	if sections[0].Records[0].Values["enabled"] != On {
		t.Fatal("a new machine is not protected")
	}
	if err := apply(t, p, Request{Section: "allowed", Action: "add", Values: Values{"name": "web", "ports": "8000-8010", "protocol": "both"}}); err != nil {
		t.Fatal(err)
	}
	last := (*calls)[len(*calls)-1]
	if !strings.Contains(last, "udp dport 8000-8010 accept") || !strings.Contains(last, "policy drop") || strings.Contains(last, "dport 22") {
		t.Fatal(last)
	}
	for _, ports := range []string{"0", "70000", "9-5", "80 accept", "80;flush ruleset", ""} {
		if err := apply(t, p, Request{Section: "allowed", Action: "add", Values: Values{"name": "x", "ports": ports, "protocol": "tcp"}}); err == nil {
			t.Errorf("accepted port %q", ports)
		}
	}
	// Broken rules leave the machine protected, not open.
	if err := h.write(firewallFile, "{", 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadFirewall(ctx, h); err == nil || !strings.Contains((*calls)[len(*calls)-1], "policy drop") {
		t.Fatal(err, *calls)
	}
}

func TestExtraPackages(t *testing.T) {
	h, _ := host(t, map[string]string{extraFile: "# drivers\nnvidia-open # card\n"}, map[string]string{"system-update status --json": `{"running":{"kernel":"7"}}`})
	p := updates{h}
	if err := apply(t, p, Request{Section: "extra", Action: "add", Values: Values{"name": "openvpn"}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "extra", Key: "nvidia-open", Action: "remove"}); err != nil || h.read(extraFile) != "# drivers\nopenvpn\n" {
		t.Fatalf("%v %q", err, h.read(extraFile))
	}
	for _, name := range []string{"openvpn", "--overwrite", "a b"} {
		if err := apply(t, p, Request{Section: "extra", Action: "add", Values: Values{"name": name}}); err == nil {
			t.Error("accepted", name)
		}
	}
}

func TestSandboxes(t *testing.T) {
	status := `{"name":"web","app":{"title":"The Web"},"permissions":{"network":"offline","audio":true,"folders":[{"source":"/home/me/Pictures","target":"/mnt/Pictures"}]}}`
	answers := map[string]string{"system-sandbox list": "web abc\n", "system-sandbox status web": status + "\nNo running managed processes.\n"}
	h, calls := host(t, nil, answers)
	p := apps{h}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v := sections[0].Records[0].Values; v["sound"] != On || v["screen"] != Off || v["running"] != Off || v["folders"] != "/home/me/Pictures (read only)" {
		t.Fatal(v)
	}
	if r := sections[0].Records[0]; r.Title != "The Web" || r.Key != "web" {
		t.Fatal(r)
	}
	change := Request{Section: "access", Key: "web", Values: Values{"network": "internet", "sound": Off, "screen": On}}
	if err = apply(t, p, change); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"network web internet", "revoke web audio", "grant web wayland"} {
		if !slices.Contains(*calls, "system-sandbox --yes "+want) {
			t.Error(want, *calls)
		}
	}
	answers["system-sandbox status web"] = status + "\nsystem-sandbox-web.service\n"
	if err = apply(t, p, change); err == nil {
		t.Error("changed the access of running apps")
	}
	for want, values := range map[string]Values{
		"add gimp":                          {"name": "gimp"},
		"add gimp --access none":            {"name": "gimp", "screen": Off},
		"add gimp --access screen,pictures": {"name": "gimp", "screen": On, "graphics": Off, "pictures": On},
	} {
		if err = apply(t, p, Request{Section: "install", Action: "add", Values: values}); err != nil || (*calls)[len(*calls)-1] != "system-sandbox --yes "+want {
			t.Error(want, err, (*calls)[len(*calls)-1])
		}
	}
	add, _ := sections[1].Action("", "add")
	if screen, _ := FindField(add.Fields, "screen"); screen.Start(nil) != On || screen.Start(Values{"screen": Off}) != Off {
		t.Error("the screen is not proposed")
	}
}

func TestSystemSandboxes(t *testing.T) {
	status := `{"name":"mail","system":true,"app":{"title":"Mail"},"permissions":{"network":"internet"}}`
	answers := map[string]string{"system-sandbox list": "mail system\n", "system-sandbox status mail": status + "\nNo running managed processes.\n",
		"system-sandbox apps": "gimp\tGIMP\tthe screen\nmusic\tMusic\tthe screen\tsystem\n"}
	h, _ := host(t, nil, answers)
	sections, err := apps{h}.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := sections[1].Records[0]
	if r.Values["system"] != On {
		t.Fatal(r.Values)
	}
	for _, a := range r.Actions {
		if a.ID == "install" || a.ID == "uninstall" || a.ID == "update" {
			t.Error("a system app offers", a.ID)
		}
	}
	music, ok := sections[1].Action("", addApp+"music")
	gimp, _ := sections[1].Action("", addApp+"gimp")
	if !ok || music.Title != "Give Music a sandbox" || strings.Contains(music.Confirm, "Arch") || !strings.Contains(gimp.Confirm, "from Arch") {
		t.Fatal(music, gimp)
	}
}

func TestLook(t *testing.T) {
	h, _ := host(t, map[string]string{systemGTK: "[Settings]\ngtk-application-prefer-dark-theme=1\n"}, nil)
	p := look{h: h, style: true, config: "/home/a/.config"}
	sections, err := p.Read(ctx)
	if err != nil || sections[0].Records[0].Values["style"] != "dark" {
		t.Fatal("not the system's dark:", sections, err)
	}
	if err = h.write(p.gtkFile("3.0"), "# mine\n[Settings]\ngtk-font-name=Sans 11\n", 0o644); err != nil {
		t.Fatal(err)
	}
	if err = apply(t, p, Request{Section: "style", Values: Values{"style": "light"}}); err != nil {
		t.Fatal(err)
	}
	three, four := h.read(p.gtkFile("3.0")), h.read(p.gtkFile("4.0"))
	if !strings.Contains(three, "gtk-font-name=Sans 11") || iniValue(three, "gtk-application-prefer-dark-theme") != "0" ||
		iniValue(three, "gtk-theme-name") != "Adwaita" || iniValue(four, "gtk-application-prefer-dark-theme") != "0" || strings.Contains(four, "theme-name") {
		t.Fatalf("written:\n%s\n%s", three, four)
	}
	if sections, _ = p.Read(ctx); sections[0].Records[0].Values["style"] != "light" {
		t.Fatal("the person's choice is not read first")
	}
	if err = h.write(p.gtkFile("3.0"), withValues(three, [][2]string{{"gtk-theme-name", "Mine"}}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = apply(t, p, Request{Section: "style", Values: Values{"style": "dark"}}); err != nil {
		t.Fatal(err)
	}
	if three = h.read(p.gtkFile("3.0")); iniValue(three, "gtk-theme-name") != "Mine" || iniValue(three, "gtk-application-prefer-dark-theme") != "1" ||
		strings.Count(three, "gtk-theme-name") != 1 {
		t.Fatalf("replaced a chosen theme:\n%s", three)
	}
	if apply(t, p, Request{Section: "style", Values: Values{"style": "grey"}}) == nil {
		t.Fatal("a style that is not there was taken")
	}
}

// The effects of a desktop that has them are set with the rest of its settings, and keep
// what else was set.
func TestEffects(t *testing.T) {
	d, s := desk(t)
	p := look{h: s.h, d: d}
	sections, err := p.Read(ctx)
	if err != nil || len(sections) != 4 || sections[0].ID != "effects" || sections[1].ID != "colours" || sections[2].ID != "wallpaper" || sections[3].ID != "night" {
		t.Fatal(sections, err)
	}
	if v := sections[0].Records[0].Values; v["fade"] != On || v["turn"] != "slide" || v["wobbly"] != Off {
		t.Fatal("not the desktop's usual effects:", v)
	}
	if err = apply(t, s, Request{Section: "lock", Values: Values{"lock_after": "5", "dark_after": "30"}}); err != nil {
		t.Fatal(err)
	}
	if err = apply(t, p, Request{Section: "effects", Values: Values{"fade": Off, "turn": "cube", "wobbly": On}}); err != nil {
		t.Fatal(err)
	}
	want := effects{Cube: true, Wobbly: true}
	if d.saved.Effects == nil || *d.saved.Effects != want || d.saved.Idle == nil || d.saved.Idle.Lock != 5 {
		t.Fatalf("shown %+v", d.saved)
	}
	if sections, _ = p.Read(ctx); sections[0].Records[0].Values["turn"] != "cube" {
		t.Fatal("not kept:", sections[0].Records[0].Values)
	}
	if err = apply(t, p, Request{Section: "effects", Values: Values{"fade": On, "turn": "cube-up", "wobbly": Off}}); err != nil {
		t.Fatal(err)
	}
	if want = (effects{Fade: true, Cube: true, Vertical: true}); *d.saved.Effects != want {
		t.Fatalf("shown %+v", d.saved.Effects)
	}
	if sections, _ = p.Read(ctx); sections[0].Records[0].Values["turn"] != "cube-up" {
		t.Fatal("not kept:", sections[0].Records[0].Values)
	}
	if apply(t, p, Request{Section: "effects", Values: Values{"fade": On, "turn": "spin", "wobbly": Off}}) == nil {
		t.Fatal("a way to turn that is not there was taken")
	}
	if sections, _ = (look{h: s.h}).Read(ctx); len(sections) != 0 {
		t.Fatal("effects without a desktop:", sections)
	}
}

func TestSound(t *testing.T) {
	h, calls := host(t, nil, map[string]string{"pw-dump": `[
	{"id":30,"type":"PipeWire:Interface:Device","info":{"props":{"media.class":"Audio/Device","device.name":"alsa_card.pci","device.description":"Built-in Audio"},"params":{
	  "EnumProfile":[{"index":0,"name":"off","description":"Off","available":"yes"},{"index":1,"name":"stereo","description":"Stereo","available":"yes"},{"index":2,"name":"surround","description":"5.1","available":"no"}],
	  "Profile":[{"index":1,"name":"stereo"}],
	  "EnumRoute":[{"index":0,"direction":"Output","name":"speaker","description":"Speakers","available":"unknown","devices":[1]},
	    {"index":1,"direction":"Output","name":"headphones","description":"Headphones","available":"no","devices":[1]},
	    {"index":2,"direction":"Input","name":"mic","description":"Microphone","available":"yes","devices":[2]}],
	  "Route":[{"index":0,"direction":"Output","name":"speaker","device":1}]}}},
	{"id":40,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"speakers","node.description":"Speakers","device.id":30,"card.profile.device":1},
	  "params":{"Props":[{"mute":false,"channelVolumes":[0.064,0.166375]}]}}},
	{"id":42,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Source","node.name":"mic","node.description":"Microphone","device.id":30,"card.profile.device":2},
	  "params":{"Props":[{"channelVolumes":[1]}]}}},
	{"id":41,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Stream/Output/Audio","node.name":"a player","application.name":"Player","media.name":"Song"},
	  "params":{"Props":[{"channelVolumes":[1,1]}]}}},
	{"id":2,"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},
	  "metadata":[{"subject":0,"key":"default.audio.sink","type":"Spa:String:JSON","value":{"name":"speakers"}},
	    {"subject":41,"key":"target.object","type":"Spa:Id","value":"speakers"}]}]`})
	p := sound{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections) != 6 || sections[5].ID != "hearing" {
		t.Fatal(sections, err)
	}
	out := sections[0].Records[0]
	if v := out.Values; v["volume"] != "55" || v["balance"] != "27" || v["default"] != On || v["port"] != "speaker" || v["profile"] != "stereo" {
		t.Fatal(v)
	}
	if len(out.Options["port"]) != 2 || out.Options["port"][1].Title != "Headphones (unplugged)" || len(out.Options["profile"]) != 2 {
		t.Fatal(out.Options)
	}
	mic := sections[1].Records[0]
	if !slices.Contains(mic.Lacks, "balance") || !slices.Contains(mic.Lacks, "port") || mic.Values["default"] != Off {
		t.Fatal(mic)
	}
	if app := sections[2].Records[0]; app.Title != "Player: Song" || app.Values["device"] != "speakers" {
		t.Fatal(app)
	}
	if err = apply(t, p, Request{Section: "outputs", Key: "speakers", Values: Values{"volume": "30", "mute": On, "balance": "0", "profile": "off", "port": "headphones"}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pw-cli set-param 40 Props { channelVolumes: [ 0.027, 0.027 ] }", "wpctl set-mute 40 1", "wpctl set-profile 30 0",
		"pw-cli set-param 30 Route { index: 1, device: 1, save: true }"} {
		if !slices.Contains(*calls, want) {
			t.Fatal(want, *calls)
		}
	}
	if err = apply(t, p, Request{Section: "inputs", Key: "mic", Values: Values{"default": On, "volume": "50"}}); err != nil ||
		!slices.Contains(*calls, "wpctl set-default 42") || !slices.Contains(*calls, "wpctl set-volume 42 50%") {
		t.Fatal(err, *calls)
	}
	if err = apply(t, p, Request{Section: "playing", Key: "41", Values: Values{"device": ""}}); err != nil ||
		!slices.Contains(*calls, `pw-metadata 41 target.object "" Spa:String:JSON`) {
		t.Fatal(err, *calls)
	}
	// A card set to Off keeps its place among the cards, to be set back there.
	if card := sections[4].Records; sections[4].ID != "cards" || len(card) != 1 || card[0].Key != "alsa_card.pci" || card[0].Title != "Built-in Audio" ||
		card[0].Values["profile"] != "stereo" || len(card[0].Options["profile"]) != 2 {
		t.Fatal(sections[4])
	}
	before := len(*calls)
	if err = apply(t, p, Request{Section: "cards", Key: "alsa_card.pci", Values: Values{"profile": "off"}}); err != nil ||
		!slices.Contains((*calls)[before:], "wpctl set-profile 30 0") {
		t.Fatal(err, *calls)
	}
	if err = apply(t, p, Request{Section: "outputs", Key: "speakers", Action: "test"}); err != nil || !strings.HasPrefix((*calls)[len(*calls)-1], "pw-play --target speakers ") {
		t.Fatal(err, *calls)
	}
}

func TestBalance(t *testing.T) {
	for _, b := range []int{-100, -40, 0, 27, 100} {
		ch := channels(80, b)
		if got := balance(ch[:]); got != b {
			t.Errorf("%d came back as %d", b, got)
		}
	}
	if w := testTone(); len(w) != 44+48000*4 || string(w[:4]) != "RIFF" {
		t.Fatal(len(w))
	}
}

func TestDisks(t *testing.T) {
	h, calls := host(t, nil, map[string]string{"lsblk --json --bytes --output NAME,PATH,TYPE,SIZE,FSUSED,FSAVAIL,FSTYPE,LABEL,MODEL,RM,HOTPLUG,MOUNTPOINTS": `{"blockdevices":[
		{"path":"/dev/sda","type":"disk","size":64000000000,"model":"Big","rm":false,"hotplug":false,"mountpoints":[null],"children":[{"path":"/dev/sda1","type":"part","size":1000,"fstype":"ext4","fsavail":500,"mountpoints":["/home","/"]}]},
		{"path":"/dev/sdb","type":"disk","size":8000000000,"model":"Stick","rm":true,"hotplug":true,"mountpoints":[null],"children":[{"path":"/dev/sdb1","type":"part","size":1000,"fstype":"vfat","label":"PHOTOS","mountpoints":[null]}]}]}`})
	p := disks{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections[0].Records) != 2 {
		t.Fatal(sections, err)
	}
	fixed, stick := sections[1].Records[0], sections[1].Records[1]
	if len(fixed.Actions) != 0 || fixed.Values["place"] != "/" || stick.Title != "PHOTOS (/dev/sdb1)" {
		t.Fatal(fixed, stick)
	}
	if stick.Actions[0].ID != "open" || stick.Values["label"] != "PHOTOS" {
		t.Fatal(stick)
	}
	me, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	if err = apply(t, p, Request{Section: "volumes", Key: "/dev/sdb1", Action: "open"}); err != nil {
		t.Fatal(err)
	}
	want := "mount -t vfat -o nosuid,nodev,relatime,uid=" + me.Uid + ",gid=" + me.Gid + ",dmask=0077,fmask=0177,utf8,shortname=mixed,flush -- /dev/sdb1 /run/media/" + me.Username + "/PHOTOS"
	if last := (*calls)[len(*calls)-1]; last != want {
		t.Fatal(last)
	}
	if info, err := os.Stat(h.path("/run/media/" + me.Username + "/PHOTOS")); err != nil || !info.IsDir() {
		t.Fatal(err)
	}
	if info, err := os.Stat(h.path("/run/media")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatal(info.Mode(), err)
	}
}

func TestVolumeFolderNames(t *testing.T) {
	for label, want := range map[string]string{"PHOTOS": "PHOTOS", " a/b ": "a_b", "..": "sdb1", "": "sdb1", "x\nq": "x_q"} {
		if got := folderName(label, "/dev/sdb1"); got != want {
			t.Errorf("%q: %q", label, got)
		}
	}
	if _, kind := mountOptions("crypto_LUKS", "1", "1"); kind != "" {
		t.Fatal(kind)
	}
}

func TestServices(t *testing.T) {
	h, calls := host(t, nil, map[string]string{
		"systemctl list-unit-files --type=service --output=json":  `[{"unit_file":"cups.service","state":"enabled"},{"unit_file":"systemd-networkd.service","state":"enabled"},{"unit_file":"x.service","state":"static"},{"unit_file":"foo@.service","state":"disabled"}]`,
		"systemctl list-units --type=service --output=json --all": `[{"unit":"cups.service","active":"active","description":"Printing"}]`})
	p := services{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections[0].Records) != 1 || sections[0].Records[0].Values["state"] != "running" {
		t.Fatal(sections, err)
	}
	if err = apply(t, p, Request{Section: "services", Key: "cups.service", Action: "log"}); err != nil || (*calls)[len(*calls)-1] != "journalctl --unit=cups.service --lines=300 --no-pager --output=short-iso --quiet" {
		t.Fatal(err, *calls)
	}
	if err = apply(t, p, Request{Section: "services", Key: "cups.service", Values: Values{"start": Off}}); err != nil || (*calls)[len(*calls)-1] != "systemctl disable -- cups.service" {
		t.Fatal(err, *calls)
	}
	// One's own: added, changed, removed; a command without its full path is refused.
	for _, v := range []Values{{"name": "web", "command": "python3 -m http.server", "user": "root"}, {"name": "Web!", "command": "/usr/bin/true", "user": "root"}} {
		if err = apply(t, p, Request{Section: "own", Action: "add", Values: v}); err == nil {
			t.Error("accepted", v)
		}
	}
	if err = apply(t, p, Request{Section: "own", Action: "add", Values: Values{"name": "web", "command": "/usr/bin/python3 -m http.server", "user": "root"}}); err != nil {
		t.Fatal(err)
	}
	unit := h.read("etc/systemd/system/system-config-own-web.service")
	if !strings.Contains(unit, "ExecStart=/usr/bin/python3 -m http.server\n") || strings.Contains(unit, "User=") || (*calls)[len(*calls)-1] != "systemctl enable --now system-config-own-web.service" {
		t.Fatal(unit, *calls)
	}
	sections, _ = p.Read(ctx)
	if r := sections[1].Records; len(r) != 1 || r[0].Key != "web" || r[0].Values["command"] != "/usr/bin/python3 -m http.server" {
		t.Fatal(r)
	}
	if err = apply(t, p, Request{Section: "own", Key: "web", Action: "remove"}); err != nil || h.exists("etc/systemd/system/system-config-own-web.service") {
		t.Fatal(err)
	}
}

func TestPower(t *testing.T) {
	h, calls := host(t, map[string]string{"sys/class/power_supply/BAT0/type": "Battery\n", "sys/class/power_supply/BAT0/capacity": "80\n", "sys/class/power_supply/BAT0/status": "Charging\n",
		"sys/class/power_supply/BAT0/energy_full": "45000000", "sys/class/power_supply/BAT0/energy_full_design": "50000000", "sys/class/power_supply/BAT0/model_name": "5B10",
		"sys/class/power_supply/BAT0/charge_control_end_threshold": "100", "sys/class/power_supply/BAT0/charge_control_start_threshold": "0",
		"sys/class/power_supply/hidpp_battery_0/type": "Battery", "sys/class/power_supply/hidpp_battery_0/scope": "Device",
		"sys/class/power_supply/hidpp_battery_0/model_name": "MX Mouse", "sys/class/power_supply/hidpp_battery_0/capacity_level": "Normal",
		"sys/class/backlight/x/brightness": "500\n", "sys/class/backlight/x/max_brightness": "1000\n"}, nil)
	p := power{h: h}
	sections, _ := p.Read(ctx)
	if len(sections) != 4 || sections[3].Records[0].Values["brightness"] != "50" {
		t.Fatal(sections)
	}
	own, mouse := sections[1].Records[0], sections[1].Records[1]
	if own.Values["level"] != "80%" || own.Values["health"] != "90%" || own.Values["kind"] != "This machine" || mouse.Title != "MX Mouse" || mouse.Values["level"] != "Normal" {
		t.Fatal(own, mouse)
	}
	if v := sections[2].Records[0].Values; v["on"] != Off || v["stop"] != "80" {
		t.Fatal(v)
	}
	if err := apply(t, p, Request{Section: "protection", Values: Values{"on": On, "stop": "60", "start": "70"}}); err == nil {
		t.Fatal("took a start above the stop")
	}
	if err := apply(t, p, Request{Section: "protection", Values: Values{"on": On, "stop": "80", "start": "75"}}); err != nil ||
		h.read("sys/class/power_supply/BAT0/charge_control_end_threshold") != "80" || !strings.Contains(h.read(batteryFile), "charge_control_start_threshold - - - - 75") {
		t.Fatal(err, h.read(batteryFile))
	}
	if err := apply(t, p, Request{Section: "protection", Values: Values{"on": Off, "stop": "80", "start": "75"}}); err != nil ||
		h.read("sys/class/power_supply/BAT0/charge_control_end_threshold") != "100" || h.exists(batteryFile) {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "screen", Values: Values{"brightness": "20"}}); err != nil || h.read("sys/class/backlight/x/brightness") != "200\n" && h.read("sys/class/backlight/x/brightness") != "200" {
		t.Fatal(err, h.read("sys/class/backlight/x/brightness"))
	}
	for _, c := range []struct{ action, want string }{{"brighter", "250"}, {"darker", "200"}} {
		if err := apply(t, p, Request{Section: "screen", Action: c.action}); err != nil || strings.TrimSpace(h.read("sys/class/backlight/x/brightness")) != c.want {
			t.Fatal(c.action, err, h.read("sys/class/backlight/x/brightness"))
		}
	}
	if err := apply(t, p, Request{Section: "power", Values: Values{"lid": "ignore"}}); err != nil || !slices.Contains(*calls, "systemctl reload systemd-logind.service") {
		t.Fatal(err, *calls)
	}
	if sections, _ = p.Read(ctx); sections[0].Records[0].Values["lid"] != "ignore" || sections[0].Records[0].Values["button"] != "poweroff" {
		t.Fatal(sections[0].Records)
	}
}

func TestHibernation(t *testing.T) {
	answers := map[string]string{"system-update disk status --json": `{"encrypted":true,"hibernation":false,"hibernation_bytes":17179869184}`}
	h, calls := host(t, nil, answers)
	p := power{h, true}
	sections, err := p.Read(ctx)
	if err != nil || len(sections) != 3 || sections[1].Records[0].Values["on"] != Off || !strings.Contains(sections[1].Fields[0].Help, "16 GB") {
		t.Fatal(sections, err)
	}
	if _, offered := FindOption(sections[0].Fields[0].Options, "hibernate"); sections[0].Fields[0].ID != "lid" || offered {
		t.Fatal("the lid hibernates without room for it")
	}
	if err = apply(t, p, Request{Section: "hibernation", Values: Values{"on": On}}); err != nil || (*calls)[len(*calls)-1] != "system-update disk hibernation on" {
		t.Fatal(err, *calls)
	}
	answers["system-update disk status --json"] = `{"hibernation":true}`
	if err = apply(t, p, Request{Section: "power", Values: Values{"lid": "hibernate"}}); err != nil {
		t.Fatal(err)
	}
	if err = apply(t, p, Request{Section: "hibernation", Values: Values{"on": Off}}); err == nil {
		t.Fatal("took the room away that the lid uses")
	}
}

func TestEncryption(t *testing.T) {
	answers := map[string]string{"system-update disk status --json": `{"encrypted":false}`}
	h, calls := host(t, nil, answers)
	p := encryption{h}
	if sections, err := p.Read(ctx); err != nil || len(sections[0].Actions) != 0 {
		t.Fatal(sections, err)
	}
	answers["system-update disk status --json"] = `{"encrypted":true}`
	change := Request{Section: "disk", Action: "password", Values: Values{"old": "a", "new": "b", "again": "c"}}
	if err := apply(t, p, change); err == nil {
		t.Fatal("accepted passwords that differ")
	}
	change.Values["again"] = "b"
	if err := apply(t, p, change); err != nil || !strings.HasPrefix((*calls)[len(*calls)-1], "system-update disk password") {
		t.Fatal(err, *calls)
	}
}

// bus gives h a message bus with a service of the test's own on it.
func bus(t *testing.T, h *Host, name string) *dbus.Conn {
	b := dbustest.New(t)
	connect := func(ctx context.Context) (*dbus.Conn, error) { return dbus.Connect(ctx, b.Address()) }
	h.Connect = connect
	conn, err := connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err = conn.RequestName(ctx, name, 0); err != nil {
		t.Fatal(err)
	}
	return conn
}

func export(t *testing.T, c *dbus.Conn, path dbus.ObjectPath, i dbus.Interface) {
	t.Helper()
	if err := c.Export(path, i); err != nil {
		t.Fatal(err)
	}
}

func TestWifi(t *testing.T) {
	h, _ := host(t, map[string]string{"sys/class/net/wlan0/device/x": ""}, nil)
	service := bus(t, h, iwd)
	const device, home = dbus.ObjectPath("/w/0"), dbus.ObjectPath("/w/0/home")
	var connected atomic.Bool
	var agent atomic.Value
	export(t, service, "/", dbus.Interface{Name: "org.freedesktop.DBus.ObjectManager", Methods: map[string]any{"GetManagedObjects": func() objects {
		v := dbus.MakeVariant
		return objects{device: {iwd + ".Device": {"Powered": v(true)}, iwd + ".Station": {"State": v("disconnected")}},
			home: {iwd + ".Network": {"Name": v("Home"), "Type": v("psk"), "Connected": v(connected.Load())}},
			"/k": {iwd + ".KnownNetwork": {"Name": v("Café"), "Type": v("open")}}}
	}}})
	export(t, service, device, dbus.Interface{Name: iwd + ".Station", Methods: map[string]any{"GetOrderedNetworks": func() []seen { return []seen{{home, -5000}} }}})
	export(t, service, "/net/connman/iwd", dbus.Interface{Name: iwd + ".AgentManager", Methods: map[string]any{
		"RegisterAgent":   func(m *dbus.Message, _ dbus.ObjectPath) { agent.Store(m.Sender) },
		"UnregisterAgent": func(dbus.ObjectPath) { agent.Store("") }}})
	export(t, service, home, dbus.Interface{Name: iwd + ".Network", Methods: map[string]any{"Connect": func(ctx context.Context) error {
		var password string
		if err := service.Object(agent.Load().(string), agentPath).Call(ctx, iwd+".Agent.RequestPassphrase", home).Store(&password); err != nil {
			return &dbus.Error{Name: iwd + ".Aborted"}
		}
		if password != "right one" {
			return &dbus.Error{Name: iwd + ".Failed", Body: []any{"Operation failed"}}
		}
		connected.Store(true)
		return nil
	}}})
	p := network{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections) != 3 {
		t.Fatal(sections, err)
	}
	if r := sections[1].Records; len(r) != 2 || r[0].Values["signal"] != "strong" || r[1].Title != "Café" || r[1].Values["state"] != "saved, not in reach" {
		t.Fatal(r)
	}
	join := Request{Section: "wifi", Key: "Home", Action: "join", Values: Values{"password": "wrong one"}}
	var known *Error
	if err = apply(t, p, join); !errors.As(err, &known) || known.Field != "password" || connected.Load() {
		t.Fatal("a wrong password", err)
	}
	join.Values["password"] = "right one"
	if err = apply(t, p, join); err != nil || !connected.Load() {
		t.Fatal(err)
	}
}

func TestBluetoothPairing(t *testing.T) {
	h, _ := host(t, map[string]string{"sys/class/bluetooth/x": ""}, nil)
	service := bus(t, h, bluez)
	const adapter, keyboard = dbus.ObjectPath("/b"), dbus.ObjectPath("/b/k")
	var agent atomic.Value
	var paired atomic.Bool
	export(t, service, "/", dbus.Interface{Name: "org.freedesktop.DBus.ObjectManager", Methods: map[string]any{"GetManagedObjects": func() objects {
		v := dbus.MakeVariant
		return objects{adapter: {bluez + ".Adapter1": {"Powered": v(true)}},
			keyboard: {bluez + ".Device1": {"Address": v("02:00:00:00:00:01"), "Alias": v("Keys"), "Paired": v(paired.Load())}}}
	}}})
	export(t, service, "/org/bluez", dbus.Interface{Name: bluez + ".AgentManager1", Methods: map[string]any{
		"RegisterAgent":   func(m *dbus.Message, _ dbus.ObjectPath, _ string) { agent.Store(m.Sender) },
		"UnregisterAgent": func(dbus.ObjectPath) {}}})
	export(t, service, keyboard, dbus.Interface{Name: bluez + ".Device1", Methods: map[string]any{
		"Pair": func(ctx context.Context) error {
			paired.Store(true)
			return service.Object(agent.Load().(string), agentPath).Call(ctx, bluez+".Agent1.DisplayPasskey", keyboard, uint32(42), uint16(0)).Err
		}, "Connect": func() {}}, Properties: map[string]dbus.Property{"Trusted": {Value: false, Writable: true}}})
	var out strings.Builder
	p := bluetooth{h}
	if _, err := p.Apply(ctx, Change{Request: Request{Section: "nearby", Key: "02:00:00:00:00:01", Action: "pair"}, Output: &out}); err != nil || !paired.Load() || !strings.Contains(out.String(), "000042") {
		t.Fatal(err, out.String())
	}
}

func TestEncryptedStick(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	h, calls := host(t, nil, map[string]string{
		"lsblk --json --bytes --output NAME,PATH,TYPE,SIZE,FSUSED,FSAVAIL,FSTYPE,LABEL,MODEL,RM,HOTPLUG,MOUNTPOINTS": `{"blockdevices":[
		{"path":"/dev/sdc","type":"disk","size":8000000000,"model":"Stick","rm":true,"hotplug":true,"mountpoints":[null],"children":[{"path":"/dev/sdc1","type":"part","size":1000,"fstype":"crypto_LUKS","mountpoints":[null]}]}]}`,
		"lsblk --noheadings --nodeps --pairs --output FSTYPE,LABEL -- /dev/mapper/media-sdc1": `FSTYPE="vfat" LABEL="SECRET"`,
	})
	p := disks{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections[1].Records) != 1 {
		t.Fatal(sections, err)
	}
	locked := sections[1].Records[0]
	if len(locked.Actions) != 1 || locked.Actions[0].ID != "unlock" || locked.Actions[0].Fields[0].Kind != Secret {
		t.Fatal(locked)
	}
	if err := apply(t, p, Request{Section: "volumes", Key: "/dev/sdc1", Action: "unlock", Values: Values{"passphrase": "open sesame"}}); err != nil {
		t.Fatal(err)
	}
	want := []string{"cryptsetup open --type luks --key-file=- -- /dev/sdc1 media-sdc1 open sesame",
		"mount -t vfat -o nosuid,nodev,relatime,uid=" + me.Uid + ",gid=" + me.Gid + ",dmask=0077,fmask=0177,utf8,shortname=mixed,flush -- /dev/mapper/media-sdc1 /run/media/" + me.Username + "/SECRET"}
	for _, w := range want {
		if !slices.Contains(*calls, w) {
			t.Fatal(w, *calls)
		}
	}
	undo, err := p.Apply(ctx, Change{Request: Request{Section: "volumes", Key: "/dev/mapper/media-sdc1", Action: "close"}, Before: Values{"place": "/run/media/" + me.Username + "/SECRET"}})
	if err != nil || undo != nil || (*calls)[len(*calls)-1] != "cryptsetup close -- media-sdc1" {
		t.Fatal(undo, err, *calls)
	}

	// A wrong passphrase is said plainly, and nothing is opened.
	run := h.Run
	h.Run = func(ctx context.Context, input, name string, args ...string) (string, error) {
		if name == "cryptsetup" {
			return "", errors.New("cryptsetup: No key available with this passphrase.")
		}
		return run(ctx, input, name, args...)
	}
	*calls = nil
	err = apply(t, p, Request{Section: "volumes", Key: "/dev/sdc1", Action: "unlock", Values: Values{"passphrase": "wrong"}})
	if err == nil || !strings.Contains(err.Error(), "does not unlock") || slices.ContainsFunc(*calls, func(c string) bool { return strings.HasPrefix(c, "mount") }) {
		t.Fatal(err, *calls)
	}
}

// The wallpaper is a picture that came with the system, one of the person's, or a plain
// colour; the desktop's own until one is chosen.
func TestWallpaper(t *testing.T) {
	d, s := desk(t)
	p := look{h: s.h, d: d}
	for _, f := range []string{"/usr/share/backgrounds/clinux/default.png", "/usr/share/backgrounds/clinux/sea-at-night.jpg", "/home/a/Pictures/me.png"} {
		if err := s.h.write(f, "picture", 0o644); err != nil {
			t.Fatal(err)
		}
	}
	section := func() Section {
		sections, err := p.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range sections {
			if x.ID == "wallpaper" {
				return x
			}
		}
		t.Fatal("no wallpaper:", sections)
		return Section{}
	}
	w := section()
	if v := w.Records[0].Values["picture"]; v != "usual" {
		t.Fatal("not the desktop's own at first:", v)
	}
	var names []string
	for _, o := range w.Fields[0].Options {
		names = append(names, o.Label())
	}
	if want := "The desktop's own|Clinux|Sea at night|A picture of yours|A plain colour"; strings.Join(names, "|") != want {
		t.Fatalf("pictures %q", names)
	}
	for _, c := range []struct {
		values Values
		want   wallpaper
	}{
		{Values{"picture": "/usr/share/backgrounds/clinux/sea-at-night.jpg"}, wallpaper{File: "/usr/share/backgrounds/clinux/sea-at-night.jpg"}},
		{Values{"picture": "own", "file": "/home/a/Pictures/me.png"}, wallpaper{File: "/home/a/Pictures/me.png"}},
		{Values{"picture": "plain", "color": "#1e2a38"}, wallpaper{Color: "#1e2a38"}},
	} {
		if err := apply(t, p, Request{Section: "wallpaper", Values: c.values}); err != nil {
			t.Fatal(c.values, err)
		}
		if d.saved.Wallpaper == nil || *d.saved.Wallpaper != c.want {
			t.Fatalf("shown %+v, want %+v", d.saved.Wallpaper, c.want)
		}
		if v := section().Records[0].Values; v["picture"] != c.values["picture"] {
			t.Fatalf("read back %v after %v", v, c.values)
		}
	}
	for _, bad := range []Values{{"picture": "own", "file": "me.png"}, {"picture": "own", "file": "/home/a/none.png"}, {"picture": "own", "file": "/etc/passwd"},
		{"picture": "plain", "color": "red"}, {"picture": "/etc/shadow"}} {
		if apply(t, p, Request{Section: "wallpaper", Values: bad}) == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if err := apply(t, p, Request{Section: "wallpaper", Values: Values{"picture": "usual"}}); err != nil || d.saved.Wallpaper != nil {
		t.Fatalf("the desktop's own again: %+v %v", d.saved.Wallpaper, err)
	}
}

// Fonts are kept in the look every goframework program follows, the rest of it kept.
func TestFonts(t *testing.T) {
	h, _ := host(t, map[string]string{"/home/a/.config/goframework-desktop-ui/look.json": `{"version": 2, "theme": "breeze6", "followDesktop": true}`},
		map[string]string{"fc-list : family": "DejaVu Sans,DejaVu Sans Book\nInter\nDejaVu Sans Mono\n", "fc-list :spacing=mono family": "DejaVu Sans Mono\n"})
	p := look{h: h, style: true, config: "/home/a/.config"}
	fonts := func() Values {
		sections, err := p.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sections {
			if s.ID == "fonts" {
				return s.Records[0].Values
			}
		}
		t.Fatal("no fonts")
		return nil
	}
	if v := fonts(); v["size"] != "1" || v["ui"] != "" || v["mono"] != "" {
		t.Fatal("not the theme's own at first:", v)
	}
	if err := apply(t, p, Request{Section: "fonts", Values: Values{"size": "1.25", "ui": "Inter", "mono": "DejaVu Sans Mono"}}); err != nil {
		t.Fatal(err)
	}
	file := h.read("/home/a/.config/goframework-desktop-ui/look.json")
	for _, want := range []string{`"textScale": 1.25`, `"fontUI": "Inter"`, `"fontMono": "DejaVu Sans Mono"`, `"theme": "breeze6"`, `"followDesktop": true`} {
		if !strings.Contains(file, want) {
			t.Fatalf("no %s in\n%s", want, file)
		}
	}
	if v := fonts(); v["size"] != "1.25" || v["ui"] != "Inter" || v["mono"] != "DejaVu Sans Mono" {
		t.Fatal("not read back:", v)
	}
	if apply(t, p, Request{Section: "fonts", Values: Values{"size": "1", "ui": "Comic Sans"}}) == nil {
		t.Fatal("a font that is not there was taken")
	}
	if err := apply(t, p, Request{Section: "fonts", Values: Values{"size": "1", "ui": "", "mono": ""}}); err != nil {
		t.Fatal(err)
	}
	if file = h.read("/home/a/.config/goframework-desktop-ui/look.json"); strings.Contains(file, "textScale") || strings.Contains(file, "fontUI") {
		t.Fatalf("the theme's own again still says\n%s", file)
	}
}

// Notifications: do not disturb, and apps silenced, in the file clinux's shell follows.
func TestNotices(t *testing.T) {
	h, _ := host(t, map[string]string{"/home/a/.config/clinux/notifications.json": `{"quiet": false, "seen": ["Mail", "Calendar"]}`}, nil)
	p := notices{h: h, config: "/home/a/.config"}
	sections, err := p.Read(ctx)
	if err != nil || len(sections[1].Records) != 2 || sections[1].Records[0].Key != "Calendar" || sections[1].Records[1].Values["show"] != On {
		t.Fatal(sections, err)
	}
	if err = apply(t, p, Request{Section: "quiet", Values: Values{"on": On}}); err != nil {
		t.Fatal(err)
	}
	if err = apply(t, p, Request{Section: "apps", Key: "Mail", Values: Values{"show": Off}}); err != nil {
		t.Fatal(err)
	}
	if n := p.prefs(); !n.Quiet || !slices.Equal(n.Silenced, []string{"Mail"}) || len(n.Seen) != 2 {
		t.Fatalf("%+v", n)
	}
	if err = apply(t, p, Request{Section: "apps", Key: "Mail", Values: Values{"show": On}}); err != nil || len(p.prefs().Silenced) != 0 {
		t.Fatal("not shown again:", p.prefs(), err)
	}
	if apply(t, p, Request{Section: "apps", Key: "Unknown", Values: Values{"show": Off}}) == nil {
		t.Fatal("an app never seen was taken")
	}
}

func TestAccess(t *testing.T) {
	h, _ := host(t, map[string]string{"/home/a/.config/goframework-desktop-ui/look.json": `{"theme": "breeze6", "textScale": 1.25}`}, nil)
	p := seeing{h: h, config: "/home/a/.config"}
	if err := apply(t, p, Request{Section: "seeing", Values: Values{"contrast": On, "motion": On}}); err != nil {
		t.Fatal(err)
	}
	if a := p.prefs(); !a.Contrast || !a.ReduceMotion {
		t.Fatalf("%+v", a)
	}
	l := look{h: h, config: "/home/a/.config"}.lookValues()
	if string(l["reduceMotion"]) != "true" || string(l["textScale"]) != "1.25" {
		t.Fatal("look:", l)
	}
	if err := apply(t, p, Request{Section: "seeing", Values: Values{"contrast": On, "motion": Off}}); err != nil {
		t.Fatal(err)
	}
	if l = (look{h: h, config: "/home/a/.config"}).lookValues(); l["reduceMotion"] != nil || string(l["textScale"]) != "1.25" {
		t.Fatal("look:", l)
	}
	sections, _ := p.Read(ctx)
	if v := sections[0].Records[0].Values; v["contrast"] != On || v["motion"] != Off {
		t.Fatal(v)
	}
}

func TestDefaults(t *testing.T) {
	h, calls := host(t, nil, map[string]string{
		"clinux-open mime query apps x-scheme-handler/https":    "firefox.desktop\tFirefox\nchromium.desktop\tChromium\n",
		"clinux-open mime query default x-scheme-handler/https": "firefox.desktop\n",
		"clinux-open mime query apps image/png":                 "viewer.desktop\tImage viewer\n",
		"clinux-open mime query default image/png":              "viewer.desktop\n",
	})
	p := defaults{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections[0].Fields) != 2 || sections[0].Fields[0].ID != "browser" || sections[0].Records[0].Values["browser"] != "firefox.desktop" {
		t.Fatal(sections, err)
	}
	*calls = nil
	if err = apply(t, p, Request{Section: "apps", Values: Values{"browser": "chromium.desktop", "pictures": "viewer.desktop"}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "clinux-open mime default chromium.desktop x-scheme-handler/https x-scheme-handler/http text/html") ||
		slices.ContainsFunc(*calls, func(c string) bool { return strings.Contains(c, "default viewer") }) {
		t.Fatal(*calls)
	}
	if apply(t, p, Request{Section: "apps", Values: Values{"browser": "gone.desktop"}}) == nil {
		t.Fatal("an app not installed was taken")
	}
}

func TestAtLogin(t *testing.T) {
	h, _ := host(t, map[string]string{
		"/etc/xdg/autostart/tray.desktop":      "[Desktop Entry]\nType=Application\nName=Tray\nExec=tray\n",
		"/home/a/.config/autostart/me.desktop": "[Desktop Entry]\nType=Application\nName=Mine\nExec=mine\n[Desktop Action x]\nExec=x\n",
	}, nil)
	p := atLogin{h: h, config: "/home/a/.config"}
	starts := func() map[string]string {
		sections, _ := p.Read(ctx)
		out := map[string]string{}
		for _, r := range sections[0].Records {
			out[r.Title] = r.Values["start"]
		}
		return out
	}
	if s := starts(); s["Tray"] != On || s["Mine"] != On || len(s) != 2 {
		t.Fatal(s)
	}
	for _, key := range []string{"tray.desktop", "me.desktop"} {
		if err := apply(t, p, Request{Section: "apps", Key: key, Values: Values{"start": Off}}); err != nil {
			t.Fatal(err)
		}
	}
	if s := starts(); s["Tray"] != Off || s["Mine"] != Off {
		t.Fatal(s)
	}
	if mine := h.read("/home/a/.config/autostart/me.desktop"); !strings.Contains(mine, "Exec=mine\nHidden=true\n[Desktop Action x]") {
		t.Fatalf("%q", mine)
	}
	for _, key := range []string{"tray.desktop", "me.desktop"} {
		if err := apply(t, p, Request{Section: "apps", Key: key, Values: Values{"start": On}}); err != nil {
			t.Fatal(err)
		}
	}
	if s := starts(); s["Tray"] != On || s["Mine"] != On || h.exists("/home/a/.config/autostart/tray.desktop") {
		t.Fatal(s)
	}
	if h.read("/home/a/.config/autostart/me.desktop") != "[Desktop Entry]\nType=Application\nName=Mine\nExec=mine\n[Desktop Action x]\nExec=x\n" {
		t.Fatal(h.read("/home/a/.config/autostart/me.desktop"))
	}
}

func TestProxy(t *testing.T) {
	h, _ := host(t, nil, nil)
	p := proxy{h}
	if err := apply(t, p, Request{Section: "proxy", Values: Values{"on": On, "address": "http://proxy.example.org:3128", "except": "localhost .example.org"}}); err != nil {
		t.Fatal(err)
	}
	text := h.read(proxyFile)
	if !strings.Contains(text, "https_proxy=http://proxy.example.org:3128\n") || !strings.Contains(text, "NO_PROXY=localhost,.example.org\n") {
		t.Fatal(text)
	}
	if v := p.values(); v["on"] != On || v["except"] != "localhost .example.org" {
		t.Fatal(v)
	}
	for _, bad := range []string{"proxy:3128", "http://a b", "ftp://x:1", "http://x/$HOME"} {
		if apply(t, p, Request{Section: "proxy", Values: Values{"on": On, "address": bad}}) == nil {
			t.Fatal("taken:", bad)
		}
	}
	if err := apply(t, p, Request{Section: "proxy", Values: Values{"on": Off}}); err != nil || p.values()["on"] != Off {
		t.Fatal(err, h.read(proxyFile))
	}
}

func TestNightLight(t *testing.T) {
	d, s := desk(t)
	p := look{h: s.h, d: d}
	nightNow := func() Values {
		sections, _ := p.Read(ctx)
		for _, x := range sections {
			if x.ID == "night" {
				return x.Records[0].Values
			}
		}
		t.Fatal("no night light:", sections)
		return nil
	}
	if v := nightNow(); v["on"] != Off || v["from"] != "20:00" {
		t.Fatal(v)
	}
	if err := apply(t, p, Request{Section: "night", Values: Values{"on": On, "warmth": "2700", "when": "evening", "from": "21:30", "to": "06:00"}}); err != nil {
		t.Fatal(err)
	}
	if n := d.saved.Night; n == nil || *n != (night{Warmth: 2700, From: "21:30", To: "06:00"}) {
		t.Fatalf("%+v", d.saved.Night)
	}
	if v := nightNow(); v["on"] != On || v["warmth"] != "2700" || v["from"] != "21:30" {
		t.Fatal(v)
	}
	if err := apply(t, p, Request{Section: "night", Values: Values{"on": On, "warmth": "3400", "when": "always"}}); err != nil || d.saved.Night.From != "" {
		t.Fatal(err, d.saved.Night)
	}
	for _, bad := range []Values{{"on": On, "warmth": "100", "when": "always"}, {"on": On, "warmth": "3400", "when": "evening", "from": "9pm", "to": "06:00"},
		{"on": On, "warmth": "3400", "when": "evening", "from": "06:00", "to": "06:00"}} {
		if apply(t, p, Request{Section: "night", Values: bad}) == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if err := apply(t, p, Request{Section: "night", Values: Values{"on": Off}}); err != nil || d.saved.Night != nil {
		t.Fatal("not off:", err, d.saved.Night)
	}
}

func TestAccent(t *testing.T) {
	h, _ := host(t, map[string]string{"/home/a/.config/clinux/appearance.json": `{"other": 1}`}, nil)
	p := look{h: h, accent: true, config: "/home/a/.config"}
	if v := p.accentSection().Records[0].Values["color"]; v != "" {
		t.Fatal(v)
	}
	if err := apply(t, p, Request{Section: "accent", Values: Values{"color": "#3a944a"}}); err != nil {
		t.Fatal(err)
	}
	if a := p.appearance(); string(a["accent"]) != `"#3a944a"` || string(a["other"]) != "1" {
		t.Fatal(a)
	}
	if apply(t, p, Request{Section: "accent", Values: Values{"color": "#123456"}}) == nil {
		t.Fatal("a colour not offered was taken")
	}
	if err := apply(t, p, Request{Section: "accent", Values: Values{"color": ""}}); err != nil || p.appearance()["accent"] != nil {
		t.Fatal(err, p.appearance())
	}
}

func TestBluetoothDevices(t *testing.T) {
	h, _ := host(t, map[string]string{"sys/class/bluetooth/x": ""}, nil)
	service := bus(t, h, bluez)
	const adapter, mouse = dbus.ObjectPath("/b"), dbus.ObjectPath("/b/m")
	var mu sync.Mutex
	set := map[string]any{}
	keep := func(name string, was any) dbus.Property {
		return dbus.Property{Value: was, Writable: true, OnSet: func(v dbus.Variant) error {
			mu.Lock()
			defer mu.Unlock()
			set[name] = v.Value()
			return nil
		}}
	}
	export(t, service, "/", dbus.Interface{Name: "org.freedesktop.DBus.ObjectManager", Methods: map[string]any{"GetManagedObjects": func() objects {
		v := dbus.MakeVariant
		mu.Lock()
		defer mu.Unlock()
		return objects{adapter: {bluez + ".Adapter1": {"Powered": v(true), "Alias": v("desk"), "Discoverable": v(false), "Address": v("02:00:00:00:00:00"), "Discovering": v(set["searching"] == true)}},
			mouse: {bluez + ".Device1": {"Address": v("02:00:00:00:00:02"), "Alias": v("Mouse"), "Icon": v("input-mouse"), "Paired": v(true),
				"Connected": v(true), "Trusted": v(true)}, bluez + ".Battery1": {"Percentage": v(byte(80))}},
			"/b/p": {bluez + ".Device1": {"Address": v("02:00:00:00:00:03"), "Alias": v("Phone"), "Icon": v("phone"), "RSSI": v(int16(-58))}}}
	}}})
	searching := func(on bool) func() {
		return func() { mu.Lock(); defer mu.Unlock(); set["searching"] = on }
	}
	export(t, service, adapter, dbus.Interface{Name: bluez + ".Adapter1", Properties: map[string]dbus.Property{"Alias": keep("adapter name", ""), "Discoverable": keep("visible", false)},
		Methods: map[string]any{"SetDiscoveryFilter": func(map[string]dbus.Variant) {}, "StartDiscovery": searching(true), "StopDiscovery": searching(false)}})
	export(t, service, mouse, dbus.Interface{Name: bluez + ".Device1", Properties: map[string]dbus.Property{"Alias": keep("name", ""), "Blocked": keep("blocked", false), "Trusted": keep("trusted", true)}})
	p := bluetooth{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections) != 3 || len(sections[1].Records) != 1 {
		t.Fatal(sections, err)
	}
	// Found and not paired: nearby, not among the machine's devices.
	if phone := sections[2].Records[0]; sections[2].ID != "nearby" || phone.Values["kind"] != "Phone" || phone.Values["signal"] != "Strong" || phone.Actions[0].ID != "pair" {
		t.Fatal(sections[2])
	}
	searchTime = 50 * time.Millisecond
	defer func() { searchTime = 2 * time.Minute }()
	if err = apply(t, p, Request{Section: "radio", Values: Values{"searching": On}}); err != nil {
		t.Fatal(err)
	}
	if sections, _ = p.Read(ctx); sections[0].Records[0].Values["searching"] != On {
		t.Fatal("not searching", sections[0])
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if sections, _ = p.Read(ctx); sections[0].Records[0].Values["searching"] == Off {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the search did not stop by itself")
		}
	}
	m := sections[1].Records[0]
	if v := m.Values; v["kind"] != "Mouse" || v["battery"] != "80%" || v["state"] != "Connected" || v["connects"] != "itself" || m.Title != "Mouse · 80%" {
		t.Fatal(m)
	}
	if err = apply(t, p, Request{Section: "devices", Key: m.Key, Values: Values{"name": "Desk mouse", "connects": "never"}}); err != nil {
		t.Fatal(err)
	}
	if err = apply(t, p, Request{Section: "radio", Values: Values{"name": "studio", "visible": On}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if set["name"] != "Desk mouse" || set["blocked"] != true || set["trusted"] != false || set["adapter name"] != "studio" || set["visible"] != true {
		t.Fatal(set)
	}
}

// One person may be signed in by itself; nobody, or a person who can not log in, is
// the choice of none.
func TestSignIn(t *testing.T) {
	h, _ := host(t, map[string]string{loginProgram: "",
		"etc/passwd": "ann:x:1000:1000::/home/ann:/bin/bash\nbob:x:1001:1001::/home/bob:/bin/bash\n",
		"etc/shadow": "ann:$y$abc:1::::::\nbob:!:1::::::\n"}, nil)
	p := users{h}
	sections, _ := p.Read(ctx)
	if len(sections) != 2 || sections[1].Records[0].Values["automatic"] != nobody || len(sections[1].Fields[0].Options) != 2 {
		t.Fatal(sections)
	}
	if err := apply(t, p, Request{Section: "signin", Values: Values{"automatic": "bob"}}); err == nil {
		t.Fatal("bob has no password, and was signed in by itself")
	}
	if err := apply(t, p, Request{Section: "signin", Values: Values{"automatic": "ann"}}); err != nil || h.read(automaticFile) != "ann\n" {
		t.Fatal(err, h.read(automaticFile))
	}
	if err := apply(t, p, Request{Section: "signin", Values: Values{"automatic": nobody}}); err != nil || h.exists(automaticFile) {
		t.Fatal(err)
	}
}

// Panel add-ons: those installed are listed, the person's own first, and turned on in
// the order chosen.
func TestApplets(t *testing.T) {
	h, _ := host(t, map[string]string{
		"/home/a/.local/share/clinux/applets/weather.json": `{"title":"Weather (mine)","command":["w"],"sandbox":"weather"}`,
		"usr/share/clinux/applets/weather.json":            `{"title":"Weather","command":["w"]}`,
		"usr/share/clinux/applets/clock.json":              `{"title":"A clock","about":"The time elsewhere","command":["c"],"place":"middle"}`,
		"usr/share/clinux/applets/broken.json":             `{"title":"Broken"}`,
		"/home/a/.config/clinux/applets.json":              `{"on":["clock"]}`,
	}, nil)
	p := applets{h: h, config: "/home/a/.config", data: "/home/a/.local/share"}
	sections, _ := p.Read(ctx)
	r := sections[0].Records
	if len(r) != 2 || r[0].Key != "clock" || r[0].Values["on"] != On || r[0].Values["place"] != "Beside the clock" ||
		r[1].Title != "Weather (mine)" || r[1].Values["sandbox"] != "Its sandbox, weather" {
		t.Fatal(r)
	}
	if err := apply(t, p, Request{Section: "applets", Key: "broken", Values: Values{"on": On}}); err == nil {
		t.Fatal("a broken add-on was turned on")
	}
	if err := apply(t, p, Request{Section: "applets", Key: "weather", Values: Values{"on": On}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "applets", Key: "clock", Values: Values{"on": Off}}); err != nil {
		t.Fatal(err)
	}
	if got := p.prefs().On; !slices.Equal(got, []string{"weather"}) {
		t.Fatal(got)
	}
}

// The panel: its edge, and its parts turned off and on, in the file clinux's shell follows.
func TestPanel(t *testing.T) {
	h, _ := host(t, nil, nil)
	p := panel{h: h, config: "/home/a/.config"}
	sections, _ := p.Read(ctx)
	if sections[0].Records[0].Values["edge"] != "top" || len(sections[1].Records) != len(panelParts) {
		t.Fatal(sections)
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"edge": "middle"}}); err == nil {
		t.Fatal("a panel in the middle")
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"edge": "left", "floating": On, "hide": Off}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "parts", Key: "clock", Values: Values{"shown": Off}}); err != nil {
		t.Fatal(err)
	}
	if got := p.prefs(); got.Edge != "left" || !got.Floating || !slices.Equal(got.Off, []string{"clock"}) {
		t.Fatal(got)
	}
}

// An experience sets the panel, keeping the apps pinned, and the desktop's frames, keys
// and arrangement, keeping the person's own shortcuts.
func TestExperience(t *testing.T) {
	h, _ := host(t, map[string]string{"/home/a/.config/clinux/panel.json": `{"pinned":["firefox"],"edge":"left"}`}, nil)
	d := &fakeDesktop{}
	p := experience{h: h, d: d, config: "/home/a/.config"}
	sections, _ := p.Read(ctx)
	if sections[0].Records[0].Values["now"] != "clinux" || len(sections[0].Fields[0].Options) != len(experiences) {
		t.Fatal(sections)
	}
	if err := apply(t, p, Request{Section: "experience", Values: Values{"now": "beos"}}); err == nil {
		t.Fatal("an experience that is not there")
	}
	if err := apply(t, p, Request{Section: "experience", Values: Values{"now": "familiar"}}); err != nil {
		t.Fatal(err)
	}
	pp := panel{h: h, config: "/home/a/.config"}.prefs()
	if pp.Edge != "bottom" || !slices.Equal(pp.Pinned, []string{"firefox"}) || pp.Experience != "familiar" {
		t.Fatalf("%+v", pp)
	}
	w, _ := h.wanted()
	if w.Frames == nil || w.Frames.Look != "fluent" || w.Keys == nil || w.Keys.Changed["Super+Alt+1"] != "Super+1" || w.Arrange != nil {
		t.Fatalf("%+v", w)
	}
	if err := apply(t, p, Request{Section: "experience", Values: Values{"now": "keyboard"}}); err != nil {
		t.Fatal(err)
	}
	if w, _ = h.wanted(); w.Frames != nil || w.Keys != nil || w.Arrange == nil || *w.Arrange != "tile" {
		t.Fatalf("%+v", w)
	}
}

// Widgets on the lock screen, turned off and on in the file clinux's lock screen reads;
// what else is in it stays.
func TestWidgets(t *testing.T) {
	h, _ := host(t, map[string]string{"/home/a/.config/clinux/widgets.json": `{"desktop":["clock"]}`}, nil)
	p := widgets{h: h, config: "/home/a/.config"}
	sections, _ := p.Read(ctx)
	if v := sections[1].Records[0].Values; v["media"] != On || v["battery"] != On {
		t.Fatal(v)
	}
	if err := apply(t, p, Request{Section: "lock", Values: Values{"media": "maybe"}}); err == nil {
		t.Fatal("a widget neither on nor off")
	}
	if err := apply(t, p, Request{Section: "lock", Values: Values{"media": Off}}); err != nil {
		t.Fatal(err)
	}
	if w := p.prefs(); !slices.Equal(w.LockOff, []string{"media"}) || !slices.Equal(w.Desktop, []string{"clock"}) {
		t.Fatal(w)
	}
	sections, _ = p.Read(ctx)
	if v := sections[1].Records[0].Values; v["media"] != Off || v["battery"] != On {
		t.Fatal(v)
	}
}

// Widgets on the desktop: the desktop's own and each applet installed, in the order they
// were turned on.
func TestDeskWidgets(t *testing.T) {
	h, _ := host(t, map[string]string{
		"/home/a/.config/clinux/widgets.json":              `{"desktop":["clock"],"lockOff":["battery"]}`,
		"/home/a/.local/share/clinux/applets/weather.json": `{"title":"Weather","command":["weather"]}`,
	}, nil)
	p := widgets{h: h, config: "/home/a/.config", data: "/home/a/.local/share"}
	sections, _ := p.Read(ctx)
	desk := sections[0]
	var keys []string
	for _, r := range desk.Records {
		keys = append(keys, r.Key)
	}
	if desk.ID != "desktop" || !slices.Equal(keys, []string{"clock", "calendar", "media", "applet.weather"}) {
		t.Fatal(desk.ID, keys)
	}
	if desk.Records[0].Values["on"] != On || desk.Records[1].Values["on"] != Off {
		t.Fatal(desk.Records)
	}
	if err := apply(t, p, Request{Section: "desktop", Key: "applet.gone", Values: Values{"on": On}}); err == nil {
		t.Fatal("an applet not installed")
	}
	if err := apply(t, p, Request{Section: "desktop", Key: "applet.weather", Values: Values{"on": On}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "desktop", Key: "calendar", Values: Values{"on": On}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "desktop", Key: "clock", Values: Values{"on": Off}}); err != nil {
		t.Fatal(err)
	}
	if w := p.prefs(); !slices.Equal(w.Desktop, []string{"applet.weather", "calendar"}) || !slices.Equal(w.LockOff, []string{"battery"}) {
		t.Fatal(w)
	}
}

// The dock: on at first at the left; its edge, hiding, size and parts in the file the
// shell follows; an experience sets it, keeping the size.
func TestDock(t *testing.T) {
	h, _ := host(t, nil, nil)
	p := dock{h: h, config: "/home/a/.config"}
	sections, _ := p.Read(ctx)
	if v := sections[0].Records[0].Values; v["on"] != On || v["edge"] != "left" || v["hide"] != "covered" || v["size"] != "48" {
		t.Fatal(v)
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"edge": "middle"}}); err == nil {
		t.Fatal("a dock in the middle")
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"on": On, "edge": "bottom", "hide": "never", "size": "64"}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "parts", Key: "trash", Values: Values{"shown": Off}}); err != nil {
		t.Fatal(err)
	}
	if dp := p.prefs(); dp.Edge != "bottom" || dp.Hide != "never" || dp.Size != 64 || !slices.Equal(dp.Parts, []string{"trash"}) || dp.Off {
		t.Fatal(dp)
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"spaces": "this"}}); err != nil || p.prefs().Spaces != "this" {
		t.Fatal("only this workspace", err, p.prefs())
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"spaces": "some"}}); err == nil {
		t.Fatal("some workspaces")
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"glow": On, "tint": "grey"}}); err != nil || !p.prefs().Looks.Glow || p.prefs().Looks.Tint != "grey" {
		t.Fatal("the looks", err, p.prefs().Looks)
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"tint": "pink"}}); err == nil {
		t.Fatal("pink")
	}
	groups := `[{"name":"Group","apps":["mail"]}]`
	dp := p.prefs()
	dp.Groups = json.RawMessage(groups)
	if err := p.write(dp); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "buttons", Values: Values{"middle": "close", "wheel": "none"}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "buttons", Values: Values{"shift": "fly"}}); err == nil {
		t.Fatal("Shift flies")
	}
	if b := p.prefs().Buttons; b["middle"] != "close" || b["wheel"] != "none" || len(b) != 2 {
		t.Fatal(b)
	}
	if string(p.prefs().Groups) == "" || !strings.Contains(string(p.prefs().Groups), `"mail"`) {
		t.Fatal("the dock's groups are lost", string(p.prefs().Groups))
	}
	sections, _ = p.Read(ctx)
	if v := sections[1].Records[0].Values; sections[1].ID != "buttons" || v["middle"] != "close" || v["click"] != "auto" {
		t.Fatal(sections[1])
	}
	if err := apply(t, p, Request{Section: "buttons", Values: Values{"middle": "new", "wheel": "cycle"}}); err != nil || p.prefs().Buttons != nil {
		t.Fatal("back as at first", err, p.prefs().Buttons)
	}
	e := experience{h: h, config: "/home/a/.config"}
	if err := apply(t, e, Request{Section: "experience", Values: Values{"now": "familiar"}}); err != nil {
		t.Fatal(err)
	}
	if dp := p.prefs(); !dp.Off || dp.Size != 64 {
		t.Fatal("Familiar has no dock", dp)
	}
	if pp := (panel{h: h, config: "/home/a/.config"}).prefs(); !slices.Contains(pp.Order, "clock") {
		t.Fatal("Familiar's clock is not at the end", pp.Order)
	}
	if err := apply(t, e, Request{Section: "experience", Values: Values{"now": "studio"}}); err != nil {
		t.Fatal(err)
	}
	if dp := p.prefs(); dp.Off || dp.Edge != "bottom" || !dp.Magnify {
		t.Fatal("Studio's dock", dp)
	}
	if err := apply(t, p, Request{Section: "where", Values: Values{"bar": On}}); err != nil {
		t.Fatal(err)
	}
	if !p.prefs().Bar {
		t.Error("the apps on the panel too, not kept")
	}
}
