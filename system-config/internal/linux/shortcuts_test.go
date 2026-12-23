package linux

import (
	"context"
	"slices"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

// keying is a desktop with two shortcuts, which refuses two things on the same keys,
// as the desktop does.
type keying struct{ *fakeDesktop }

var cameWith = []binding{{Name: "Super+e", Title: "Files", Group: "Apps"}, {Name: "Super+q", Title: "Close", Group: "Windows"}}

func (k keying) shortcuts(context.Context) ([]binding, error) {
	out := slices.Clone(cameWith)
	for i := range out {
		out[i].Keys = out[i].Name
		if k.saved.Keys != nil {
			if v, ok := k.saved.Keys.Changed[out[i].Name]; ok {
				out[i].Keys = v
			}
		}
	}
	return out, nil
}

func (k keying) show(ctx context.Context, all, now wanted, replace bool) error {
	if all.Keys != nil {
		taken := map[string]string{}
		for _, b := range cameWith {
			keys := b.Name
			if v, ok := all.Keys.Changed[b.Name]; ok {
				keys = v
			}
			for _, one := range strings.Split(keys, ",") {
				if one = strings.TrimSpace(one); one == "" {
				} else if other, ok := taken[one]; ok {
					return Errorf("", "the desktop refused this: %s is %s already; give one of them other keys", one, other)
				} else {
					taken[one] = b.Title
				}
			}
		}
	}
	return k.fakeDesktop.show(ctx, all, now, replace)
}

func TestShortcuts(t *testing.T) {
	d, s := desk(t)
	p := shortcuts{h: s.h, d: keying{d}}
	read := func() []Section {
		t.Helper()
		sections, err := p.Read(ctx)
		if err != nil || len(sections) != 2 {
			t.Fatal(sections, err)
		}
		return sections
	}
	files, _ := read()[0].Record("Super+e")
	if files.Title != "Files" || files.Values["keys"] != "Super+e" || files.Values["came"] != "Super+e" {
		t.Fatalf("files is %+v", files)
	}
	if err := apply(t, p, Request{Section: "keys", Key: "Super+e", Values: Values{"group": "Apps", "keys": "Super+x", "came": "Super+e"}}); err != nil {
		t.Fatal(err)
	}
	if files, _ = read()[0].Record("Super+e"); files.Values["keys"] != "Super+x" {
		t.Fatal("not changed:", files)
	}
	err := apply(t, p, Request{Section: "keys", Key: "Super+q", Values: Values{"group": "Windows", "keys": "Super+x", "came": "Super+q"}})
	if e, ok := err.(*Error); !ok || e.Field != "keys" || !strings.Contains(e.Message, "Super+x is Files already") {
		t.Fatalf("a clash gives %v", err)
	}
	if d.saved.Keys == nil || d.saved.Keys.Changed["Super+q"] != "" || len(d.saved.Keys.Changed) != 1 {
		t.Fatalf("the clash is kept: %+v", d.saved.Keys)
	}

	// Their own.
	if err := apply(t, p, Request{Section: "own", Action: "add", Values: Values{"title": "Notes", "keys": "Super+n", "command": `editor '/home/me/my notes.txt'`}}); err != nil {
		t.Fatal(err)
	}
	notes, ok := read()[1].Record("Notes")
	if !ok || notes.Values["command"] != `editor '/home/me/my notes.txt'` {
		t.Fatal("not added:", read()[1])
	}
	if c := d.saved.Keys.Own[0].Command; !slices.Equal(c, []string{"editor", "/home/me/my notes.txt"}) {
		t.Fatalf("the command is %q", c)
	}
	if apply(t, p, Request{Section: "own", Action: "add", Values: Values{"title": "Notes", "keys": "Super+m", "command": "x"}}) == nil {
		t.Error("two called Notes")
	}
	if err := apply(t, p, Request{Section: "own", Key: "Notes", Action: "remove"}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "keys", Action: "defaults"}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Keys != nil {
		t.Errorf("all as they came, yet saved: %+v", d.saved.Keys)
	}
	// A desktop that can not change them has no such page.
	if sections, _ := (shortcuts{h: s.h, d: d}).Read(ctx); sections != nil {
		t.Error("shortcuts without a desktop that has them:", sections)
	}
}

func TestSplitCommand(t *testing.T) {
	for line, want := range map[string][]string{
		`firefox --private-window`: {"firefox", "--private-window"},
		`a "b c" d\ e 'f\g'`:       {"a", "b c", "d e", `f\g`},
		`  x  ''  `:                {"x", ""},
	} {
		got, err := splitCommand(line)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q %v", line, got, err)
		}
		if again, _ := splitCommand(joinCommand(got)); !slices.Equal(again, got) {
			t.Errorf("%s: written back as %s", line, joinCommand(got))
		}
	}
	for _, bad := range []string{``, `   `, `a "b`, `a\`} {
		if _, err := splitCommand(bad); err == nil {
			t.Errorf("%q is taken", bad)
		}
	}
}

func TestTypingHelp(t *testing.T) {
	d, s := desk(t)
	p := pointer{h: s.h, d: d}
	if err := apply(t, p, Request{Section: "typing", Values: Values{"sticky": On, "slow": Off, "slow_for": "300", "bounce": On, "bounce_for": "700"}}); err != nil {
		t.Fatal(err)
	}
	if i := d.in; !i.StickyKeys || i.SlowKeys != 0 || i.BounceKeys != 700 {
		t.Fatalf("shown %+v", i)
	}
	sections, _ := p.Read(ctx)
	typing, ok := Area{Sections: sections}.Section("typing")
	if !ok {
		t.Fatal("no typing section")
	}
	if v := typing.Records[0].Values; v["sticky"] != On || v["slow"] != Off || v["slow_for"] != "300" || v["bounce_for"] != "700" {
		t.Errorf("read back as %v", v)
	}
}

func TestPrivacy(t *testing.T) {
	status := `{"name":"web","app":{"title":"The Web"},"permissions":{"network":"internet","microphone":true,"folders":[{"source":"/home/me/Downloads","target":"/home/sandbox/Downloads","write":true}]}}`
	answers := map[string]string{"system-sandbox list": "web abc\n", "system-sandbox status web": status + "\nNo running managed processes.\n"}
	h, calls := host(t, nil, answers)
	p := apps{h}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	area := Area{Sections: sections}
	mic, _ := area.Section("privacy-microphone")
	camera, _ := area.Section("privacy-camera")
	files, _ := area.Section("privacy-files")
	if len(mic.Records) != 1 || mic.Records[0].Values["allowed"] != On || camera.Records[0].Values["allowed"] != Off {
		t.Fatal(mic, camera)
	}
	if v := files.Records[0].Values["folders"]; v != "/home/me/Downloads" {
		t.Error("folders:", v)
	}
	if _, ok := files.Action("web", "share"); !ok {
		t.Error("no folder can be shared from Privacy")
	}
	if err := apply(t, p, Request{Section: "privacy-camera", Key: "web", Values: Values{"allowed": On, "running": Off}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "privacy-microphone", Key: "web", Values: Values{"allowed": Off, "running": Off}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"grant web camera", "revoke web microphone"} {
		if !slices.Contains(*calls, "system-sandbox --yes "+want) {
			t.Error(want, *calls)
		}
	}
	answers["system-sandbox status web"] = status + "\nsystem-sandbox-web.service\n"
	if apply(t, p, Request{Section: "privacy-camera", Key: "web", Values: Values{"allowed": Off, "running": On}}) == nil {
		t.Error("changed the access of running apps")
	}
}

func TestHealth(t *testing.T) {
	h, calls := host(t, map[string]string{
		"sys/class/power_supply/BAT0/type":               "Battery\n",
		"sys/class/power_supply/BAT0/energy_full":        "30000000\n",
		"sys/class/power_supply/BAT0/energy_full_design": "50000000\n",
		"sys/class/thermal/thermal_zone0/temp":           "47000\n",
		"sys/class/thermal/thermal_zone0/type":           "x86_pkg_temp\n",
		"proc/meminfo":                                   "MemTotal:       16000000 kB\nMemAvailable:   12000000 kB\n",
		"proc/uptime":                                    "93784.5 100.0\n",
	}, map[string]string{
		"systemctl list-units --state=failed --output=json":                             `[{"unit":"cups.service"}]`,
		"df --block-size=1 --output=size,avail /":                                       "   1B-blocks      Avail\n100000000000 5000000000\n",
		"journalctl --priority=err --boot --output=cat --quiet --no-pager --lines=1000": "one\ntwo\n",
	})
	p := health{h}
	sections, err := p.Read(ctx)
	if err != nil || len(sections) != 1 {
		t.Fatal(sections, err)
	}
	v := sections[0].Records[0].Values
	for field, want := range map[string]string{
		"summary":  "3 things need a look",
		"services": "Needs a look: 1 stopped by a failure: cups",
		"disk":     "Needs a look: 4.7 GiB free of 93.1 GiB (95% used)",
		"errors":   "2 since it started",
		"battery":  "Needs a look: Holds 60% of what it held new",
		"warmth":   "47 °C at its warmest (x86_pkg_temp)",
		"memory":   "3.8 GiB in use of 15.3 GiB",
		"running":  "For 1 day, 2 hours",
	} {
		if v[field] != want {
			t.Errorf("%s: %q, not %q", field, v[field], want)
		}
	}
	if err := apply(t, p, Request{Section: "health", Action: "errors"}); err != nil {
		t.Fatal(err)
	}
	if last := (*calls)[len(*calls)-1]; last != "journalctl --priority=err --boot --lines=300 --no-pager --output=short-iso --quiet" {
		t.Error(last)
	}
}

func TestCleanup(t *testing.T) {
	h, calls := host(t, map[string]string{
		"var/cache/pacman/pkg/a-1.pkg.tar.zst": strings.Repeat("x", 3000),
		"var/log/journal/m/system.journal":     strings.Repeat("x", 2048),
	}, nil)
	p := cleanup{h}
	sections, _ := p.Read(ctx)
	packages, _ := sections[0].Record("packages")
	crashes, _ := sections[0].Record("crashes")
	if packages.Values["size"] != "2.9 KiB" || len(packages.Actions) != 1 || len(crashes.Actions) != 0 {
		t.Fatal(sections[0].Records)
	}
	if err := apply(t, p, Request{Section: "machine", Key: "packages", Action: "clean"}); err != nil {
		t.Fatal(err)
	}
	if h.exists("var/cache/pacman/pkg/a-1.pkg.tar.zst") || !h.exists("var/cache/pacman/pkg") {
		t.Error("the cache is not emptied, or is gone")
	}
	if err := apply(t, p, Request{Section: "machine", Key: "journal", Action: "clean"}); err != nil || (*calls)[len(*calls)-1] != "journalctl --vacuum-size=100M" {
		t.Error(err, *calls)
	}

	h.write("home/a/.local/share/Trash/files/old.txt", "gone", 0o644)
	h.write("home/a/.local/share/Trash/info/old.txt.trashinfo", "[Trash Info]", 0o644)
	yours := space{h: h, data: "/home/a/.local/share", home: "/home/a"}
	if err := apply(t, yours, Request{Section: "yours", Key: "trash", Action: "clean"}); err != nil {
		t.Fatal(err)
	}
	if h.exists("home/a/.local/share/Trash/files/old.txt") || !h.exists("home/a/.local/share/Trash/files") {
		t.Error("the Trash is not emptied as it should be")
	}
}

// A machine with Secure Boot off, a TPM 2.0, no encryption, a firewall on and one
// person signed in by itself.
func TestSecurity(t *testing.T) {
	h, _ := host(t, map[string]string{
		secureBootVar:                    "\x06\x00\x00\x00\x00",
		setupModeVar:                     "\x06\x00\x00\x00\x01",
		tpmDevice + "/tpm_version_major": "2\n",
		automaticFile:                    "ann\n",
		loginProgram:                     "",
	}, map[string]string{diskTool + " disk status --json": `{"encrypted":false}`})
	sections, err := deviceSecurity{h}.Read(ctx)
	if err != nil || len(sections) != 1 {
		t.Fatal(sections, err)
	}
	v := sections[0].Records[0].Values
	for field, want := range map[string]string{
		"summary":  "3 things could protect it better",
		"boot":     "Weaker: Secure Boot is off, and the firmware waits for keys: Disk encryption can enrol them",
		"tpm":      "Version 2.0",
		"disk":     "Weaker: Not encrypted: anyone who takes the disk can read it. It is chosen when installing",
		"firewall": "On",
		"signin":   "Weaker: ann is signed in by itself after each start, with no password",
	} {
		if v[field] != want {
			t.Errorf("%s: %q, want %q", field, v[field], want)
		}
	}
}
