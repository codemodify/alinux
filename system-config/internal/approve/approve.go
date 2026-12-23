// Package approve decides who may change the machine's settings, without polkit:
// root always; the person at the machine may make it sleep, restart or turn off; any
// other change needs an administrator's password (a member of the wheel group), which
// the interface asks for over its own connection and this checks with PAM. An
// approval holds for the same program for five minutes.
package approve

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What is the change asked for.
type What struct {
	Op, Area, Section, Action string
	// Shows only shows what it finds, as a log: an administrator reads it without a
	// password, as journalctl lets the administrators' group.
	Shows bool
}

// Ask puts a question to the person and gives the answer; ok is false when they give up.
type Ask func(question string) (answer []byte, ok bool)

// Caller is who asks: the user's ID and the process.
type Caller struct{ UID, PID int }

// keep is how long an approval holds for the program that obtained it.
const keep = 5 * time.Minute

// Approver keeps the approvals given. Its functions can be replaced in tests.
type Approver struct {
	Check  func(user string, password []byte) (said string, err error) // a password
	Admins func() ([]string, error)                                    // the administrators' names
	Name   func(uid int) (string, error)                               // a user's name
	Active func(uid int) bool                                          // whether the user is at the machine
	Start  func(pid int) (string, error)                               // when a process began, to tell it from a later one
	Now    func() time.Time

	mu   sync.Mutex
	kept map[string]time.Time
}

// New is an approver for this machine.
func New() *Approver {
	return &Approver{Check: check, Admins: admins, Name: name, Active: active, Start: start, Now: time.Now}
}

// Denied is the answer when nobody approved.
var Denied = errors.New("changing the machine's settings needs an administrator's approval")

// Approve says whether the caller may make the change, asking for a password if needed.
func (a *Approver) Approve(who Caller, w What, ask Ask) error {
	if who.UID == 0 {
		return nil
	}
	if !a.Asks(who, w) {
		return nil
	}
	key, err := a.key(who)
	if err != nil {
		return err
	}
	now := a.Now()
	a.mu.Lock()
	if until, ok := a.kept[key]; ok && now.Before(until) {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	self, err := a.Name(who.UID)
	if err != nil {
		return err
	}
	names, err := a.Admins()
	if err != nil {
		return err
	}
	// The person at the keyboard if they are an administrator, otherwise another one;
	// root's password is locked on most machines.
	names = slices.DeleteFunc(names, func(n string) bool { return n == "root" })
	if len(names) == 0 {
		return errors.New("no administrator can approve this")
	}
	admin := names[0]
	if slices.Contains(names, self) {
		admin = self
	}
	question := "Password for " + admin
	for range 3 {
		password, ok := ask(question)
		if !ok {
			clear(password)
			return Denied
		}
		said, err := a.Check(admin, password)
		clear(password)
		if err == nil {
			a.mu.Lock()
			if a.kept == nil {
				a.kept = map[string]time.Time{}
			}
			for k, until := range a.kept {
				if !now.Before(until) {
					delete(a.kept, k)
				}
			}
			a.kept[key] = now.Add(keep)
			a.mu.Unlock()
			return nil
		}
		// PAM's words say, for one, that too many wrong passwords locked the account.
		notes := []string{"That was not right."}
		for _, line := range strings.Split(said, "\n") {
			if line = strings.TrimSpace(line); line != "" && len(notes) < 5 {
				notes = append(notes, line)
			}
		}
		question = strings.Join(append(notes, "Password for "+admin), " ")
	}
	return Denied
}

// Asks says whether the change needs an administrator's password from the caller,
// leaving aside an approval the caller holds now: false for root, and for what the
// person at the machine may do freely.
func (a *Approver) Asks(who Caller, w What) bool {
	if who.UID == 0 {
		return false
	}
	if w.Shows && a.admin(who.UID) {
		return false
	}
	return !((power(w) || removable(w) || brightness(w)) && a.Active(who.UID))
}

// admin says whether a user is one of the administrators.
func (a *Approver) admin(uid int) bool {
	name, err := a.Name(uid)
	if err != nil {
		return false
	}
	names, err := a.Admins()
	return err == nil && slices.Contains(names, name)
}

// Left is how long the caller's approval still holds; 0 for none.
func (a *Approver) Left(who Caller) time.Duration {
	key, err := a.key(who)
	if err != nil {
		return 0
	}
	a.mu.Lock()
	until, ok := a.kept[key]
	a.mu.Unlock()
	if left := until.Sub(a.Now()); ok && left > 0 {
		return left
	}
	return 0
}

// key tells the caller's process from a later one with the same ID.
func (a *Approver) key(who Caller) (string, error) {
	began, err := a.Start(who.PID)
	if err != nil {
		return "", errors.New("the caller has ended")
	}
	return fmt.Sprintf("%d %d %s", who.UID, who.PID, began), nil
}

// brightness is the screen's brightness.
func brightness(w What) bool {
	return w.Op == "apply" && w.Area == "power" && w.Section == "screen"
}

// removable is opening a removable drive, or making it safe to pull out.
func removable(w What) bool {
	return w.Op == "apply" && w.Area == "disks" && (w.Action == "open" || w.Action == "close" || w.Action == "unlock")
}

// power is making the machine sleep, hibernate, restart or turn off.
func power(w What) bool {
	return w.Op == "apply" && w.Area == "power" && slices.Contains([]string{"sleep", "hibernate", "restart", "off"}, w.Action)
}

// admins are the members of the wheel group.
func admins() ([]string, error) {
	f, err := os.Open("/etc/group")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	in := bufio.NewScanner(f)
	for in.Scan() {
		fields := strings.Split(in.Text(), ":")
		if len(fields) == 4 && fields[0] == "wheel" {
			return strings.FieldsFunc(fields[3], func(r rune) bool { return r == ',' }), nil
		}
	}
	return nil, in.Err()
}

func name(uid int) (string, error) {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return "", err
	}
	defer f.Close()
	in := bufio.NewScanner(f)
	for in.Scan() {
		fields := strings.Split(in.Text(), ":")
		if len(fields) > 2 && fields[2] == strconv.Itoa(uid) {
			return fields[0], nil
		}
	}
	return "", errors.New("unknown caller")
}

// active is whether the user has a session in front, at the machine's screen and
// keyboard, as logind sees it.
func active(uid int) bool { return activeWith(loginctl, uid) }

func loginctl(args ...string) string {
	out, _ := exec.Command("loginctl", args...).Output()
	return string(out)
}

// activeWith decides with what loginctl says. A user's own state is no answer:
// logind calls a session without a seat (SSH, runuser) active. It takes a session on
// a seat, in front, not remote, of a person or of the login screen.
func activeWith(loginctl func(args ...string) string, uid int) bool {
	ids := strings.Fields(loginctl("show-user", strconv.Itoa(uid), "--property=Sessions", "--value"))
	for _, id := range ids {
		p := map[string]string{}
		for _, line := range strings.Split(loginctl("show-session", id, "--property=Seat", "--property=Active", "--property=Remote", "--property=Class"), "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
				p[k] = v
			}
		}
		if p["Seat"] != "" && p["Active"] == "yes" && p["Remote"] == "no" && (p["Class"] == "user" || p["Class"] == "greeter") {
			return true
		}
	}
	return false
}

// start is when a process began, field 22 of its stat; the name in parentheses may
// hold spaces.
func start(pid int) (string, error) {
	text, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(text[strings.LastIndexByte(string(text), ')')+1:]))
	if len(fields) < 20 {
		return "", errors.New("unreadable process information")
	}
	return fields[19], nil
}
