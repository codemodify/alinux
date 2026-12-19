package devices

import (
	"context"
	"syscall"
)

// Watch sends the kernel's device events until ctx ends. It needs no udev; root, or
// anyone, may listen. The channel closes when the watch ends.
func Watch(ctx context.Context) (<-chan Event, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.NETLINK_KOBJECT_UEVENT)
	if err != nil {
		return nil, err
	}
	if err = syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK, Groups: 1}); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	// A receive times out now and then, so that the end of ctx is seen.
	tv := syscall.Timeval{Sec: 1}
	if err = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	out := make(chan Event, 64)
	go func() {
		defer close(out)
		defer syscall.Close(fd)
		buf := make([]byte, 64<<10)
		for ctx.Err() == nil {
			n, _, err := syscall.Recvfrom(fd, buf, 0)
			if err != nil {
				if err == syscall.EAGAIN || err == syscall.EINTR || err == syscall.ENOBUFS {
					continue
				}
				return
			}
			if e, ok := parseEvent(buf[:n]); ok {
				select {
				case out <- e:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}
