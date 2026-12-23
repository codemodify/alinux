package linux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/codemodify/alinux/system-config/fingerprint"
	. "github.com/codemodify/alinux/system-config/settings"
	password "goframework.io/auth-password"
)

// signin are the person's own ways to unlock the screen besides the password: a PIN, and
// their fingers on the reader (system-fingerprint, our own). The first login after a start always needs the
// password (the owner, 2026-12-23). clinux's window-manager/internal/pin is the other
// end of the PIN's file: the same place, and goframework's password hash (Argon2id).
type signin struct {
	h       *Host
	state   string // XDG_STATE_HOME
	fingers fingerService
}

func (p signin) pinFile() string { return filepath.Join(p.state, "clinux", "pin") }

func (signin) About() Area {
	return Area{ID: "signin", Title: "Sign-in options", Help: "A PIN and fingers, to unlock the screen"}
}

func (p signin) hasPIN() bool {
	var k struct {
		Hash string `json:"hash"`
	}
	return json.Unmarshal([]byte(p.h.read(p.pinFile())), &k) == nil && k.Hash != ""
}

// me is the person this runs for.
func me() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

// fingerService is system-fingerprint, as its client asks it.
type fingerService interface {
	Status(ctx context.Context) (fingerprint.Reply, error)
	Enroll(ctx context.Context, finger string, stage func(done, of int)) error
	Delete(ctx context.Context, finger string) error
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
	s := Section{ID: "fingers", Title: "Fingerprints",
		Help:   "A finger on the reader unlocks the screen. The first login after a start needs the password",
		Fields: []Field{{ID: "reader", Title: "Reader", Kind: Text, ReadOnly: true}, {ID: "state", Title: "Enrolled", Kind: Text, ReadOnly: true}}}
	st, err := p.fingers.Status(ctx)
	switch {
	case err != nil || st.Reader == "" && len(st.Readers) == 0:
		s.Records = single(Values{"reader": "None on this machine", "state": "—"})
	case st.Reader == "":
		s.Records = single(Values{"reader": strings.Join(st.Readers, ", "), "state": "—"})
	default:
		state := "None enrolled"
		if len(st.Fingers) > 0 {
			state = fingerNames(st.Fingers)
		}
		s.Records = single(Values{"reader": st.Reader, "state": state})
		s.Actions = []Action{{ID: "enroll", Title: "Enrol a finger", Long: true, Help: "Touch the reader several times, as it asks",
			Fields: []Field{{ID: "finger", Title: "Finger", Kind: Choice, Required: true, Options: fingerOptions}}}}
		if len(st.Fingers) > 0 {
			s.Actions = append(s.Actions, Action{ID: "forget", Title: "Forget every finger", Confirm: "Forget every enrolled finger?"})
		}
	}
	return append(sections, s), nil
}

// fingerNames are the fingers as people say them: "right index finger, left thumb".
func fingerNames(fingers []string) string {
	names := make([]string, len(fingers))
	for i, f := range fingers {
		names[i] = strings.ReplaceAll(f, "-", " ")
	}
	return strings.Join(names, ", ")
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
				fmt.Fprintln(c.Output, "Touch the reader with your "+strings.ToLower(o.Title)+" finger, several times.")
				err := p.fingers.Enroll(ctx, finger, func(done, of int) { fmt.Fprintf(c.Output, "%d of %d\n", done, of) })
				if err == nil {
					fmt.Fprintln(c.Output, "Enrolled.")
				}
				return nil, err
			}
		}
		return nil, Errorf("finger", "no such finger")
	case "fingers/forget":
		return nil, p.fingers.Delete(ctx, "")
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
	h, err := password.New(password.Policy{})
	if err != nil {
		return err
	}
	hash, err := h.Hash(context.Background(), pin)
	if err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Hash string `json:"hash"`
	}{hash})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.h.path(p.pinFile())), 0o700); err != nil {
		return err
	}
	return p.h.write(p.pinFile(), string(data), 0o600)
}
