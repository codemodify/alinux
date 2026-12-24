package linux

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
)

// look is how programs draw themselves: dark or light. It is kept in GTK's own settings
// files, which GTK programs read and the desktop's portal hands on to every other
// program, sandboxed ones too, so that open programs follow at once; no settings
// service (dconf) is needed. The effects of a desktop that has them are here too; d is
// nil where no desktop is known.
type look struct {
	h      *Host
	d      desktop
	style  bool   // there is a desktop to draw dark or light
	accent bool   // the desktop's portal gives apps an accent colour (clinux's shell)
	config string // the user's settings folder, XDG_CONFIG_HOME
}

// gtkFile is where the person's choice is kept, for a version of GTK.
func (p look) gtkFile(version string) string {
	return filepath.Join(p.config, "gtk-"+version, "settings.ini")
}

// systemGTK is the system's default, which a desktop may give.
const systemGTK = "/etc/xdg/gtk-3.0/settings.ini"

// iniValue is a key's value in the [Settings] part of a GTK settings file, or "".
func iniValue(text, key string) string {
	in := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			in = line == "[Settings]"
			continue
		}
		if k, v, ok := strings.Cut(line, "="); in && ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// withValues sets keys in the [Settings] part of a GTK settings file, keeping the rest.
func withValues(text string, values [][2]string) string {
	var lines []string
	if text != "" {
		lines = strings.Split(strings.TrimRight(text, "\n"), "\n")
	}
	settings := slices.Index(lines, "[Settings]")
	if settings < 0 {
		lines = append(lines, "[Settings]")
		settings = len(lines) - 1
	}
	for _, kv := range values {
		at := -1
		for i := settings + 1; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "["); i++ {
			if k, _, ok := strings.Cut(lines[i], "="); ok && strings.TrimSpace(k) == kv[0] {
				at = i
			}
		}
		line := kv[0] + "=" + kv[1]
		if at >= 0 {
			lines[at] = line
		} else {
			lines = slices.Insert(lines, settings+1, line)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// dark is whether programs are asked to be dark: the person's choice, or the system's.
func (p look) dark() bool {
	for _, file := range []string{p.gtkFile("3.0"), systemGTK} {
		switch iniValue(p.h.read(file), "gtk-application-prefer-dark-theme") {
		case "1", "true":
			return true
		case "0", "false":
			return false
		}
	}
	return false
}

func (look) About() Area {
	return Area{ID: "look", Title: "Look", Help: "Dark or light windows, and effects"}
}

func (p look) Read(ctx context.Context) ([]Section, error) {
	var all []Section
	if p.style {
		style := "light"
		if p.dark() {
			style = "dark"
		}
		all = append(all, Section{ID: "style", Title: "Style", Export: true,
			Fields: []Field{{ID: "style", Title: "Windows", Help: "Programs with a look of their own may not follow",
				Kind: Choice, Required: true, Options: Titled("dark", "Dark", "light", "Light")}},
			Records: []Record{{Values: Values{"style": style}}}})
	}
	if p.accent {
		all = append(all, p.accentSection())
	}
	if p.d != nil && p.d.animates() {
		s, err := p.effects()
		if err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	if f, ok := p.d.(framer); ok && p.d != nil {
		if s, has := p.everything(ctx, f); has && p.style {
			all = append(all, s)
		}
		if s, has := p.frames(ctx, f); has {
			all = append(all, s)
		}
	}
	if p.style {
		all = append(all, p.fonts(ctx))
	}
	if p.d != nil && p.d.draws() {
		all = append(all, p.filterSection())
	}
	if p.d != nil && p.d.draws() {
		s, err := p.wallpaper()
		if err != nil {
			return nil, err
		}
		all = append(all, s, p.night())
	}
	return all, nil
}

// warmths are night light's strengths, as the kelvin of a light.
var warmths = Titled("4500", "A little warmer", "3400", "Warmer", "2700", "Warm, as a bulb", "1900", "As warm as a candle")

// night is the section about night light: screens with less blue in the evening.
func (p look) night() Section {
	v := Values{"on": Off, "warmth": "3400", "when": "evening", "from": "20:00", "to": "07:00"}
	if saved, _ := p.h.wanted(); saved.Night != nil {
		n := saved.Night
		v["on"], v["warmth"] = On, strconv.Itoa(n.Warmth)
		if n.From == "" {
			v["when"] = "always"
		} else {
			v["from"], v["to"] = n.From, n.To
		}
	}
	return Section{ID: "night", Title: "Night light", Help: "Less blue light in the evening, easier on the eyes", Export: true, Fields: []Field{
		{ID: "on", Title: "Night light", Kind: Switch},
		{ID: "warmth", Title: "Warmth", Kind: Choice, Required: true, Options: warmths, When: "on"},
		{ID: "when", Title: "When", Kind: Choice, Required: true, Options: Titled("evening", "In the hours below", "always", "All the time"), When: "on"},
		{ID: "from", Title: "From", Help: "As 20:00", Kind: Text, When: "on,when=evening"},
		{ID: "to", Title: "Until", Help: "As 07:00", Kind: Text, When: "on,when=evening"},
	}, Records: single(v)}
}

func (p look) applyNight(ctx context.Context, c Change) (*Request, error) {
	if p.d == nil || !p.d.draws() {
		return nil, Errorf("", "this desktop has no night light")
	}
	if c.Values["on"] != On {
		return nil, p.h.want(ctx, p.d, c.Replace, wanted{Night: &night{}})
	}
	if _, ok := FindOption(warmths, c.Values["warmth"]); !ok {
		return nil, Errorf("warmth", "choose a warmth")
	}
	n := night{}
	n.Warmth, _ = strconv.Atoi(c.Values["warmth"])
	if c.Values["when"] != "always" {
		for _, f := range []string{"from", "to"} {
			if _, err := time.Parse("15:04", strings.TrimSpace(c.Values[f])); err != nil {
				return nil, Errorf(f, "give a time of day, as 20:00")
			}
		}
		n.From, n.To = strings.TrimSpace(c.Values["from"]), strings.TrimSpace(c.Values["to"])
		if n.From == n.To {
			return nil, Errorf("to", "give a time other than the first")
		}
	}
	return nil, p.h.want(ctx, p.d, c.Replace, wanted{Night: &n})
}

// lookFile is the look every goframework program follows, the person's own: its theme,
// text size and fonts. Sandboxed apps read it too.
func (p look) lookFile() string {
	return filepath.Join(p.config, "goframework-desktop-ui", "look.json")
}

// sizes of text, as factors of the theme's own.
var sizes = Titled("1", "As the theme has it", "1.1", "A little larger", "1.25", "Larger", "1.5", "Much larger", "0.9", "Smaller")

// families are the names of the fonts installed, mono ones alone if asked.
func (p look) families(ctx context.Context, mono bool) []Option {
	pattern := ":"
	if mono {
		pattern = ":spacing=mono"
	}
	out, err := p.h.Run(ctx, "", "fc-list", pattern, "family")
	if err != nil {
		return nil
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(line, ",")
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	options := []Option{{Value: "", Title: "The theme's own"}}
	for _, n := range names {
		options = append(options, Option{Value: n, Title: n})
	}
	return options
}

// lookValues is the look file as it is, every key kept.
func (p look) lookValues() map[string]json.RawMessage {
	all := map[string]json.RawMessage{}
	json.Unmarshal([]byte(p.h.read(p.lookFile())), &all)
	return all
}

// fonts is the section about the size and the faces of text in programs.
func (p look) fonts(ctx context.Context) Section {
	now := p.lookValues()
	text := func(key string) string {
		var s string
		json.Unmarshal(now[key], &s)
		return s
	}
	size := "1"
	var scale float64
	if json.Unmarshal(now["textScale"], &scale) == nil && scale > 0 {
		size = strconv.FormatFloat(scale, 'f', -1, 64)
	}
	return Section{ID: "fonts", Title: "Fonts", Help: "In programs made with goframework, the desktop's own among them", Export: true, Fields: []Field{
		{ID: "size", Title: "Size of text", Kind: Choice, Required: true, Options: sizes},
		{ID: "ui", Title: "Text", Kind: Choice, Options: p.families(ctx, false)},
		{ID: "mono", Title: "Text of the same width", Help: "For code and terminals", Kind: Choice, Options: p.families(ctx, true)},
	}, Records: single(Values{"size": size, "ui": text("fontUI"), "mono": text("fontMono")})}
}

func (p look) applyFonts(ctx context.Context, c Change) error {
	if _, ok := FindOption(sizes, c.Values["size"]); !ok {
		return Errorf("size", "choose a size")
	}
	for field, mono := range map[string]bool{"ui": false, "mono": true} {
		if v := c.Values[field]; v != "" {
			if _, ok := FindOption(p.families(ctx, mono), v); !ok {
				return Errorf(field, "this font is not installed")
			}
		}
	}
	all := p.lookValues()
	set := func(key string, value any, none bool) {
		if none {
			delete(all, key)
			return
		}
		b, _ := json.Marshal(value)
		all[key] = b
	}
	scale, _ := strconv.ParseFloat(c.Values["size"], 64)
	set("textScale", scale, scale == 1)
	set("fontUI", c.Values["ui"], c.Values["ui"] == "")
	set("fontMono", c.Values["mono"], c.Values["mono"] == "")
	if _, ok := all["theme"]; !ok { // a file of its own must name a theme
		all["theme"] = json.RawMessage(`"breeze6"`)
		all["followDesktop"] = json.RawMessage("true")
	}
	text, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return p.h.write(p.lookFile(), string(text)+"\n", 0o600)
}

// backgrounds is where pictures for behind the windows come with the system.
const backgrounds = "/usr/share/backgrounds"

// pictures are the pictures that came with the system, by path, and their names.
func (p look) pictures() []Option {
	var out []Option
	filepath.WalkDir(p.h.path(backgrounds), func(path string, e fs.DirEntry, err error) error {
		ext := strings.ToLower(filepath.Ext(path))
		if err != nil || e.IsDir() || ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
			return nil
		}
		rel, _ := filepath.Rel(p.h.path(backgrounds), path)
		name := strings.TrimSuffix(rel, filepath.Ext(rel))
		if dir, file := filepath.Split(name); file == "default" && dir != "" {
			name = filepath.Clean(dir) // the default of clinux is "clinux"
		} else {
			name = file
		}
		name = strings.ReplaceAll(strings.ReplaceAll(name, "-", " "), "_", " ")
		out = append(out, Option{Value: filepath.Join(backgrounds, rel), Title: strings.ToUpper(name[:1]) + name[1:]})
		return nil
	})
	return out
}

// colours to choose from for a plain wallpaper.
var colours = Titled("#0b1d26", "Deep teal", "#1e2a38", "Slate", "#2d3a2e", "Forest", "#3b2f45", "Plum", "#4a4a4a", "Grey", "#000000", "Black")

const (
	ownPicture = "own"
	plainColor = "plain"
	usual      = "usual"
)

// wallpaper is the section about what is behind the windows.
func (p look) wallpaper() (Section, error) {
	saved, err := p.h.wanted()
	pictures := p.pictures()
	options := append([]Option{{Value: usual, Title: "The desktop's own"}}, pictures...)
	options = append(options, Option{Value: ownPicture, Title: "A picture of yours"}, Option{Value: plainColor, Title: "A plain colour"})
	values := Values{"picture": usual, "file": "", "color": colours[0].Value}
	if w := saved.Wallpaper; w != nil {
		switch _, shipped := FindOption(pictures, w.File); {
		case w.Color != "":
			values["picture"], values["color"] = plainColor, w.Color
		case shipped:
			values["picture"] = w.File
		case w.File != "":
			values["picture"], values["file"] = ownPicture, w.File
		}
	}
	return Section{ID: "wallpaper", Title: "Wallpaper", Export: true, Fields: []Field{
		{ID: "picture", Title: "Behind the windows", Kind: Choice, Required: true, Options: options},
		{ID: "file", Title: "Your picture", Help: "Its full path, such as /home/you/Pictures/sea.jpg, for a picture of yours", Kind: Text, When: "picture=" + ownPicture},
		{ID: "color", Title: "Colour", Help: "For a plain colour", Kind: Choice, Options: colours, When: "picture=" + plainColor},
	}, Records: single(values)}, err
}

func (p look) applyWallpaper(ctx context.Context, c Change) (*Request, error) {
	if p.d == nil || !p.d.draws() {
		return nil, Errorf("", "this desktop has no wallpaper to set")
	}
	var w wallpaper
	switch picture := c.Values["picture"]; {
	case picture == usual:
	case picture == plainColor:
		if _, ok := FindOption(colours, c.Values["color"]); !ok {
			return nil, Errorf("color", "choose a colour")
		}
		w.Color = c.Values["color"]
	case picture == ownPicture:
		file := strings.TrimSpace(c.Values["file"])
		if !filepath.IsAbs(file) {
			return nil, Errorf("file", "give the full path of a picture, from /")
		}
		ext := strings.ToLower(filepath.Ext(file))
		if ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
			return nil, Errorf("file", "a picture is a .png or .jpg file")
		}
		if st, err := os.Stat(p.h.path(file)); err != nil || !st.Mode().IsRegular() {
			return nil, Errorf("file", "there is no such picture")
		}
		w.File = file
	default:
		if _, ok := FindOption(p.pictures(), picture); !ok {
			return nil, wrongRequest(c)
		}
		w.File = picture
	}
	return nil, p.h.want(ctx, p.d, c.Replace, wanted{Wallpaper: &w})
}

var turns = Titled("slide", "Slides sideways", "cube", "Turns as a cube, sideways", "cube-up", "Turns as a cube, up and down", "none", "At once")

// effects is the section about how windows come and go.
func (p look) effects() (Section, error) {
	now := usualEffects
	saved, err := p.h.wanted()
	if saved.Effects != nil {
		now = *saved.Effects
	}
	turn := "none"
	switch {
	case now.Cube && now.Vertical:
		turn = "cube-up"
	case now.Cube:
		turn = "cube"
	case now.Slide:
		turn = "slide"
	}
	away := "scale"
	if now.Genie {
		away = "genie"
	}
	return Section{ID: "effects", Title: "Effects", Export: true, Fields: []Field{
		{ID: "fade", Title: "Windows fade in", Kind: Switch},
		{ID: "turn", Title: "Going to another workspace", Kind: Choice, Required: true, Options: turns},
		{ID: "wobbly", Title: "Windows wobble as they are dragged", Kind: Switch},
		{ID: "away", Title: "A window put away goes into the dock", Kind: Choice, Required: true,
			Options: Titled("scale", "Shrinking", "genie", "As a genie")},
	}, Records: single(Values{"fade": SwitchValue(now.Fade), "turn": turn, "wobbly": SwitchValue(now.Wobbly), "away": away})}, err
}

func (p look) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section == "fonts" {
		return nil, p.applyFonts(ctx, c)
	}
	if c.Section == "night" {
		return p.applyNight(ctx, c)
	}
	if c.Section == "accent" {
		return nil, p.applyAccent(c)
	}
	if c.Section == "wallpaper" {
		return p.applyWallpaper(ctx, c)
	}
	if c.Section == "frames" {
		return nil, p.applyFrames(ctx, c)
	}
	if c.Section == "everything" {
		return nil, p.applyEverything(ctx, c)
	}
	if c.Section == "colours" {
		if p.d == nil || !p.d.draws() {
			return nil, wrongRequest(c)
		}
		filter := c.Values["filter"]
		if _, ok := FindOption(colourFilters, filter); !ok {
			return nil, Errorf("filter", "there is no colour filter %q", filter)
		}
		if filter == noFilter {
			filter = ""
		}
		return nil, p.h.want(ctx, p.d, c.Replace, wanted{Colours: &screenFilter{Filter: filter}})
	}
	if c.Section == "effects" {
		turn := c.Values["turn"]
		if p.d == nil || !p.d.animates() {
			return nil, Errorf("", "this desktop has no effects to set")
		}
		if _, known := FindOption(turns, turn); !known {
			return nil, wrongRequest(c)
		}
		e := effects{Fade: c.Values["fade"] == On, Slide: turn == "slide", Cube: turn == "cube" || turn == "cube-up", Vertical: turn == "cube-up", Wobbly: c.Values["wobbly"] == On, Genie: c.Values["away"] == "genie"}
		return nil, p.h.want(ctx, p.d, c.Replace, wanted{Effects: &e})
	}
	if c.Values["style"] != "dark" && c.Values["style"] != "light" {
		return nil, wrongRequest(c)
	}
	dark, theme := "0", "Adwaita"
	if c.Values["style"] == "dark" {
		dark, theme = "1", "Adwaita-dark"
	}
	three := p.h.read(p.gtkFile("3.0"))
	values := [][2]string{{"gtk-application-prefer-dark-theme", dark}}
	// GTK 3 only knows themes by name. One that a person chose stays.
	if now := iniValue(three, "gtk-theme-name"); now == "" || now == "Adwaita" || now == "Adwaita-dark" {
		values = append(values, [2]string{"gtk-theme-name", theme})
	}
	if err := p.h.write(p.gtkFile("3.0"), withValues(three, values), 0o644); err != nil {
		return nil, err
	}
	four := p.h.read(p.gtkFile("4.0"))
	if err := p.h.write(p.gtkFile("4.0"), withValues(four, values[:1]), 0o644); err != nil {
		return nil, err
	}
	return nil, p.followStyle(ctx, c.Values["style"] == "dark", c.Replace)
}

// followStyle frames windows in the dark or light sibling of their look, as goframework
// programs show theirs.
func (p look) followStyle(ctx context.Context, dark, replace bool) error {
	f, ok := p.d.(framer)
	saved, _ := p.h.wanted()
	if !ok || p.d == nil || saved.Frames == nil || saved.Frames.Look == "" {
		return nil
	}
	looks, err := f.looks(ctx)
	if err != nil {
		return nil
	}
	if next := sibling(looks, saved.Frames.Look, dark); next != saved.Frames.Look {
		return p.h.want(ctx, p.d, replace, wanted{Frames: &frames{Look: next}})
	}
	return nil
}

// accents are the colours apps may draw what is chosen and pressed in.
var accents = Titled("", "The theme's own", "#3584e4", "Blue", "#2190a4", "Teal", "#3a944a", "Green", "#c88800", "Yellow",
	"#ed5b00", "Orange", "#e62d42", "Red", "#d56199", "Pink", "#9141ac", "Purple", "#6f8396", "Slate")

// appearanceFile is the person's look of the desktop that clinux's portal serves to apps.
func (p look) appearanceFile() string { return filepath.Join(p.config, "clinux", "appearance.json") }

func (p look) appearance() map[string]json.RawMessage {
	all := map[string]json.RawMessage{}
	json.Unmarshal([]byte(p.h.read(p.appearanceFile())), &all)
	return all
}

// accentSection is the colour of what is chosen and pressed, in apps that follow the
// desktop's (goframework, GTK, Qt and browsers through the portal).
func (p look) accentSection() Section {
	var now string
	json.Unmarshal(p.appearance()["accent"], &now)
	if _, ok := FindOption(accents, now); !ok {
		now = ""
	}
	return Section{ID: "accent", Title: "Accent colour", Help: "What is chosen and pressed, in apps that follow the desktop", Export: true, Fields: []Field{
		{ID: "color", Title: "Accent colour", Kind: Choice, Options: accents}}, Records: single(Values{"color": now})}
}

func (p look) applyAccent(c Change) error {
	color := c.Values["color"]
	if _, ok := FindOption(accents, color); !ok {
		return Errorf("color", "choose a colour")
	}
	all := p.appearance()
	if color == "" {
		delete(all, "accent")
	} else {
		b, _ := json.Marshal(color)
		all["accent"] = b
	}
	text, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return p.h.write(p.appearanceFile(), string(text)+"\n", 0o600)
}
