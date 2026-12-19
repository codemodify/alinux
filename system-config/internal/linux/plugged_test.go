package linux

import (
	"context"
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
	q := "lsblk --json --nodeps --output FSTYPE,LABEL,UUID,MODEL,VENDOR,SERIAL,TRAN,PKNAME,RM,HOTPLUG -- "
	h, calls := host(t, map[string]string{
		"etc/system-config/devices/photos.device": "[Match]\nLabel=PHOTOS\nSerial=4C53*\n[Device]\nOpen=yes\n",
		"proc/self/mountinfo": "36 25 8:17 / /run/media/" + me.Username + "/MY\\040PHOTOS rw,nosuid - vfat /dev/sdb1 rw\n" +
			"37 25 8:2 / /home rw - ext4 /dev/sda2 rw\n",
	}, map[string]string{
		q + "/dev/sdb1": `{"blockdevices":[{"fstype":"vfat","label":"PHOTOS","pkname":"sdb","rm":false,"hotplug":false}]}`,
		q + "/dev/sdb":  `{"blockdevices":[{"model":"Cruzer","vendor":"SanDisk ","serial":"4C530001","tran":"usb","rm":true,"hotplug":true}]}`,
		q + "/dev/sda2": `{"blockdevices":[{"fstype":"ext4","label":"PHOTOS","pkname":"sda","rm":false,"hotplug":false}]}`,
		q + "/dev/sda":  `{"blockdevices":[{"model":"Big","serial":"4C539999","rm":false,"hotplug":false}]}`,
	})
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
