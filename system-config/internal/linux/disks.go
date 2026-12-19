package linux

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// disks lists storage, and opens and ejects removable volumes as the user.
type disks struct{ h *Host }

func (disks) About() Area {
	return Area{ID: "disks", Title: "Disks", Help: "Space, and USB drives"}
}

type blockDevice struct {
	Path        string        `json:"path"`
	Type        string        `json:"type"`
	Size        int64         `json:"size"`
	Used        *int64        `json:"fsused"`
	Free        *int64        `json:"fsavail"`
	Format      *string       `json:"fstype"`
	Label       *string       `json:"label"`
	Model       *string       `json:"model"`
	Removable   bool          `json:"rm"`
	Hotplug     bool          `json:"hotplug"`
	Mountpoints []*string     `json:"mountpoints"`
	Children    []blockDevice `json:"children"`
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func (p disks) Read(ctx context.Context) ([]Section, error) {
	out, err := p.h.Run(ctx, "", "lsblk", "--json", "--bytes", "--output",
		"PATH,TYPE,SIZE,FSUSED,FSAVAIL,FSTYPE,LABEL,MODEL,RM,HOTPLUG,MOUNTPOINTS")
	if err != nil {
		return nil, err
	}
	var list struct {
		Devices []blockDevice `json:"blockdevices"`
	}
	if err = json.Unmarshal([]byte(out), &list); err != nil {
		return nil, err
	}
	drives := Section{ID: "drives", Title: "Drives", List: true, Fields: []Field{
		{ID: "model", Title: "Model", Kind: Text, ReadOnly: true}, {ID: "size", Title: "Size", Kind: Text, ReadOnly: true}}}
	volumes := Section{ID: "volumes", Title: "Volumes", List: true, Fields: []Field{
		{ID: "size", Title: "Size", Kind: Text, ReadOnly: true}, {ID: "free", Title: "Free", Kind: Text, ReadOnly: true},
		{ID: "format", Title: "Format", Kind: Text, ReadOnly: true}, {ID: "place", Title: "Open at", Kind: Text, ReadOnly: true}}}
	var visit func(d blockDevice, drive string, removable bool)
	visit = func(d blockDevice, drive string, removable bool) {
		if format := text(d.Format); format != "" && format != "crypto_LUKS" && format != "swap" {
			r := Record{Key: d.Path, Title: d.Path, Values: Values{"size": size(d.Size), "format": format, "label": text(d.Label)}}
			if label := text(d.Label); label != "" {
				r.Title = label + " (" + d.Path + ")"
			}
			for _, m := range d.Mountpoints {
				// One of several places is enough; the shortest says most.
				if place := text(m); place != "" && (r.Values["place"] == "" || len(place) < len(r.Values["place"])) {
					r.Values["place"] = place
				}
			}
			if d.Free != nil {
				r.Values["free"] = size(*d.Free)
			}
			if removable {
				if _, kind := mountOptions(format, "", ""); r.Values["place"] == "" && kind != "" {
					r.Actions = []Action{{ID: "open", Title: "Open"}}
				} else if r.Values["place"] != "" {
					r.Actions = []Action{{ID: "close", Title: "Make safe to remove"}}
				}
			}
			volumes.Records = append(volumes.Records, r)
		}
		for _, child := range d.Children {
			visit(child, drive, removable)
		}
	}
	for _, d := range list.Devices {
		if d.Type != "disk" && d.Type != "rom" || d.Size == 0 {
			continue
		}
		if d.Type == "disk" {
			drives.Records = append(drives.Records, Record{Key: d.Path, Title: d.Path, Values: Values{"model": text(d.Model), "size": size(d.Size)}})
		}
		visit(d, d.Path, d.Removable || d.Hotplug)
	}
	return []Section{drives, volumes}, nil
}

// Apply opens a removable volume for the user who asked, under /run/media/USER, or
// closes it so the drive can be pulled out. The engine has checked that the volume is
// removable: only those offer the actions.
func (p disks) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Action == "close" {
		_, err := p.h.Run(ctx, "", "umount", "--all-targets", "--", c.Key)
		if err == nil && strings.HasPrefix(c.Before["place"], mediaRoot+"/") {
			_ = os.Remove(p.h.path(c.Before["place"])) // the empty folder; a busy one stays
		}
		return &Request{Area: "disks", Section: "volumes", Key: c.Key, Action: "open"}, err
	}
	who, err := user.Lookup(c.User)
	if err != nil {
		return nil, Errorf("", "unknown user %q", c.User)
	}
	format := c.Before["format"]
	options, kind := mountOptions(format, who.Uid, who.Gid)
	if kind == "" {
		return nil, Errorf("", "volumes formatted as %s are not opened here", format)
	}
	place, err := p.place(who, c)
	if err != nil {
		return nil, err
	}
	if _, err = p.h.Run(ctx, "", "mount", "-t", kind, "-o", options, "--", c.Key, place); err != nil {
		_ = os.Remove(p.h.path(place))
		return nil, err
	}
	return &Request{Area: "disks", Section: "volumes", Key: c.Key, Action: "close"}, nil
}

const mediaRoot = "/run/media"

// place makes the empty folder a volume opens at: /run/media/USER/LABEL, with a
// number after the label when another volume has it.
func (p disks) place(who *user.User, c Change) (string, error) {
	gid, _ := strconv.Atoi(who.Gid)
	mine := filepath.Join(mediaRoot, who.Username)
	// Everyone passes through /run/media; only the user into their own folder.
	if err := os.MkdirAll(p.h.path(mediaRoot), 0o755); err != nil {
		return "", err
	}
	if err := os.Chmod(p.h.path(mediaRoot), 0o755); err != nil {
		return "", err
	}
	if err := os.Mkdir(p.h.path(mine), 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if err := os.Chown(p.h.path(mine), 0, gid); err != nil && p.h.Root == "" {
		return "", err
	}
	name := folderName(c.Before["label"], c.Key)
	for n := 1; n < 100; n++ {
		place := filepath.Join(mine, name)
		if n > 1 {
			place += " " + strconv.Itoa(n)
		}
		if err := os.Mkdir(p.h.path(place), 0o700); err == nil {
			return place, nil
		} else if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", Errorf("", "too many volumes are open")
}

// folderName is a volume's label made safe as one folder name, or the device's name.
func folderName(label, device string) string {
	name := strings.Map(func(r rune) rune {
		if r == '/' || r < ' ' || r == 0x7f {
			return '_'
		}
		return r
	}, strings.TrimSpace(label))
	if name == "" || name == "." || name == ".." {
		name = filepath.Base(device)
	}
	return name
}

// mountOptions are how a format opens for a user: formats without owners belong to
// the user; formats with owners keep theirs. Nothing on a removable volume runs as
// another user or reaches a device. kind is "" for a format that is not opened.
func mountOptions(format, uid, gid string) (options, kind string) {
	safe := "nosuid,nodev,relatime"
	owned := ",uid=" + uid + ",gid=" + gid
	switch format {
	case "vfat":
		return safe + owned + ",dmask=0077,fmask=0177,utf8,shortname=mixed,flush", "vfat"
	case "exfat":
		return safe + owned + ",dmask=0077,fmask=0177", "exfat"
	case "ntfs":
		return safe + owned + ",dmask=0077,fmask=0177", "ntfs3"
	case "iso9660", "udf":
		return "ro," + safe + owned, format
	case "ext2", "ext3", "ext4", "btrfs", "xfs", "f2fs":
		return safe, format
	}
	return "", ""
}
