package linux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/settings"
)

// desktop is the program that draws the screens and reads the mouse and keyboard.
// Screens and input belong to the person who is logged in, and only exist while
// their desktop runs.
type desktop interface {
	screens(ctx context.Context) ([]screen, error)
	input(ctx context.Context) (input, error)
	// idles reports whether it can lock and darken when nobody is there.
	idles() bool
	// animates reports whether it has effects, such as windows that fade in.
	animates() bool
	// draws reports whether it draws what is behind the windows and the pointer, as
	// clinux's display does, so that they can be set.
	draws() bool
	// identify has each screen show its name for a few seconds.
	identify(ctx context.Context) error
	// show makes now so at once, and all of it at every later start.
	show(ctx context.Context, all, now wanted, replace bool) error
}

type screen struct {
	Name  string   // the socket: eDP-1, DP-2
	Model string   // the same wherever it is plugged in; "" when not known
	Modes []string // 1920x1080@60.00
	screenSetup
}

type screenSetup struct {
	On       bool    `json:"on"`
	Mode     string  `json:"mode"`
	Scale    float64 `json:"scale"`
	X        int     `json:"x"`
	Y        int     `json:"y"`
	Rotation int     `json:"rotation"` // quarter turns
	// Main is the screen the pointer starts on, and the one shown over remote
	// graphics; without one, the machine's own.
	Main bool `json:"main,omitempty"`
}

// key names a screen in the saved settings.
func (s screen) key() string {
	if s.Model != "" {
		return "desc:" + s.Model
	}
	return s.Name
}

type input struct {
	Speed       float64 `json:"speed"` // -1 to 1
	Flat        bool    `json:"flat"`  // the same distance at any speed
	LeftHanded  bool    `json:"left_handed"`
	Natural     bool    `json:"natural"`
	PadTap      bool    `json:"pad_tap"`
	PadNatural  bool    `json:"pad_natural"`
	PadQuiet    bool    `json:"pad_quiet"` // off while typing
	RepeatRate  int     `json:"repeat_rate"`
	RepeatDelay int     `json:"repeat_delay"`
	NumLock     bool    `json:"num_lock"`
	// NumLockLast has Num Lock as it was when the desktop ended, in the place of NumLock.
	NumLockLast bool `json:"num_lock_last,omitempty"`
	NoRepeat    bool `json:"no_repeat,omitempty"` // held keys do not repeat
	// Model is the kind of keyboard, as "pc105"; "" is the machine's.
	Model string `json:"model,omitempty"`
	// PointerSize is how much larger than usual the pointer is: 0 or 1 is usual.
	PointerSize float64 `json:"pointer_size,omitempty"`
	// Languages can be typed in besides those of the machine's keyboard.
	Languages []string `json:"languages,omitempty"`
	// StickyKeys, SlowKeys and BounceKeys help with typing; the times in milliseconds,
	// 0 for off.
	StickyKeys bool `json:"sticky_keys,omitempty"`
	SlowKeys   int  `json:"slow_keys,omitempty"`
	BounceKeys int  `json:"bounce_keys,omitempty"`

	touchpad bool
	known    []typed  // the languages there are; none where the desktop has no choice
	typing   []string // the IDs of those the keyboard types in now, in their order
}

// typed is a language to type in, as the desktop calls it and as people do.
type typed struct{ ID, Name string }

// wanted is what was set with this tool. What was never set stays the desktop's.
type wanted struct {
	Screens map[string]screenSetup `json:"screens,omitempty"`
	Input   *input                 `json:"input,omitempty"`
	Idle    *idle                  `json:"idle,omitempty"`
	Effects *effects               `json:"effects,omitempty"`
	// Wallpaper is nil for the desktop's own picture.
	Wallpaper *wallpaper `json:"wallpaper,omitempty"`
	// Night is night light; nil is never.
	Night *night `json:"night,omitempty"`
	// Remote shows the desktop over VNC; nil is to nobody.
	Remote *remoteDesk `json:"remote,omitempty"`
	// Frames is the look of the frames round windows; nil is the desktop's own.
	Frames *frames `json:"frames,omitempty"`
	// Keys are the shortcuts changed, and the person's own; nil is all as they came.
	Keys *keys `json:"keys,omitempty"`
	// Colours is a colour filter; nil is none.
	Colours *screenFilter `json:"colours,omitempty"`
	// Arrange is how a workspace arranges its windows at first: "tile", "strip" or
	// "stages"; nil is floating.
	Arrange *string `json:"arrange,omitempty"`
}

// frames are the look of windows' frames: their border, title bar and buttons. Look is
// one of goframework's looks, by name; empty is the desktop's own.
type frames struct {
	Look string `json:"look,omitempty"`
}

// frameLook is a look a desktop can frame windows in.
type frameLook struct {
	Name, Title, Lineage string
	Year                 int
	Dark                 bool
}

// remoteDesk is the desktop shown over the network (graphics.go).
type remoteDesk struct {
	VNC      bool   `json:"vnc"`
	RDP      bool   `json:"rdp,omitempty"`
	Password string `json:"password,omitempty"`
}

// night makes the screens warmer, as a light of Warmth kelvin, from From to To ("20:00"
// to "07:00"); with neither, all day.
type night struct {
	Warmth int    `json:"warmth"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
}

// wallpaper is a picture, or a plain colour when Color is set: "#203040".
type wallpaper struct {
	File  string `json:"file,omitempty"`
	Color string `json:"color,omitempty"`
}

// effects are how windows come and go. The cube turns between workspaces in the place of
// sliding.
type effects struct {
	Fade   bool `json:"fade"`   // windows that come are faded in
	Slide  bool `json:"slide"`  // workspaces slide sideways
	Cube   bool `json:"cube"`   // workspaces turn as the sides of a cube
	Wobbly bool `json:"wobbly"` // a window that is dragged wobbles
	// Vertical turns the cube up and down: the next workspace comes from below.
	Vertical bool `json:"vertical,omitempty"`
	// Genie pours a window put away into its picture on the dock; else it shrinks there.
	Genie bool `json:"genie,omitempty"`
}

// usualEffects hold until something else is set; they are the desktop's own.
var usualEffects = effects{Fade: true, Slide: true}

// idle is what happens when nobody touches the machine, in minutes; 0 is never.
type idle struct {
	Lock int `json:"lock"`
	Dark int `json:"dark"`
}

// usualIdle holds until something else is set.
var usualIdle = idle{Lock: 10, Dark: 15}

func (h *Host) wantedFile() string { return filepath.Join(h.State, "desktop.json") }

func (h *Host) wanted() (wanted, error) {
	w := wanted{}
	text, err := os.ReadFile(h.wantedFile())
	if err == nil {
		if err = json.Unmarshal(text, &w); err != nil {
			return w, fmt.Errorf("%s: %w", h.wantedFile(), err)
		}
	} else if !os.IsNotExist(err) {
		return w, err
	}
	if w.Screens == nil {
		w.Screens = map[string]screenSetup{}
	}
	return w, nil
}

// want adds to what is saved, and shows what was added.
func (h *Host) want(ctx context.Context, d desktop, replace bool, now wanted) error {
	old, err := h.wanted()
	if err != nil {
		return err
	}
	w := wanted{Screens: maps.Clone(old.Screens), Input: old.Input, Idle: old.Idle, Effects: old.Effects, Wallpaper: old.Wallpaper, Night: old.Night, Remote: old.Remote, Frames: old.Frames, Keys: old.Keys, Colours: old.Colours, Arrange: old.Arrange}
	maps.Copy(w.Screens, now.Screens)
	if now.Input != nil {
		w.Input = now.Input
	}
	if now.Idle != nil {
		w.Idle = now.Idle
	}
	if now.Effects != nil {
		w.Effects = now.Effects
	}
	if now.Wallpaper != nil {
		w.Wallpaper = now.Wallpaper
		if *w.Wallpaper == (wallpaper{}) { // the desktop's own again
			w.Wallpaper = nil
		}
	}
	if now.Night != nil {
		w.Night = now.Night
		if w.Night.Warmth == 0 { // off again
			w.Night = nil
		}
	}
	if now.Frames != nil {
		w.Frames = now.Frames
		if *w.Frames == (frames{}) {
			w.Frames = nil
		}
	}
	if now.Colours != nil {
		w.Colours = now.Colours
		if *w.Colours == (screenFilter{}) {
			w.Colours = nil
		}
	}
	if now.Keys != nil {
		w.Keys = now.Keys
		if len(w.Keys.Changed) == 0 && len(w.Keys.Own) == 0 {
			w.Keys = nil
		}
	}
	if now.Arrange != nil {
		w.Arrange = now.Arrange
		if *w.Arrange == "" {
			w.Arrange = nil
		}
	}
	if now.Remote != nil {
		w.Remote = now.Remote
		if *w.Remote == (remoteDesk{}) {
			w.Remote = nil
		}
	}
	if err = d.show(ctx, w, now, replace); err != nil {
		var known *settings.Error
		if errors.As(err, &known) && known.Code == settings.ByHand {
			return err
		}
		// What was refused must not be tried again at the next start.
		return errors.Join(err, d.show(ctx, old, wanted{}, true))
	}
	text, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return engine.WriteFile(h.wantedFile(), append(text, '\n'), 0o600)
}

// size is the screen's width and height as windows see it.
func (s screenSetup) size() (int, int) {
	var width, height int
	fmt.Sscanf(s.Mode, "%dx%d", &width, &height)
	if s.Rotation%2 == 1 {
		width, height = height, width
	}
	if s.Scale > 0 {
		width, height = int(float64(width)/s.Scale+0.5), int(float64(height)/s.Scale+0.5)
	}
	return width, height
}

// Scales are multiples of 1/120, the steps Wayland has.
const scaleStep = 120

// scales are those a resolution divides into whole points with. Others blur.
func scales(mode string) []int {
	var width, height int
	if n, _ := fmt.Sscanf(mode, "%dx%d", &width, &height); n != 2 {
		return []int{scaleStep}
	}
	var out []int
	for s := scaleStep; s <= 3*scaleStep; s++ {
		// Less than this is too small for the windows of a desktop.
		if width*scaleStep%s == 0 && height*scaleStep%s == 0 && (s == scaleStep || min(width, height)*scaleStep/s >= 480) {
			out = append(out, s)
		}
	}
	return out
}

func percent(scale int) string { return strconv.Itoa((scale*100 + scaleStep/2) / scaleStep) }

func steps(scale float64) int { return int(scale*scaleStep + 0.5) }

func nearest(all []int, scale float64) int {
	want := steps(scale)
	return slices.MinFunc(all, func(a, b int) int { return max(a-want, want-a) - max(b-want, want-b) })
}

// modeTitle writes 1920x1080@59.94 for people.
func modeTitle(mode string) string {
	size, rate, _ := strings.Cut(mode, "@")
	width, height, _ := strings.Cut(size, "x")
	return fmt.Sprintf("%s × %s, %s Hz", width, height, strings.TrimSuffix(strings.TrimRight(rate, "0"), "."))
}

// settled waits until the screens show what was asked. A screen that can not do
// it is left as it was, without an error from the desktop.
func settled(ctx context.Context, d desktop, w wanted) error {
	for try := 0; ; try++ {
		all, err := d.screens(ctx)
		if err != nil {
			return err
		}
		wrong := ""
		for _, s := range all {
			if asked, ok := w.Screens[s.key()]; ok && (asked.On != s.On || asked.On && (asked.Mode != s.Mode || math.Abs(asked.Scale-s.Scale) > 0.01)) {
				wrong = s.Name
			}
		}
		if wrong == "" {
			return nil
		}
		if try == settleTries {
			return settings.Errorf("", "%s did not accept this", wrong)
		}
		time.Sleep(settleWait)
	}
}

const settleTries = 20

var settleWait = 150 * time.Millisecond
