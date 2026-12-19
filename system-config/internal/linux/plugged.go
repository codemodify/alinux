package linux

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codemodify/alinux/system-config/devices"
	. "github.com/codemodify/alinux/system-config/settings"
)

// Plugged is the daemon's answer to a device that comes or goes: a drive a device
// file names opens for the user at the screen, and a drive pulled out without being
// made safe leaves no open place behind.
type Plugged struct {
	h     *Host
	Files string // the device files' folder, devices.FilesDir on a real machine
	// AtScreen is the account in front of the machine, "" when nobody is.
	AtScreen func(ctx context.Context) string
}

func NewPlugged(h *Host) *Plugged {
	return &Plugged{h: h, Files: devices.FilesDir, AtScreen: func(ctx context.Context) string { return atScreen(ctx, h) }}
}

// Watch handles the kernel's device events until ctx ends.
func (p *Plugged) Watch(ctx context.Context, events <-chan devices.Event) {
	for e := range events {
		if e.Subsystem != "block" || e.Values["DEVNAME"] == "" {
			continue
		}
		device := "/dev/" + e.Values["DEVNAME"]
		switch e.Action {
		case "add":
			go p.Added(ctx, device)
		case "remove":
			p.Removed(ctx, device)
		}
	}
}

// Added opens a removable volume when a device file asks for it.
func (p *Plugged) Added(ctx context.Context, device string) {
	files, err := devices.ReadFiles(p.h.path(p.Files))
	if err != nil {
		log.Printf("device files: %v", err)
	}
	if len(files) == 0 {
		return
	}
	v, ok := p.volume(ctx, device)
	if !ok {
		return
	}
	settings := devices.Settings(files, v.Properties())
	if settings["Open"] != "yes" {
		return
	}
	who := p.AtScreen(ctx)
	if who == "" {
		return // nobody to open it for; it opens by hand later
	}
	c := Change{Request: Request{Area: "disks", Section: "volumes", Key: device, Action: "open"},
		Before: Values{"format": v.Format, "label": v.Label}, User: who}
	if _, err := (disks{p.h}).Apply(ctx, c); err != nil {
		log.Printf("open %s for %s: %v", device, who, err)
		return
	}
	log.Printf("opened %s for %s, as a device file asks", device, who)
}

// volume waits for a new volume's format to be known: udev reads it a moment after
// the kernel tells of the device. Only removable volumes with a format count.
func (p *Plugged) volume(ctx context.Context, device string) (devices.Volume, bool) {
	for try := 0; try < 20; try++ {
		v, ok := devices.Root(p.h.Root).Volume(device)
		if !ok || !v.Removable {
			return v, false // gone again, or not one to pull out
		}
		if v.Format != "" {
			return v, v.Format != "crypto_LUKS" && v.Format != "swap"
		}
		select {
		case <-ctx.Done():
			return v, false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return devices.Volume{}, false
}

// Removed lets go of a volume pulled out while open, and removes its empty folder.
func (p *Plugged) Removed(ctx context.Context, device string) {
	mountinfo := p.h.read("proc/self/mountinfo")
	// An encrypted volume is mounted from its unlocked side, which is then locked.
	unlocked := unlockedPrefix + filepath.Base(device)
	if inside := mountedFrom(mountinfo, "/dev/mapper/"+unlocked); len(inside) > 0 {
		for _, place := range inside {
			p.letGo(ctx, device, place)
		}
		if _, err := p.h.Run(ctx, "", "cryptsetup", "close", "--", unlocked); err != nil {
			log.Printf("lock %s again: %v", unlocked, err)
		}
	}
	for _, place := range mountedFrom(mountinfo, device) {
		p.letGo(ctx, device, place)
	}
}

func (p *Plugged) letGo(ctx context.Context, device, place string) {
	if !strings.HasPrefix(place, mediaRoot+"/") {
		return // opened by someone else, some other way: theirs to close
	}
	if _, err := p.h.Run(ctx, "", "umount", "--lazy", "--", place); err != nil {
		log.Printf("let go of %s: %v", place, err)
		return
	}
	_ = os.Remove(p.h.path(place))
	log.Printf("%s was pulled out while open at %s", device, place)
}

// mountedFrom lists where a device is mounted, from /proc/self/mountinfo.
func mountedFrom(mountinfo, device string) []string {
	var out []string
	for _, line := range strings.Split(mountinfo, "\n") {
		before, after, ok := strings.Cut(line, " - ")
		fields, tail := strings.Fields(before), strings.Fields(after)
		if !ok || len(fields) < 5 || len(tail) < 2 || tail[1] != device {
			continue
		}
		out = append(out, unescapeMount(fields[4]))
	}
	return out
}

// unescapeMount undoes the kernel's octal escapes (\040 for a space) in a place.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && isOctal(s[i+1:i+4]) {
			b.WriteByte((s[i+1]-'0')<<6 | (s[i+2]-'0')<<3 | (s[i+3] - '0'))
			i += 3
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isOctal(s string) bool {
	return len(s) == 3 && s[0] >= '0' && s[0] <= '3' && s[1] >= '0' && s[1] <= '7' && s[2] >= '0' && s[2] <= '7'
}

// atScreen is the user of the session in front of seat0: active, local, a user's.
func atScreen(ctx context.Context, h *Host) string {
	id, err := h.Run(ctx, "", "loginctl", "show-seat", "seat0", "--property=ActiveSession", "--value")
	if id = strings.TrimSpace(id); err != nil || id == "" {
		return ""
	}
	out, err := h.Run(ctx, "", "loginctl", "show-session", id, "--property=Name", "--property=Class", "--property=Remote", "--property=Active")
	if err != nil {
		return ""
	}
	s := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			s[k] = v
		}
	}
	if s["Class"] != "user" || s["Remote"] != "no" || s["Active"] != "yes" {
		return "" // the login screen, or nobody
	}
	return s["Name"]
}

// OwnDrives opens drives for the person, as their own device files say, by asking
// open: the machine's settings service, as Open in the settings does, so the same
// rule decides (the person at the screen, a removable drive). A drive the machine's
// files open already is left to the machine.
func OwnDrives(ctx context.Context, events <-chan devices.Event, open func(ctx context.Context, device string) error) {
	p := &Plugged{h: NewHost("")}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	mine := filepath.Join(home, devices.UserDir)
	for e := range events {
		if e.Subsystem != "block" || e.Action != "add" || e.Values["DEVNAME"] == "" {
			continue
		}
		go func(device string) {
			own, _ := devices.ReadFiles(mine)
			if len(own) == 0 {
				return
			}
			v, ok := p.volume(ctx, device)
			if !ok || devices.Settings(own, v.Properties())["Open"] != "yes" {
				return
			}
			machine, _ := devices.ReadFiles(devices.FilesDir)
			if devices.Settings(machine, v.Properties())["Open"] == "yes" {
				return
			}
			if err := open(ctx, device); err != nil {
				log.Printf("open %s, as a device file of yours asks: %v", device, err)
			}
		}("/dev/" + e.Values["DEVNAME"])
	}
}
