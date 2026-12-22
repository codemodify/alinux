package linux

import (
	"context"
	"fmt"
	"os"
	"time"

	"goframework.io/vfs"
	disk "goframework.io/vfs-source-disk"
)

// A nearly full disk is told before it breaks things: updates need 4 GiB, and apps
// stop saving. The machine's service puts a notice in the console's login messages;
// the person's service shows one on their desktop.
const (
	lowPercent  = 5       // under this share free, the disk is nearly full
	fineAgain   = 7       // and fine again only above this one, so that it does not flap
	lowAtLeast  = 1 << 30 // and always under 1 GiB free
	spaceNotice = "run/motd.d/50-disk-space.motd"
)

// lowSpace tells whether u is nearly full. was is the last answer.
func lowSpace(u vfs.Usage, was bool) bool {
	if u.Total <= 0 {
		return false
	}
	share := int64(lowPercent)
	if was {
		share = fineAgain
	}
	return u.Available < lowAtLeast || u.Available*100 < u.Total*share
}

// SpaceText says how much is free, in the units people know from shops.
func SpaceText(u vfs.Usage) string {
	return gigabytes(u.Available) + " free of " + gigabytes(u.Total)
}

func gigabytes(n int64) string {
	if n < 1e6 {
		return "nothing"
	}
	if n < 1e9 {
		return fmt.Sprintf("%d MB", n/1e6)
	}
	if n < 10e9 {
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	}
	return fmt.Sprintf("%d GB", (n+5e8)/1e9)
}

// usageOf is the space of the file system that holds path.
func usageOf(ctx context.Context, path string) (vfs.Usage, error) {
	fsys, err := disk.Open(path)
	if err != nil {
		return vfs.Usage{}, err
	}
	defer fsys.Close()
	return fsys.Usage(ctx, ".")
}

// watchSpace calls change each time the file system of path becomes nearly full or
// fine again, checking each minute; at the start it tells only a nearly full one. With
// again, it also tells a disk that stays nearly full that often. A change that could
// not be told (change gives false) is told again at the next check.
func watchSpace(ctx context.Context, path string, again time.Duration, change func(low bool, u vfs.Usage) bool) {
	low, told, owed := false, time.Time{}, false
	for first := true; ; first = false {
		if u, err := usageOf(ctx, path); err == nil {
			now := lowSpace(u, low)
			if now != low || owed || (first && now) || (now && again > 0 && time.Since(told) >= again) {
				low, told = now, time.Now()
				owed = !change(low, u)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// WatchDiskSpace keeps a notice in the console's login messages (pam_motd reads
// /run/motd.d) while the data partition, or the root one without it, is nearly full.
func WatchDiskSpace(ctx context.Context, h *Host) {
	where := h.path("system-data")
	if info, err := os.Stat(where); err != nil || !info.IsDir() {
		where = h.path("/")
	}
	watchSpace(ctx, where, 0, func(low bool, u vfs.Usage) bool {
		if !low {
			err := os.Remove(h.path(spaceNotice))
			return err == nil || os.IsNotExist(err)
		}
		return h.write(spaceNotice, "The disk is nearly full: "+SpaceText(u)+".\n"+
			"Make room, or updates and apps may stop working: see system-config show disks.\n", 0o644) == nil
	})
}

// WatchOwnDiskSpace calls tell when the disk of the person's files becomes nearly
// full, and again each day it stays so. tell says whether it was told: at login the
// desktop that shows notices may not be there yet.
func WatchOwnDiskSpace(ctx context.Context, home string, tell func(u vfs.Usage) bool) {
	watchSpace(ctx, home, 24*time.Hour, func(low bool, u vfs.Usage) bool {
		return !low || tell(u)
	})
}
