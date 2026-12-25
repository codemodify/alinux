package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/codemodify/alinux/updater/internal/secureboot"
)

// Secure Boot with keys of the machine's own. The installer makes them on the data
// part, where only root reads them (and nobody at all while an encrypted disk is
// locked), and signs the boot loader with them. Every new system then also gets a
// unified kernel image: the kernel, its initramfs and its command line in one file,
// signed, so that firmware that enforces Secure Boot starts nothing else. The keys
// are enrolled in firmware that is in setup mode, Microsoft's with them, as the
// graphics cards and other devices of most machines carry firmware that Microsoft
// signed. A machine without keys (installed before this) starts as before.

const secureBootKeys = Data + "/secure-boot"

const (
	ukiName        = "system.efi"
	signedMarker   = "signed"
	globalVariable = "8be4df61-93ca-11d2-aa0d-00e098032b8c"
)

var loaderFiles = []string{"EFI/systemd/systemd-bootx64.efi", "EFI/BOOT/BOOTX64.EFI"}

const secureBootUsage = `Usage: system-update secure-boot [status [--json]|enroll]
       system-update secure-boot release-key DIR NAME | sign DIR FILE...

  status   Whether this machine has keys of its own, whether its firmware
           knows them, and whether it enforces Secure Boot
  enroll   Give the firmware this machine's keys, with Microsoft's, so that it
           starts only what they signed. The firmware must be in setup mode:
           clear its Secure Boot keys in its own settings first.

  For building an installer image, as any user:
  release-key  Make a release key named NAME in DIR, unless it is there,
               and print its certificate, for the definition's
               source.secure_boot
  sign         Sign EFI programs in place with the key in DIR`

// makeSecureBootKeys makes the keys in dir, unless they are there.
func makeSecureBootKeys(dir string) error { return secureboot.MakeKeys(dir) }

// withSecureBoot says whether new systems get a signed kernel image.
func withSecureBoot(dir string) bool { return secureboot.Exists(dir) }

// signEFI signs EFI programs in place with the database key in dir.
func signEFI(dir string, paths ...string) error {
	k, err := secureboot.Load(dir, secureboot.DB)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err = secureboot.SignFile(k, path); err != nil {
			return err
		}
	}
	return nil
}

// signLoader signs the boot loader on the boot partition, in place.
func signLoader(dir, esp string) error {
	var paths []string
	for _, name := range loaderFiles {
		paths = append(paths, filepath.Join(esp, name))
	}
	return signEFI(dir, paths...)
}

// efiVariable reads a one-byte global UEFI variable: SecureBoot or SetupMode.
func efiVariable(name string) (bool, error) {
	b, err := os.ReadFile("/sys/firmware/efi/efivars/" + name + "-" + globalVariable)
	if err != nil {
		return false, err
	}
	if len(b) != 5 { // four bytes of attributes, then the value
		return false, fmt.Errorf("%s has an unexpected size", name)
	}
	return b[4] == 1, nil
}

type secureBootStatus struct {
	Keys      bool `json:"keys"`
	SetupMode bool `json:"setup_mode"`
	Enforced  bool `json:"enforced"`
	Signed    bool `json:"signed"` // the running system has a signed kernel image
	// Release: the firmware's database holds the certificate of the distribution's
	// installer images.
	Release bool `json:"release"`
}

func readSecureBootStatus() (secureBootStatus, error) {
	var s secureBootStatus
	var err error
	s.Keys = withSecureBoot(secureBootKeys)
	if s.SetupMode, err = efiVariable("SetupMode"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	if s.Enforced, err = efiVariable("SecureBoot"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	if d, err := readDistro("/" + distroFile); err == nil {
		if der := d.releaseCertificate(); der != nil {
			s.Release, _ = secureboot.Trusted(der)
		}
	}
	core, err := os.ReadFile("/usr/lib/system-update/core-id")
	if err == nil {
		s.Signed = exists(filepath.Join("/boot/system", strings.TrimSpace(string(core)), signedMarker))
	}
	return s, nil
}

func secureBootCommand(args []string) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	if args[0] == "--help" {
		fmt.Println(secureBootUsage)
		return nil
	}
	switch {
	case args[0] == "release-key" && len(args) == 3:
		if err := secureboot.MakeReleaseKey(args[1], args[2]); err != nil {
			return err
		}
		cert, err := secureboot.Certificate(args[1], secureboot.DB)
		if err == nil {
			_, err = os.Stdout.Write(cert)
		}
		return err
	case args[0] == "sign" && len(args) >= 3:
		return signEFI(args[1], args[2:]...)
	}
	if err := rootOnly(); err != nil {
		return err
	}
	switch strings.Join(args, " ") {
	case "status", "status --json":
		s, err := readSecureBootStatus()
		if err != nil {
			return err
		}
		if len(args) == 2 {
			return json.NewEncoder(os.Stdout).Encode(s)
		}
		fmt.Printf("Keys of its own: %t\nRunning a signed system: %t\nFirmware in setup mode: %t\nSecure Boot enforced: %t\nStarts the signed installer images: %t\n", s.Keys, s.Signed, s.SetupMode, s.Enforced, s.Release)
		return nil
	case "enroll":
		return enrollSecureBoot()
	}
	return errors.New(secureBootUsage)
}

// enrollSecureBoot gives firmware in setup mode the machine's keys. A machine that
// has none yet gets them, and its loader is signed; the firmware then waits for a
// system with a signed kernel image, which the next update builds.
func enrollSecureBoot() error {
	s, err := readSecureBootStatus()
	if err != nil {
		return err
	}
	if !s.SetupMode {
		return errors.New("the firmware is not in setup mode: clear its Secure Boot keys in its own settings, then try again")
	}
	if !s.Keys {
		if err = makeSecureBootKeys(secureBootKeys); err != nil {
			return err
		}
		if err = signLoader(secureBootKeys, "/boot"); err != nil {
			return err
		}
	}
	if !s.Signed {
		return errors.New("this machine has keys now; the next update builds a signed system, then run this again")
	}
	distro, err := readDistro("/" + distroFile)
	if err != nil {
		return err
	}
	return secureboot.Enroll(secureBootKeys, releaseCertificates(distro)...)
}

// releaseCertificates are the certificates enrolled beside the machine's own: the
// one that signs the distribution's installer images, if it has one.
func releaseCertificates(d Distro) [][]byte {
	if der := d.releaseCertificate(); der != nil {
		return [][]byte{der}
	}
	return nil
}

// trustRelease adds the distribution's release certificate to the database of
// firmware that holds this machine's keys, so that its signed installer images
// start here too, with Secure Boot on. Firmware without the machine's keys, or in
// setup mode, is left as it is. A firmware that refuses is said, and the update
// goes on.
func trustRelease(keys string, d Distro) {
	der := d.releaseCertificate()
	if der == nil || !withSecureBoot(keys) || setupMode() {
		return
	}
	own, err := secureboot.Load(keys, secureboot.DB)
	if err != nil {
		return
	}
	if ok, err := secureboot.Trusted(own.Cert.Raw); err != nil || !ok {
		return
	}
	added, err := secureboot.Trust(keys, der)
	switch {
	case err != nil:
		fmt.Println("The firmware did not take", d.Name+"'s installer certificate:", err)
	case added:
		fmt.Println("The firmware now also starts", d.Name+"'s signed installer images.")
	}
}

// setupMode says whether the firmware takes new keys now.
func setupMode() bool {
	on, err := efiVariable("SetupMode")
	return err == nil && on
}
