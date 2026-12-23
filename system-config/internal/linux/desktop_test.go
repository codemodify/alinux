package linux

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

// fakeDesktop shows whatever is asked.
type fakeDesktop struct {
	all   []screen
	in    input
	saved wanted
	shown []wanted
	fail  error
	// identified counts the times the screens showed their names.
	identified int
}

func (d *fakeDesktop) identify(context.Context) error { d.identified++; return nil }

func (d *fakeDesktop) screens(context.Context) ([]screen, error) { return slices.Clone(d.all), nil }
func (d *fakeDesktop) input(context.Context) (input, error)      { return d.in, nil }
func (d *fakeDesktop) idles() bool                               { return true }
func (d *fakeDesktop) animates() bool                            { return true }
func (d *fakeDesktop) draws() bool                               { return true }
func (d *fakeDesktop) show(_ context.Context, all, now wanted, _ bool) error {
	d.saved, d.shown = all, append(d.shown, now)
	if d.fail != nil && (now.Input != nil || now.Screens != nil) {
		return d.fail
	}
	for i, s := range d.all {
		if setup, ok := now.Screens[s.key()]; ok {
			d.all[i].screenSetup = setup
		}
	}
	if now.Input != nil {
		d.in = *now.Input
	}
	return nil
}

func desk(t *testing.T) (*fakeDesktop, screens) {
	h, _ := host(t, nil, nil)
	modes := []string{"1920x1080@60.00", "3840x2160@60.00", "1366x768@59.94"}
	d := &fakeDesktop{all: []screen{
		{Name: "eDP-1", Model: "Laptop", Modes: modes, screenSetup: screenSetup{On: true, Mode: modes[0], Scale: 1}},
		{Name: "DP-1", Model: "Desk", Modes: modes, screenSetup: screenSetup{On: true, Mode: modes[0], Scale: 1, X: 1920}},
		{Name: "DP-2", Model: "Far", Modes: modes, screenSetup: screenSetup{On: true, Mode: modes[0], Scale: 1, X: 3840}},
	}}
	return d, screens{h, d}
}

func (d *fakeDesktop) at(t *testing.T, want ...[2]int) {
	t.Helper()
	for i, s := range d.all {
		if [2]int{s.X, s.Y} != want[i] {
			t.Fatalf("%s is at %d,%d, not %v", s.Name, s.X, s.Y, want[i])
		}
	}
}

func TestScreensKeepTogether(t *testing.T) {
	d, p := desk(t)
	set := func(key string, v Values) {
		t.Helper()
		if err := apply(t, p, Request{Section: "screens", Key: key, Values: v}); err != nil {
			t.Fatal(err)
		}
	}
	sections, _ := p.Read(ctx)
	if v := sections[0].Records[1].Values; v["place"] != "left:DP-2" && v["place"] != "right:eDP-1" {
		t.Fatal(v)
	}
	if r := sections[0].Records[0]; !sections[0].Pick || r.Values["kind"] != "Built in" || len(r.Options["mode"]) == 0 || len(r.Options["scale"]) == 0 {
		t.Fatal(r)
	}
	// A bigger first screen pushes both others.
	set("eDP-1", Values{"mode": "3840x2160@60.00"})
	if d.all[1].X-d.all[0].X != 3840 || d.all[2].X-d.all[1].X != 1920 {
		t.Fatal(d.all)
	}
	set("eDP-1", Values{"scale": "200"})
	if d.all[1].X-d.all[0].X != 1920 {
		t.Fatal(d.all)
	}
	set("DP-2", Values{"place": "below:eDP-1", "rotation": "1"})
	if d.all[2].Y != d.all[0].Y+1080 || d.all[2].X != d.all[0].X {
		t.Fatal(d.all)
	}
	// Off and on again: it returns to its place.
	x := d.all[1].X
	set("DP-1", Values{"on": Off})
	set("DP-1", Values{"on": On})
	if d.all[1].X != x || len(d.saved.Screens) != 3 {
		t.Fatal(d.all, d.saved)
	}
}

func TestScreensArranged(t *testing.T) {
	d, p := desk(t)
	set := func(key string, v Values) error {
		t.Helper()
		return apply(t, p, Request{Section: "screens", Key: key, Values: v})
	}
	sections, _ := p.Read(ctx)
	s := sections[0]
	if !s.Arrange {
		t.Fatal("three screens are not arranged")
	}
	if v := s.Records[1].Values; v["x"] != "1920" || v["y"] != "0" || v["width"] != "1920" || v["height"] != "1080" || v["main"] != Off {
		t.Fatal(v)
	}
	if s.Records[0].Values["main"] != On {
		t.Fatal("the first screen is not the main one")
	}
	// Dropped nearly below the first: lined up under it.
	if err := set("DP-2", Values{"x": "30", "y": "1150"}); err != nil {
		t.Fatal(err)
	}
	d.at(t, [2]int{0, 0}, [2]int{1920, 0}, [2]int{0, 1080})
	// Dropped over another's edge: beside it, on the side it was nearest.
	if err := set("DP-2", Values{"x": "3500", "y": "100"}); err != nil {
		t.Fatal(err)
	}
	d.at(t, [2]int{0, 0}, [2]int{1920, 0}, [2]int{3840, 100})
	// Dropped far to the left: the corner of them all stays.
	if err := set("DP-2", Values{"x": "-5000", "y": "0"}); err != nil {
		t.Fatal(err)
	}
	d.at(t, [2]int{1920, 0}, [2]int{3840, 0}, [2]int{0, 0})
	if err := set("DP-1", Values{"main": On}); err != nil {
		t.Fatal(err)
	}
	if !d.all[1].Main || d.all[0].Main || d.all[2].Main {
		t.Fatal(d.all)
	}
	if err := set("DP-1", Values{"main": Off}); err == nil {
		t.Fatal("the main screen was made no screen's")
	}
	if err := apply(t, p, Request{Section: "screens", Action: "identify"}); err != nil || d.identified != 1 {
		t.Fatal(err, d.identified)
	}
}

func TestScreenRefusals(t *testing.T) {
	d, p := desk(t)
	for name, v := range map[string]Values{"place": {"place": "right:eDP-1"}, "scale": {"scale": "150", "mode": "1366x768@59.94"}} {
		err := apply(t, p, Request{Section: "screens", Key: "DP-2", Values: v})
		if err == nil || !strings.Contains(err.Error(), map[string]string{"place": "already there", "scale": "nearest"}[name]) {
			t.Fatal(name, err)
		}
	}
	d.all = d.all[:1]
	if err := apply(t, p, Request{Section: "screens", Key: "eDP-1", Values: Values{"on": Off}}); err == nil {
		t.Fatal("the only screen was turned off")
	}
	if len(d.shown) != 0 {
		t.Fatal("a refused change reached the desktop")
	}
}

func TestScales(t *testing.T) {
	var titles []string
	for _, s := range scales("1920x1080@60.00") {
		titles = append(titles, percent(s))
	}
	if got := strings.Join(titles, " "); got != "100 120 125 133 150 160 167 188 200" {
		t.Fatal(got)
	}
	if modeTitle("1920x1080@59.94") != "1920 × 1080, 59.94 Hz" || modeTitle("2560x1440@60.00") != "2560 × 1440, 60 Hz" {
		t.Fatal(modeTitle("1920x1080@59.94"), modeTitle("2560x1440@60.00"))
	}
}

func TestPointerSections(t *testing.T) {
	d, s := desk(t)
	p := pointer{s.h, d}
	d.in = input{RepeatRate: 25, RepeatDelay: 600, touchpad: true}
	// Mice and touchpads are set each by itself now, among the peripherals.
	if sections, _ := p.Read(ctx); len(sections) != 3 || sections[0].ID != "keys" || sections[1].ID != "typing" || sections[2].ID != "cursor" {
		t.Fatal(sections)
	}
	d.fail = os.ErrInvalid
	if err := apply(t, p, Request{Section: "keys", Values: Values{"delay": "300"}}); err == nil {
		t.Fatal("no error")
	}
	if d.saved.Input != nil && d.saved.Input.RepeatDelay == 300 {
		t.Fatal("what was refused is kept", d.saved.Input)
	}
}

const hyprMonitors = `[{"name":"Virtual-1","description":"Red \"Hat\" Monitor","width":1920,"height":1080,"refreshRate":59.99900,"x":0,"y":0,"scale":1.00,
	"transform":0,"disabled":false,"availableModes":["1920x1080@60.00Hz","1920x1080@50.00Hz","1280x800@74.99Hz","1280x800@74.99Hz"]}]`

func TestHyprland(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/config")
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "one")
	settleWait = 0
	answers := map[string]string{"hyprctl -j monitors all": hyprMonitors}
	h, calls := host(t, nil, answers)
	p := hyprland{h}
	all, err := p.screens(ctx)
	if err != nil || all[0].Mode != "1920x1080@60.00" || len(all[0].Modes) != 3 {
		t.Fatal(all, err)
	}
	line := `hl.monitor({ output = "desc:Red \034Hat\034 Monitor", disabled = false, mode = "1280x800@74.99", position = "0x0", scale = 1.000000, transform = 0 })`
	answers["hyprctl eval "+line] = "ok\n"
	area := screens{h, p}
	change := Request{Section: "screens", Key: "Virtual-1", Values: Values{"mode": "1280x800@74.99"}}
	if err = apply(t, area, change); err == nil || !strings.Contains(err.Error(), "did not accept") {
		t.Fatal(err)
	}
	file := filepath.Join(h.Root, "config/system-config/hyprland.lua")
	if text, _ := os.ReadFile(file); strings.Contains(string(text), "hl.monitor") {
		t.Fatal("a refused screen would be tried at the next start")
	}
	h.Run = func(_ context.Context, _, name string, args ...string) (string, error) {
		line := strings.Join(append([]string{name}, args...), " ")
		if strings.HasPrefix(line, "hyprctl eval") {
			answers["hyprctl -j monitors all"] = strings.NewReplacer(`"width":1920,"height":1080,"refreshRate":59.99900`, `"width":1280,"height":800,"refreshRate":74.99400`).Replace(hyprMonitors)
		}
		return answers[line], nil
	}
	if err = apply(t, area, change); err != nil {
		t.Fatal(err, *calls)
	}
	text, _ := os.ReadFile(file)
	if !strings.HasPrefix(string(text), "-- Written by system-config") || !strings.Contains(string(text), line) {
		t.Fatal(string(text))
	}
	if err = os.WriteFile(file, append(text, "-- mine\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = apply(t, area, Request{Section: "screens", Key: "Virtual-1", Values: Values{"mode": "1920x1080@50.00"}}); err == nil || !strings.Contains(err.Error(), "outside this tool") {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(file); !strings.HasSuffix(string(now), "-- mine\n") {
		t.Fatal("a hand edit was lost")
	}
}

func TestIdle(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/config")
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "one")
	shipped, err := os.ReadFile("../../share/hypridle.conf")
	if err != nil || !strings.HasSuffix(string(shipped), idleLines(usualIdle)) {
		t.Fatal("the shipped rules are not what is shown as set", err)
	}
	h, calls := host(t, map[string]string{"usr/bin/hypridle": ""}, map[string]string{"hyprctl -j monitors all": hyprMonitors})
	p := screens{h, hyprland{h}}
	if err = apply(t, p, Request{Section: "lock", Values: Values{"lock_after": "0", "dark_after": "2"}}); err != nil {
		t.Fatal(err)
	}
	text := h.read("config/system-config/hypridle.conf")
	if strings.Contains(text, "lock-session") || !strings.Contains(text, "timeout = 120\n") || !slices.Contains(*calls, "systemctl --user restart hypridle.service") {
		t.Fatal(text, *calls)
	}
	if h.exists("config/system-config/hyprland.lua") {
		t.Fatal("the screens were touched")
	}
	sections, err := p.Read(ctx)
	if v := sections[1].Records[0].Values; err != nil || v["lock_after"] != "0" || v["dark_after"] != "2" {
		t.Fatal(v, err)
	}
	// A restart that fails puts the old rules back.
	run := h.Run
	h.Run = func(ctx context.Context, input, name string, args ...string) (string, error) {
		if name == "systemctl" {
			return "", os.ErrInvalid
		}
		return run(ctx, input, name, args...)
	}
	if err = apply(t, p, Request{Section: "lock", Values: Values{"lock_after": "5"}}); err == nil || h.read("config/system-config/hypridle.conf") != text {
		t.Fatal("refused rules stay", err)
	}
}

// The pointer's size goes with the rest of the mouse's settings.
func TestPointerSize(t *testing.T) {
	d, s := desk(t)
	p := pointer{s.h, d}
	d.in = input{RepeatRate: 25, RepeatDelay: 600}
	if err := apply(t, p, Request{Section: "cursor", Values: Values{"size": "2"}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Input == nil || d.saved.Input.PointerSize != 2 || d.saved.Input.RepeatRate != 25 {
		t.Fatalf("shown %+v", d.saved.Input)
	}
	if apply(t, p, Request{Section: "cursor", Values: Values{"size": "9"}}) == nil {
		t.Fatal("a size that is not offered was taken")
	}
}

// The keyboard is set as KDE sets it: its kind, Num Lock, and the key repeat on one line.
func TestKeyboard(t *testing.T) {
	h, _ := host(t, map[string]string{"usr/share/X11/xkb/rules/base.lst": "! model\n  pc104           Generic 104-key PC\n  pc105           Generic 105-key PC\n\n! layout\n  us              English (US)\n"}, nil)
	d := &fakeDesktop{in: input{RepeatRate: 25, RepeatDelay: 600}}
	p := pointer{h, d}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sections, func(s Section) bool { return s.ID == "keys" })
	if i < 0 {
		t.Fatal("no keyboard")
	}
	keys := sections[i]
	var ids []string
	for _, f := range keys.Fields {
		ids = append(ids, f.ID)
	}
	if strings.Join(ids, " ") != "model numlock repeat delay rate try" {
		t.Fatal(ids)
	}
	if f, _ := FindField(keys.Fields, "delay"); !f.Beside || f.Unit != "ms" || f.Show("200") != "200 ms" {
		t.Fatal(f)
	}
	if f, _ := FindField(keys.Fields, "model"); len(f.Options) != 3 || keys.Records[0].Values["model"] != "" || keys.Records[0].Values["repeat"] != On {
		t.Fatal(f.Options, keys.Records[0].Values)
	}
	if err := apply(t, p, Request{Section: "keys", Values: Values{"model": "pc105", "repeat": Off, "delay": "200"}}); err != nil || d.in.Model != "pc105" || !d.in.NoRepeat || d.in.RepeatDelay != 200 || d.in.RepeatRate != 25 {
		t.Fatal(err, d.in)
	}
	if err := apply(t, p, Request{Section: "keys", Values: Values{"model": "nonesuch"}}); err == nil {
		t.Fatal("a keyboard that is not there")
	}
	// Num Lock as it was when the desktop ended, or on, or off.
	if err := apply(t, p, Request{Section: "keys", Values: Values{"numlock": "last"}}); err != nil || !d.in.NumLockLast {
		t.Fatal(err, d.in)
	}
	if sections, _ = p.Read(ctx); sections[i].Records[0].Values["numlock"] != "last" {
		t.Fatal(sections[i].Records[0].Values)
	}
	if err := apply(t, p, Request{Section: "keys", Values: Values{"numlock": On}}); err != nil || d.in.NumLockLast || !d.in.NumLock {
		t.Fatal(err, d.in)
	}
	if err := Check(keys.Fields, Values{"try": "typed"}, false); err == nil {
		t.Fatal("the test area was taken as a setting")
	}
}

func TestScreenSocket(t *testing.T) {
	for name, want := range map[string][2]string{"eDP-1": {"Built in", ""}, "HDMI-A-1": {"Plugged in", "HDMI"}, "DP-2": {"Plugged in", "DisplayPort"},
		"Virtual-1": {"Of this virtual machine", ""}} {
		if kind, connection := socket(name); kind != want[0] || connection != want[1] {
			t.Errorf("%s: %s, %s", name, kind, connection)
		}
	}
}
