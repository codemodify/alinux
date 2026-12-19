package linux

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// criticalBattery is the charge, in percent, at which a machine on battery
// hibernates, or turns off when it cannot, before the battery dies under it.
const criticalBattery = 3

// WatchBattery saves the machine when its batteries run out. It returns when ctx ends.
func WatchBattery(ctx context.Context, h *Host) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if batteryCritical(h) {
			if _, err := h.Run(ctx, "", "systemctl", "hibernate"); err != nil {
				_, _ = h.Run(ctx, "", "systemctl", "poweroff")
			}
			// Give the machine time to go down, or the user time to plug it in.
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Minute):
			}
		}
	}
}

// batteryCritical is whether the machine runs on batteries and all of them are
// nearly empty. A machine without batteries, or on mains power, never is.
func batteryCritical(h *Host) bool {
	found := false
	for _, supply := range h.entries("sys/class/power_supply") {
		switch strings.TrimSpace(h.read(supply + "/type")) {
		case "Mains", "USB":
			if strings.TrimSpace(h.read(supply+"/online")) == "1" {
				return false
			}
		case "Battery":
			if strings.TrimSpace(h.read(supply+"/scope")) == "Device" {
				continue // a mouse's or a headset's
			}
			level, err := strconv.Atoi(strings.TrimSpace(h.read(supply + "/capacity")))
			if err != nil || strings.TrimSpace(h.read(supply+"/status")) != "Discharging" || level > criticalBattery {
				return false
			}
			found = true
		}
	}
	return found
}
