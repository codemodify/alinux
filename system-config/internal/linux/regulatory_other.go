//go:build !linux

package linux

import "errors"

func setRegulatory(string) error { return errors.New("Wi-Fi country: only on Linux") }
