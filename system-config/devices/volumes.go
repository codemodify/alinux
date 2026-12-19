package devices

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Volume is a block device that holds files, or could: a partition, or a whole
// drive without partitions. What it is comes from the kernel's files under /sys and
// from what udev found on it (/run/udev/data), as lsblk reads them.
type Volume struct {
	Device    string // "/dev/sdb1"
	Format    string // "vfat", "ext4", "crypto_LUKS"; "" while unknown
	Label     string
	UUID      string
	Model     string // the drive's
	Maker     string // the drive's
	Serial    string `json:",omitempty"` // the drive's; not for everyone's eyes
	Bus       string // "usb", "ata", "nvme", "scsi", ...
	Removable bool   // it can be pulled out: a removable medium, or on USB
}

// Properties are what device files match a volume by.
func (v Volume) Properties() map[string]string {
	return properties("Kind", "disk", "Device", v.Device, "Format", v.Format, "Label", v.Label, "UUID", v.UUID,
		"Model", v.Model, "Maker", v.Maker, "Serial", v.Serial, "Bus", v.Bus)
}

func properties(kv ...string) map[string]string {
	out := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			out[kv[i]] = kv[i+1]
		}
	}
	return out
}

// Volumes lists the block devices that hold, or could hold, files: partitions, and
// drives without them. Device-mapper, loop and zram devices are left out: they are
// made from others, not plugged in.
func (r Root) Volumes() []Volume {
	entries, _ := os.ReadDir(r.path("sys/class/block"))
	var out []Volume
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "dm-") || strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "zram") || strings.HasPrefix(name, "ram") {
			continue
		}
		dir := "sys/class/block/" + name
		if r.line(dir+"/partition") == "" && len(r.partitions(name)) > 0 {
			continue // a drive whose partitions are its volumes
		}
		if v, ok := r.Volume("/dev/" + name); ok {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b Volume) int { return strings.Compare(a.Device, b.Device) })
	return out
}

func (r Root) partitions(drive string) []string {
	parts, _ := filepath.Glob(r.path("sys/class/block/" + drive + "/" + drive + "*"))
	return parts
}

// Volume reads one volume, "/dev/sdb1". It is false when there is no such device.
func (r Root) Volume(device string) (Volume, bool) {
	name := filepath.Base(device)
	dir := "sys/class/block/" + name
	where, err := filepath.EvalSymlinks(r.path(dir))
	if err != nil {
		return Volume{}, false
	}
	v := Volume{Device: "/dev/" + name}
	drive := name
	if r.line(dir+"/partition") != "" {
		drive = filepath.Base(filepath.Dir(where))
	}
	found := r.udev(r.line(dir + "/dev"))
	v.Format, v.UUID = found["ID_FS_TYPE"], found["ID_FS_UUID"]
	v.Label = cutEscapes(found["ID_FS_LABEL_ENC"])
	if v.Label == "" {
		v.Label = found["ID_FS_LABEL"]
	}
	onDrive := r.udev(r.line("sys/class/block/" + drive + "/dev"))
	for _, values := range []map[string]string{found, onDrive} {
		v.Serial = first(v.Serial, values["ID_SERIAL_SHORT"])
		v.Bus = first(v.Bus, values["ID_BUS"])
	}
	// The drive says its own maker and model: SCSI and USB sticks under device/, NVMe
	// and MMC in their own words.
	v.Model = first(r.line("sys/class/block/"+drive+"/device/model"), r.line("sys/class/block/"+drive+"/device/name"), cutEscapes(onDrive["ID_MODEL_ENC"]))
	v.Maker = first(r.line("sys/class/block/"+drive+"/device/vendor"), cutEscapes(onDrive["ID_VENDOR_ENC"]))
	if strings.Contains(where, "/usb") {
		v.Removable = true
		v.Bus = first(v.Bus, "usb")
	}
	if strings.Contains(where, "/nvme/") {
		v.Bus = first(v.Bus, "nvme")
	}
	v.Removable = v.Removable || r.line("sys/class/block/"+drive+"/removable") == "1"
	return v, true
}

// udev reads what udev recorded of a block device, "8:17": its E: lines.
func (r Root) udev(number string) map[string]string {
	out := map[string]string{}
	if number == "" {
		return out
	}
	b, _ := os.ReadFile(r.path("run/udev/data/b" + number))
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimPrefix(line, "E:"), "="); ok && strings.HasPrefix(line, "E:") {
			out[k] = v
		}
	}
	return out
}

// cutEscapes undoes udev's \x20 escapes, and trims the padding drives put in names.
func cutEscapes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && s[i+1] == 'x' {
			if n, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return strings.TrimSpace(b.String())
}

func first(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
