//go:build linux

package wired

import (
	"context"
	"errors"
	"net"
	"syscall"
	"time"
	"unsafe"
)

// The PAE group address switches listen at, and EAPOL's Ethernet type.
var paeGroup = [8]byte{0x01, 0x80, 0xc2, 0x00, 0x00, 0x03}

const etherPAE = 0x888e

func htons(v uint16) uint16 { return v<<8 | v>>8 }

// ethPort is a cable's port: a packet socket for EAPOL frames alone.
type ethPort struct {
	fd    int
	index int
}

// OpenPort opens the network card by name, as root.
func OpenPort(name string) (Port, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, int(htons(etherPAE)))
	if err != nil {
		return nil, err
	}
	p := &ethPort{fd: fd, index: ifc.Index}
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{Protocol: htons(etherPAE), Ifindex: ifc.Index}); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	// Frames to the group address come in too.
	mreq := struct {
		ifindex int32
		kind    uint16
		alen    uint16
		address [8]byte
	}{int32(ifc.Index), 1 /* PACKET_MR_MULTICAST */, 6, paeGroup}
	_, _, errno := syscall.Syscall6(syscall.SYS_SETSOCKOPT, uintptr(fd), syscall.SOL_PACKET, 1, /* PACKET_ADD_MEMBERSHIP */
		uintptr(unsafe.Pointer(&mreq)), unsafe.Sizeof(mreq), 0)
	if errno != 0 {
		syscall.Close(fd)
		return nil, errno
	}
	tv := syscall.NsecToTimeval(int64(time.Second))
	syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)
	return p, nil
}

func (p *ethPort) Send(frame []byte) error {
	to := &syscall.SockaddrLinklayer{Protocol: htons(etherPAE), Ifindex: p.index, Halen: 6, Addr: paeGroup}
	return syscall.Sendto(p.fd, frame, 0, to)
}

func (p *ethPort) Recv(ctx context.Context) ([]byte, error) {
	buf := make([]byte, 2048)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, _, err := syscall.Recvfrom(p.fd, buf, 0)
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return buf[:n], nil
	}
}

// Close lets the card go.
func (p *ethPort) Close() error { return syscall.Close(p.fd) }
