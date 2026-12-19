package linux

import (
	"context"
	"encoding/json"
	"log"
	"os"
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
	settings := devices.Settings(files, v.properties())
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

// plugged is what the machine knows of a volume and its drive.
type plugged struct {
	Format, Label, UUID       string
	Model, Maker, Serial, Bus string
	Removable                 bool
}

func (v plugged) properties() map[string]string {
	out := map[string]string{"Kind": "disk"}
	for k, s := range map[string]string{"Format": v.Format, "Label": v.Label, "UUID": v.UUID,
		"Model": v.Model, "Maker": v.Maker, "Serial": v.Serial, "Bus": v.Bus} {
		if s != "" {
			out[k] = s
		}
	}
	return out
}

// volume waits for a new volume's format to be known: udev reads it a moment after
// the kernel tells of the device. Only removable volumes with a format count.
func (p *Plugged) volume(ctx context.Context, device string) (plugged, bool) {
	for try := 0; try < 20; try++ {
		v, err := p.lsblk(ctx, device)
		if err != nil {
			return v, false // gone again, or not a block device after all
		}
		if !v.Removable {
			return v, false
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
	return plugged{}, false
}

func (p *Plugged) lsblk(ctx context.Context, device string) (plugged, error) {
	type row struct {
		Format *string `json:"fstype"`
		Label  *string `json:"label"`
		UUID   *string `json:"uuid"`
		Model  *string `json:"model"`
		Maker  *string `json:"vendor"`
		Serial *string `json:"serial"`
		Bus    *string `json:"tran"`
		Parent *string `json:"pkname"`
		RM     bool    `json:"rm"`
		Hot    bool    `json:"hotplug"`
	}
	read := func(dev string) (row, error) {
		out, err := p.h.Run(ctx, "", "lsblk", "--json", "--nodeps", "--output",
			"FSTYPE,LABEL,UUID,MODEL,VENDOR,SERIAL,TRAN,PKNAME,RM,HOTPLUG", "--", dev)
		if err != nil {
			return row{}, err
		}
		var list struct {
			Devices []row `json:"blockdevices"`
		}
		if err = json.Unmarshal([]byte(out), &list); err != nil || len(list.Devices) != 1 {
			return row{}, os.ErrNotExist
		}
		return list.Devices[0], nil
	}
	r, err := read(device)
	if err != nil {
		return plugged{}, err
	}
	v := plugged{Format: text(r.Format), Label: text(r.Label), UUID: text(r.UUID), Removable: r.RM || r.Hot}
	drive := r
	if parent := text(r.Parent); parent != "" {
		// A partition: the drive tells the maker, model and serial.
		if drive, err = read("/dev/" + parent); err != nil {
			return plugged{}, err
		}
		v.Removable = v.Removable || drive.RM || drive.Hot
	}
	v.Model, v.Maker, v.Serial, v.Bus = text(drive.Model), text(drive.Maker), text(drive.Serial), text(drive.Bus)
	return v, nil
}

// Removed lets go of a volume pulled out while open, and removes its empty folder.
func (p *Plugged) Removed(ctx context.Context, device string) {
	for _, place := range mountedFrom(p.h.read("proc/self/mountinfo"), device) {
		if !strings.HasPrefix(place, mediaRoot+"/") {
			continue // opened by someone else, some other way: theirs to close
		}
		if _, err := p.h.Run(ctx, "", "umount", "--lazy", "--", place); err != nil {
			log.Printf("let go of %s: %v", place, err)
			continue
		}
		_ = os.Remove(p.h.path(place))
		log.Printf("%s was pulled out while open at %s", device, place)
	}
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
