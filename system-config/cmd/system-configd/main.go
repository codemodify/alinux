// system-configd reads and changes settings for every interface. As root it offers
// the machine's on a socket and decides itself who may change them (internal/approve). As "system-configd
// user" it offers those of the user it runs as, to that user alone.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/codemodify/alinux/system-config/devices"
	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/internal/approve"
	"github.com/codemodify/alinux/system-config/internal/authority"
	"github.com/codemodify/alinux/system-config/internal/linux"
	"github.com/codemodify/alinux/system-config/open"
	"github.com/codemodify/alinux/system-config/rpc"
	"github.com/codemodify/alinux/system-config/settings"
	"goframework.io/networking-connections/peer"
	dbus "goframework.io/system-dbus"
)

const stateDir = "/var/lib/system-config"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "system-configd:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if len(args) == 1 && args[0] == "user" {
		return serveUser(ctx)
	}
	if os.Geteuid() != 0 {
		return errors.New("the machine's settings service runs as root; system-configd user is yours")
	}
	host := linux.NewHost(stateDir)
	if len(args) == 1 && args[0] == "firewall" {
		return linux.LoadFirewall(ctx, host)
	}
	if len(args) != 0 {
		return errors.New("usage: system-configd [firewall | user]")
	}
	e, err := engine.New(stateDir, linux.Machine(host)...)
	if err != nil {
		return err
	}
	go linux.WatchBattery(ctx, host)
	go linux.WatchDiskSpace(ctx, host)
	go linux.FollowNetworks(ctx, host)
	go linux.FollowWifiCountry(ctx, host)
	go answerForPolkit(ctx)
	if events, err := devices.Watch(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "system-configd: devices are not watched:", err)
	} else {
		go linux.NewPlugged(host).Watch(ctx, events)
	}
	// Anyone may ask; what they may change is decided for each request.
	return serve(ctx, rpc.Socket, 0o666, e, policy)
}

func serveUser(ctx context.Context) error {
	path, me := rpc.UserSocket(), os.Geteuid()
	if path == "" || me == 0 {
		return errors.New("system-configd user runs in the session of a user other than root")
	}
	// The person's well-known folders, at their first login; and a word when their
	// disk is nearly full.
	if home, err := os.UserHomeDir(); err == nil {
		go linux.WatchOwnDiskSpace(ctx, home, tellFullDisk(ctx, home))
		config := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(config) {
			config = filepath.Join(home, ".config")
		}
		if err := linux.Folders(home, config); err != nil {
			fmt.Fprintln(os.Stderr, "system-configd: the well-known folders:", err)
		}
	}
	e, err := open.UserEngine()
	if err != nil {
		return err
	}
	go linux.WatchSoundDevices(ctx)
	if events, err := devices.Watch(ctx); err == nil {
		machine := rpc.Remote{Path: rpc.Socket}
		go linux.OwnDrives(ctx, events, func(ctx context.Context, device string) error {
			_, err := machine.Apply(ctx, settings.Request{Area: "disks", Section: "volumes", Key: device, Action: "open"}, nil)
			return err
		})
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return serve(ctx, path, 0o600, e, rpc.Policy{Authorize: func(_ context.Context, who peer.Peer, _ rpc.Intent, _ func(string) ([]byte, bool)) error {
		if who.UID != strconv.Itoa(me) {
			return errors.New("these are another user's settings")
		}
		return nil
	}})
}

func serve(ctx context.Context, path string, mode os.FileMode, e *engine.Engine, p rpc.Policy) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err = os.Chmod(path, mode); err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { listener.Close() })
	err = rpc.ServeWith(listener, e, p)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

var approver = approve.New()

// answerForPolkit answers the system services that ask polkit, with system-config's
// rule (internal/authority). The bus may come later than this service.
func answerForPolkit(ctx context.Context) {
	for ctx.Err() == nil {
		conn, err := dbus.ConnectSystemBus(ctx)
		if err == nil {
			err = authority.Serve(ctx, conn, approver.Active)
			conn.Close()
		}
		if errors.Is(err, authority.ErrTaken) {
			fmt.Fprintln(os.Stderr, "system-configd: polkit is installed and answers for itself")
			return
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "system-configd: answering for polkit:", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// policy is the machine service's: authorize, and the marks and time left from the
// same approver.
var policy = rpc.Policy{
	Authorize: authorize,
	Asks: func(who peer.Peer, w rpc.Intent) bool {
		uid, err := strconv.Atoi(who.UID)
		return err != nil || approver.Asks(approve.Caller{UID: uid, PID: who.PID}, approve.What{Op: w.Op, Area: w.Area, Section: w.Section, Action: w.Action, Shows: w.Shows})
	},
	Left: func(who peer.Peer) time.Duration {
		uid, err := strconv.Atoi(who.UID)
		if err != nil {
			return 0
		}
		return approver.Left(approve.Caller{UID: uid, PID: who.PID})
	},
}

func authorize(ctx context.Context, who peer.Peer, w rpc.Intent, ask func(string) ([]byte, bool)) error {
	uid, err := strconv.Atoi(who.UID)
	if err != nil {
		return errors.New("unknown caller")
	}
	return approver.Approve(approve.Caller{UID: uid, PID: who.PID}, approve.What{Op: w.Op, Area: w.Area, Section: w.Section, Action: w.Action, Shows: w.Shows}, ask)
}
