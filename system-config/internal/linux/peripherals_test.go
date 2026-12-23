package linux

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/codemodify/alinux/system-config/devices"
	. "github.com/codemodify/alinux/system-config/settings"
)

// fakeDevices is a desktop that sets each device: it says what the device files say.
type fakeDevices struct {
	all     []inputDevice
	changed int
}

func (f *fakeDevices) inputDevices(context.Context) ([]inputDevice, error) { return f.all, nil }
func (f *fakeDevices) devicesChanged(context.Context) error                { f.changed++; return nil }
func (f *fakeDevices) input(context.Context) (input, error) {
	return input{typing: []string{"us", "ru"}, known: []typed{{"us", "English (US)"}, {"ru", "Russian"}}}, nil
}
func (f *fakeDevices) screens(context.Context) ([]screen, error) {
	return []screen{{Name: "eDP-1"}, {Name: "HDMI-A-1", Model: "Big"}}, nil
}

func TestPeripherals(t *testing.T) {
	keyboard := "sys/class/input/event4/device/"
	pad := "sys/class/input/event5/device/"
	h, _ := host(t, map[string]string{
		keyboard + "name": "AT Translated Set 2 keyboard", keyboard + "id/bustype": "0011", keyboard + "capabilities/key": "fffffffffffffffe",
		keyboard + "capabilities/rel": "0", keyboard + "capabilities/abs": "0", keyboard + "properties": "0",
		pad + "name": "SYNA Touchpad", pad + "id/bustype": "0018", pad + "id/vendor": "06cb", pad + "id/product": "cd8c",
		pad + "capabilities/key": "6420 10000 0 0 0 0", pad + "capabilities/rel": "0", pad + "capabilities/abs": "3", pad + "properties": "5",
	}, nil)
	usual := map[string]string{"Enabled": "yes", "Speed": "0", "Flat": "no", "Natural": "yes", "Tap": "yes", "TapDrag": "yes", "TapLock": "no",
		"TapButtons": "lrm", "TypingOff": "yes", "ScrollMethod": "fingers", "ClickMethod": "areas", "ScrollSpeed": "1", "LeftHanded": "no", "MiddleClick": "no"}
	now := map[string]string{}
	for k, v := range usual {
		now[k] = v
	}
	now["Speed"] = "-20"
	f := &fakeDevices{all: []inputDevice{
		{Event: "event5", Name: "SYNA Touchpad", Kind: "touchpad", Bus: "i2c", Now: now, Usual: usual},
		{Event: "event7", Name: "ELAN Touchscreen", Kind: "touchscreen", Bus: "i2c", Now: map[string]string{"Enabled": "yes", "Screen": ""}, Usual: map[string]string{"Enabled": "yes", "Screen": ""}},
		{Event: "event9", Name: "USB Mouse", Kind: "mouse", Bus: "usb", Now: map[string]string{"Enabled": "yes", "Speed": "0"}, Usual: map[string]string{"Enabled": "yes", "Speed": "0"}},
		{Event: "event12", Name: "Wacom Pen", Kind: "tablet", Bus: "usb", Now: map[string]string{"Enabled": "yes", "Screen": "", "LeftHanded": "no", "PenPressure": "usual", "PenButton": "right", "PenButton2": "middle"},
			Usual: map[string]string{"Enabled": "yes", "Screen": "", "LeftHanded": "no", "PenPressure": "usual", "PenButton": "right", "PenButton2": "middle"}},
		{Event: "event11", Name: "Desk keyboard", Kind: "keyboard", Bus: "usb", Now: map[string]string{"Layout": "ru"}, Usual: map[string]string{"Layout": ""}},
	}}
	p := peripherals{h: h, desk: func() devicesDesktop { return f }, dir: t.TempDir()}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]Section{}
	for _, s := range sections {
		ids[s.ID] = s
	}
	k := ids["keyboards"]
	if len(k.Records) != 2 || k.Records[0].Values["connection"] != "Built in" || k.Records[0].Has("layout") || !k.Pick {
		t.Fatal("keyboards", k.Records)
	}
	// A keyboard types in a language of its own, one of those the desktop types in.
	desk := k.Records[1]
	if desk.Values["layout"] != "ru" || desk.Defaults["layout"] != "" || len(desk.Options["layout"]) != 3 || desk.Options["layout"][2].Title != "Russian" {
		t.Fatal("keyboard", desk)
	}
	m := ids["mice"]
	if !m.Pick || len(m.Records) != 1 || m.Records[0].Has("rotation") || !m.Records[0].Has("speed") || m.Records[0].Values["connection"] != "USB" {
		t.Fatal("mice", m.Records)
	}
	tp := ids["touchpads"].Records[0]
	if tp.Values["speed"] != "-20" || tp.Defaults["speed"] != "0" || tp.Values["accel"] != On || tp.Values["scroll_by"] != "fingers" || tp.Has("mouse_off") {
		t.Fatal("touchpad", tp)
	}
	if s := ids["controllers"]; len(s.Records) != 0 || s.None == "" {
		t.Fatal("controllers", s)
	}
	if err := apply(t, p, Request{Section: "touchpads", Key: tp.Key, Values: Values{"accel": Off, "two_tap": "lmr"}}); err != nil {
		t.Fatal(err)
	}
	files, _ := devices.ReadFiles(p.dir)
	if len(files) != 1 || files[0].Device["Flat"] != "yes" || files[0].Device["TapButtons"] != "lmr" || files[0].Device["Speed"] != "" ||
		files[0].Match["Kind"] != "touchpad" || files[0].Match["Vendor"] != "06cb" || f.changed != 1 {
		t.Fatal(files, f.changed)
	}
	touch := ids["touchscreens"].Records[0]
	if len(touch.Options["screen"]) != 3 || touch.Options["screen"][2].Title != "Big (HDMI-A-1)" {
		t.Fatal(touch)
	}
	if err := apply(t, p, Request{Section: "touchscreens", Key: touch.Key, Values: Values{"screen": "HDMI-A-1"}}); err != nil {
		t.Fatal(err)
	}
	if files, _ = devices.ReadFiles(p.dir); !slices.ContainsFunc(files, func(f devices.File) bool { return f.Device["Screen"] == "HDMI-A-1" }) {
		t.Fatal(files)
	}
	pen := ids["tablets"].Records[0]
	if pen.Values["pressure"] != "usual" || pen.Values["button2"] != "middle" || pen.Has("battery") {
		t.Fatal("tablet", pen)
	}
	if err := apply(t, p, Request{Section: "tablets", Key: pen.Key, Values: Values{"pressure": "soft", "button": "none"}}); err != nil {
		t.Fatal(err)
	}
	if files, _ = devices.ReadFiles(p.dir); !slices.ContainsFunc(files, func(f devices.File) bool {
		return f.Device["PenPressure"] == "soft" && f.Device["PenButton"] == "none" && f.Device["PenButton2"] == ""
	}) {
		t.Fatal(files)
	}
	if err := apply(t, p, Request{Section: "keyboards", Key: desk.Key, Values: Values{"layout": "us"}}); err != nil {
		t.Fatal(err)
	}
	if files, _ = devices.ReadFiles(p.dir); !slices.ContainsFunc(files, func(f devices.File) bool { return f.Device["Layout"] == "us" }) {
		t.Fatal(files)
	}
	if err := apply(t, p, Request{Section: "mice", Key: m.Records[0].Key, Values: Values{"rotation": "90"}}); err == nil {
		t.Fatal("a mouse without rotation was turned")
	}
}

func TestControllerTest(t *testing.T) {
	pad := "sys/class/input/event8/device/"
	var events bytes.Buffer
	for _, e := range [][3]int{{evKey, 0x130, 1}, {evKey, 0x130, 0}, {evAbs, 0, 1200}, {evAbs, 1, -300}} {
		events.Write(make([]byte, strconv.IntSize/8*2))
		binary.Write(&events, binary.NativeEndian, struct {
			Type, Code uint16
			Value      int32
		}{uint16(e[0]), uint16(e[1]), int32(e[2])})
	}
	h, _ := host(t, map[string]string{
		pad + "name": "Xbox Wireless Controller", pad + "id/bustype": "0005", pad + "id/vendor": "045e", pad + "id/product": "0b13",
		pad + "capabilities/key": "7fff000000000000 0 0 0 0", pad + "capabilities/rel": "0", pad + "capabilities/abs": "3003f", pad + "properties": "0",
		"dev/input/event8": events.String(), pad + "uniq": "AA:BB:CC:DD:EE:FF",
		"sys/class/power_supply/ps-controller-battery-aa:bb:cc:dd:ee:ff/scope":    "Device",
		"sys/class/power_supply/ps-controller-battery-aa:bb:cc:dd:ee:ff/capacity": "80",
		"sys/class/power_supply/ps-controller-battery-aa:bb:cc:dd:ee:ff/status":   "Charging",
		"sys/class/power_supply/BAT0/scope":                                       "", "sys/class/power_supply/BAT0/capacity": "50",
	}, nil)
	p := peripherals{h: h, desk: func() devicesDesktop { return nil }, dir: t.TempDir()}
	sections, _ := p.Read(ctx)
	i := slices.IndexFunc(sections, func(s Section) bool { return s.ID == "controllers" })
	if i < 0 || len(sections[i].Records) != 1 || len(sections[i].Records[0].Actions) != 1 {
		t.Fatal(sections)
	}
	if b := sections[i].Records[0].Values["battery"]; b != "80%, charging" {
		t.Fatalf("the controller's battery is %q", b)
	}
	var out strings.Builder
	key := sections[i].Records[0].Key
	if _, err := p.Apply(ctx, Change{Request: Request{Section: "controllers", Key: key, Action: "test"}, Output: &out}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Pressed: A", "Let go: A", "left stick x 1200, left stick y -300", "Done."} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, "\n", out.String())
		}
	}
}
