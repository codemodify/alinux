package linux

import (
	"context"
	"os"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// deviceSecurity is what protects the machine, in plain words: how it starts, its chip of
// keys, the lock on its disk, the firewall, and who is signed in by itself. Each line
// says what is missing and where to change it.
type deviceSecurity struct{ h *Host }

func (deviceSecurity) About() Area {
	return Area{ID: "security", Title: "Device security", Help: "What protects this machine"}
}

// The firmware's variable that says whether Secure Boot is on, and the one that says
// the firmware takes new keys from anyone (setup mode).
const (
	efiGlobal     = "-8be4df61-93ca-11d2-aa0d-00e098032b8c"
	secureBootVar = "sys/firmware/efi/efivars/SecureBoot" + efiGlobal
	setupModeVar  = "sys/firmware/efi/efivars/SetupMode" + efiGlobal
	efiDirectory  = "sys/firmware/efi"
	tpmDevice     = "sys/class/tpm/tpm0"
	weakerPrefix  = "Weaker: "
)

// efiFlag reads a one-byte variable of the firmware, after its 4 bytes of attributes.
func (p deviceSecurity) efiFlag(name string) (on, known bool) {
	b, err := os.ReadFile(p.h.path(name))
	if err != nil || len(b) < 5 {
		return false, false
	}
	return b[4] == 1, true
}

func (p deviceSecurity) Read(ctx context.Context) ([]Section, error) {
	v, weak := Values{}, 0
	say := func(field string, weaker bool, text string) {
		if weaker {
			weak++
			text = weakerPrefix + text
		}
		v[field] = text
	}

	// How it starts.
	switch on, known := p.efiFlag(secureBootVar); {
	case !p.h.exists(efiDirectory):
		say("boot", true, "The machine starts the old way (BIOS), which has no Secure Boot")
	case on:
		say("boot", false, "Secure Boot is on: only signed systems start")
	case !known:
		say("boot", true, "The firmware does not tell whether Secure Boot is on")
	default:
		text := "Secure Boot is off: turn it on in the firmware's settings"
		if setup, _ := p.efiFlag(setupModeVar); setup {
			text = "Secure Boot is off, and the firmware waits for keys: Disk encryption can enrol them"
		}
		say("boot", true, text)
	}

	// The chip that keeps keys.
	if p.h.exists(tpmDevice) {
		version := p.h.line(tpmDevice + "/tpm_version_major")
		if version == "2" {
			version = "2.0"
		}
		if version == "" {
			say("tpm", false, "There is one")
		} else {
			say("tpm", version != "2.0", "Version "+version)
		}
	} else {
		say("tpm", true, "This machine has none, or it is off in the firmware's settings")
	}

	// The lock on the disk.
	if state, err := p.h.diskState(ctx); err == nil {
		if state.Encrypted {
			say("disk", false, "Encrypted: nobody can read it without the disk password")
		} else {
			say("disk", true, "Not encrypted: anyone who takes the disk can read it. It is chosen when installing")
		}
	}

	// The firewall.
	if r, err := (firewall{p.h}).rules(); err == nil {
		switch {
		case !r.Enabled:
			say("firewall", true, "Off: every port that a program opens is open to the network")
		case len(r.Remote) > 0:
			say("firewall", false, "On, and lets in the remote shells: "+strings.Join(r.Remote, ", "))
		default:
			say("firewall", false, "On")
		}
	}

	// Signed in with no password.
	if who := strings.TrimSpace(p.h.read(automaticFile)); who != "" {
		say("signin", true, who+" is signed in by itself after each start, with no password")
	} else if p.h.exists(loginProgram) {
		say("signin", false, "A password is asked of everyone")
	}

	switch weak {
	case 0:
		v["summary"] = "Well protected"
	case 1:
		v["summary"] = "One thing could protect it better"
	default:
		v["summary"] = strconv.Itoa(weak) + " things could protect it better"
	}
	fields := []Field{{ID: "summary", Title: "Now", Kind: Text, ReadOnly: true}}
	for _, f := range []struct{ id, title string }{
		{"boot", "Starting"}, {"tpm", "Key chip (TPM)"}, {"disk", "Disk"}, {"firewall", "Firewall"}, {"signin", "Signing in"},
	} {
		if _, ok := v[f.id]; ok {
			fields = append(fields, Field{ID: f.id, Title: f.title, Kind: Text, ReadOnly: true})
		}
	}
	return []Section{{ID: "security", Title: "Device security", Fields: fields, Records: single(v)}}, nil
}

func (p deviceSecurity) Apply(ctx context.Context, c Change) (*Request, error) {
	return nil, wrongRequest(c)
}
