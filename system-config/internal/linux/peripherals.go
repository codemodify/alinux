package linux

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/codemodify/alinux/system-config/devices"
	. "github.com/codemodify/alinux/system-config/settings"
)

// peripherals are the keyboards, mice, touchpads, touchscreens, drawing tablets and game
// controllers plugged in now, each with its own settings, as KDE has them: a device is
// chosen, and all it can do is shown. Its settings are a device file of the person's
// own, kept for when it comes again; the desktop reads it and says what each device can
// do and has. Without such a desktop the devices are only told of.
type peripherals struct {
	h *Host
	// desk is the desktop that sets each device, or nil for none.
	desk func() devicesDesktop
	dir  string // the person's device files
}

func newPeripherals(h *Host, d desktop) peripherals {
	home, _ := os.UserHomeDir()
	p := peripherals{h: h, dir: filepath.Join(home, devices.UserDir), desk: func() devicesDesktop { return nil }}
	if r, ok := d.(running); ok {
		p.desk = r.devices
	}
	return p
}

func (peripherals) About() Area {
	return Area{ID: "peripherals", Title: "Input devices", Help: "Keyboards, mice, touchpads, touchscreens, drawing tablets and game controllers"}
}

// How a field is kept in a device file.
const (
	asIs         = iota // the same value
	asSwitch            // yes or no
	asNotSwitch         // no or yes: the switch says the opposite of the key
	asButtonDrag        // a switch for ScrollMethod "button"; off is "none"
)

// knob is a setting of a device: its field, and the key of the device files it is.
type knob struct {
	field Field
	key   string
	as    int
}

var scrollSpeeds = Titled("0.1", "×0.1, slowest", "0.3", "×0.3", "0.5", "×0.5", "0.75", "×0.75", "1", "×1, usual", "1.5", "×1.5",
	"2", "×2", "3", "×3", "4", "×4", "5", "×5", "7", "×7", "9", "×9", "12", "×12", "15", "×15", "20", "×20, fastest")

var mainScreen = []Option{{Value: "", Title: "The main screen"}}

var penButtons = Titled("right", "Right-click", "middle", "Middle-click", "none", "Nothing")

var inUse = []Option{{Value: "", Title: "The language in use, which Super+Space changes"}}

var (
	knobEnabled = knob{Field{ID: "enabled", Title: "Enabled", Help: "Off, it does nothing", Kind: Switch}, "Enabled", asSwitch}
	knobLeft    = knob{Field{ID: "left", Title: "Left-handed", Help: "Swaps the left and right buttons", Kind: Switch}, "LeftHanded", asSwitch}
	knobMiddle  = knob{Field{ID: "middle", Title: "Press both buttons to middle-click", Help: "Clicks come a little later", Kind: Switch}, "MiddleClick", asSwitch}
	knobSpeed   = knob{Field{ID: "speed", Title: "Pointer speed", Help: "From -100, slow, to 100, fast", Kind: Number, Min: -100, Max: 100, Required: true, Slide: true}, "Speed", asIs}
	knobAccel   = knob{Field{ID: "accel", Title: "Pointer acceleration", Help: "A fast move goes further than a slow one of the same length", Kind: Switch}, "Flat", asNotSwitch}
	knobScroll  = knob{Field{ID: "scroll", Title: "Scrolling speed", Kind: Choice, Required: true, Options: scrollSpeeds}, "ScrollSpeed", asIs}
	knobScreen  = knob{Field{ID: "screen", Title: "Works on", Help: "The screen it points at, where there are more", Kind: Choice, Options: mainScreen}, "Screen", asIs}
	knobLayout  = knob{Field{ID: "layout", Title: "Types in", Help: "The language it always types in; languages are added under Language and keyboard", Kind: Choice, Options: inUse}, "Layout", asIs}
	knobNatural = knob{Field{ID: "natural", Title: "Invert scroll direction", Help: "The page follows the fingers, as on a phone", Kind: Switch}, "Natural", asSwitch}
)

// feel is a section of devices with settings, the kinds of device it has, and their
// settings in order.
type feel struct {
	section Section
	kinds   []string
	knobs   []knob
}

var feels = []feel{
	{Section{ID: "keyboards", Title: "Keyboards", None: "This machine has no keyboard. Connect one."}, []string{"keyboard"}, []knob{knobLayout}},
	{Section{ID: "mice", Title: "Mice", None: "This machine has no mouse. Connect one."}, []string{"mouse"}, []knob{
		knobEnabled, knobLeft, knobMiddle, knobSpeed, knobAccel, knobScroll, knobNatural,
		{Field{ID: "drag", Title: "Scroll while holding the middle button", Help: "Moving the mouse scrolls", Kind: Switch}, "ScrollMethod", asButtonDrag},
		{Field{ID: "rotation", Title: "Angle", Help: "Turns what the mouse moves, for one held at an angle", Kind: Number, Unit: "°", Min: 0, Max: 359, Required: true}, "Rotation", asIs},
	}},
	{Section{ID: "touchpads", Title: "Touchpads", None: "This machine has no touchpad."}, []string{"touchpad"}, []knob{
		knobEnabled,
		{Field{ID: "mouse_off", Title: "Off while a mouse is plugged in", Kind: Switch}, "MouseOff", asSwitch},
		{Field{ID: "typing_off", Title: "Off while typing", Kind: Switch}, "TypingOff", asSwitch},
		knobLeft, knobMiddle, knobSpeed, knobAccel, knobScroll,
		{Field{ID: "scroll_by", Title: "Scroll by", Kind: Choice, Required: true, Options: Titled("fingers", "Moving two fingers anywhere", "edge", "Moving one finger on the edge", "none", "Not at all")}, "ScrollMethod", asIs},
		knobNatural,
		{Field{ID: "click", Title: "Right-click by", Kind: Choice, Required: true, Options: Titled("areas", "Pressing the bottom-right corner", "fingers", "Pressing anywhere with two fingers", "none", "The buttons alone")}, "ClickMethod", asIs},
		{Field{ID: "tap", Title: "Tap to click", Kind: Switch}, "Tap", asSwitch},
		{Field{ID: "tap_drag", Title: "Drag after tapping", Help: "Tap, then touch again and move", Kind: Switch}, "TapDrag", asSwitch},
		{Field{ID: "tap_lock", Title: "Lift the finger briefly while dragging", Help: "The drag goes on for a moment", Kind: Switch}, "TapLock", asSwitch},
		{Field{ID: "two_tap", Title: "Two-finger tap", Kind: Choice, Required: true, Options: Titled("lrm", "Right-click, three fingers middle-click", "lmr", "Middle-click, three fingers right-click")}, "TapButtons", asIs},
	}},
	{Section{ID: "touchscreens", Title: "Touchscreens", None: "This machine has no touchscreen."}, []string{"touchscreen"}, []knob{knobEnabled, knobScreen}},
	{Section{ID: "tablets", Title: "Drawing tablets", None: "This machine has no drawing tablet. Connect one to set it up here."}, []string{"tablet"}, []knob{knobEnabled, knobScreen, knobLeft,
		{Field{ID: "pressure", Title: "Pen pressure", Kind: Choice, Required: true, Options: Titled(
			"soft", "Soft: a light touch draws a full line", "usual", "Usual", "firm", "Firm: press harder for a full line")}, "PenPressure", asIs},
		{Field{ID: "button", Title: "Lower pen button", Kind: Choice, Required: true, Options: penButtons}, "PenButton", asIs},
		{Field{ID: "button2", Title: "Upper pen button", Kind: Choice, Required: true, Options: penButtons}, "PenButton2", asIs},
	}},
}

var connection = Field{ID: "connection", Title: "Connection", Kind: Text, ReadOnly: true}

var batteryField = Field{ID: "battery", Title: "Battery", Kind: Text, ReadOnly: true}

// connected says how a device is plugged in, as people say it.
func connected(bus string) string {
	switch bus {
	case "usb":
		return "USB"
	case "bluetooth":
		return "Bluetooth"
	case "ps2", "i2c", "host", "rmi":
		return "Built in"
	case "virtual":
		return "Made by a program"
	}
	return ""
}

func (k knob) value(device string) string {
	switch k.as {
	case asSwitch:
		return SwitchValue(yes(device))
	case asNotSwitch:
		return SwitchValue(!yes(device))
	case asButtonDrag:
		return SwitchValue(device == "button")
	}
	return device
}

func (k knob) device(value string) string {
	switch k.as {
	case asSwitch:
		return map[bool]string{true: "yes", false: "no"}[value == On]
	case asNotSwitch:
		return map[bool]string{true: "no", false: "yes"}[value == On]
	case asButtonDrag:
		return map[bool]string{true: "button", false: "none"}[value == On]
	}
	return value
}

// record is a device as a section shows it.
func (k knobs) record(d inputDevice) Record {
	r := Record{Key: fileName(d.Kind, d.Name), Title: d.Name, Values: Values{"connection": connected(d.Bus)}}
	if d.Usual != nil {
		r.Defaults = Values{}
	}
	for _, k := range k {
		now, has := d.Now[k.key]
		if !has {
			r.Lacks = append(r.Lacks, k.field.ID)
			continue
		}
		r.Values[k.field.ID] = k.value(now)
		if usual, ok := d.Usual[k.key]; ok {
			r.Defaults[k.field.ID] = k.value(usual)
		}
	}
	return r
}

type knobs []knob

// list is the input devices: as the desktop tells of them where it sets each, and
// otherwise as the kernel does, without settings.
func (p peripherals) list(ctx context.Context) []inputDevice {
	var out []inputDevice
	if desk := p.desk(); desk != nil {
		if found, err := desk.inputDevices(ctx); err == nil {
			out = found
		}
	}
	told := map[string]bool{}
	for _, d := range out {
		told[d.Event] = true
	}
	for _, d := range devices.Root(p.h.Root).Inputs() {
		if !told[d.Event] && (d.Kind == "keyboard" || d.Kind == "controller" || len(out) == 0) {
			out = append(out, inputDevice{Event: d.Event, Name: d.Name, Kind: d.Kind, Vendor: d.Vendor, Product: d.Product, Bus: d.Bus})
		}
	}
	slices.SortStableFunc(out, func(a, b inputDevice) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

func (p peripherals) Read(ctx context.Context) ([]Section, error) {
	all := p.list(ctx)
	// The screens a touchscreen or a tablet may work on.
	screenOptions := mainScreen
	if desk, ok := p.desk().(interface {
		screens(context.Context) ([]screen, error)
	}); ok {
		if found, err := desk.screens(ctx); err == nil {
			screenOptions = slices.Clone(mainScreen)
			for _, one := range found {
				title := one.Name
				if one.Model != "" {
					title = one.Model + " (" + one.Name + ")"
				}
				screenOptions = append(screenOptions, Option{Value: one.Name, Title: title})
			}
		}
	}
	// The languages a keyboard may type in: those the desktop types in now.
	layoutOptions := inUse
	if desk, ok := p.desk().(interface {
		input(context.Context) (input, error)
	}); ok {
		if i, err := desk.input(ctx); err == nil {
			layoutOptions = slices.Clone(inUse)
			for _, id := range i.typing {
				title := id
				if at := slices.IndexFunc(i.known, func(t typed) bool { return t.ID == id }); at >= 0 {
					title = i.known[at].Name
				}
				layoutOptions = append(layoutOptions, Option{Value: id, Title: title})
			}
		}
	}
	// own gives a record its choices, and the one it has where that is not among them.
	own := func(r *Record, field string, options []Option, gone string) {
		if !r.Has(field) {
			return
		}
		if r.Options == nil {
			r.Options = map[string][]Option{}
		}
		r.Options[field] = options
		if _, known := FindOption(options, r.Values[field]); !known {
			r.Options[field] = append(slices.Clone(options), Option{Value: r.Values[field], Title: r.Values[field] + gone})
		}
	}
	of := func(kinds ...string) []inputDevice {
		var out []inputDevice
		seen := map[string]bool{}
		for _, d := range all {
			if key := fileName(d.Kind, d.Name); slices.Contains(kinds, d.Kind) && !seen[key] {
				seen[key] = true // two of the same are set as one
				out = append(out, d)
			}
		}
		return out
	}
	var out []Section
	plain := func(id, title, none string, kinds ...string) Section {
		s := Section{ID: id, Title: title, List: true, None: none, Fields: []Field{connection, batteryField}}
		for _, d := range of(kinds...) {
			r := Record{Key: fileName(d.Kind, d.Name), Title: d.Name, Values: Values{"connection": connected(d.Bus)}}
			if d.Kind == "controller" {
				r.Actions = []Action{testAction}
			}
			if r.Values["battery"] = p.battery(d.Event); r.Values["battery"] == "" {
				r.Lacks = append(r.Lacks, "battery")
			}
			s.Records = append(s.Records, r)
		}
		return s
	}
	for _, f := range feels {
		s := f.section
		s.List, s.Pick, s.Export = true, true, false
		s.Fields = []Field{connection, batteryField}
		for _, k := range f.knobs {
			s.Fields = append(s.Fields, k.field)
		}
		for _, d := range of(f.kinds...) {
			r := knobs(f.knobs).record(d)
			if r.Values["battery"] = p.battery(d.Event); r.Values["battery"] == "" {
				r.Lacks = append(r.Lacks, "battery")
			}
			own(&r, "screen", screenOptions, ", not plugged in")
			own(&r, "layout", layoutOptions, ", no longer typed in")
			if d.Kind == "tablet" {
				r.Actions = []Action{testAction}
			}
			s.Records = append(s.Records, r)
		}
		out = append(out, s)
	}
	out = append(out, plain("controllers", "Game controllers", "No game controller is connected to this machine. Connect a wired or wireless one.", "controller"))
	return out, nil
}

func (p peripherals) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Action == "test" {
		return nil, p.test(ctx, c)
	}
	i := slices.IndexFunc(feels, func(f feel) bool { return f.section.ID == c.Section })
	desk := p.desk()
	if i < 0 || c.Action != "" {
		return nil, wrongRequest(c)
	}
	if desk == nil {
		return nil, Errorf("", "this desktop does not set each device by itself")
	}
	f := feels[i]
	var device *inputDevice
	for _, d := range p.list(ctx) {
		if slices.Contains(f.kinds, d.Kind) && fileName(d.Kind, d.Name) == c.Key {
			device = &d
			break
		}
	}
	if device == nil {
		return nil, Errorf("", "%s is not plugged in now", c.Key)
	}
	match := map[string]string{"Kind": device.Kind, "Model": device.Name}
	if sys, ok := devices.Root(p.h.Root).Input(device.Event); ok {
		match = map[string]string{"Kind": sys.Kind, "Vendor": sys.Vendor, "Product": sys.Product, "Model": sys.Name}
	}
	for k, v := range match {
		if v == "" {
			delete(match, k)
		}
	}
	// The person's file keeps what they chose, and only that: what the machine's own
	// files say of the rest still counts.
	file := ownFile(c.Key, match)
	if all, err := devices.ReadFiles(p.dir); err == nil {
		for _, old := range all {
			if old.Name == c.Key {
				file.Device = old.Device
			}
		}
	}
	for _, k := range f.knobs {
		v := c.Values[k.field.ID]
		if _, has := device.Now[k.key]; !has {
			if v != "" && c.Changed(k.field.ID) {
				return nil, Errorf(k.field.ID, "%s has no %s", device.Name, lower(k.field.Title))
			}
			continue
		}
		if v != "" && c.Changed(k.field.ID) {
			file.Device[k.key] = k.device(v)
		}
	}
	if err := devices.WriteFile(p.dir, file); err != nil {
		return nil, err
	}
	return nil, desk.devicesChanged(ctx)
}

func lower(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// battery is how full a wireless device's own battery is, as "80%, charging"; "" for none
// known. The kernel tells of it apart, as a power supply of the device's scope, named
// with the device's address or saying it in its own device's HID_UNIQ.
func (p peripherals) battery(event string) string {
	uniq := strings.ToLower(p.h.line("sys/class/input/" + event + "/device/uniq"))
	if uniq == "" || event == "" {
		return ""
	}
	for _, b := range p.h.entries("sys/class/power_supply") {
		if p.h.line(b+"/scope") != "Device" {
			continue
		}
		named := strings.Contains(strings.ToLower(filepath.Base(b)), uniq)
		if !named && !strings.Contains(strings.ToLower(p.h.read(b+"/device/uevent")), "hid_uniq="+uniq+"\n") {
			continue
		}
		level := p.h.line(b + "/capacity")
		if level == "" {
			level = strings.ToLower(p.h.line(b + "/capacity_level")) // full, high, normal, low, critical
		} else {
			level += "%"
		}
		if status := strings.ToLower(p.h.line(b + "/status")); status == "charging" || status == "full" {
			level += ", " + status
		}
		return level
	}
	return ""
}
