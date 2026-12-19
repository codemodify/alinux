// Package authority answers the system services that ask polkit whether a program may
// do something, in place of polkit: system-configd owns its name on the system bus.
// The rule is system-config's own: the person at the machine's screen and keyboard
// may switch consoles, hold off sleep for a moment (to lock the screen first), and
// make the machine sleep, restart or turn off; root may do anything; nobody else
// anything. Administrators change the machine through system-config, which asks for
// their password itself.
package authority

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	dbus "goframework.io/system-dbus"
)

const (
	Name = "org.freedesktop.PolicyKit1"
	path = "/org/freedesktop/PolicyKit1/Authority"
	api  = "org.freedesktop.PolicyKit1.Authority"
)

// forThePersonAtTheScreen are the actions the active session's user may take.
var forThePersonAtTheScreen = []string{
	"org.freedesktop.login1.chvt",
	"org.freedesktop.login1.lock-sessions",
	"org.freedesktop.login1.suspend", "org.freedesktop.login1.hibernate", "org.freedesktop.login1.hybrid-sleep",
	"org.freedesktop.login1.suspend-then-hibernate", "org.freedesktop.login1.sleep",
	"org.freedesktop.login1.power-off", "org.freedesktop.login1.reboot", "org.freedesktop.login1.halt",
}

// Allowed says whether the action is one the person at the screen may take: those
// above, and holding off sleep, shutdown, idleness or the power keys, which a
// screen locker and a video player do.
func Allowed(action string) bool {
	return slices.Contains(forThePersonAtTheScreen, action) || strings.HasPrefix(action, "org.freedesktop.login1.inhibit-")
}

// Subject is who a check is about, as polkit's callers name them.
type Subject struct {
	Kind    string
	Details map[string]dbus.Variant
}

// Result is a check's answer: authorized, whether a password would help, details.
type Result struct {
	Authorized, Challenge bool
	Details               map[string]string
}

// Authority decides.
type Authority struct {
	// Active says whether a user has a session in front, as logind sees it.
	Active func(uid int) bool
	// Owner gives the user ID of a connection on the bus.
	Owner func(ctx context.Context, name string) (int, error)
	// Process gives a process's user ID and when it started, in clock ticks.
	Process func(pid int) (uid int, start uint64, err error)
}

// Check decides one question.
func (a Authority) Check(ctx context.Context, s Subject, action string) Result {
	uid, err := a.who(ctx, s)
	if err != nil {
		return Result{Details: map[string]string{}}
	}
	ok := uid == 0 || Allowed(action) && a.Active(uid)
	return Result{Authorized: ok, Details: map[string]string{}}
}

func (a Authority) who(ctx context.Context, s Subject) (int, error) {
	switch s.Kind {
	case "system-bus-name":
		var name string
		if v, ok := s.Details["name"]; !ok || v.Store(&name) != nil || name == "" {
			return 0, errors.New("no name")
		}
		return a.Owner(ctx, name)
	case "unix-process":
		var pid uint32
		if v, ok := s.Details["pid"]; !ok || v.Store(&pid) != nil || pid == 0 {
			return 0, errors.New("no process")
		}
		uid, start, err := a.Process(int(pid))
		if err != nil {
			return 0, err
		}
		// A process that has ended may have left its number to another.
		var given uint64
		if v, ok := s.Details["start-time"]; ok && v.Store(&given) == nil && given != 0 && given != start {
			return 0, errors.New("another process")
		}
		var claimed int32
		if v, ok := s.Details["uid"]; ok && v.Store(&claimed) == nil && claimed >= 0 && int(claimed) != uid {
			return 0, errors.New("another user")
		}
		return uid, nil
	}
	return 0, errors.New("unknown subject " + s.Kind)
}

// ErrTaken says that another program, polkit itself, answers.
var ErrTaken = errors.New("another program answers for " + Name)

// Serve answers on conn until ctx ends. It returns at once when another program,
// polkit itself, has the name.
func Serve(ctx context.Context, conn *dbus.Conn, active func(uid int) bool) error {
	a := Authority{Active: active, Process: process,
		Owner: func(ctx context.Context, name string) (int, error) {
			var uid uint32
			err := conn.BusObject().Call(ctx, dbus.BusInterface+".GetConnectionUnixUser", name).Store(&uid)
			return int(uid), err
		}}
	err := conn.Export(path, dbus.Interface{Name: api,
		Methods: map[string]any{
			"CheckAuthorization": func(ctx context.Context, s Subject, action string, _ map[string]string, _ uint32, _ string) Result {
				return a.Check(ctx, s, action)
			},
			"CancelCheckAuthorization": func(string) {},
			// Nobody is asked for a password here: system-config asks for its own.
			"RegisterAuthenticationAgent":            func(Subject, string, string) {},
			"RegisterAuthenticationAgentWithOptions": func(Subject, string, string, map[string]dbus.Variant) {},
			"UnregisterAuthenticationAgent":          func(Subject, string) {},
			"AuthenticationAgentResponse":            func(string, Identity) {},
			"AuthenticationAgentResponse2":           func(uint32, string, Identity) {},
			"EnumerateTemporaryAuthorizations":       func(Subject) []Temporary { return nil },
			"RevokeTemporaryAuthorizations":          func(Subject) {},
			"RevokeTemporaryAuthorizationById":       func(string) {},
		},
		Properties: map[string]dbus.Property{
			"BackendName":     {Value: "system-config"},
			"BackendVersion":  {Value: "1"},
			"BackendFeatures": {Value: uint32(0)},
		}})
	if err != nil {
		return err
	}
	reply, err := conn.RequestName(ctx, Name, dbus.NameDoNotQueue)
	if err != nil {
		return err
	}
	if reply != dbus.RequestNamePrimaryOwner && reply != dbus.RequestNameAlreadyOwner {
		return ErrTaken
	}
	<-ctx.Done()
	return nil
}

// Identity and Temporary are polkit's types, for the methods that take them.
type Identity struct {
	Kind    string
	Details map[string]dbus.Variant
}

type Temporary struct {
	ID             string
	Action         string
	Subject        Subject
	Obtained, Ends uint64
}

// process reads a process's real user ID and start time from /proc.
func process(pid int) (int, uint64, error) {
	status, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0, 0, err
	}
	uid := -1
	for _, line := range strings.Split(string(status), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "Uid:" {
			uid, _ = strconv.Atoi(f[1])
		}
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, err
	}
	// The name in parentheses may hold spaces; field 22 is the start time.
	rest := string(stat)
	if i := strings.LastIndexByte(rest, ')'); i >= 0 {
		rest = rest[i+1:]
	}
	f := strings.Fields(rest)
	if uid < 0 || len(f) < 20 {
		return 0, 0, errors.New("unreadable process")
	}
	start, err := strconv.ParseUint(f[19], 10, 64)
	return uid, start, err
}
