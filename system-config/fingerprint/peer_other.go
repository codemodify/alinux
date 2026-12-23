//go:build !linux

package fingerprint

import (
	"errors"
	"net"
)

// PeerUID is Linux's alone here.
func PeerUID(net.Conn) (int, error) {
	return 0, errors.New("the fingerprint service runs on Linux only")
}
