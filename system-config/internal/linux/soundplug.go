package linux

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/codemodify/alinux/system-config/devices"
)

// SoundPlugged applies device files to speakers and microphones as PipeWire offers
// them: those there when the session starts, and each one that comes later, a USB or
// Bluetooth headset included. It runs as the person, in their session.
type SoundPlugged struct {
	h    *Host
	Dirs []string // device files: the machine's, then the person's own
	seen map[int]bool
	devs map[int]map[string]any // PipeWire's devices, by id: nodes name theirs
}

func NewSoundPlugged(h *Host) *SoundPlugged {
	dirs := []string{devices.FilesDir}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, devices.UserDir))
	}
	return &SoundPlugged{h: h, Dirs: dirs}
}

// Watch follows PipeWire until ctx ends, starting it again when it stops.
func (s *SoundPlugged) Watch(ctx context.Context) {
	for ctx.Err() == nil {
		c := exec.CommandContext(ctx, "pw-dump", "--monitor", "--no-colors")
		out, err := c.StdoutPipe()
		if err == nil {
			err = c.Start()
		}
		if err == nil {
			err = s.Follow(ctx, out)
			_ = c.Wait()
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("follow sound devices: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second): // PipeWire starts again with the session
		}
	}
}

// Follow reads pw-dump's changes, one JSON list after another, and applies device
// files to each speaker and microphone the first time it is seen.
func (s *SoundPlugged) Follow(ctx context.Context, r io.Reader) error {
	s.seen, s.devs = map[int]bool{}, map[int]map[string]any{}
	in := json.NewDecoder(r)
	for {
		var changes []pwObject
		if err := in.Decode(&changes); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		var fresh []pwObject
		for _, o := range changes {
			if o.Info == nil {
				if o.Props == nil && o.Metadata == nil { // {"id": N, "info": null}: gone
					delete(s.seen, o.ID)
					delete(s.devs, o.ID)
				}
				continue
			}
			switch o.Type {
			case "PipeWire:Interface:Device":
				s.devs[o.ID] = o.Info.Props
			case "PipeWire:Interface:Node":
				class := prop(o.Info.Props, "media.class")
				if (class == "Audio/Sink" || class == "Audio/Source") && !s.seen[o.ID] {
					s.seen[o.ID] = true
					fresh = append(fresh, o)
				}
			}
		}
		for _, o := range fresh {
			s.apply(ctx, o)
		}
	}
}

func prop(m map[string]any, key string) string {
	switch v := m[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// soundProperties are what device files match a speaker or a microphone by.
func soundProperties(node map[string]any, device map[string]any) map[string]string {
	kind := "microphone"
	if prop(node, "media.class") == "Audio/Sink" {
		kind = "speakers"
	}
	id := func(key string) string {
		return strings.ToLower(strings.TrimPrefix(prop(device, key), "0x"))
	}
	out := map[string]string{"Kind": kind}
	for k, v := range map[string]string{
		"Name": prop(node, "node.name"), "Model": firstOf(prop(device, "device.product.name"), prop(node, "node.description")),
		"Maker": prop(device, "device.vendor.name"), "Vendor": id("device.vendor.id"), "Product": id("device.product.id"),
		"Bus": prop(device, "device.bus"), "Form": firstOf(prop(node, "device.form-factor"), prop(device, "device.form-factor")),
	} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// apply does what the device files say of one new speaker or microphone.
func (s *SoundPlugged) apply(ctx context.Context, o pwObject) {
	files, err := devices.ReadFiles(s.Dirs...)
	if err != nil {
		log.Printf("device files: %v", err)
	}
	if len(files) == 0 {
		return
	}
	device, _ := strconv.Atoi(prop(o.Info.Props, "device.id"))
	p := soundProperties(o.Info.Props, s.devs[device])
	said := devices.Settings(files, p)
	if len(said) == 0 {
		return
	}
	soundSet(ctx, s.h, o.ID, p, said)
	log.Printf("%s %s: device files say %v", p["Kind"], firstOf(p["Model"], p["Name"]), said)
}

func yes(s string) bool {
	switch strings.ToLower(s) {
	case "yes", "true", "on", "1":
		return true
	}
	return false
}

func no(s string) bool {
	switch strings.ToLower(s) {
	case "no", "false", "off", "0":
		return true
	}
	return false
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// WatchSoundDevices applies device files to the session's speakers and microphones
// until ctx ends; without PipeWire's tools there are none to watch.
func WatchSoundDevices(ctx context.Context) {
	if hasProgram("pw-dump") && hasProgram("wpctl") {
		NewSoundPlugged(NewHost("")).Watch(ctx)
	}
}

// SoundDevices are the session's speakers and microphones, by what device files match
// them by; none when PipeWire is not there.
func SoundDevices(ctx context.Context) []map[string]string {
	out, err := exec.CommandContext(ctx, "pw-dump", "--no-colors").Output()
	if err != nil {
		return nil
	}
	var list []map[string]string
	for _, n := range soundNodes(out) {
		list = append(list, n.props)
	}
	return list
}

// soundNode is a speaker or a microphone: PipeWire's id, and its properties.
type soundNode struct {
	id    int
	props map[string]string
}

func soundNodes(dump []byte) []soundNode {
	var objects []pwObject
	if json.Unmarshal(dump, &objects) != nil {
		return nil
	}
	devs := map[int]map[string]any{}
	for _, o := range objects {
		if o.Info != nil && o.Type == "PipeWire:Interface:Device" {
			devs[o.ID] = o.Info.Props
		}
	}
	var list []soundNode
	for _, o := range objects {
		if o.Info == nil || o.Type != "PipeWire:Interface:Node" {
			continue
		}
		if class := prop(o.Info.Props, "media.class"); class == "Audio/Sink" || class == "Audio/Source" {
			device, _ := strconv.Atoi(prop(o.Info.Props, "device.id"))
			list = append(list, soundNode{o.ID, soundProperties(o.Info.Props, devs[device])})
		}
	}
	return list
}

// soundSet does what device files say to a speaker or microphone, by PipeWire's id.
func soundSet(ctx context.Context, h *Host, node int, p, said map[string]string) {
	id := strconv.Itoa(node)
	wpctl := func(args ...string) {
		if _, err := h.Run(ctx, "", "wpctl", args...); err != nil {
			log.Printf("%s: wpctl %s: %v", p["Model"], strings.Join(args, " "), err)
		}
	}
	if yes(said["Default"]) {
		wpctl("set-default", id)
	}
	if n, err := strconv.Atoi(said["Volume"]); err == nil && n >= 0 && n <= 150 {
		wpctl("set-volume", id, strconv.Itoa(n)+"%")
	}
	if m := said["Mute"]; yes(m) || no(m) {
		mute := "0"
		if yes(m) {
			mute = "1"
		}
		wpctl("set-mute", id, mute)
	}
}
