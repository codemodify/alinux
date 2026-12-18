// Command system-first-login runs, once for each person, the scripts that finish an
// installation: those that need the person's own session, such as making their apps
// sandbox. A layer or spinoff puts them in /usr/lib/system-installer/first-login.d;
// they are written in Go Script where the system has it (blinux and above).
//
// It runs at each login, from the user service system-first-login.service. A script
// that succeeded is not run again; one that failed, for example without a network, is
// tried again at the next login. Names in ~/.local/state/system-installer/done are
// those that succeeded.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	scripts = "/usr/lib/system-installer/first-login.d"
	timeout = 30 * time.Minute
)

func main() {
	if err := run(scripts, doneFile()); err != nil {
		fmt.Fprintln(os.Stderr, "system-first-login:", err)
		os.Exit(1)
	}
}

func doneFile() string {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, _ := os.UserHomeDir()
		state = filepath.Join(home, ".local/state")
	}
	return filepath.Join(state, "system-installer/done")
}

// run runs each script in folder, in name order, that done does not name, and adds the
// name of each that succeeds. A failure does not stop the others; all are reported.
func run(folder, done string) error {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	text, err := os.ReadFile(done)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	finished := strings.Fields(string(text))
	var failed []error
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || slices.Contains(finished, name) {
			continue
		}
		fmt.Println("running", name)
		if err := runOne(filepath.Join(folder, name)); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w (it runs again at the next login)", name, err))
			continue
		}
		if err := record(done, name); err != nil {
			return err
		}
		fmt.Println("finished", name)
	}
	return errors.Join(failed...)
}

func runOne(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, path)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if home, err := os.UserHomeDir(); err == nil {
		c.Dir = home
	}
	return c.Run()
}

func record(done, name string) error {
	if err := os.MkdirAll(filepath.Dir(done), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(done, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(f, name); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
