package linux

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/codemodify/alinux/system-config/devices"
	. "github.com/codemodify/alinux/system-config/settings"
)

// ownDevices are settings for one device at a time, the person's own: each is a
// device file in ~/.config/system-config/devices, read where the device is used (the
// window manager for mice, the person's settings service for sound and drives).
type ownDevices struct {
	h   *Host
	d   desktop // nil without a desktop: mice and touchpads are then not offered
	dir string  // the person's device files
}

func newOwnDevices(h *Host, d desktop) ownDevices {
	home, _ := os.UserHomeDir()
	return ownDevices{h: h, d: d, dir: filepath.Join(home, devices.UserDir)}
}

func (ownDevices) About() Area {
	return Area{ID: "devices", Title: "Devices", Help: "Settings for one mouse, headset or drive, kept for when it comes back"}
}

var asForAll = Titled("", "As for all", "yes", "Yes", "no", "No")

// owned is a device of a section: its file's name, what the file matches it by, and
// how it is named.
type owned struct {
	name, title string
	match       map[string]string
	properties  map[string]string
	node        int // PipeWire's, for speakers and microphones
}

// The settings of each section, and the device file keys they are kept as.
var ownFields = map[string][]struct{ field, key string }{
	"pointing": {{"speed", "Speed"}, {"left", "LeftHanded"}, {"natural", "Natural"}, {"tap", "Tap"}},
	"sound":    {{"default", "Default"}, {"volume", "Volume"}, {"mute", "Mute"}},
	"drives":   {{"open", "Open"}},
}

func (p ownDevices) list(ctx context.Context, section string) []owned {
	var out []owned
	switch section {
	case "pointing":
		for _, d := range devices.Root(p.h.Root).Inputs() {
			if d.Kind == "mouse" || d.Kind == "touchpad" {
				out = append(out, owned{name: fileName(d.Kind, d.Name), title: d.Name,
					match:      map[string]string{"Kind": d.Kind, "Vendor": d.Vendor, "Product": d.Product, "Model": d.Name},
					properties: d.Properties()})
			}
		}
	case "sound":
		dump, err := p.h.Run(ctx, "", "pw-dump", "--no-colors")
		if err != nil {
			return nil
		}
		for _, n := range soundNodes([]byte(dump)) {
			title := firstOf(n.props["Model"], n.props["Name"])
			out = append(out, owned{name: fileName(n.props["Kind"], n.props["Name"]), title: title + " (" + n.props["Kind"] + ")",
				match: map[string]string{"Kind": n.props["Kind"], "Name": n.props["Name"]}, properties: n.props, node: n.id})
		}
	case "drives":
		for _, v := range devices.Root(p.h.Root).Volumes() {
			if !v.Removable || v.Format == "" || v.Format == "crypto_LUKS" { // that one takes a passphrase
				continue
			}
			match := map[string]string{"Kind": "disk", "UUID": v.UUID}
			if v.UUID == "" {
				match = map[string]string{"Kind": "disk", "Label": v.Label, "Serial": v.Serial}
			}
			title := firstOf(v.Label, v.Device)
			if name := strings.TrimSpace(v.Maker + " " + v.Model); name != "" {
				title += " (" + name + ")"
			}
			out = append(out, owned{name: fileName("disk", firstOf(v.UUID, v.Label+"-"+v.Serial)), title: title, match: match, properties: v.Properties()})
		}
	}
	for i := range out {
		for k, v := range out[i].match {
			if v == "" {
				delete(out[i].match, k)
			}
		}
	}
	return out
}

// fileName is a device's file name, from its kind and name: "mouse-logitech-usb-mouse".
func fileName(kind, name string) string {
	slug := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r - 'A' + 'a'
		}
		return '-'
	}, kind+"-"+name)
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	return strings.Trim(slug, "-")
}

func (p ownDevices) Read(ctx context.Context) ([]Section, error) {
	files, _ := devices.ReadFiles(p.dir) // one that cannot be read does nothing anywhere
	sections := []Section{}
	for _, s := range []Section{
		{ID: "pointing", Title: "Mice and touchpads", List: true, Fields: []Field{
			{ID: "speed", Title: "Speed", Help: "From -100, slow, to 100, fast; empty for the speed of every mouse", Kind: Text},
			{ID: "left", Title: "Left-handed", Kind: Choice, Options: asForAll},
			{ID: "natural", Title: "Scroll as on a phone", Kind: Choice, Options: asForAll},
			{ID: "tap", Title: "Tap to click", Help: "Touchpads", Kind: Choice, Options: asForAll},
		}},
		{ID: "sound", Title: "Speakers and microphones", List: true, Fields: []Field{
			{ID: "default", Title: "Use it when it comes", Kind: Choice, Options: Titled("", "No", "yes", "Yes")},
			{ID: "volume", Title: "Volume when it comes", Help: "Percent, up to 150; empty to leave it", Kind: Text},
			{ID: "mute", Title: "Muted when it comes", Kind: Choice, Options: Titled("", "As it was", "yes", "Yes", "no", "No")},
		}},
		{ID: "drives", Title: "Drives", List: true, Fields: []Field{
			{ID: "open", Title: "Open when plugged in", Kind: Choice, Options: Titled("", "No", "yes", "Yes")},
		}},
	} {
		if s.ID == "pointing" && p.d == nil {
			continue
		}
		for _, o := range p.list(ctx, s.ID) {
			said := devices.Settings(files, o.properties)
			v := Values{}
			for _, f := range ownFields[s.ID] {
				v[f.field] = said[f.key]
				// A file written by hand may say it in other words.
				if field, _ := FindField(s.Fields, f.field); field.Kind == Choice {
					switch {
					case yes(said[f.key]):
						v[f.field] = "yes"
					case no(said[f.key]):
						v[f.field] = "no"
					}
					if _, ok := FindOption(field.Options, v[f.field]); !ok {
						v[f.field] = ""
					}
				}
			}
			s.Records = append(s.Records, Record{Key: o.name, Title: o.title, Values: v})
		}
		if len(s.Records) > 0 {
			sections = append(sections, s)
		}
	}
	return sections, nil
}

func (p ownDevices) Apply(ctx context.Context, c Change) (*Request, error) {
	keys, known := ownFields[c.Section]
	if !known {
		return nil, wrongRequest(c)
	}
	var device *owned
	for _, o := range p.list(ctx, c.Section) {
		if o.name == c.Key {
			device = &o
			break
		}
	}
	if device == nil {
		return nil, Errorf("", "%s is not here now", c.Key)
	}
	number := func(field string, low, high int) error {
		if v := c.Values[field]; v != "" {
			if n, err := strconv.Atoi(v); err != nil || n < low || n > high {
				return Errorf(field, "a number from %d to %d, or empty", low, high)
			}
		}
		return nil
	}
	if err := number("speed", -100, 100); err != nil {
		return nil, err
	}
	if err := number("volume", 0, 150); err != nil {
		return nil, err
	}
	f := ownFile(device.name, device.match)
	for _, k := range keys {
		if v := c.Values[k.field]; v != "" {
			f.Device[k.key] = v
		}
	}
	if err := devices.WriteFile(p.dir, f); err != nil {
		return nil, err
	}
	// The device takes it now, not only when it comes again.
	switch c.Section {
	case "pointing":
		if i, err := p.d.input(ctx); err == nil {
			_ = p.h.want(ctx, p.d, c.Replace, wanted{Input: &i})
		}
	case "sound":
		files, _ := devices.ReadFiles(p.dir)
		soundSet(ctx, p.h, device.node, device.properties, devices.Settings(files, device.properties))
	}
	return &Request{Area: "devices", Section: c.Section, Key: c.Key, Values: c.Before}, nil
}

// ownFile is a device file to write: a name, what it matches, nothing to do yet.
func ownFile(name string, match map[string]string) devices.File {
	return devices.File{Name: name, Match: match, Device: map[string]string{}}
}
