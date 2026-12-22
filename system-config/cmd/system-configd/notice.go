package main

import (
	"context"
	"os/exec"
	"strings"

	"github.com/codemodify/alinux/system-config/internal/linux"
	dbus "goframework.io/system-dbus"
	"goframework.io/vfs"
)

// tellFullDisk shows a notice on the person's desktop that their files' disk is nearly
// full, with a button that opens their files. Without a desktop that shows notices it
// does nothing and says so, to be tried again: the desktop may still be starting.
func tellFullDisk(ctx context.Context, home string) func(vfs.Usage) bool {
	return func(u vfs.Usage) bool {
		bus, err := dbus.ConnectSessionBus(ctx)
		if err != nil {
			return false
		}
		const notices = "org.freedesktop.Notifications"
		// Listening first, so that no answer comes before it.
		sub, err := bus.Subscribe(ctx, dbus.Match{Interface: notices, Member: "ActionInvoked"}, dbus.Match{Interface: notices, Member: "NotificationClosed"})
		if err != nil {
			bus.Close()
			return false
		}
		var id uint32
		err = bus.Object(notices, "/org/freedesktop/Notifications").Call(ctx, notices+".Notify",
			"Settings", uint32(0), "preferences-system", "The disk is nearly full",
			sentence(linux.SpaceText(u))+". Make room in your files, or updates and apps may stop working.",
			[]string{"default", "Show files", "files", "Show files"},
			map[string]dbus.Variant{"urgency": dbus.MakeVariant(byte(2))}, int32(0)).Store(&id)
		if err != nil {
			sub.Close()
			bus.Close()
			return false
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
		return true
	}
}

// sentence starts text with a capital, as "Nothing free of 54 GB".
func sentence(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
