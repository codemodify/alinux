// system-wired-auth signs a cable network card in to a company network (802.1X), as its
// file in /etc/system-config/wired says, and again whenever the switch asks. Settings
// writes the file and starts it: system-wired-auth@CARD.service.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/codemodify/alinux/system-config/wired"
)

var cardName = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,15}$`)

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 || !cardName.MatchString(os.Args[1]) {
		fmt.Fprintln(os.Stderr, "usage: system-wired-auth CARD")
		os.Exit(2)
	}
	card := os.Args[1]
	cfg, err := wired.Load(filepath.Join(wired.Folder, card+".json"))
	if err != nil {
		log.Fatal(err)
	}
	port, err := wired.OpenPort(card)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	err = wired.Authenticate(ctx, port, cfg, func(s wired.State) {
		log.Print(s.Text)
		if err := wired.WriteStatus(card, s); err != nil {
			log.Print(err)
		}
		if s.Authorized {
			// The port is open now: ask for an address at once, not at the next try.
			if out, err := exec.Command("networkctl", "renew", card).CombinedOutput(); err != nil {
				log.Printf("networkctl renew: %v %s", err, out)
			}
		}
	})
	os.Remove(filepath.Join(wired.StatusFolder, card+".json"))
	if err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}
