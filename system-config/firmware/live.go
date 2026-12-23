package firmware

import (
	"bytes"
	"context"
	"crypto/x509"
	_ "embed"
	"encoding/pem"
	"errors"
	"net/http"
	"time"

	cms "goframework.io/cryptography-cms"
	httpclient "goframework.io/networking-http-client"
	"goframework.io/vfs"
	cab "goframework.io/vfs-source-archive-cab"
)

// lvfsCA is the Linux Vendor Firmware Service's certificate authority (the one fwupd
// keeps as /etc/pki/fwupd/LVFS-CA.pem): the metadata's RSA signature chains to it.
//
//go:embed lvfs-ca.pem
var lvfsCA []byte

// Limits of what is fetched and unpacked: LVFS's metadata is a few MB, an archive a few
// tens; firmware padded with 0xFF packs a thousand to one, so no ratio is set.
const (
	maxDownload = 256 << 20
	maxUnpacked = 512 << 20
)

// Live is the updater of the machine: the network, LVFS's certificate, goframework's
// CMS check and CAB reader, and the firmware's capsule loader.
func Live() Updater {
	client := httpclient.Client(httpclient.AttemptTimeout(time.Minute), httpclient.Timeout(10*time.Minute))
	return Updater{Root: "/",
		Get:    func(ctx context.Context, url string) ([]byte, error) { return get(ctx, client, url) },
		Verify: VerifyLVFS,
		Unpack: Unpack,
		Stage:  Stage,
	}
}

func get(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	data, _, err := httpclient.Get(ctx, client, url, maxDownload)
	return data, err
}

// VerifyLVFS checks a detached signature (PEM or DER) of content: a code-signing
// certificate under LVFS's authority signed it.
func VerifyLVFS(content, signature []byte) error {
	opts, err := lvfsOptions()
	if err != nil {
		return err
	}
	_, err = opts.Verify(der(signature), content)
	return err
}

func lvfsOptions() (cms.Options, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(lvfsCA) {
		return cms.Options{}, errors.New("LVFS's certificate is damaged")
	}
	return cms.Options{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}, nil
}

// der is a signature without its PEM, if it has one.
func der(signature []byte) []byte {
	if block, _ := pem.Decode(signature); block != nil {
		return block.Bytes
	}
	return signature
}

// Unpack reads an update's cabinet into its files.
func Unpack(archive []byte) (map[string][]byte, error) {
	ctx := context.Background()
	fsys, err := cab.New(bytes.NewReader(archive), "update.cab", cab.MaxUnpacked(maxUnpacked))
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for entry, err := range vfs.Walk(ctx, fsys, ".") {
		if err != nil {
			return nil, err
		}
		if entry.Kind != vfs.FileKind {
			continue
		}
		if files[entry.Path], err = vfs.ReadFile(ctx, fsys, entry.Path); err != nil {
			return nil, err
		}
	}
	return files, nil
}
