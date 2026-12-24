package firmware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// ErrNotYet is what updates say until the checks they need exist: a CMS signature check
// (goframework R1000) and a CAB reader (goframework R999).
var ErrNotYet = errors.New("firmware updates are off until the signature check and the archive reader exist")

// Updater finds and installs firmware updates. Every part is given, so tests can stand
// in for the network and the firmware, and none of it is chosen here.
type Updater struct {
	Root string // where the firmware's table is: "/" on the machine

	// Get fetches a URL.
	Get func(ctx context.Context, url string) ([]byte, error)
	// Verify checks a detached signature (PKCS#7, PEM or DER) of content against the
	// makers' service's certificate.
	Verify func(content, signature []byte) error
	// Unpack reads an update's archive (a CAB) into its files.
	Unpack func(archive []byte) (map[string][]byte, error)
	// Stage hands a checked capsule to the firmware.
	Stage func(capsule []byte) error
}

func (u Updater) ready() error {
	if u.Get == nil || u.Verify == nil || u.Unpack == nil || u.Stage == nil {
		return ErrNotYet
	}
	return nil
}

// Check reads the parts, fetches the makers' metadata, checks its signature, and says
// what is newer for each part, by part class.
func (u Updater) Check(ctx context.Context) ([]Part, map[string]Release, error) {
	parts, err := Parts(u.Root)
	if err != nil {
		return nil, nil, err
	}
	if err := u.ready(); err != nil {
		return parts, nil, err
	}
	releases, err := u.Releases(ctx)
	if err != nil {
		return parts, nil, err
	}
	return parts, Newer(parts, releases, ReadMachine(u.Root)), nil
}

// Look is Check, kept for Settings: what is new, and which parts the service knows at all.
func (u Updater) Look(ctx context.Context, now time.Time) ([]Part, Found, error) {
	parts, err := Parts(u.Root)
	if err != nil {
		return nil, Found{}, err
	}
	if err := u.ready(); err != nil {
		return parts, Found{}, err
	}
	releases, err := u.Releases(ctx)
	if err != nil {
		return parts, Found{}, err
	}
	return parts, Found{At: now, Updates: Newer(parts, releases, ReadMachine(u.Root)), Known: Known(parts, releases)}, nil
}

// Releases fetches the makers' metadata, checks its signature and reads it.
func (u Updater) Releases(ctx context.Context) ([]Release, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	data, err := u.Get(ctx, MetadataURL)
	if err != nil {
		return nil, err
	}
	jcat, err := u.Get(ctx, MetadataURL+".jcat")
	if err != nil {
		return nil, err
	}
	signatures, err := Signatures(jcat, path.Base(MetadataURL))
	if err != nil {
		return nil, err
	}
	if !u.signed(data, signatures) {
		return nil, errors.New("the makers' list of updates is not signed by the service: it was not used")
	}
	return Parse(bytes.NewReader(data))
}

func (u Updater) signed(content []byte, signatures [][]byte) bool {
	for _, s := range signatures {
		if u.Verify(content, s) == nil {
			return true
		}
	}
	return false
}

// Install fetches the release for a part, checks the archive and the capsule in it by the
// checksums of the signed metadata, checks the capsule is for that part, and hands it to
// the firmware, which installs it at the next start.
func (u Updater) Install(ctx context.Context, class string) (Release, error) {
	parts, newer, err := u.Check(ctx)
	if err != nil {
		return Release{}, err
	}
	r, ok := newer[class]
	if !ok {
		for _, p := range parts {
			if p.Class == class {
				return Release{}, errors.New("this part is up to date")
			}
		}
		return Release{}, fmt.Errorf("the firmware has no part %s", class)
	}
	if !strings.HasPrefix(r.Location, "https://") {
		return r, fmt.Errorf("the update is not at an https address: %s", r.Location)
	}
	archive, err := u.Get(ctx, r.Location)
	if err != nil {
		return r, err
	}
	if sum(archive) != r.Container {
		return r, errors.New("the update's archive is not the one the makers signed for")
	}
	files, err := u.Unpack(archive)
	if err != nil {
		return r, err
	}
	capsule, err := pickCapsule(files, r.Content)
	if err != nil {
		return r, err
	}
	if err := CapsuleFor(capsule, class); err != nil {
		return r, err
	}
	return r, u.Stage(capsule)
}

// pickCapsule finds the capsule of an archive: the file whose SHA-256 the metadata named.
// Without that checksum, an archive of one firmware file is taken by the archive's own.
func pickCapsule(files map[string][]byte, content string) ([]byte, error) {
	var candidates [][]byte
	for name, data := range files {
		if content != "" && sum(data) == content {
			return data, nil
		}
		switch strings.ToLower(path.Ext(name)) {
		case ".cap", ".bin", ".efi":
			candidates = append(candidates, data)
		}
	}
	if content == "" && len(candidates) == 1 {
		return candidates[0], nil
	}
	return nil, errors.New("the update's archive holds no capsule the makers signed for")
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
