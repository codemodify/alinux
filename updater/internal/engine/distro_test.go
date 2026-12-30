package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codemodify/alinux/updater/internal/secureboot"
)

func TestDistro(t *testing.T) {
	d, err := parseDistro([]byte(`{"format":1,"id":"clinux","name":"clinux","packages":["clinux-desktop"],"start":"graphical","disk":{"system_gib":16}}`))
	if err != nil || d.target() != "graphical.target" || d.minimumDisk() != 512<<20+37<<30 || d.Defaults.Hostname != "clinux" || !strings.Contains(d.osRelease(), "ID=clinux\n") {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = parseDistro([]byte(`{ "format": 1, "id": "testdistro", "name": "Test Distro", "packages": [] }`)); err != nil || d.target() != "multi-user.target" || d.minimumDisk() != 512<<20+13<<30 || d.Installer != nil {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = parseDistro([]byte(`{"format":1,"id":"a","name":"A","packages":[],"defaults":{"user":"user","password":"1"}}`)); err != nil || d.Defaults.User != "user" || d.Defaults.Password != "1" {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = parseDistro([]byte(`{"format":1,"id":"a","name":"A","packages":[],"source":{"url":"http://10.0.2.2:8737/","key":"0123456789ABCDEF0123456789ABCDEF01234567"}}`)); err != nil || d.server() != "http://10.0.2.2:8737" {
		t.Fatalf("%+v %v", d, err)
	}
	if d.Source = nil; d.server() != "file://"+ownRepository {
		t.Fatal(d.server())
	}
	if d, err = parseDistro([]byte(`{"format":1,"id":"a","name":"A","packages":[],"installer":{"packages":["a-installer"],"command":"/usr/lib/a/install"}}`)); err != nil || d.Installer.Command != "/usr/lib/a/install" {
		t.Fatalf("%+v %v", d, err)
	}
	for _, bad := range []string{
		`{"format":2,"id":"a","name":"A","packages":[]}`, `{"format":1,"id":"A b","name":"A","packages":[]}`,
		`{"format":1,"id":"a","name":"A"}`, `{"format":1,"id":"a","name":"A","packages":["--root"]}`,
		`{"format":1,"id":"a","name":"A","packages":["x","x"]}`, `{"format":1,"id":"a","name":"A","packages":["a"]}`,
		`{"format":1,"id":"a","name":"A\"\nB","packages":[]}`, `{"format":1,"id":"blinux","name":"A","packages":[]}`,
		`{"format":1,"id":"a","name":"A","packages":[],"script":"x"}`, `{"format":1,"id":"a","name":"A","packages":[]} x`,
		`{"format":1,"id":"a","name":"A","packages":[],"start":"web"}`, `{"format":1,"id":"a","name":"A","packages":[],"disk":{"system_gib":3}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"source":{"url":"https://example.org","key":"k"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"defaults":{"user":"root"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"defaults":{"user":"Ann"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"defaults":{"password":"a\nb"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"source":{"url":"ftp://example.org","key":"0123456789ABCDEF0123456789ABCDEF01234567"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"source":{"url":"https://example.org/a b","key":"0123456789ABCDEF0123456789ABCDEF01234567"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"source":{"url":"https://example.org\nServer = file:///","key":"0123456789ABCDEF0123456789ABCDEF01234567"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"source":{"url":"https://example.org/../x","key":"0123456789ABCDEF0123456789ABCDEF01234567"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"installer":{"packages":["x"],"command":"rm -rf /"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"installer":{"packages":["x"],"command":"/usr/lib/../../bin/sh"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"installer":{"packages":[],"command":"x"}}`,
		`{"format":1,"id":"a","name":"A","packages":[],"installer":{"packages":["x"],"command":"x","more":1}}`,
	} {
		if d, err := parseDistro([]byte(bad)); err == nil {
			t.Errorf("accepted %s as %+v", bad, d)
		}
	}
}

func TestNewerDefinitionOnAMachine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "distro.json")
	if err := os.WriteFile(path, []byte(`{"format":1,"id":"a","name":"A","packages":[],"later":{"x":1}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if d, err := readDistro(path); err != nil || d.ID != "a" {
		t.Fatal(d, err)
	}
}

func TestNoDistroIsALayer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "distro.json")
	d, err := readDistro(path)
	if err != nil || d.ID != "alinux" || !strings.Contains(d.osRelease(), "ID=alinux\nID_LIKE=\"arch\"\n") {
		t.Fatal(d, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "layer"), []byte("blinux\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if d, err = readDistro(path); err != nil || d.ID != "blinux" || !strings.Contains(d.osRelease(), "ID=blinux\nID_LIKE=\"alinux arch\"\n") {
		t.Fatal(d, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "layer"), []byte("clinux\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = readDistro(path); err == nil {
		t.Fatal("only a layer may be named in the layer file")
	}
	if err = os.WriteFile(path, []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = readDistro(path); err == nil {
		t.Fatal("a damaged definition must stop an update, not turn the system into a layer")
	}
}

func TestParent(t *testing.T) {
	d, err := parseDistro([]byte(`{"format":1,"id":"c","name":"C","packages":[]}`))
	if err != nil || d.Parent != "alinux" || !strings.Contains(d.osRelease(), "ID_LIKE=\"alinux arch\"") {
		t.Fatal(d, err)
	}
	d, err = parseDistro([]byte(`{"format":1,"id":"c","name":"C","parent":"blinux","packages":[]}`))
	if err != nil || !strings.Contains(d.osRelease(), "ID_LIKE=\"blinux alinux arch\"") {
		t.Fatal(d, err)
	}
	for _, parent := range []string{"c", "clinux", "arch"} {
		if _, err = parseDistro([]byte(`{"format":1,"id":"c","name":"C","parent":"` + parent + `","packages":[]}`)); err == nil {
			t.Fatal("a parent that is not a layer:", parent)
		}
	}
}

// TestReleaseCertificate: source.secure_boot is a certificate in PEM, and the
// installation enrolls it; anything else is refused.
func TestReleaseCertificate(t *testing.T) {
	dir := t.TempDir()
	if err := secureboot.MakeReleaseKey(dir, "clinux release"); err != nil {
		t.Fatal(err)
	}
	cert, _ := secureboot.Certificate(dir, secureboot.DB)
	source := map[string]any{"url": "http://10.0.2.2:8737", "key": strings.Repeat("A", 40), "secure_boot": string(cert)}
	text, _ := json.Marshal(map[string]any{"format": 1, "id": "clinux", "name": "clinux", "packages": []string{}, "source": source})
	d, err := parseDistro(text)
	if err != nil || len(releaseCertificates(d)) != 1 {
		t.Fatal(err, releaseCertificates(d))
	}
	source["secure_boot"] = "not a certificate"
	text, _ = json.Marshal(map[string]any{"format": 1, "id": "clinux", "name": "clinux", "packages": []string{}, "source": source})
	if _, err = parseDistro(text); err == nil || !strings.Contains(err.Error(), "source.secure_boot") {
		t.Fatal(err)
	}
	if d, _ = parseDistro([]byte(`{"format":1,"id":"a","name":"A","packages":[]}`)); releaseCertificates(d) != nil {
		t.Fatal("a certificate from nowhere")
	}
}

// A layer's release names its update channel beside the layer file.
func TestLayerChannel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "distro.json")
	os.WriteFile(filepath.Join(dir, "layer"), []byte("blinux\n"), 0644)
	key := strings.Repeat("AB", 20)
	os.WriteFile(filepath.Join(dir, "source-alinux.json"), []byte(`{"url":"https://example.org/alinux","key":"`+key+`"}`), 0644)
	d, err := readDistro(path)
	if err != nil || d.Source != nil || d.server() != "file://"+ownRepository {
		t.Fatal("blinux took alinux's channel:", d.Source, err)
	}
	os.WriteFile(filepath.Join(dir, "source-blinux.json"), []byte(`{"url":"https://github.com/codemodify/blinux/releases/download/channel","key":"`+key+`"}`), 0644)
	if d, err = readDistro(path); err != nil || d.server() != "https://github.com/codemodify/blinux/releases/download/channel" || d.Source.Key != key {
		t.Fatal(d.Source, err)
	}
	for _, bad := range []string{`{"url":"ftp://x","key":"` + key + `"}`, `{"url":"https://x","key":"short"}`, `{"url":"https://x","key":"` + key + `","more":1}`, `{`} {
		os.WriteFile(filepath.Join(dir, "source-blinux.json"), []byte(bad), 0644)
		if _, err = readDistro(path); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
