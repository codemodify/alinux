package main

import (
	"context"
	"os/exec"

	"github.com/codemodify/alinux/system-config/internal/linux"
	dbus "goframework.io/system-dbus"
	"goframework.io/vfs"
)

// tellFullDisk shows a notice on the person's desktop that their files' disk is nearly
// full, with a button that opens their files. Without a desktop that shows notices it
// does nothing: the console's login tells it there.
func tellFullDisk(ctx context.Context, home string) func(vfs.Usage) {
	return func(u vfs.Usage) {
		bus, err := dbus.ConnectSessionBus(ctx)
		if err != nil {
			return
		}
		const notices = "org.freedesktop.Notifications"
		// Listening first, so that no answer comes before it.
		sub, err := bus.Subscribe(ctx, dbus.Match{Interface: notices, Member: "ActionInvoked"}, dbus.Match{Interface: notices, Member: "NotificationClosed"})
		if err != nil {
			bus.Close()
			return
		}
		var id uint32
		err = bus.Object(notices, "/org/freedesktop/Notifications").Call(ctx, notices+".Notify",
			"system-config", uint32(0), "drive-harddisk", "The disk is nearly full",
			linux.SpaceText(u)+". Make room in your files, or updates and apps may stop working.",
			[]string{"default", "Show files", "files", "Show files"},
			map[string]dbus.Variant{"urgency": dbus.MakeVariant(byte(2))}, int32(0)).Store(&id)
		if err != nil {
			sub.Close()
			bus.Close()
			return
		}
		// The connection stays until the notice is answered or closed.
		go func() {
			defer bus.Close()
			defer sub.Close()
			for m := range sub.C {
				var which uint32
				switch m.Member {
				case "ActionInvoked":
					if m.Store(&which, nil) == nil && which == id {
						_ = exec.Command("xdg-open", home).Start()
						return
					}
				case "NotificationClosed":
					if m.Store(&which, nil) == nil && which == id {
						return
					}
				}
			}
		}()
	}
}
