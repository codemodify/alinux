package linux

import (
	"bufio"
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
)

// direct is a desktop that takes settings itself and keeps them, through the socket
// desktop-settings in the session's folder. A request and its answer are a line of JSON:
//
//	{"ask": true}                            {"screens": [...], "input": {...}, "touchpad": true,
//	                                          "languages": [{"id": "ru", "name": "Russian"}]}
//	{"set": {"screens": {}, "input": {}, "idle": {}, "effects": {}}}    {} or {"error": "why not"}
//
// Set is everything that was ever set, in the form of wanted; nothing else holds any more.
type direct struct{}

func directSocket() string { return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "desktop-settings") }

type directAnswer struct {
	Error   string
	Screens []struct {
		Name, Model string
		Modes       []string
		screenSetup
	}
	Input     input
	Touchpad  bool
	Languages []typed
	Typing    []string
	Devices   []inputDevice
	Looks     []frameLook
	Shortcuts []binding
}

// inputDevice is a keyboard, mouse, touchpad, touchscreen or tablet as the desktop
// tells of it: its settings in the keys of the device files, what it has now and what it
// has without a file of its own. It has only the keys of what it can do.
type inputDevice struct {
	Event, Name, Kind, Vendor, Product, Bus string
	Now, Usual                              map[string]string
}

// devicesDesktop is a desktop that sets each input device by itself.
type devicesDesktop interface {
	inputDevices(ctx context.Context) ([]inputDevice, error)
	// devicesChanged has it read the device files again.
	devicesChanged(ctx context.Context) error
}

func (d direct) inputDevices(ctx context.Context) ([]inputDevice, error) {
	a, err := d.talk(ctx, map[string]bool{"ask": true})
	return a.Devices, err
}

func (d direct) devicesChanged(ctx context.Context) error {
	_, err := d.talk(ctx, map[string]bool{"devices": true})
	return err
}

func (direct) talk(ctx context.Context, request any) (a directAnswer, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", directSocket())
	if err != nil {
		return a, Errorf("", "these settings are only there while the desktop runs")
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	if err = json.NewEncoder(c).Encode(request); err == nil {
		err = json.NewDecoder(bufio.NewReader(c)).Decode(&a)
	}
	if err != nil {
		return a, Errorf("", "the desktop does not answer: %v", err)
	}
	if a.Error != "" {
		return a, Errorf("", "the desktop refused this: %s", a.Error)
	}
	return a, nil
}

func (d direct) screens(ctx context.Context) ([]screen, error) {
	a, err := d.talk(ctx, map[string]bool{"ask": true})
	if err != nil {
		return nil, err
	}
	models := map[string]int{}
	for _, s := range a.Screens {
		models[s.Model]++
	}
	var out []screen
	for _, s := range a.Screens {
		if models[s.Model] > 1 {
			s.Model = "" // two of the same: only the socket tells them apart
		}
		out = append(out, screen{Name: s.Name, Model: s.Model, Modes: s.Modes, screenSetup: s.screenSetup})
	}
	return out, nil
}

func (d direct) input(ctx context.Context) (input, error) {
	a, err := d.talk(ctx, map[string]bool{"ask": true})
	a.Input.touchpad, a.Input.known, a.Input.typing = a.Touchpad, a.Languages, a.Typing
	return a.Input, err
}

// looks are those it can frame windows in.
func (d direct) looks(ctx context.Context) ([]frameLook, error) {
	a, err := d.talk(ctx, map[string]bool{"ask": true})
	return a.Looks, err
}

// Locking and darkening are among its settings.
func (direct) idles() bool { return true }

// Its effects are among its settings too.
func (direct) animates() bool { return true }
func (direct) draws() bool    { return true }

func (d direct) show(ctx context.Context, all, now wanted, _ bool) error {
	if _, err := d.talk(ctx, map[string]wanted{"set": all}); err != nil {
		return err
	}
	return settled(ctx, d, now)
}

func (d direct) identify(ctx context.Context) error {
	_, err := d.talk(ctx, map[string]bool{"identify": true})
	return err
}

// running is the desktop that runs now.
type running struct{ h *Host }

func (r running) now() desktop {
	if s, err := os.Stat(directSocket()); err == nil && s.Mode()&fs.ModeSocket != 0 {
		return direct{}
	}
	return hyprland{r.h}
}

func (r running) screens(ctx context.Context) ([]screen, error) { return r.now().screens(ctx) }
func (r running) input(ctx context.Context) (input, error)      { return r.now().input(ctx) }
func (r running) idles() bool                                   { return r.now().idles() }
func (r running) animates() bool                                { return r.now().animates() }
func (r running) draws() bool                                   { return r.now().draws() }
func (r running) identify(ctx context.Context) error            { return r.now().identify(ctx) }
func (r running) show(ctx context.Context, all, now wanted, replace bool) error {
	return r.now().show(ctx, all, now, replace)
}

// looks are those the desktop that runs can frame windows in; none for one that cannot.
func (r running) looks(ctx context.Context) ([]frameLook, error) {
	if f, ok := r.now().(framer); ok {
		return f.looks(ctx)
	}
	return nil, nil
}

// framer is a desktop that frames windows in a look chosen.
type framer interface {
	looks(ctx context.Context) ([]frameLook, error)
}

// devices is the desktop that sets each input device by itself, if the one that runs does.
func (r running) devices() devicesDesktop {
	d, _ := r.now().(devicesDesktop)
	return d
}
