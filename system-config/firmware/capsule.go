package firmware

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// fmpCapsule is the GUID of a capsule for devices' own Firmware Management Protocol: the
// part it is for is named inside, once per payload.
const fmpCapsule = "6dcbd5ed-e82d-4c44-bda1-7194199ad92a"

// capsuleFlags the firmware must keep the capsule across a restart by.
const persistAcrossReset = 0x00010000

// guidText writes a GUID the way UEFI keeps it (the first three fields little-endian).
func guidText(b []byte) string {
	return fmt.Sprintf("%08x-%04x-%04x-%x-%x", binary.LittleEndian.Uint32(b[0:4]),
		binary.LittleEndian.Uint16(b[4:6]), binary.LittleEndian.Uint16(b[6:8]), b[8:10], b[10:16])
}

// CapsuleFor checks that capsule is whole and is for the part of class: by its header's
// GUID, or for an FMP capsule by the GUID of each payload in it.
func CapsuleFor(capsule []byte, class string) error {
	if len(capsule) < 28 {
		return errors.New("the capsule is too short")
	}
	guid := guidText(capsule[0:16])
	header := binary.LittleEndian.Uint32(capsule[16:20])
	flags := binary.LittleEndian.Uint32(capsule[20:24])
	size := binary.LittleEndian.Uint32(capsule[24:28])
	if int(size) != len(capsule) || header < 28 || int(header) > len(capsule) {
		return errors.New("the capsule's sizes do not match it")
	}
	if flags&persistAcrossReset == 0 {
		return errors.New("the capsule would not be kept for the next start")
	}
	if guid == class {
		return nil
	}
	if guid != fmpCapsule {
		return fmt.Errorf("the capsule is for %s, not %s", guid, class)
	}
	body := capsule[header:]
	if len(body) < 8 {
		return errors.New("the capsule's FMP header is missing")
	}
	drivers := int(binary.LittleEndian.Uint16(body[4:6]))
	payloads := int(binary.LittleEndian.Uint16(body[6:8]))
	if payloads == 0 || len(body) < 8+8*(drivers+payloads) {
		return errors.New("the capsule's FMP header is damaged")
	}
	for i := drivers; i < drivers+payloads; i++ {
		at := binary.LittleEndian.Uint64(body[8+8*i:])
		if at > uint64(len(body)) || uint64(len(body))-at < 20 {
			return errors.New("the capsule's FMP payload is outside it")
		}
		if got := guidText(body[at+4 : at+20]); got != class {
			return fmt.Errorf("the capsule holds an update for %s, not %s", got, class)
		}
	}
	return nil
}
