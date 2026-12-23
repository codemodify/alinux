// system-firmware shows the firmware the machine's UEFI can update, looks for new versions
// from the makers (LVFS: a signed list, checked against LVFS's certificate), and installs
// one by a capsule the firmware takes at the next start. Settings shows the same (System,
// Firmware) and asks this to look and to install.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/codemodify/alinux/system-config/firmware"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	u := firmware.Live()
	switch os.Args[1] {
	case "list":
		parts, err := firmware.Parts(u.Root)
		if err != nil {
			fail(err)
		}
		if len(parts) == 0 {
			fmt.Println("This machine's firmware tells of no part it can update.")
			return
		}
		found, _ := firmware.LoadFound(u.Root)
		for _, p := range parts {
			fmt.Printf("%s  %s, version %d\n", p.Class, p.Kind, p.Version)
			if p.LastVersion != 0 {
				fmt.Printf("    last update: %s, version %d\n", p.LastStatus, p.LastVersion)
			}
			if r, ok := found.Updates[p.Class]; ok {
				fmt.Printf("    new: %s %s from %s\n", r.Name, r.Text, r.Vendor)
			}
		}
	case "check":
		fmt.Println("Asking the Linux Vendor Firmware Service what is new…")
		parts, newer, err := u.Check(ctx)
		if err != nil {
			fail(err)
		}
		if err := firmware.SaveFound(u.Root, firmware.Found{At: time.Now().UTC(), Updates: newer}); err != nil {
			fail(err)
		}
		if len(parts) == 0 {
			fmt.Println("This machine's firmware tells of no part it can update.")
			return
		}
		if len(newer) == 0 {
			fmt.Println("Every part is up to date.")
			return
		}
		for class, r := range newer {
			fmt.Printf("%s: %s %s from %s\n", class, r.Name, r.Text, r.Vendor)
		}
	case "update":
		if len(os.Args) != 3 || !firmware.IsGUID(os.Args[2]) {
			usage()
		}
		fmt.Println("Fetching the update and checking it…")
		r, err := u.Install(ctx, strings.ToLower(os.Args[2]))
		if err != nil {
			fail(err)
		}
		fmt.Printf("%s %s is handed to the firmware: it is installed at the next restart. Keep the machine on power.\n", r.Name, r.Text)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: system-firmware list | check | update CLASS")
	os.Exit(2)
}

func fail(err error) {
	if errors.Is(err, fs.ErrPermission) {
		err = errors.New("only root may read the firmware's table: run it with sudo")
	}
	fmt.Fprintln(os.Stderr, "system-firmware:", err)
	os.Exit(1)
}
