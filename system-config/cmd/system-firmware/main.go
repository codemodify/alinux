// system-firmware shows the firmware the machine's UEFI can update and, once it can check
// what it fetches, updates it from the makers (LVFS) by capsules installed at the next
// start. Settings shows the same (System, Firmware).
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/codemodify/alinux/system-config/firmware"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "list":
		parts, err := firmware.Parts("/")
		if err != nil {
			fail(err)
		}
		if len(parts) == 0 {
			fmt.Println("This machine's firmware tells of no part it can update.")
			return
		}
		for _, p := range parts {
			last := "none yet"
			if p.LastVersion != 0 {
				last = fmt.Sprintf("%s, version %d", p.LastStatus, p.LastVersion)
			}
			fmt.Printf("%s  %s\n    version %d; last update: %s\n", p.Class, p.Kind, p.Version, last)
		}
	case "check", "update":
		u := firmware.Updater{Root: "/"} // the checks it needs are not here yet (goframework R999, R1000)
		var err error
		if os.Args[1] == "check" {
			_, _, err = u.Check(context.Background())
		} else {
			if len(os.Args) != 3 || !firmware.IsGUID(os.Args[2]) {
				usage()
			}
			_, err = u.Install(context.Background(), strings.ToLower(os.Args[2]))
		}
		if errors.Is(err, firmware.ErrNotYet) {
			fmt.Fprintln(os.Stderr, "system-firmware:", err)
			os.Exit(3)
		}
		if err != nil {
			fail(err)
		}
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
