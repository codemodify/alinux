package authority

import (
	"context"
	"errors"
	"os"
	"testing"

	dbus "goframework.io/system-dbus"
)

func TestCheck(t *testing.T) {
	a := Authority{
		Active: func(uid int) bool { return uid == 1000 },
		Owner: func(_ context.Context, name string) (int, error) {
			return map[string]int{":1.5": 1000, ":1.6": 1001, ":1.1": 0}[name], map[string]error{":1.9": errors.New("gone")}[name]
		},
		Process: func(pid int) (int, uint64, error) {
			return map[int]int{50: 1000, 60: 1001}[pid], 777, nil
		},
	}
	ctx := context.Background()
	bus := func(name string) Subject {
		return Subject{Kind: "system-bus-name", Details: map[string]dbus.Variant{"name": dbus.MakeVariant(name)}}
	}
	proc := func(pid uint32, start uint64) Subject {
		return Subject{Kind: "unix-process", Details: map[string]dbus.Variant{"pid": dbus.MakeVariant(pid), "start-time": dbus.MakeVariant(start)}}
	}
	for _, c := range []struct {
		who    Subject
		action string
		want   bool
	}{
		{bus(":1.5"), "org.freedesktop.login1.chvt", true},
		{bus(":1.5"), "org.freedesktop.login1.inhibit-delay-sleep", true},
		{bus(":1.5"), "org.freedesktop.login1.power-off", true},
		{bus(":1.5"), "org.freedesktop.login1.power-off-multiple-sessions", false},
		{bus(":1.5"), "org.freedesktop.systemd1.manage-units", false},
		{bus(":1.5"), "org.freedesktop.hostname1.set-hostname", false},
		{bus(":1.6"), "org.freedesktop.login1.chvt", false}, // not at the screen
		{bus(":1.1"), "org.freedesktop.systemd1.manage-units", true},
		{bus(":1.9"), "org.freedesktop.login1.chvt", false},
		{proc(50, 777), "org.freedesktop.login1.suspend", true},
		{proc(50, 778), "org.freedesktop.login1.suspend", false}, // the number went to another process
		{proc(60, 0), "org.freedesktop.login1.suspend", false},
		{Subject{Kind: "unix-session"}, "org.freedesktop.login1.chvt", false},
	} {
		if got := a.Check(ctx, c.who, c.action); got.Authorized != c.want || got.Challenge || got.Details == nil {
			t.Errorf("%v %s: %+v", c.who, c.action, got)
		}
	}
}

func TestProcess(t *testing.T) {
	uid, start, err := process(os.Getpid())
	if err != nil || uid != os.Getuid() || start == 0 {
		t.Fatal(uid, start, err)
	}
	if _, _, err = process(0); err == nil {
		t.Fatal("process 0")
	}
}
