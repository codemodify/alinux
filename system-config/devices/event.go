package devices

import (
	"bytes"
	"strings"
)

// Event is a device coming or going, as the kernel tells it.
type Event struct {
	Action    string // "add", "remove", "change", "bind", ...
	Subsystem string // "block", "usb", "input", "drm", "net", ...
	Path      string // under /sys: "/devices/pci0000:00/..."
	Values    map[string]string
}

// parseEvent reads one kernel message: "action@path", then KEY=value, each ended by
// a zero byte. Messages of udev's own (they start with "libudev") are not the kernel's.
func parseEvent(b []byte) (Event, bool) {
	parts := bytes.Split(bytes.TrimRight(b, "\x00"), []byte{0})
	if len(parts) < 2 || !bytes.Contains(parts[0], []byte("@")) {
		return Event{}, false
	}
	e := Event{Values: map[string]string{}}
	for _, p := range parts[1:] {
		if k, v, ok := strings.Cut(string(p), "="); ok {
			e.Values[k] = v
		}
	}
	e.Action, e.Subsystem, e.Path = e.Values["ACTION"], e.Values["SUBSYSTEM"], e.Values["DEVPATH"]
	return e, e.Action != "" && e.Path != ""
}
