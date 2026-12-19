package linux

import (
	"context"
	"os"
	"os/user"
	"slices"
	"strings"
	"testing"
)

func TestPlugged(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	h, calls := host(t, map[string]string{
		"etc/system-config/devices/photos.device": "[Match]\nLabel=PHOTOS\nSerial=4C53*\n[Device]\nOpen=yes\n",
		"proc/self/mountinfo": "36 25 8:17 / /run/media/" + me.Username + "/MY\\040PHOTOS rw,nosuid - vfat /dev/sdb1 rw\n" +
			"37 25 8:2 / /home rw - ext4 /dev/sda2 rw\n",
		// A USB stick, and a fixed disk with a volume of the same name.
		"sys/devices/usb1/1-2/host6/block/sdb/dev":            "8:16",
		"sys/devices/usb1/1-2/host6/block/sdb/sdb1/dev":       "8:17",
		"sys/devices/usb1/1-2/host6/block/sdb/sdb1/partition": "1",
		"run/udev/data/b8:16":                                 "E:ID_SERIAL_SHORT=4C530001\nE:ID_BUS=usb\n",
		"run/udev/data/b8:17":                                 "E:ID_FS_TYPE=vfat\nE:ID_FS_LABEL_ENC=PHOTOS\n",
		"sys/devices/ata1/host0/block/sda/dev":                "8:0",
		"sys/devices/ata1/host0/block/sda/removable":          "0",
		"sys/devices/ata1/host0/block/sda/sda2/dev":           "8:2",
		"sys/devices/ata1/host0/block/sda/sda2/partition":     "2",
		"run/udev/data/b8:0":                                  "E:ID_SERIAL_SHORT=4C539999\nE:ID_BUS=ata\n",
		"run/udev/data/b8:2":                                  "E:ID_FS_TYPE=ext4\nE:ID_FS_LABEL_ENC=PHOTOS\n",
	}, nil)
	for name, to := range map[string]string{"sdb": "usb1/1-2/host6/block/sdb", "sdb1": "usb1/1-2/host6/block/sdb/sdb1",
		"sda": "ata1/host0/block/sda", "sda2": "ata1/host0/block/sda/sda2"} {
		check(t, os.MkdirAll(h.path("sys/class/block"), 0o755))
		check(t, os.Symlink(h.path("sys/devices/"+to), h.path("sys/class/block/"+name)))
	}
	p := NewPlugged(h)
	who := ""
	p.AtScreen = func(context.Context) string { return who }
	mounts := func() (n int) {
		for _, c := range *calls {
			if strings.HasPrefix(c, "mount ") {
				n++
			}
		}
		return n
	}

	p.Added(ctx, "/dev/sdb1") // nobody at the screen
	if mounts() != 0 {
		t.Fatal("opened for nobody:", *calls)
	}
	who = me.Username
	p.Added(ctx, "/dev/sda2") // fits the file but is no removable drive
	if mounts() != 0 {
		t.Fatal("opened a fixed disk:", *calls)
	}
	p.Added(ctx, "/dev/sdb1")
	want := "mount -t vfat -o nosuid,nodev,relatime,uid=" + me.Uid + ",gid=" + me.Gid + ",dmask=0077,fmask=0177,utf8,shortname=mixed,flush -- /dev/sdb1 /run/media/" + me.Username + "/PHOTOS"
	if mounts() != 1 || !slices.Contains(*calls, want) {
		t.Fatal(*calls)
	}

	p.Removed(ctx, "/dev/sda2") // not one of ours
	p.Removed(ctx, "/dev/sdb1")
	if !slices.Contains(*calls, "umount --lazy -- /run/media/"+me.Username+"/MY PHOTOS") || slices.ContainsFunc(*calls, func(c string) bool { return strings.Contains(c, "/home") }) {
		t.Fatal(*calls)
	}
}

func TestAtScreen(t *testing.T) {
	h, _ := host(t, nil, map[string]string{
		"loginctl show-seat seat0 --property=ActiveSession --value":                                    "4\n",
		"loginctl show-session 4 --property=Name --property=Class --property=Remote --property=Active": "Name=ana\nClass=user\nRemote=no\nActive=yes\n",
	})
	if got := atScreen(ctx, h); got != "ana" {
		t.Fatal(got)
	}
	h, _ = host(t, nil, map[string]string{
		"loginctl show-seat seat0 --property=ActiveSession --value":                                     "c1\n",
		"loginctl show-session c1 --property=Name --property=Class --property=Remote --property=Active": "Name=greeter\nClass=greeter\nRemote=no\nActive=yes\n",
	})
	if got := atScreen(ctx, h); got != "" {
		t.Fatal("the login screen counted as a user:", got)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPulledOutUnlocked(t *testing.T) {
	h, calls := host(t, map[string]string{
		"proc/self/mountinfo": "40 25 254:1 / /run/media/ann/SECRET rw,nosuid - vfat /dev/mapper/media-sdc1 rw\n",
	}, nil)
	NewPlugged(h).Removed(ctx, "/dev/sdc1")
	if !slices.Equal(*calls, []string{"umount --lazy -- /run/media/ann/SECRET", "cryptsetup close -- media-sdc1"}) {
		t.Fatal(*calls)
	}
}
