package install

import (
	"strings"
	"testing"
	"time"
)

func TestSteps(t *testing.T) {
	var s Steps
	start := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for i, line := range []string{
		`{"steps":[{"id":"disk","title":"Prepare the disk","weight":10},{"id":"unpack","title":"Unpack the packages","weight":40},{"id":"system","title":"Install the system","weight":50}]}`,
		`{"step":"disk"}`,
		`{"step":"unpack"}`,
		`{"step":"unpack","done":5,"total":10,"item":"glibc"}`,
	} {
		e, ok := ParseEvent([]byte(line))
		if !ok {
			t.Fatal(line)
		}
		s.Apply(e, start.Add(time.Duration(i)*time.Minute))
	}
	if f := s.Fraction(); f != 0.3 {
		t.Fatalf("fraction %v, want 0.3", f)
	}
	text := RowsText(s.Rows(), 40)
	if !strings.Contains(text, " √ Prepare the disk\n") || !strings.Contains(text, "› Unpack the packages") || !strings.Contains(text, "5 of 10") || !strings.Contains(text, "    › glibc") {
		t.Fatal(text)
	}
	// 3 minutes for 30%: 7 more.
	if left := s.LeftText(start.Add(3 * time.Minute)); left != "about 7 minutes left" {
		t.Fatal(left)
	}
	for _, line := range []string{
		`{"step":"system","parts":[{"id":"alinux","title":"Base","total":4},{"id":"drivers","title":"Drivers","total":1}]}`,
		`{"step":"system","part":"alinux","done":4,"total":4,"item":"bash"}`,
	} {
		e, _ := ParseEvent([]byte(line))
		s.Apply(e, start.Add(4*time.Minute))
	}
	if s.List[1].State != Done || s.List[2].Done != 4 || s.List[2].Parts[0].State != Done {
		t.Fatalf("%+v", s.List[2])
	}
	if s.Fail() != "Install the system" || s.List[2].Parts[1].State != Waiting {
		t.Fatal("the failed step")
	}
	if f := s.Fraction(); f != 0.5+0.5*0.8 {
		t.Fatalf("fraction after failing %v", f)
	}
	if text := s.BarText(start.Add(5 * time.Minute)); text != "90%" {
		t.Fatalf("a stopped installation guesses %q", text)
	}
	s.Finish()
	if s.Fraction() != 1 {
		t.Fatal("finished but not whole")
	}
}

func TestGroups(t *testing.T) {
	var s Steps
	for _, line := range []string{
		`{"steps":[{"id":"disk","title":"Prepare disk","weight":10},{"id":"os","title":"Install OS"},{"id":"packages","title":"Verify + unpack packages","weight":40,"parent":"os"},{"id":"system","weight":50,"parent":"os"},{"id":"done","title":"Done"}]}`,
		`{"step":"disk"}`,
		`{"step":"packages","done":1,"total":2,"item":"glibc"}`,
		`{"step":"system","parts":[{"id":"alinux","title":"Base system (alinux)","total":2},{"id":"clinux","title":"Desktop (clinux)","total":1}]}`,
	} {
		e, _ := ParseEvent([]byte(line))
		s.Apply(e, time.Now())
	}
	want := []string{
		" √ Prepare disk",
		" › Install OS",
		"     › Verify + unpack packages             1 of 2",
		"         › glibc",
		"     · Base system (alinux)",
		"     · Desktop (clinux)",
		" · Done",
	}
	if got := RowsText(s.Rows(), 50); got != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	// The parts are named while the packages are still being unpacked.
	for _, line := range []string{`{"step":"packages","done":2,"total":3,"item":"mesa"}`} {
		e, _ := ParseEvent([]byte(line))
		s.Apply(e, time.Now())
	}
	if rows := s.Rows(); rows[2].State != Running {
		t.Fatalf("unpacking shows as %v while it goes on", rows[2].State)
	}
	e, _ := ParseEvent([]byte(`{"step":"system","part":"alinux","done":1,"total":2,"item":"bash"}`))
	s.Apply(e, time.Now())
	if name := s.Fail(); name != "Base system (alinux)" {
		t.Fatalf("failed at %q", name)
	}
	if rows := s.Rows(); rows[1].State != Failed || rows[3].State != Failed || rows[4].State != Waiting {
		t.Fatalf("%+v", rows)
	}
	s.Finish()
	if rows := s.Rows(); rows[1].State != Done || rows[5].State != Done || s.Fraction() != 1 {
		t.Fatalf("%+v", rows)
	}
}
