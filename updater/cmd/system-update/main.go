package main

import (
	"fmt"
	"os"

	"github.com/codemodify/alinux/updater/internal/engine"
)

func main() {
	if err := engine.Main(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "system-update:", err)
		os.Exit(1)
	}
}
