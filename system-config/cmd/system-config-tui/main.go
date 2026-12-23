// system-config-tui shows and changes the settings of this machine in a
// terminal window. It draws what the settings engine describes.
package main

import (
	"fmt"
	"os"

	"github.com/codemodify/alinux/system-config/open"
	"github.com/codemodify/alinux/system-config/settings"
	ui "goframework.io/terminal-ui"
)

func main() {
	w := newWindow()
	if len(os.Args) > 1 {
		page, part, ok := settings.ParseLink(os.Args[1])
		if !ok || len(os.Args) > 2 {
			fmt.Fprintln(os.Stderr, "Usage: system-config-tui [PAGE[/SECTION] | settings:PAGE[/SECTION]]\n\nPAGE is the page to open, such as network. system-config does the same from the command line.")
			os.Exit(2)
		}
		w.current, w.part = page, part
	}
	service, err := open.Settings(w.askPassword)
	if err == nil {
		w.service = service
		err = w.run(ui.Options{Title: "Settings", Mouse: ui.MouseClicks})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "system-config-tui:", err)
		os.Exit(1)
	}
}
