package linux

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/codemodify/alinux/system-config/names"
	. "github.com/codemodify/alinux/system-config/settings"
)

// screens are the monitors of the person who is logged in.
type screens struct {
	h *Host
	d desktop
}

func (screens) About() Area {
	return Area{ID: "screens", Title: "Screens", Help: "Resolution, size of text, and how screens stand together"}
}

var rotations = Titled("0", "Upright", "1", "Turned left", "2", "Upside down", "3", "Turned right")

// far is as far from the corner as a screen may stand, as the display has it.
const far = 1 << 20

// snapReach is how near to lining up with another screen's edge a dragged one lines up.
const snapReach = 64

// A screen that shows nothing can not be answered on, so it returns by itself.
const screenKeepWithin = 20

func (p screens) Read(ctx context.Context) ([]Section, error) {
	all, err := p.d.screens(ctx)
	if err != nil {
		return nil, err
	}
	s := Section{ID: "screens", Title: "Screens", List: true, Pick: true, None: "No screen found.", KeepWithin: screenKeepWithin, Fields: []Field{
		{ID: "kind", Title: "Kind", Kind: Text, ReadOnly: true},
		{ID: "connection", Title: "Connection", Kind: Text, ReadOnly: true},
		{ID: "on", Title: "On", Kind: Switch},
		{ID: "mode", Title: "Resolution", Kind: Choice, Required: true},
		{ID: "scale", Title: "Size of text and windows", Kind: Choice, Required: true},
		{ID: "rotation", Title: "Rotation", Kind: Choice, Required: true, Options: rotations},
	}}
	modes, sizes, places := &s.Fields[3], &s.Fields[4], []Option{{Value: "", Title: "By itself"}}
	for _, one := range all {
		for _, m := range one.Modes {
			addOption(&modes.Options, m, modeTitle(m))
		}
		addOption(&modes.Options, one.Mode, modeTitle(one.Mode))
		for _, n := range scales(one.Mode) {
			addOption(&sizes.Options, percent(n), percent(n)+"%")
		}
		addOption(&sizes.Options, percent(steps(one.Scale)), percent(steps(one.Scale))+"%")
		for _, side := range sides {
			places = append(places, Option{Value: side.id + ":" + one.Name, Title: side.title + " " + one.Name})
		}
	}
	slices.SortFunc(sizes.Options, func(a, b Option) int {
		x, _ := strconv.Atoi(a.Value)
		y, _ := strconv.Atoi(b.Value)
		return cmp.Compare(x, y)
	})
	if len(all) > 1 {
		s.Arrange = true
		s.Fields = append(s.Fields, Field{ID: "place", Title: "Place", Kind: Choice, Options: places},
			Field{ID: "x", Title: "Left", Kind: Number, Min: -far, Max: far, Hidden: true},
			Field{ID: "y", Title: "Top", Kind: Number, Min: -far, Max: far, Hidden: true})
		if p.d.draws() {
			s.Fields = append(s.Fields, Field{ID: "main", Title: "Main screen", Help: "The pointer starts on it, and it is the one shown over remote graphics", Kind: Switch})
			s.Actions = append(s.Actions, Action{ID: "identify", Title: "Identify"})
		}
	}
	// The display tells which is the main one, or has its screens in order.
	main := slices.IndexFunc(all, func(s screen) bool { return s.On && s.Main })
	if main < 0 {
		main = slices.IndexFunc(all, func(s screen) bool { return s.On })
	}
	for _, one := range all {
		title := one.Name
		if one.Model != "" {
			title = one.Model + " (" + one.Name + ")"
		}
		kind, connection := socket(one.Name)
		v := Values{"kind": kind, "connection": connection, "on": SwitchValue(one.On), "mode": one.Mode, "scale": percent(steps(one.Scale)), "rotation": strconv.Itoa(one.Rotation)}
		if len(all) > 1 {
			width, height := one.size()
			v["place"], v["x"], v["y"] = place(one, all), strconv.Itoa(one.X), strconv.Itoa(one.Y)
			v["width"], v["height"] = strconv.Itoa(width), strconv.Itoa(height)
			if p.d.draws() {
				v["main"] = SwitchValue(main >= 0 && all[main].Name == one.Name)
			}
		}
		// Its own resolutions, and the sizes that fit the one it shows.
		var ownModes, ownSizes []Option
		for _, m := range one.Modes {
			addOption(&ownModes, m, modeTitle(m))
		}
		addOption(&ownModes, one.Mode, modeTitle(one.Mode))
		for _, n := range scales(one.Mode) {
			addOption(&ownSizes, percent(n), percent(n)+"%")
		}
		addOption(&ownSizes, v["scale"], v["scale"]+"%")
		r := Record{Key: one.Name, Title: title, Values: v, Options: map[string][]Option{"mode": ownModes, "scale": ownSizes}}
		if connection == "" {
			r.Lacks = append(r.Lacks, "connection")
		}
		s.Records = append(s.Records, r)
	}
	lock, err := p.idle()
	return []Section{s, lock}, err
}

// socket tells from a screen's socket whether it is the machine's own, and how it is
// connected.
func socket(name string) (kind, connection string) {
	kind = "Plugged in"
	prefix, _, _ := strings.Cut(name, "-")
	switch prefix {
	case "eDP", "LVDS", "DSI":
		kind = "Built in"
	case "Virtual", "VGA":
	}
	connection = map[string]string{"HDMI": "HDMI", "DP": "DisplayPort", "DVI": "DVI", "VGA": "VGA", "USB": "USB",
		"eDP": "", "LVDS": "", "DSI": "", "Virtual": "Virtual machine"}[prefix]
	if prefix == "Virtual" {
		kind = "Of this virtual machine"
		connection = ""
	}
	return kind, connection
}

func addOption(all *[]Option, value, title string) {
	if _, known := FindOption(*all, value); !known && value != "" {
		*all = append(*all, Option{Value: value, Title: title})
	}
}

var sides = []struct{ id, title string }{{"right", "Right of"}, {"left", "Left of"}, {"above", "Above"}, {"below", "Below"}}

// beside is where a screen of this size goes on a side of another.
func beside(side string, s, other screenSetup) (int, int) {
	width, height := s.size()
	w, h := other.size()
	switch side {
	case "left":
		return other.X - width, other.Y
	case "above":
		return other.X, other.Y - height
	case "below":
		return other.X, other.Y + h
	}
	return other.X + w, other.Y
}

// place says where a screen stands, when that is exactly beside another one.
func place(s screen, all []screen) string {
	for _, other := range all {
		if other.Name == s.Name || !other.On || !s.On {
			continue
		}
		for _, side := range sides {
			if x, y := beside(side.id, s.screenSetup, other.screenSetup); x == s.X && y == s.Y {
				return side.id + ":" + other.Name
			}
		}
	}
	return ""
}

// idle is the section about locking, and what happens when nobody is there.
func (p screens) idle() (Section, error) {
	s := Section{ID: "lock", Title: "Lock", Actions: []Action{{ID: "lock", Title: "Lock now"}}}
	if !p.d.idles() {
		return s, nil
	}
	now := usualIdle
	saved, err := p.h.wanted()
	if saved.Idle != nil {
		now = *saved.Idle
	}
	s.Export = true
	s.Fields = []Field{
		{ID: "lock_after", Title: "Lock when nobody is there", Help: "A film that plays counts as somebody. The screen always locks before the machine sleeps", Kind: Choice, Required: true, Options: afterMinutes(now.Lock)},
		{ID: "dark_after", Title: "Turn the screen off", Kind: Choice, Required: true, Options: afterMinutes(now.Dark)}}
	s.Records = single(Values{"lock_after": strconv.Itoa(now.Lock), "dark_after": strconv.Itoa(now.Dark)})
	return s, err
}

func afterMinutes(now int) []Option {
	all := []Option{{Value: "0", Title: "Never"}, {Value: "1", Title: "After a minute"}}
	for _, n := range []int{2, 5, 10, 15, 30, 60, now} {
		addOption(&all, strconv.Itoa(n), fmt.Sprintf("After %d minutes", n))
	}
	return all
}

// lock asks the desktop of this user to lock. It is told through logind, as before a
// sleep, so that whatever locks here is the same each time.
func (p screens) lock(ctx context.Context) error {
	out, err := p.h.Run(ctx, "", "loginctl", "show-user", strconv.Itoa(os.Getuid()), "--property=Display", "--value")
	if err != nil {
		return err
	}
	session := strings.TrimSpace(out)
	if session == "" {
		return Errorf("", "you have no desktop running here")
	}
	_, err = p.h.Run(ctx, "", "loginctl", "lock-session", session)
	return err
}

func (p screens) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section == "lock" && c.Action == "lock" {
		return nil, p.lock(ctx)
	}
	if c.Section == "screens" && c.Action == "identify" && c.Key == "" {
		return nil, p.d.identify(ctx)
	}
	if c.Section == "lock" && c.Action == "" {
		lock, err := strconv.Atoi(c.Values["lock_after"])
		dark, err2 := strconv.Atoi(c.Values["dark_after"])
		if err != nil || err2 != nil {
			return nil, wrongRequest(c)
		}
		return nil, p.h.want(ctx, p.d, c.Replace, wanted{Idle: &idle{Lock: lock, Dark: dark}})
	}
	all, err := p.d.screens(ctx)
	if err != nil {
		return nil, err
	}
	before := slices.Clone(all)
	var s *screen
	on := 0
	for i := range all {
		if all[i].Name == c.Key {
			s = &all[i]
		} else if all[i].On {
			on++
		}
	}
	if s == nil || c.Action != "" {
		return nil, wrongRequest(c)
	}
	if c.Values["on"] == Off && on == 0 {
		return nil, Errorf("on", "this is the only screen that is on")
	}
	if c.Changed("mode") && !slices.Contains(s.Modes, c.Values["mode"]) {
		return nil, Errorf("mode", "%s can not show %s", s.Name, modeTitle(c.Values["mode"]))
	}
	asked, err := strconv.ParseFloat(c.Values["scale"], 64)
	if err != nil {
		return nil, wrongRequest(c)
	}
	scale := steps(s.Scale)
	s.On, s.Mode = c.Values["on"] == On, c.Values["mode"]
	if fits := scales(s.Mode); c.Changed("mode") || c.Changed("scale") {
		n := nearest(fits, asked/100)
		if c.Changed("scale") && percent(n) != c.Values["scale"] {
			return nil, Errorf("scale", "%s%% does not fit this resolution. The nearest that does is %s%%", c.Values["scale"], percent(n))
		}
		scale = n
	}
	s.Scale = float64(scale) / scaleStep
	s.Rotation, _ = strconv.Atoi(c.Values["rotation"])
	if side, name, ok := strings.Cut(c.Values["place"], ":"); ok {
		if name == s.Name {
			return nil, Errorf("place", "a screen can not stand beside itself")
		}
		for _, other := range all {
			if other.Name == name {
				s.X, s.Y = beside(side, s.screenSetup, other.screenSetup)
			}
		}
	}
	moved := c.Changed("x") || c.Changed("y")
	if moved && !c.Changed("place") && s.On {
		x, err := strconv.Atoi(c.Values["x"])
		y, err2 := strconv.Atoi(c.Values["y"])
		if err != nil || err2 != nil {
			return nil, wrongRequest(c)
		}
		if err := snap(s, all, x, y); err != nil {
			return nil, err
		}
		// The corner of them all stays where it was.
		corner := func(list []screen) (x, y int) {
			x, y = far, far
			for _, o := range list {
				if o.On {
					x, y = min(x, o.X), min(y, o.Y)
				}
			}
			return x, y
		}
		was, wasY := corner(before)
		now, nowY := corner(all)
		for i := range all {
			all[i].X, all[i].Y = all[i].X-now+was, all[i].Y-nowY+wasY
		}
	}
	if !c.Changed("place") && !moved {
		follow(before, all, s.Name)
	}
	if c.Changed("main") {
		if c.Values["main"] != On {
			return nil, Errorf("main", "make another screen the main one instead")
		}
		if !s.On {
			return nil, Errorf("main", "a screen that is off can not be the main one")
		}
		for i := range all {
			all[i].Main = all[i].Name == s.Name
		}
	}
	for _, other := range all {
		if other.Name == s.Name || !s.On || !other.On || !overlap(s.screenSetup, other.screenSetup) {
			continue
		}
		if c.Changed("place") {
			return nil, Errorf("place", "%s is already there", other.Name)
		}
		// Turned on where another stands: after the last one.
		for _, o := range all {
			if width, _ := o.size(); o.On && o.Name != s.Name {
				s.X, s.Y = max(s.X, o.X+width), o.Y
			}
		}
	}
	now := wanted{Screens: map[string]screenSetup{}}
	for _, one := range all {
		// The others too: without a saved place they would move with this one.
		now.Screens[one.key()] = one.screenSetup
	}
	return nil, p.h.want(ctx, p.d, c.Replace, now)
}

// follow moves the screens that stood beside a changed one, and those beside them.
func follow(before, all []screen, changed string) {
	done := map[string]bool{changed: true}
	for again := true; again; {
		again = false
		for i := range all {
			if done[all[i].Name] || !all[i].On {
				continue
			}
			for j := range all {
				if !done[all[j].Name] || !before[j].On || !all[j].On || done[all[i].Name] {
					continue
				}
				for _, side := range sides {
					if x, y := beside(side.id, before[i].screenSetup, before[j].screenSetup); x == before[i].X && y == before[i].Y {
						all[i].X, all[i].Y = beside(side.id, all[i].screenSetup, all[j].screenSetup)
						done[all[i].Name], again = true, true
						break
					}
				}
			}
		}
	}
}

// snap puts a screen that was dragged to x, y at the nearest place beside another where
// it covers none: along the side it is nearest to, lined up with an edge when it is
// nearly so.
func snap(s *screen, all []screen, x, y int) error {
	width, height := s.size()
	// along is where it touches a side, from low and as long as size, nearest to at; and
	// the same lined up with an edge or the middle when it is nearly.
	along := func(at, low, size, own int) (touching, lined int) {
		touching = min(max(at, low-own+1), low+size-1) // by a pixel at least
		for _, edge := range []int{low, low + size - own, low + (size-own)/2} {
			if d := touching - edge; d <= snapReach && d >= -snapReach {
				return touching, edge
			}
		}
		return touching, touching
	}
	best, found := 0, false
	for _, o := range all {
		if o.Name == s.Name || !o.On {
			continue
		}
		w, h := o.size()
		ty, ly := along(y, o.Y, h, height)
		tx, lx := along(x, o.X, w, width)
		// The nearest side wins; then it is lined up.
		for _, at := range [][4]int{{o.X + w, ty, o.X + w, ly}, {o.X - width, ty, o.X - width, ly},
			{tx, o.Y - height, lx, o.Y - height}, {tx, o.Y + h, lx, o.Y + h}} {
			there := s.screenSetup
			there.X, there.Y = at[2], at[3]
			if slices.ContainsFunc(all, func(other screen) bool {
				return other.Name != s.Name && other.On && overlap(there, other.screenSetup)
			}) {
				continue
			}
			if d := (at[0]-x)*(at[0]-x) + (at[1]-y)*(at[1]-y); !found || d < best {
				best, found = d, true
				s.X, s.Y = at[2], at[3]
			}
		}
	}
	if !found {
		return Errorf("x", "there is no room for %s there", s.Name)
	}
	return nil
}

func overlap(a, b screenSetup) bool {
	aw, ah := a.size()
	bw, bh := b.size()
	return a.X < b.X+bw && b.X < a.X+aw && a.Y < b.Y+bh && b.Y < a.Y+ah
}

// pointer is the mouse, the touchpad and the keyboard's feel.
type pointer struct {
	h *Host
	d desktop
}

func (pointer) About() Area {
	return Area{ID: "input", Title: "Keyboard and pointer", Help: "Key repeat, the pointer's size, and the languages to type"}
}

func (p pointer) Read(ctx context.Context) ([]Section, error) {
	i, err := p.d.input(ctx)
	if err != nil {
		return nil, err
	}
	var out []Section
	out = append(out, p.keys(i))
	if p.d.draws() {
		out = append(out, typingHelp(i))
		size := "1"
		if i.PointerSize > 1 {
			size = strconv.FormatFloat(i.PointerSize, 'f', -1, 64)
		}
		out = append(out, Section{ID: "cursor", Title: "Pointer", Export: true, Fields: []Field{
			{ID: "size", Title: "Size", Help: "Programs that draw a pointer of their own keep theirs", Kind: Choice, Required: true, Options: pointerSizes}},
			Records: single(Values{"size": size})})
	}
	if len(i.known) > 0 {
		out = append(out, i.languages())
	}
	return out, nil
}

// keys is the keyboard: its kind, Num Lock and the key repeat, as KDE has them, and a
// box to try them in.
func (p pointer) keys(i input) Section {
	s := Section{ID: "keys", Title: "Keyboard", Export: true}
	values := Values{"delay": strconv.Itoa(i.RepeatDelay), "rate": strconv.Itoa(i.RepeatRate), "numlock": SwitchValue(i.NumLock)}
	if i.NumLockLast {
		values["numlock"] = "last"
	}
	if models := p.models(); len(models) > 0 {
		s.Fields = append(s.Fields, Field{ID: "model", Title: "Model", Help: "The kind of keyboard, for its extra keys", Kind: Choice, Options: models})
		values["model"] = i.Model
	}
	s.Fields = append(s.Fields, Field{ID: "numlock", Title: "Num Lock at start", Kind: Choice, Required: true, Options: p.numLocks()})
	delay := Field{ID: "delay", Title: "Key repeat delay", Help: "How long a key is held before it repeats", Kind: Number, Unit: "ms", Min: 100, Max: 2000, Required: true}
	rate := Field{ID: "rate", Title: "Key repeat rate", Kind: Number, Unit: "repeats/s", Min: 1, Max: 100, Required: true}
	if p.d.draws() { // the switch, then its delay and rate on the same line
		s.Fields = append(s.Fields, Field{ID: "repeat", Title: "Key repeat", Help: "A held key types again and again", Kind: Switch})
		values["repeat"] = SwitchValue(!i.NoRepeat)
		delay.Title, delay.Beside, rate.Title, rate.Beside = "Delay", true, "Rate", true
	}
	s.Fields = append(s.Fields, delay, rate, Field{ID: "try", Title: "Test area", Help: "Type here to test the settings", Kind: Try})
	s.Records = single(values)
	return s
}

// Slow and bounce keys wait this long, in milliseconds, until another time is chosen.
const usualSlow, usualBounce = 300, 500

// typingHelp is for those who find keys hard to press, as every desktop has it.
func typingHelp(i input) Section {
	ms := func(id, title, help, when string) Field {
		return Field{ID: id, Title: title, Help: help, Kind: Number, Unit: "ms", Min: 50, Max: 5000, Required: true, Beside: true, When: when}
	}
	values := Values{"sticky": SwitchValue(i.StickyKeys), "slow": SwitchValue(i.SlowKeys > 0), "bounce": SwitchValue(i.BounceKeys > 0),
		"slow_for": strconv.Itoa(cmp.Or(i.SlowKeys, usualSlow)), "bounce_for": strconv.Itoa(cmp.Or(i.BounceKeys, usualBounce))}
	return Section{ID: "typing", Title: "Typing", Export: true, Fields: []Field{
		{ID: "sticky", Title: "Sticky keys", Help: "Shift, Ctrl, Alt and Super pressed alone are held for the next key; pressed twice, until pressed again", Kind: Switch},
		{ID: "slow", Title: "Slow keys", Help: "A key counts only once it is held a while", Kind: Switch},
		ms("slow_for", "Held for", "How long a key is held before it counts", "slow"),
		{ID: "bounce", Title: "Bounce keys", Help: "A key pressed again too soon is left out", Kind: Switch},
		ms("bounce_for", "Within", "How soon after it is let go a key pressed again is left out", "bounce"),
		{ID: "try", Title: "Test area", Help: "Type here to test the settings", Kind: Try},
	}, Records: single(values)}
}

// numLocks are how Num Lock can be when the desktop starts.
func (p pointer) numLocks() []Option {
	all := Titled(On, "Turned on", Off, "Turned off")
	if p.d.draws() {
		all = append(all, Option{Value: "last", Title: "As it was last time"})
	}
	return all
}

// models are the kinds of keyboard to choose from, where the desktop takes one.
func (p pointer) models() []Option {
	if !p.d.draws() {
		return nil
	}
	models := names.KeyboardModels(p.h.path("/"))
	if len(models) == 0 {
		return nil
	}
	return append([]Option{{Value: "", Title: "The machine's"}}, models...)
}

var pointerSizes = Titled("1", "Usual", "1.5", "Large", "2", "Larger", "3", "Very large")

// languages are those to type in, besides the machine's keyboard.
func (i input) languages() Section {
	s := Section{ID: "languages", Title: "More languages to type", List: true, Export: true, Add: "add", KeyField: "language",
		Help: "Super+Space goes to the next one. The keyboard chosen under Language and keyboard is always the first"}
	names := map[string]string{}
	var options []Option
	for _, l := range i.known {
		names[l.ID] = l.Name
		if !slices.Contains(i.Languages, l.ID) {
			options = append(options, Option{Value: l.ID, Title: l.Name})
		}
	}
	s.Actions = []Action{{ID: "add", Title: "Add a language", Fields: []Field{{ID: "language", Title: "Language", Kind: Choice, Required: true, Options: options}}}}
	for _, id := range i.Languages {
		s.Records = append(s.Records, Record{Key: id, Title: cmp.Or(names[id], id), Values: Values{}, Actions: []Action{{ID: "remove", Title: "Remove"}}})
	}
	return s
}

func (p pointer) Apply(ctx context.Context, c Change) (*Request, error) {
	i, err := p.d.input(ctx)
	if err != nil {
		return nil, err
	}
	on := func(field string) bool { return c.Values[field] == On }
	number := func(field string) int { n, _ := strconv.Atoi(c.Values[field]); return n }
	if c.Section == "languages" {
		undo := &Request{Area: "input", Section: "languages"}
		switch at := slices.Index(i.Languages, c.Key); {
		case c.Action == "add" && c.Values["language"] != "":
			id := c.Values["language"]
			if slices.Contains(i.Languages, id) {
				return nil, Errorf("language", "this language is already there")
			}
			i.Languages = append(i.Languages, id)
			undo.Key, undo.Action = id, "remove"
		case c.Action == "remove" && at >= 0:
			i.Languages = slices.Delete(i.Languages, at, at+1)
			undo.Action, undo.Values = "add", Values{"language": c.Key}
		default:
			return nil, wrongRequest(c)
		}
		return undo, p.h.want(ctx, p.d, c.Replace, wanted{Input: &i})
	}
	switch c.Section {
	case "keys":
		i.RepeatDelay, i.RepeatRate, i.NumLock = number("delay"), number("rate"), on("numlock")
		if _, ok := FindOption(p.numLocks(), c.Values["numlock"]); !ok {
			return nil, Errorf("numlock", "Num Lock can not be %q at start", c.Values["numlock"])
		}
		i.NumLockLast = c.Values["numlock"] == "last"
		if p.d.draws() {
			i.NoRepeat = !on("repeat")
		}
		if models := p.models(); len(models) > 0 {
			if _, ok := FindOption(models, c.Values["model"]); !ok {
				return nil, Errorf("model", "there is no such keyboard")
			}
			i.Model = c.Values["model"]
		}
	case "typing":
		if !p.d.draws() {
			return nil, wrongRequest(c)
		}
		i.StickyKeys, i.SlowKeys, i.BounceKeys = on("sticky"), 0, 0
		if on("slow") {
			i.SlowKeys = number("slow_for")
		}
		if on("bounce") {
			i.BounceKeys = number("bounce_for")
		}
	case "cursor":
		if _, ok := FindOption(pointerSizes, c.Values["size"]); !ok || !p.d.draws() {
			return nil, wrongRequest(c)
		}
		i.PointerSize, _ = strconv.ParseFloat(c.Values["size"], 64)
	default:
		return nil, wrongRequest(c)
	}
	return nil, p.h.want(ctx, p.d, c.Replace, wanted{Input: &i})
}
