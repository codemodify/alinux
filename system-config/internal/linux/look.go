package linux

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
	if p.d != nil && p.d.animates() {
		s, err := p.effects()
		if err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	if p.d != nil && p.d.wallpapers() {
		s, err := p.wallpaper()
		if err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	return all, nil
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
		{ID: "file", Title: "Your picture", Help: "Its full path, such as /home/you/Pictures/sea.jpg, for a picture of yours", Kind: Text},
		{ID: "color", Title: "Colour", Help: "For a plain colour", Kind: Choice, Options: colours},
	}, Records: single(values)}, err
}

func (p look) applyWallpaper(ctx context.Context, c Change) (*Request, error) {
	if p.d == nil || !p.d.wallpapers() {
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
	return Section{ID: "effects", Title: "Effects", Export: true, Fields: []Field{
		{ID: "fade", Title: "Windows fade in", Kind: Switch},
		{ID: "turn", Title: "Going to another workspace", Kind: Choice, Required: true, Options: turns},
		{ID: "wobbly", Title: "Windows wobble as they are dragged", Kind: Switch},
	}, Records: single(Values{"fade": SwitchValue(now.Fade), "turn": turn, "wobbly": SwitchValue(now.Wobbly)})}, err
}

func (p look) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section == "wallpaper" {
		return p.applyWallpaper(ctx, c)
	}
	if c.Section == "effects" {
		turn := c.Values["turn"]
		if p.d == nil || !p.d.animates() {
			return nil, Errorf("", "this desktop has no effects to set")
		}
		if _, known := FindOption(turns, turn); !known {
			return nil, wrongRequest(c)
		}
		e := effects{Fade: c.Values["fade"] == On, Slide: turn == "slide", Cube: turn == "cube" || turn == "cube-up", Vertical: turn == "cube-up", Wobbly: c.Values["wobbly"] == On}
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
	return nil, p.h.write(p.gtkFile("4.0"), withValues(four, values[:1]), 0o644)
}
