package firmware

import (
	"bytes"
	"crypto"
	"encoding/hex"
	"encoding/json"
	"compress/gzip"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// LVFS's own signature of its metadata, as fwupd fetched it on 2026-10-11 (goframework's
// cryptography-cms testdata): Signatures reads the real .jcat, and the RSA signature
// verifies under the embedded LVFS CA (the metadata, 2 MB, is not kept: the .jcat's own
// SHA-256 of it stands in). The post-quantum one binds no content and is refused, so
// any one signature that holds is enough.
func TestLVFSSignature(t *testing.T) {
	jcat, err := os.ReadFile("testdata/lvfs-firmware.xml.zst.jcat")
	if err != nil {
		t.Fatal(err)
	}
	sigs, err := Signatures(jcat, "firmware.xml.zst")
	if err != nil || len(sigs) != 2 {
		t.Fatal(len(sigs), err)
	}
	digest := jcatSHA256(t, jcat)
	opts, err := lvfsOptions()
	if err != nil {
		t.Fatal(err)
	}
	opts.Time = time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	held := 0
	for _, s := range sigs {
		if _, err := opts.VerifyDigest(der(s), crypto.SHA256, digest); err == nil {
			held++
		}
	}
	if held != 1 {
		t.Fatalf("%d signatures held, want the RSA one", held)
	}
	changed := bytes.Clone(digest)
	changed[0] ^= 1
	for _, s := range sigs {
		if _, err := opts.VerifyDigest(der(s), crypto.SHA256, changed); err == nil {
			t.Fatal("a signature held for other content")
		}
	}
	if err := VerifyLVFS([]byte("not the metadata"), sigs[0]); err == nil {
		t.Fatal("VerifyLVFS took other content")
	}
}

// jcatSHA256 is the .jcat's own SHA-256 of the file it signs (its Kind 1 blob).
func jcatSHA256(t *testing.T, jcat []byte) []byte {
	z, err := gzip.NewReader(bytes.NewReader(jcat))
	if err != nil {
		t.Fatal(err)
	}
	z.Multistream(false)
	data, _ := io.ReadAll(z)
	var f jcatFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	for _, b := range f.Items[0].Blobs {
		if b.Kind == 1 {
			d, err := hex.DecodeString(strings.TrimSpace(b.Data))
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
	}
	t.Fatal("no SHA-256 blob")
	return nil
}

// A cabinet as fwupdtool builds it for LVFS (goframework's vfs-source-archive-cab
// testdata): its firmware and metainfo come out whole.
func TestUnpack(t *testing.T) {
	archive, err := os.ReadFile("testdata/lvfs-gcab.cab")
	if err != nil {
		t.Fatal(err)
	}
	files, err := Unpack(archive)
	if err != nil {
		t.Fatal(err)
	}
	bin, meta := files["firmware.bin"], files["firmware.metainfo.xml"]
	if len(bin) == 0 || !bytes.Contains(meta, []byte("<component")) {
		t.Fatal(len(files), len(bin), len(meta))
	}
	if !bytes.Contains(meta, []byte("firmware.bin")) {
		t.Error("the metainfo does not name the firmware")
	}
	if _, err := Unpack(archive[:len(archive)/2]); err == nil {
		t.Error("half a cabinet")
	}
}

// With SYSTEM_FIRMWARE_NETWORK=1, LVFS's metadata of today is fetched and checked.
func TestLiveMetadata(t *testing.T) {
	if os.Getenv("SYSTEM_FIRMWARE_NETWORK") != "1" {
		t.Skip("set SYSTEM_FIRMWARE_NETWORK=1 to fetch LVFS's metadata")
	}
	releases, err := Live().Releases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) < 100 {
		t.Fatalf("only %d capsule releases", len(releases))
	}
	t.Logf("%d capsule releases, e.g. %s %s", len(releases), releases[0].Name, releases[0].Text)
}
