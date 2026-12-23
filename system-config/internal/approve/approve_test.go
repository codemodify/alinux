package approve

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func fake() (*Approver, *[]string, *time.Time) {
	now := time.Unix(1000, 0)
	var checked []string
	a := &Approver{
		Check: func(user string, password []byte) (string, error) {
			checked = append(checked, user+":"+string(password))
			if user == "ann" && string(password) == "right" {
				return "", nil
			}
			return "The account is locked due to 3 failed logins.", errors.New("Authentication failure")
		},
		Admins: func() ([]string, error) { return []string{"root", "ann"}, nil },
		Name: func(uid int) (string, error) {
			return map[int]string{1000: "ann", 1001: "eve"}[uid], nil
		},
		Active: func(uid int) bool { return uid == 1001 },
		Start:  func(pid int) (string, error) { return "77", nil },
		Now:    func() time.Time { return now },
	}
	return a, &checked, &now
}

func answers(list ...string) (Ask, *[]string) {
	var asked []string
	return func(q string) ([]byte, bool) {
		asked = append(asked, q)
		if len(list) == 0 {
			return nil, false
		}
		a := list[0]
		list = list[1:]
		return []byte(a), true
	}, &asked
}

func TestApprove(t *testing.T) {
	a, checked, now := fake()
	change := What{Op: "apply", Area: "clock"}

	if err := a.Approve(Caller{UID: 0, PID: 1}, change, nil); err != nil {
		t.Fatal("root:", err)
	}

	// The person at the machine turns it off without a password; a change of
	// another kind is not power.
	if err := a.Approve(Caller{UID: 1001, PID: 5}, What{Op: "apply", Area: "power", Action: "off"}, nil); err != nil {
		t.Fatal("off:", err)
	}
	// So are the screen's brightness and a USB stick; not for someone elsewhere.
	for _, w := range []What{{Op: "apply", Area: "power", Section: "screen", Action: "brighter"}, {Op: "apply", Area: "power", Section: "screen"},
		{Op: "apply", Area: "disks", Section: "volumes", Action: "open"}} {
		if err := a.Approve(Caller{UID: 1001, PID: 5}, w, nil); err != nil {
			t.Fatal(w, err)
		}
		if err := a.Approve(Caller{UID: 1000, PID: 5}, w, func(string) ([]byte, bool) { return nil, false }); err == nil {
			t.Fatal("not at the machine:", w)
		}
	}
	if err := a.Approve(Caller{UID: 1001, PID: 5}, What{Op: "apply", Area: "power", Section: "power"}, func(string) ([]byte, bool) { return nil, false }); err == nil {
		t.Fatal("the lid's setting is the administrator's")
	}

	// An administrator gives their own password, and is not asked again for a while.
	ask, asked := answers("wrong", "right")
	if err := a.Approve(Caller{UID: 1000, PID: 9}, change, ask); err != nil {
		t.Fatal("ann:", err)
	}
	if len(*asked) != 2 || (*asked)[0] != "Password for ann" || !strings.HasPrefix((*asked)[1], "That was not right. The account is locked") {
		t.Fatalf("asked %q", *asked)
	}
	ask, asked = answers()
	if err := a.Approve(Caller{UID: 1000, PID: 9}, change, ask); err != nil || len(*asked) != 0 {
		t.Fatalf("kept: %v %q", err, *asked)
	}
	*now = now.Add(keep)
	if err := a.Approve(Caller{UID: 1000, PID: 9}, change, ask); !errors.Is(err, Denied) || len(*asked) != 1 {
		t.Fatalf("after five minutes: %v %q", err, *asked)
	}

	// Someone else needs an administrator's password; three wrong ones are enough.
	ask, asked = answers("a", "b", "c", "d")
	*checked = nil
	if err := a.Approve(Caller{UID: 1001, PID: 6}, change, ask); !errors.Is(err, Denied) {
		t.Fatal("eve:", err)
	}
	if len(*checked) != 3 || (*checked)[0] != "ann:a" || (*asked)[0] != "Password for ann" {
		t.Fatalf("checked %q, asked %q", *checked, *asked)
	}
}

func TestActiveAtTheScreen(t *testing.T) {
	sessions := map[string]string{
		"7":  "Seat=seat0\nActive=yes\nRemote=no\nClass=user\n",
		"8":  "Seat=\nActive=yes\nRemote=no\nClass=user\n",     // runuser: no seat
		"9":  "Seat=seat0\nActive=no\nRemote=no\nClass=user\n", // another console is in front
		"10": "Seat=\nActive=yes\nRemote=yes\nClass=user\n",    // SSH
		"11": "Seat=seat0\nActive=yes\nRemote=no\nClass=manager\n",
	}
	users := map[string]string{"1000": "7 8\n", "1001": "8\n", "1002": "9 10 11\n", "1003": ""}
	loginctl := func(args ...string) string {
		if args[0] == "show-user" {
			return users[args[1]]
		}
		return sessions[args[1]]
	}
	for uid, want := range map[int]bool{1000: true, 1001: false, 1002: false, 1003: false, 1004: false} {
		if got := activeWith(loginctl, uid); got != want {
			t.Errorf("%d: %v", uid, got)
		}
	}
}

func TestAsksAndLeft(t *testing.T) {
	a, _, now := fake()
	if a.Asks(Caller{UID: 0}, What{Op: "apply", Area: "clock"}) {
		t.Fatal("root is never asked")
	}
	if a.Asks(Caller{UID: 1001}, What{Op: "apply", Area: "power", Section: "screen"}) || !a.Asks(Caller{UID: 1000}, What{Op: "apply", Area: "power", Section: "screen"}) {
		t.Fatal("brightness is free only at the machine")
	}
	if !a.Asks(Caller{UID: 1001}, What{Op: "apply", Area: "clock"}) {
		t.Fatal("the clock asks")
	}
	if a.Asks(Caller{UID: 1000}, What{Op: "apply", Area: "services", Action: "log", Shows: true}) || !a.Asks(Caller{UID: 1001}, What{Op: "apply", Area: "services", Action: "log", Shows: true}) {
		t.Fatal("a log is free only to an administrator")
	}
	who := Caller{UID: 1000, PID: 9}
	if a.Left(who) != 0 {
		t.Fatal("no approval yet")
	}
	ask, _ := answers("right")
	if err := a.Approve(who, What{Op: "apply", Area: "clock"}, ask); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	if left := a.Left(who); left != 4*time.Minute {
		t.Fatal(left)
	}
	if a.Left(Caller{UID: 1000, PID: 10}) != 0 {
		t.Fatal("another program holds none")
	}
	*now = now.Add(4 * time.Minute)
	if a.Left(who) != 0 {
		t.Fatal("ended")
	}
}
