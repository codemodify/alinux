//go:build !linux

package devices

import (
	"context"
	"errors"
)

// Watch is the kernel's device events; only Linux tells them this way.
func Watch(ctx context.Context) (<-chan Event, error) {
	return nil, errors.ErrUnsupported
}
