package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/codemodify/alinux/system-config/devices"
	"github.com/codemodify/alinux/system-config/internal/linux"
)

type devicesFlags struct {
	Files string `flagName:"files" flagDescription:"The machine's folder of device files; the person's own, ~/.config/system-config/devices, comes after it" flagDefault:"/etc/system-config/devices"`
}

// listed is one device as the devices command shows it.
type listed struct {
	Properties map[string]string `json:"properties"`
	Files      []string          `json:"files"`    // the device files that fit it, in order
	Settings   map[string]string `json:"settings"` // what they give it together
}

// sound lists the session's speakers and microphones; tests leave it out.
var sound = linux.SoundDevices

// listDevices shows every device with what a device file can match it by, and the
// files that fit it: the machine's, then the person's own. It needs no service: it
// reads what the kernel and udev know.
func listDevices(out io.Writer, root devices.Root, dirs []string, asJSON bool) error {
	files, err := devices.ReadFiles(dirs...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "system-config:", printable(err.Error())) // the others still count
	}
	m, err := root.Read()
	if err != nil {
		return err
	}
	var all []listed
	add := func(p map[string]string) {
		l := listed{Properties: p, Files: []string{}, Settings: devices.Settings(files, p)}
		for _, f := range files {
			if f.Matches(p) {
				l.Files = append(l.Files, f.Name)
			}
		}
		all = append(all, l)
	}
	for _, v := range root.Volumes() {
		add(v.Properties())
	}
	for _, d := range root.Inputs() {
		if d.Kind != "" {
			add(d.Properties())
		}
	}
	for _, p := range sound(context.Background()) {
		add(p)
	}
	for _, d := range m.Devices {
		if !d.Hub() {
			add(d.Properties())
		}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(all)
	}
	for i, l := range all {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, title(l.Properties))
		for _, k := range slices.Sorted(maps.Keys(l.Properties)) {
			fmt.Fprintf(out, "    %s=%s\n", k, printable(l.Properties[k]))
		}
		if len(l.Files) > 0 {
			fmt.Fprintln(out, "  files:", strings.Join(l.Files, ", "))
			for _, k := range slices.Sorted(maps.Keys(l.Settings)) {
				fmt.Fprintf(out, "    %s=%s\n", k, printable(l.Settings[k]))
			}
		}
	}
	return nil
}

// title names a device in one line: "disk /dev/sdb1 PHOTOS (SanDisk Cruzer Blade)".
func title(p map[string]string) string {
	var words []string
	for _, k := range []string{"Kind", "Device", "Label"} {
		if p[k] != "" {
			words = append(words, p[k])
		}
	}
	if p["Device"] == "" {
		words = append(words, p["Bus"], p["Slot"], p["Event"])
	}
	if p["Kind"] == "speakers" || p["Kind"] == "microphone" {
		words = append(words, p["Name"])
	}
	if name := strings.TrimSpace(p["Maker"] + " " + p["Model"]); name != "" {
		words = append(words, "("+name+")")
	}
	return printable(strings.Join(slices.DeleteFunc(words, func(w string) bool { return w == "" }), " "))
}
