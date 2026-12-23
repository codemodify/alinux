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
		ID    string `json:"Id"`
		Blobs []struct {
			Kind int    `json:"Kind"`
			Data string `json:"Data"`
		} `json:"Blobs"`
	} `json:"Items"`
}

// jcatPKCS7 is a blob that is a detached PKCS#7 (CMS) signature, PEM or DER.
const jcatPKCS7 = 2

// Signatures are the PKCS#7 signatures a .jcat file holds for the file named name.
func Signatures(jcat []byte, name string) ([][]byte, error) {
	data := jcat
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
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
		if item.ID != name {
			continue
		}
		for _, b := range item.Blobs {
			if b.Kind != jcatPKCS7 {
				continue
			}
			// The data is the signature as text (PEM); older files keep it in base64.
			if bytes.HasPrefix([]byte(b.Data), []byte("-----BEGIN")) {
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
