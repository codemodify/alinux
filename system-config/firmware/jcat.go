package firmware

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
)

// A .jcat file holds the signatures of files beside it: gzipped JSON, a list of items by
// file name, each with blobs (a PKCS#7 signature, a checksum...).
type jcatFile struct {
	Items []struct {
		ID      string   `json:"Id"`
		Aliases []string `json:"AliasIds"`
		Blobs []struct {
			Kind  int    `json:"Kind"`
			Flags int    `json:"Flags"`
			Data  string `json:"Data"`
		} `json:"Blobs"`
	} `json:"Items"`
}

// jcatPKCS7 is a blob that is a detached PKCS#7 (CMS) signature; jcatText marks a blob
// kept as text (PEM), not base64.
const (
	jcatPKCS7 = 3
	jcatText  = 1
)

// Signatures are the PKCS#7 signatures a .jcat file holds for the file named name.
func Signatures(jcat []byte, name string) ([][]byte, error) {
	data := jcat
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		z.Multistream(false) // LVFS's files carry bytes after the gzip member
		if data, err = io.ReadAll(z); err != nil {
			return nil, err
		}
	}
	var f jcatFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("signature file: %w", err)
	}
	var out [][]byte
	for _, item := range f.Items {
		if item.ID != name && !contains(item.Aliases, name) {
			continue // LVFS names its file by its build, firmware.xml.zst only as an alias
		}
		for _, b := range item.Blobs {
			if b.Kind != jcatPKCS7 {
				continue
			}
			if b.Flags&jcatText != 0 {
				out = append(out, []byte(b.Data))
			} else if der, err := base64.StdEncoding.DecodeString(b.Data); err == nil {
				out = append(out, der)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the signature file has no signature for %s", name)
	}
	return out, nil
}
