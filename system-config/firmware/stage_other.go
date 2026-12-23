//go:build !linux

package firmware

import "errors"

// Stage is Linux's alone here.
func Stage([]byte) error {
	return errors.New("firmware capsules are handed over on Linux only")
}
