//go:build !linux

package wired

import "errors"

// OpenPort is Linux's alone here.
func OpenPort(string) (Port, error) {
	return nil, errors.New("802.1X on a cable is done on Linux only")
}
