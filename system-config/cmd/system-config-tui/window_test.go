package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/rpc"
	. "github.com/codemodify/alinux/system-config/settings"
	ui "goframework.io/terminal-ui"
	"goframework.io/terminal-ui/uitest"
)

// machine has a clock, and Wi-Fi networks.
type machine struct {
	mu     sync.Mutex
	clock  Values
	joined string
	guard  int
}

func (m *machine) About() Area {
	return Area{ID: "time", Title: "Date and time", Related: []Related{{ID: "time", Title: "Clock again"}}}
}
func (m *machine) Read(context.Context) ([]Section, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	zones := []string{"UTC"}
	for i := range 40 {
		zones = append(zones, fmt.Sprintf("Europe/City%02d", i))
	}
	zones = append(zones, "Europe/Paris")
	wifi := Section{ID: "wifi", Title: "Wi-Fi networks", List: true, Fields: []Field{{ID: "state", Title: "State", Kind: Text, ReadOnly: true}}}
	for _, n := range []string{"Home", "Evil\x1b[2J"} {
		state := ""
		if m.joined == n {
			state = "connected"
		}
		wifi.Records = append(wifi.Records, Record{Key: n, Title: n, Values: Values{"state": state}, Actions: []Action{
			{ID: "join", Title: "Connect", Fields: []Field{{ID: "password", Title: "Password", Kind: Secret, Required: true}}}}})
	}
	return []Section{{ID: "clock", Title: "Clock", KeepWithin: m.guard, Admin: true, Fields: []Field{{ID: "now", Title: "Now", Kind: Text, ReadOnly: true},
		{ID: "zone", Title: "Time zone", Kind: Choice, Required: true, Options: Options(zones...)}, {ID: "automatic", Title: "Automatic", Kind: Switch}},
		Records: []Record{{Values: maps.Clone(m.clock)}},
		Actions: []Action{{ID: "update", Title: "Update", Confirm: "Really update?", Long: true}}}, wifi, {ID: "keys", Title: "Keyboard", Fields: []Field{
		{ID: "repeat", Title: "Key repeat", Kind: Switch},
		{ID: "delay", Title: "Delay", Kind: Number, Unit: "ms", Min: 100, Max: 2000, Required: true, Beside: true},
		{ID: "try", Title: "Test area", Help: "Type here to test the settings", Kind: Try},
	}, Records: []Record{{Values: Values{"repeat": On, "delay": "600"}}}}, {ID: "mice", Title: "Mice", List: true, Pick: true, Fields: []Field{
		{ID: "connection", Title: "Connection", Kind: Text, ReadOnly: true},
		{ID: "speed", Title: "Pointer speed", Kind: Number, Min: -100, Max: 100, Required: true},
		{ID: "rotation", Title: "Angle", Kind: Number, Unit: "°", Min: 0, Max: 359, Required: true},
	}, Records: []Record{
		{Key: "a", Title: "Desk mouse", Values: Values{"connection": "USB", "speed": "-20", "rotation": "0"}, Defaults: Values{"speed": "0", "rotation": "0"}},
		{Key: "b", Title: "Travel mouse", Values: Values{"connection": "Bluetooth", "speed": "10"}, Lacks: []string{"rotation"}},
	}}, {ID: "playing", Title: "Apps playing", List: true, Each: true, Instant: true, Fields: []Field{
		{ID: "mute", Title: "Muted", Kind: Switch},
		{ID: "volume", Title: "Volume", Kind: Number, Unit: "%", Max: 150, Required: true, Slide: true},
		{ID: "out", Title: "Plays on", Kind: Choice, Required: true},
	}, Records: []Record{
		{Key: "1", Title: "Music player", Values: Values{"mute": Off, "volume": "80", "out": "hdmi"}, Options: map[string][]Option{"out": Titled("hdmi", "The screen's speakers", "jack", "Headphones")}},
		{Key: "2", Title: "Film player", Values: Values{"mute": Off, "volume": "45", "out": "usb"}, Options: map[string][]Option{"out": Titled("usb", "USB headset")},
			Actions: []Action{{ID: "test", Title: "Play a test sound"}}},
	}}}, nil
}
func (m *machine) Apply(_ context.Context, c Change) (*Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch c.Action {
	case "":
		maps.Copy(m.clock, c.Values)
	case "join":
		if c.Values["password"] != "right one" {
			return nil, Errorf("password", "could not connect")
		}
		m.joined = c.Key
	case "update":
		fmt.Fprintln(c.Output, "downloading things")
	}
	return nil, nil
}
func (m *machine) zone() string { m.mu.Lock(); defer m.mu.Unlock(); return m.clock["zone"] }

func start(t *testing.T, guard int, rows ...int) (*machine, *window, *uitest.Driver) {
	m := &machine{clock: Values{"now": "noon", "zone": "UTC", "automatic": On}, guard: guard}
	e, err := engine.New(t.TempDir(), m)
	if err != nil {
		t.Fatal(err)
	}
	w := newWindow()
	w.service = rpc.Local{Engine: e}
	d := uitest.NewDriver(t, uitest.Size(100, append(rows, 32)[0]), uitest.WithOptions(ui.Options{}))
	w.app = d.App
	w.start()
	d.Start(w.root)
	see(t, d, "Time zone", "UTC")
	return m, w, d
}

func see(t *testing.T, d *uitest.Driver, texts ...string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		d.Settle()
		screen := d.Screen()
		if !slices.ContainsFunc(texts, func(s string) bool { return !strings.Contains(screen, s) }) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the screen does not show %q:\n%s", texts, screen)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func gone(t *testing.T, d *uitest.Driver, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); strings.Contains(d.Screen(), text); d.Settle() {
		if time.Now().After(deadline) {
			t.Fatalf("the screen still shows %q:\n%s", text, d.Screen())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestChangeASettingByKeyboard(t *testing.T) {
	m, _, d := start(t, 0)
	d.Press("enter") // into the page: the time zone, shown as it is
	see(t, d, "Apply", "Reset")
	d.Press("enter") // the time zone's list
	see(t, d, "Type to search")
	d.Type("paris")
	gone(t, d, "City01")
	t.Log("\n" + d.Screen())
	d.Press("enter")
	see(t, d, "Europe/Paris", "Not applied: Date and time")
	if m.zone() != "UTC" {
		t.Fatal("applied before Apply:", m.zone())
	}
	d.Press("ctrl+s")
	gone(t, d, "Not applied")
	for deadline := time.Now().Add(10 * time.Second); m.zone() != "Europe/Paris"; time.Sleep(2 * time.Millisecond) {
		d.Settle()
		if time.Now().After(deadline) {
			t.Fatal(m.zone())
		}
	}
	t.Log("\n" + d.Screen())
	d.Press("f2")
	see(t, d, "Changes: Enter undoes one", "Time zone → Europe/Paris")
	d.Press("enter")
	see(t, d, "Undo this change?")
	d.Press("enter")
	gone(t, d, "Undo this change?")
	see(t, d, "Undone")
	if m.zone() != "UTC" {
		t.Fatal(m.zone())
	}
}

func TestRiskyChange(t *testing.T) {
	m, w, d := start(t, 30)
	change := func() {
		// The reversal before may still be finishing: then the change is refused, and
		// asked for again.
		for deadline := time.Now().Add(10 * time.Second); ; {
			w.apply(Request{Area: "time", Section: "clock", Values: Values{"zone": "Europe/Paris"}}, "Clock", false, nil)
			for d.Settle(); !strings.Contains(d.Screen(), "Keep this change?") && !strings.Contains(d.Screen(), "still running"); d.Settle() {
				if time.Now().After(deadline) {
					t.Fatalf("no answer to the change:\n%s", d.Screen())
				}
				time.Sleep(2 * time.Millisecond)
			}
			if strings.Contains(d.Screen(), "Keep this change?") {
				break
			}
			d.Press("enter")
			gone(t, d, "still running")
			time.Sleep(20 * time.Millisecond)
		}
		see(t, d, "Keep this change?", "reversed in")
	}
	change()
	t.Log("\n" + d.Screen())
	d.Press("escape")
	gone(t, d, "Keep this change?")
	see(t, d, "UTC")
	// The page showed UTC before the change too: wait for the change to be reversed.
	reversed := func() bool {
		_, pending, _ := w.service.History(context.Background())
		return m.zone() == "UTC" && pending == nil
	}
	for deadline := time.Now().Add(10 * time.Second); !reversed(); time.Sleep(2 * time.Millisecond) {
		d.Settle()
		if time.Now().After(deadline) {
			t.Fatal("not reversed:", m.zone())
		}
	}
	change()
	d.Press("enter") // Keep is the main answer
	gone(t, d, "Keep this change?")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		d.Settle()
		_, pending, _ := w.service.History(context.Background())
		if pending == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not kept", pending)
		}
	}
	if m.zone() != "Europe/Paris" {
		t.Fatal(m.zone())
	}
}

func TestWrongPasswordStaysInTheForm(t *testing.T) {
	m, w, d := start(t, 0)
	if strings.Contains(d.Screen(), "\x1b") {
		t.Fatal("a network's name acts on the terminal")
	}
	ui.NodeOf(w.app.Find("rows/wifi")).Focus()
	d.Press("enter")
	see(t, d, "Connect")
	d.Press("enter")
	see(t, d, "Password")
	d.Type("wrong")
	d.Press("enter")
	see(t, d, "Could not connect")
	t.Log("\n" + d.Screen())
	d.Press("ctrl+u")
	d.Type("right one")
	d.Press("enter")
	gone(t, d, "Could not connect")
	see(t, d, "connected")
	if m.joined != "Home" {
		t.Fatal(m.joined)
	}
}

func TestLongActionShowsItsOutput(t *testing.T) {
	_, w, d := start(t, 0)
	ui.NodeOf(w.app.Find("action/clock/update")).Focus()
	d.Press("enter")
	see(t, d, "Really update?")
	d.Press("tab", "enter")
	see(t, d, "downloading things", "Update: done")
	t.Log("\n" + d.Screen())
}

func TestAskingForThePassword(t *testing.T) {
	_, w, d := start(t, 0)
	got := make(chan string, 1)
	ask := func() {
		go func() {
			b, ok := w.askPassword(context.Background(), "Password for ann")
			got <- fmt.Sprintf("%s %t", b, ok)
		}()
		see(t, d, "Password for ann")
	}
	ask()
	d.Type("pw")
	if strings.Contains(d.Screen(), "pw") {
		t.Fatal("the password shows")
	}
	d.Press("enter")
	if s := <-got; s != "pw true" {
		t.Fatal(s)
	}
	gone(t, d, "Password for ann")
	ask()
	d.Press("escape")
	if s := <-got; s != " false" {
		t.Fatal(s)
	}
}

func TestChangesFromOutside(t *testing.T) {
	m, _, d := start(t, 0)
	m.mu.Lock()
	m.clock["now"] = "midnight"
	m.mu.Unlock()
	see(t, d, "midnight")
}

func TestKeyboardSection(t *testing.T) {
	_, _, d := start(t, 0)
	see(t, d, "Key repeat delay (ms)", "600", "Test area", "Type here to test the settings")
	t.Log("\n" + d.Screen())
}

func TestDevicesOneAfterAnother(t *testing.T) {
	_, _, d := start(t, 0)
	see(t, d, "Desk mouse", "Travel mouse", "Bluetooth", "Angle (°)", "Defaults")
	if strings.Count(d.Screen(), "Angle") != 1 {
		t.Fatal("a mouse without an angle shows one:\n" + d.Screen())
	}
}

func TestAppsOneAfterAnother(t *testing.T) {
	_, _, d := start(t, 0, 80)
	see(t, d, "Music player", "The screen's speakers", "Film player", "USB headset", "Play a test sound", "80%", "45%")
	if strings.Contains(d.Screen(), "Volume (%)") {
		t.Fatal("a slider's unit is said twice:\n" + d.Screen())
	}
	if typed([]Field{{ID: "mute", Kind: Switch}, {ID: "volume", Kind: Number}}, Values{"mute": On}) ||
		!typed([]Field{{ID: "mute", Kind: Switch}, {ID: "volume", Kind: Number}}, Values{"volume": "4"}) {
		t.Fatal("a switch waits, or a number half typed is taken")
	}
}

func TestAdminMarks(t *testing.T) {
	_, w, d := start(t, 0)
	see(t, d, "Changes here ask for an administrator's password")
	if note := adminNote(Section{Actions: []Action{{ID: "x", Admin: true}}}); note != "Some actions here ask for an administrator's password" {
		t.Fatal(note)
	}
	if note := adminNote(Section{Fields: []Field{{ID: "x"}}}); note != "" {
		t.Fatal(note)
	}
	w.approved = time.Now().Add(150 * time.Second)
	if s := w.approval(); s != "Approved for 3 more minutes" {
		t.Fatal(s)
	}
	w.approved = time.Now().Add(20 * time.Second)
	if s := w.approval(); s != "Approved for another minute" {
		t.Fatal(s)
	}
}

func TestLinks(t *testing.T) {
	_, w, d := start(t, 50)
	d.Wait(func() bool { return d.Find("related/time") != nil })
	w.app.Do(func() { ui.NodeOf(d.Find("related/time")).Focus() })
	see(t, d, "Related settings", "Clock again")
	d.Press("enter")
	// The page linked to opens at its top.
	d.Wait(func() bool { return w.scroll.Offset() == 0 })
	see(t, d, "Time zone")
	// A link naming a section brings it into view: the Wi-Fi networks' list.
	w.app.Do(func() { w.goTo("time", "wifi") })
	d.Wait(func() bool {
		f := w.app.Focused()
		return f != nil && strings.HasPrefix(ui.NodeOf(f).Name(), "rows/wifi")
	})
}

func TestReadSmall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "office.conf"), []byte("[Interface]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, err := readSmall("~/office.conf"); text != "[Interface]\n" || err != nil {
		t.Fatal(text, err)
	}
	if _, err := readSmall(filepath.Join(home, "none")); err == nil {
		t.Fatal("a missing file is read")
	}
}
