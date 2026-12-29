// system-convert changes an alinux machine into blinux, or a layer on it, in place.
package main

import (
	"fmt"
	"os"

	"github.com/codemodify/alinux/updater/internal/engine"
)

func main() {
	if err := engine.ConvertMain(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "system-convert:", err)
		os.Exit(1)
	}
}
