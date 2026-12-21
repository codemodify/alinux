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
	if !strings.Contains(text, " ✓ Prepare the disk\n") || !strings.Contains(text, "› Unpack the packages") || !strings.Contains(text, "5 of 10") || !strings.Contains(text, "    › glibc") {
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
	if s.Fail() != s.List[2] || s.List[2].Parts[1].State != Waiting {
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
