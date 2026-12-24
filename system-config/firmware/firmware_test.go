package firmware

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	boardClass = "a4b51dca-8f99-4a89-9e5d-aa4e9b0a9e8a"
	dockClass  = "1f9b42a0-2d2e-4c39-a3e4-5b8c8d3b9e11"
)

// table writes a firmware table below a new root.
func table(t *testing.T, entries ...map[string]string) string {
	root := t.TempDir()
	for i, e := range entries {
		dir := filepath.Join(root, ESRT, "entry"+strconv.Itoa(i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, value := range e {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func TestParts(t *testing.T) {
	root := table(t,
		map[string]string{"fw_class": strings.ToUpper(dockClass), "fw_type": "2", "fw_version": "5"},
		map[string]string{"fw_class": boardClass, "fw_type": "1", "fw_version": "0x00010043",
			"lowest_supported_fw_version": "65536", "last_attempt_version": "65603", "last_attempt_status": "6"})
	parts, err := Parts(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || parts[0].Class != boardClass || parts[1].Class != dockClass {
		t.Fatal(parts)
	}
	b := parts[0]
	if b.Kind != System || b.Version != 0x10043 || b.Lowest != 0x10000 || b.LastVersion != 65603 || b.LastStatus != NoACPower {
		t.Error(b)
	}
	if b.LastStatus.String() != "Failed: the machine was not on power" || b.Kind.String() != "The machine's firmware" {
		t.Error(b.LastStatus, b.Kind)
	}
	if none, err := Parts(t.TempDir()); err != nil || none != nil {
		t.Error("no UEFI", none, err)
	}
	bad := table(t, map[string]string{"fw_class": "nope", "fw_type": "1", "fw_version": "1"})
	if _, err := Parts(bad); err == nil {
		t.Error("a class that is no GUID")
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		v      uint32
		format string
		text   string
	}{
		{0x01020003, Triplet, "1.2.3"}, {0x01020304, Quad, "1.2.3.4"}, {0x00050006, Pair, "5.6"},
		{1234, Plain, "1234"}, {0x0112, BCD, "1.12"}, {0xabcd, Hex, "0x0000abcd"}, {7, "odd", "7"},
	} {
		if got := FormatVersion(c.v, c.format); got != c.text {
			t.Errorf("%x %s: %s, want %s", c.v, c.format, got, c.text)
		}
		if got, err := ParseVersion(c.text, c.format); err != nil || got != c.v {
			t.Errorf("%s %s: %x %v, want %x", c.text, c.format, got, err, c.v)
		}
	}
	if _, err := ParseVersion("1.2", Triplet); err == nil {
		t.Error("too few numbers")
	}
	if _, err := ParseVersion("1.300.2", Triplet); err == nil {
		t.Error("a number too wide")
	}
}

const metadataXML = `<?xml version="1.0"?>
<components origin="lvfs">
 <component type="firmware">
  <id>com.maker.board.firmware</id><name>Board</name><summary>The board's firmware</summary>
  <developer_name>Maker</developer_name>
  <provides><firmware type="flashed">` + boardClass + `</firmware></provides>
  <requires><id compare="ge" version="1.5.0">org.freedesktop.fwupd</id>
   <firmware compare="regex" version="DMI:Maker.*|DMI:Old">vendor-id</firmware></requires>
  <releases>
   <release version="1.0.70" urgency="high">
    <location>https://example.org/board-70.cab</location>
    <checksum type="sha1" target="container">00</checksum>
    <checksum type="sha256" target="container">CONTAINER70</checksum>
    <checksum type="sha256" target="content" filename="board.cap">CONTENT70</checksum>
    <size type="download">4096</size>
   </release>
   <release version="1.0.68">
    <artifacts><artifact type="binary"><location>https://example.org/board-68.cab</location>
     <checksum type="sha256">container68</checksum></artifact></artifacts>
   </release>
   <release version="0.9.1"><location>https://example.org/old.cab</location>
    <checksum type="sha256" target="container">old</checksum></release>
  </releases>
  <custom><value key="LVFS::VersionFormat">triplet</value><value key="LVFS::UpdateProtocol">org.uefi.capsule</value></custom>
 </component>
 <component type="firmware">
  <id>com.maker.board.newer</id><name>Board</name>
  <provides><firmware type="flashed">` + boardClass + `</firmware></provides>
  <requires><firmware compare="ge" version="1.0.60"/><firmware compare="eq" version="DMI:Maker Inc.">vendor-id</firmware></requires>
  <releases><release version="1.0.99"><location>https://example.org/child.cab</location>
   <checksum type="sha256" target="container">c</checksum></release></releases>
  <custom><value key="LVFS::VersionFormat">triplet</value><value key="LVFS::UpdateProtocol">org.uefi.capsule</value></custom>
 </component>
 <component type="firmware">
  <id>com.maker.board.special</id><name>Board, one model</name>
  <provides><firmware type="flashed">` + boardClass + `</firmware></provides>
  <requires><hardware>6de5d951-d755-576b-bd09-c5cf66b27234</hardware></requires>
  <releases><release version="9.0.0"><location>https://example.org/x.cab</location>
   <checksum type="sha256" target="container">x</checksum></release></releases>
  <custom><value key="LVFS::VersionFormat">triplet</value><value key="LVFS::UpdateProtocol">org.uefi.capsule</value></custom>
 </component>
 <component type="firmware">
  <id>com.maker.board.child</id><name>Board</name>
  <provides><firmware type="flashed">` + boardClass + `</firmware></provides>
  <requires><firmware compare="ge" version="1" depth="1">child</firmware></requires>
  <releases><release version="5.0.0"><location>https://example.org/child.cab</location>
   <checksum type="sha256" target="container">c</checksum></release></releases>
  <custom><value key="LVFS::VersionFormat">triplet</value><value key="LVFS::UpdateProtocol">org.uefi.capsule</value></custom>
 </component>
 <component type="firmware">
  <id>com.other.mouse</id><name>Mouse</name>
  <provides><firmware type="flashed">` + dockClass + `</firmware></provides>
  <releases><release version="9"><location>https://example.org/m.cab</location>
   <checksum type="sha256" target="container">m</checksum></release></releases>
  <custom><value key="LVFS::UpdateProtocol">com.logitech.unifying</value></custom>
 </component>
</components>`

func gz(t *testing.T, b []byte) []byte {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	z.Write(b)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestParse(t *testing.T) {
	releases, err := Parse(bytes.NewReader(gz(t, []byte(metadataXML))))
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 5 {
		t.Fatal(releases)
	}
	r := releases[0]
	if r.Version != 0x01000046 || r.Text != "1.0.70" || r.Container != "container70" || r.Content != "content70" ||
		r.Size != 4096 || r.Vendor != "Maker" || r.Urgency != "high" || r.Classes[0] != boardClass {
		t.Error(r)
	}
	if releases[1].Location != "https://example.org/board-68.cab" || releases[1].Container != "container68" {
		t.Error(releases[1])
	}
	parts := []Part{{Class: boardClass, Version: 0x01000044, Lowest: 0x01000000}, {Class: dockClass, Version: 1}}
	maker := Machine{"BiosVendor": "Maker Inc."}
	newer := Newer(parts, releases, maker)
	if len(newer) != 1 || newer[boardClass].Text != "1.0.99" {
		t.Error(newer)
	}
	// The release for one model: only on a machine of it (its hardware id is LENOVO's).
	lenovo := Machine{"BiosVendor": "Maker Inc.", "Manufacturer": "LENOVO"}
	if n := Newer(parts, releases, lenovo); n[boardClass].Text != "9.0.0" {
		t.Error("the model's own release", n)
	}
	// All but the model's are for a board whose firmware Maker made; 1.0.99 from 1.0.60 on.
	if n := Newer(parts, releases, Machine{"BiosVendor": "Other"}); len(n) != 0 {
		t.Error("another maker's board", n)
	}
	if n := Newer([]Part{{Class: boardClass, Version: 0x01000020}}, releases, maker); n[boardClass].Text != "1.0.70" {
		t.Error("too old for 1.0.99", n)
	}
	if n := Newer([]Part{{Class: boardClass, Version: 0x01000063}}, releases, maker); len(n) != 0 {
		t.Error("up to date", n)
	}
	if n := Newer([]Part{{Class: boardClass, Version: 1, Lowest: 0x02000000}}, releases, maker); len(n) != 0 {
		t.Error("below the lowest the firmware takes", n)
	}
}

func jcatFor(t *testing.T, name string, sigs ...string) []byte {
	type blob struct {
		Kind, Flags int
		Data        string
	}
	var blobs []blob
	blobs = append(blobs, blob{Kind: 1, Flags: jcatText, Data: "a checksum"})
	for _, s := range sigs {
		blobs = append(blobs, blob{Kind: jcatPKCS7, Flags: jcatText, Data: s})
	}
	b, _ := json.Marshal(map[string]any{"JcatVersionMajor": 0, "Items": []any{map[string]any{"Id": name, "Blobs": blobs}}})
	// LVFS's own files carry 8 bytes after the gzip member.
	return append(gz(t, b), 1, 2, 3, 4, 5, 6, 7, 8)
}

func TestSignatures(t *testing.T) {
	j := jcatFor(t, "firmware.xml.gz", "-----BEGIN PKCS7-----\nAA==\n-----END PKCS7-----\n")
	sigs, err := Signatures(j, "firmware.xml.gz")
	if err != nil || len(sigs) != 1 || !bytes.HasPrefix(sigs[0], []byte("-----BEGIN PKCS7")) {
		t.Fatal(sigs, err)
	}
	if _, err := Signatures(j, "other.xml.gz"); err == nil {
		t.Error("no signature for that file")
	}
}

// capsule makes a capsule: a plain one for class, or an FMP one holding payloads for these.
func capsule(guid string, flags uint32, payloads ...string) []byte {
	raw := func(g string) []byte {
		h := strings.ReplaceAll(g, "-", "")
		b := make([]byte, 16)
		for i := range b {
			n, _ := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
			b[i] = byte(n)
		}
		// UEFI keeps the first three fields little-endian.
		b[0], b[1], b[2], b[3] = b[3], b[2], b[1], b[0]
		b[4], b[5] = b[5], b[4]
		b[6], b[7] = b[7], b[6]
		return b
	}
	var body []byte
	if len(payloads) > 0 {
		body = binary.LittleEndian.AppendUint32(nil, 1)
		body = binary.LittleEndian.AppendUint16(body, 0)
		body = binary.LittleEndian.AppendUint16(body, uint16(len(payloads)))
		first := 8 + 8*len(payloads)
		for i := range payloads {
			body = binary.LittleEndian.AppendUint64(body, uint64(first+i*24))
		}
		for _, p := range payloads {
			body = binary.LittleEndian.AppendUint32(body, 2)
			body = append(body, raw(p)...)
			body = append(body, 0, 0, 0, 0)
		}
	} else {
		body = []byte("the firmware itself")
	}
	c := append(raw(guid), make([]byte, 12)...)
	binary.LittleEndian.PutUint32(c[16:], 28)
	binary.LittleEndian.PutUint32(c[20:], flags)
	c = append(c, body...)
	binary.LittleEndian.PutUint32(c[24:], uint32(len(c)))
	return c
}

func TestCapsuleFor(t *testing.T) {
	keep := uint32(persistAcrossReset)
	if err := CapsuleFor(capsule(boardClass, keep), boardClass); err != nil {
		t.Error(err)
	}
	if err := CapsuleFor(capsule(dockClass, keep), boardClass); err == nil {
		t.Error("a capsule for another part")
	}
	if err := CapsuleFor(capsule(boardClass, 0), boardClass); err == nil {
		t.Error("a capsule not kept across the restart")
	}
	if err := CapsuleFor(capsule(fmpCapsule, keep, dockClass), dockClass); err != nil {
		t.Error("FMP", err)
	}
	if err := CapsuleFor(capsule(fmpCapsule, keep, dockClass, boardClass), dockClass); err == nil {
		t.Error("an FMP capsule that also holds another part's update")
	}
	cut := capsule(boardClass, keep)
	if err := CapsuleFor(cut[:len(cut)-3], boardClass); err == nil {
		t.Error("a cut capsule")
	}
}

// The whole way, with the network, the signature check, the archive and the firmware
// stood in for.
func TestInstall(t *testing.T) {
	root := table(t, map[string]string{"fw_class": boardClass, "fw_type": "1", "fw_version": "0x01000044"})
	os.MkdirAll(filepath.Join(root, DMI), 0o755)
	os.WriteFile(filepath.Join(root, DMI, "bios_vendor"), []byte("Maker Old\n"), 0o644) // 1.0.70's maker, not 1.0.99's
	good := capsule(boardClass, persistAcrossReset)
	archive := []byte("the cab archive")
	meta := strings.ReplaceAll(strings.ReplaceAll(metadataXML, "CONTAINER70", sum(archive)), "CONTENT70", sum(good))
	metaGz := gz(t, []byte(meta))
	files := map[string][]byte{"board.cap": good, "board.metainfo.xml": []byte("<component/>")}
	var staged []byte
	u := Updater{Root: root,
		Get: func(_ context.Context, url string) ([]byte, error) {
			switch url {
			case MetadataURL:
				return metaGz, nil
			case MetadataURL + ".jcat":
				return jcatFor(t, "firmware.xml.zst", "-----BEGIN bad", "-----BEGIN good"), nil
			case "https://example.org/board-70.cab":
				return archive, nil
			}
			return nil, errors.New("no " + url)
		},
		Verify: func(content, sig []byte) error {
			if string(sig) == "-----BEGIN good" && bytes.Equal(content, metaGz) {
				return nil
			}
			return errors.New("not signed")
		},
		Unpack: func(b []byte) (map[string][]byte, error) { return files, nil },
		Stage:  func(c []byte) error { staged = c; return nil },
	}
	r, err := u.Install(context.Background(), boardClass)
	if err != nil || r.Text != "1.0.70" || !bytes.Equal(staged, good) {
		t.Fatal(r, err)
	}
	if _, err := u.Install(context.Background(), dockClass); err == nil {
		t.Error("a part the firmware does not have")
	}

	// Each check stops it.
	staged = nil
	bad := u
	bad.Verify = func([]byte, []byte) error { return errors.New("no") }
	if _, err := bad.Install(context.Background(), boardClass); err == nil || staged != nil {
		t.Error("unsigned metadata", err)
	}
	bad = u
	bad.Get = func(ctx context.Context, url string) ([]byte, error) {
		if strings.HasSuffix(url, ".cab") {
			return []byte("something else"), nil
		}
		return u.Get(ctx, url)
	}
	if _, err := bad.Install(context.Background(), boardClass); err == nil || staged != nil {
		t.Error("an archive that is not the signed one", err)
	}
	bad = u
	bad.Unpack = func([]byte) (map[string][]byte, error) {
		return map[string][]byte{"board.cap": capsule(dockClass, persistAcrossReset)}, nil
	}
	if _, err := bad.Install(context.Background(), boardClass); err == nil || staged != nil {
		t.Error("a capsule that is not the signed one", err)
	}

	// Until the checks exist, nothing is fetched.
	off := Updater{Root: root}
	parts, newer, err := off.Check(context.Background())
	if !errors.Is(err, ErrNotYet) || len(parts) != 1 || newer != nil {
		t.Error(parts, newer, err)
	}
}

func TestShortForms(t *testing.T) {
	for _, c := range []struct {
		v      uint32
		format string
		text   string
	}{
		{0x00012800, DellBIOS, "1.40.0"}, {0x01100000, DellBIOSMSB, "1.16.0"}, {0x03000d07, Surface, "3.13.7"},
	} {
		if got := FormatVersion(c.v, c.format); got != c.text {
			t.Errorf("%x %s: %s, want %s", c.v, c.format, got, c.text)
		}
		if got, err := ParseVersion(c.text, c.format); err != nil || got != c.v {
			t.Errorf("%s %s: %x %v, want %x", c.text, c.format, got, err, c.v)
		}
	}
	if v, err := ParseVersion("88.4.8459", ""); err != nil || v != 88<<24|4<<16|8459 {
		t.Error("no form given", v, err)
	}
	if KnownFormat("intel-me") {
		t.Error("intel-me is not read here")
	}
}

func TestKnown(t *testing.T) {
	parts := []Part{{Class: "a"}, {Class: "b"}}
	releases := []Release{{Name: "Dock", Classes: []string{"x", "b"}}, {Name: "Dock 2", Classes: []string{"b"}}}
	if k := Known(parts, releases); len(k) != 1 || k["b"] != "Dock" {
		t.Error(k)
	}
	if k := Known(parts, nil); len(k) != 0 {
		t.Error(k)
	}
}
