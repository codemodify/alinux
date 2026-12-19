package devices

import (
	"testing"
)

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	file(t, dir, "10-sticks.device", "# every stick of this maker\n[Match]\nKind=disk\nVendor=SanDisk*\n\n[Device]\nOpen=yes\nPlace=stick\n")
	file(t, dir, "20-photos.device", "[Match]\nKind=disk\nLabel=PHOTOS\n[Device]\nPlace=photos\n")
	file(t, dir, "notes.txt", "not a device file")
	files, err := ReadFiles(dir)
	if err != nil || len(files) != 2 || files[0].Name != "10-sticks" {
		t.Fatal(files, err)
	}
	stick := map[string]string{"Kind": "disk", "Vendor": "SanDisk Corp", "Label": "PHOTOS"}
	if got := Settings(files, stick); got["Open"] != "yes" || got["Place"] != "photos" {
		t.Fatal(got)
	}
	other := map[string]string{"Kind": "disk", "Vendor": "Kingston", "Label": "PHOTOS"}
	if got := Settings(files, other); got["Open"] != "" || got["Place"] != "photos" {
		t.Fatal(got)
	}
	if got := Settings(files, map[string]string{"Kind": "disk"}); len(got) != 0 {
		t.Fatal("a file fits a device without the properties it names:", got)
	}
	for _, bad := range []string{"Open=yes\n", "[Match]\nKind\n", "[Device]\nOpen=yes\n", "[Match]\nLabel=[\n", "[Other]\nx=y\n"} {
		file(t, dir, "30-bad.device", bad)
		if got, err := ReadFiles(dir); err == nil || len(got) != 2 {
			t.Errorf("taken: %q, or the good files left out: %d", bad, len(got))
		}
	}
	mine := t.TempDir()
	file(t, mine, "05-photos.device", "[Match]\nLabel=PHOTOS\n[Device]\nPlace=mine\n")
	both, _ := ReadFiles(dir, mine)
	if got := Settings(both, stick); got["Place"] != "mine" {
		t.Fatal("the person's own file does not come last:", got)
	}
	if files, err := ReadFiles(dir + "/none"); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
