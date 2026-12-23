package linux

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// signin are the person's own ways to unlock the screen besides the password: a PIN, and
// their fingers on the reader (fprintd). The first login after a start always needs the
// password (the owner, 2026-12-23). clinux's window-manager/internal/pin is the other
// end of the PIN's file: the same place and the same slow hash.
type signin struct {
	h      *Host
	state  string // XDG_STATE_HOME
	finger bool   // fprintd is there
}

// pinRounds and pinFile as clinux's internal/pin has them.
const pinRounds = 600_000

func (p signin) pinFile() string { return filepath.Join(p.state, "clinux", "pin") }

func (signin) About() Area {
	return Area{ID: "signin", Title: "Sign-in options", Help: "A PIN and fingers, to unlock the screen"}
}

func (p signin) hasPIN() bool {
	var k struct {
		Hash []byte `json:"hash"`
	}
	return json.Unmarshal([]byte(p.h.read(p.pinFile())), &k) == nil && len(k.Hash) > 0
}

// me is the person this runs for.
func me() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

// fingers are those enrolled, as fprintd-list names them.
func (p signin) fingers(ctx context.Context) []string {
	out, _ := p.h.Run(ctx, "", "fprintd-list", me())
	var names []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if _, name, ok := strings.Cut(line, ": "); ok && strings.HasPrefix(line, "- #") {
			names = append(names, strings.ReplaceAll(name, "-", " "))
		}
	}
	return names
}

func (p signin) Read(ctx context.Context) ([]Section, error) {
	state := "None: only the password unlocks"
	actions := []Action{{ID: "set", Title: "Set a PIN", Fields: []Field{
		{ID: "pin", Title: "PIN", Kind: Secret, Required: true, Help: "4 to 12 digits"},
		{ID: "again", Title: "The same again", Kind: Secret, Required: true}}}}
	if p.hasPIN() {
		state = "Set: it unlocks the screen"
		actions[0].Title = "Change the PIN"
		actions = append(actions, Action{ID: "remove", Title: "Remove the PIN", Confirm: "Remove the PIN? Then only the password unlocks."})
	}
	sections := []Section{{ID: "pin", Title: "PIN",
		Help:    "Unlocks the screen while you are logged in. After a start, logging in needs the password, which opens your keyring too. After 5 wrong PINs, only the password unlocks",
		Fields:  []Field{{ID: "state", Title: "PIN", Kind: Text, ReadOnly: true}},
		Records: single(Values{"state": state}), Actions: actions}}
	if p.finger {
		fingers := p.fingers(ctx)
		state := "None enrolled"
		if len(fingers) > 0 {
			state = strings.Join(fingers, ", ")
		}
		s := Section{ID: "fingers", Title: "Fingerprints",
			Help:    "A finger on the reader unlocks the screen. The first login after a start needs the password",
			Fields:  []Field{{ID: "state", Title: "Enrolled", Kind: Text, ReadOnly: true}},
			Records: single(Values{"state": state}),
			Actions: []Action{{ID: "enroll", Title: "Enrol a finger", Long: true, Help: "Touch the reader several times, as it asks",
				Fields: []Field{{ID: "finger", Title: "Finger", Kind: Choice, Required: true, Options: fingerOptions}}}}}
		if len(fingers) > 0 {
			s.Actions = append(s.Actions, Action{ID: "forget", Title: "Forget every finger", Confirm: "Forget every enrolled finger?"})
		}
		sections = append(sections, s)
	}
	return sections, nil
}

var fingerOptions = Titled(
	"right-index-finger", "Right index", "left-index-finger", "Left index",
	"right-thumb", "Right thumb", "left-thumb", "Left thumb",
	"right-middle-finger", "Right middle", "left-middle-finger", "Left middle")

func (p signin) Apply(ctx context.Context, c Change) (*Request, error) {
	switch c.Section + "/" + c.Action {
	case "pin/set":
		pin, again := c.Values["pin"], c.Values["again"]
		if !validPIN(pin) {
			return nil, Errorf("pin", "a PIN is 4 to 12 digits")
		}
		if again != pin {
			return nil, Errorf("again", "not the same PIN")
		}
		return nil, p.setPIN(pin)
	case "pin/remove":
		err := os.Remove(p.h.path(p.pinFile()))
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		return nil, err
	case "fingers/enroll":
		finger := c.Values["finger"]
		for _, o := range fingerOptions {
			if o.Value == finger {
				return nil, p.h.Stream(ctx, c.Output, "fprintd-enroll", "-f", finger)
			}
		}
		return nil, Errorf("finger", "no such finger")
	case "fingers/forget":
		_, err := p.h.Run(ctx, "", "fprintd-delete", me())
		return nil, err
	}
	return nil, wrongRequest(c)
}

func validPIN(pin string) bool {
	if len(pin) < 4 || len(pin) > 12 {
		return false
	}
	return strings.Trim(pin, "0123456789") == ""
}

func (p signin) setPIN(pin string) error {
	salt := make([]byte, 16)
	rand.Read(salt)
	hash, err := pbkdf2.Key(sha256.New, pin, salt, pinRounds, 32)
	if err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Salt   []byte `json:"salt"`
		Hash   []byte `json:"hash"`
		Rounds int    `json:"rounds"`
	}{salt, hash, pinRounds})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.h.path(p.pinFile())), 0o700); err != nil {
		return err
	}
	return p.h.write(p.pinFile(), string(data), 0o600)
}
