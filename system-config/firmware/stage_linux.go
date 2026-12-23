package firmware

import (
	"errors"
	"os"
	"os/exec"
)

// CapsuleLoader is Linux's door to the firmware's UpdateCapsule: a capsule written to it
// in one piece is handed over when it is closed, and installed at the next start.
const CapsuleLoader = "/dev/efi_capsule_loader"

// Stage hands a checked capsule to the firmware.
func Stage(capsule []byte) error {
	if _, err := os.Stat(CapsuleLoader); os.IsNotExist(err) {
		exec.Command("modprobe", "efi_capsule_loader").Run() // loaded when needed: no capsules, no module
	}
	f, err := os.OpenFile(CapsuleLoader, os.O_WRONLY, 0)
	if os.IsNotExist(err) {
		return errors.New("this machine's firmware takes no capsules (no " + CapsuleLoader + "; is efi_capsule_loader loaded?)")
	}
	if err != nil {
		return err
	}
	if _, err := f.Write(capsule); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
