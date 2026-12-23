package firmware

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// MetadataURL is where LVFS keeps what is new, and its signature beside it (.jcat).
const MetadataURL = "https://cdn.fwupd.org/downloads/firmware.xml.gz"

// CapsuleProtocol is the update protocol of capsules the firmware installs itself: the
// only kind updated here.
const CapsuleProtocol = "org.uefi.capsule"

// Release is one version of a part's firmware, as the metadata tells of it.
type Release struct {
	Component string   // its id, as LVFS names it
	Name      string   // what the part is
	Vendor    string   // who made it
	Classes   []string // the parts (ESRT classes) it is for
	Version   uint32
	Text      string // the version as the maker writes it
	Format    string // the version's form
	Summary   string
	Urgency   string
	Location  string // where its archive is
	Container string // the archive's SHA-256, hex
	Content   string // the capsule's SHA-256 within the archive, hex
	Size      int64  // the archive's size, if told
}

// Parse reads LVFS's metadata, gzipped or not, and keeps the capsule releases it can
// trust to be what they say: a component that asks for more than the machine's firmware
// table can tell (hardware ids, other parts, child devices) is left out.
func Parse(r io.Reader) ([]Release, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if data, err = io.ReadAll(z); err != nil {
			return nil, err
		}
	}
	var doc xmlComponents
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("firmware metadata: %w", err)
	}
	var out []Release
	for _, c := range doc.Components {
		if c.Type != "firmware" || !c.plain() {
			continue
		}
		format, protocol := Plain, ""
		for _, v := range c.Custom {
			switch v.Key {
			case "LVFS::VersionFormat":
				format = v.Value
			case "LVFS::UpdateProtocol":
				protocol = v.Value
			}
		}
		if protocol != CapsuleProtocol {
			continue
		}
		var classes []string
		for _, f := range c.Provides {
			if g := strings.ToLower(strings.TrimSpace(f.GUID)); IsGUID(g) {
				classes = append(classes, g)
			}
		}
		if len(classes) == 0 {
			continue
		}
		for _, r := range c.Releases {
			v, err := ParseVersion(r.Version, format)
			if err != nil {
				continue
			}
			rel := Release{Component: c.ID, Name: c.Name, Vendor: c.Developer, Classes: classes,
				Version: v, Text: r.Version, Format: format, Urgency: r.Urgency,
				Summary: strings.TrimSpace(c.Summary)}
			r.pick(&rel)
			if rel.Location == "" || rel.Container == "" {
				continue // nothing to check the archive by
			}
			out = append(out, rel)
		}
	}
	return out, nil
}

// Newer is the newest release for each part that is newer than what it runs and that the
// firmware still takes, by part class. Parts with none are left out.
func Newer(parts []Part, releases []Release) map[string]Release {
	out := map[string]Release{}
	for _, p := range parts {
		for _, r := range releases {
			if !contains(r.Classes, p.Class) || r.Version <= p.Version || r.Version < p.Lowest {
				continue
			}
			if best, ok := out[p.Class]; !ok || r.Version > best.Version {
				out[p.Class] = r
			}
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type xmlComponents struct {
	Components []xmlComponent `xml:"component"`
}

type xmlComponent struct {
	Type      string `xml:"type,attr"`
	ID        string `xml:"id"`
	Name      string `xml:"name"`
	Summary   string `xml:"summary"`
	Developer string `xml:"developer_name"`
	Provides  []struct {
		GUID string `xml:",chardata"`
	} `xml:"provides>firmware"`
	Requires *struct {
		Items []struct {
			XMLName xml.Name
			Text    string `xml:",chardata"`
		} `xml:",any"`
	} `xml:"requires"`
	Releases []xmlRelease `xml:"releases>release"`
	Custom   []struct {
		Key   string `xml:"key,attr"`
		Value string `xml:",chardata"`
	} `xml:"custom>value"`
}

// plain says the component asks nothing beyond a version of fwupd, which is no matter
// here: anything else (hardware ids, other parts' versions) this updater cannot check.
func (c xmlComponent) plain() bool {
	if c.Requires == nil {
		return true
	}
	for _, r := range c.Requires.Items {
		if r.XMLName.Local != "id" || strings.TrimSpace(r.Text) != "org.freedesktop.fwupd" {
			return false
		}
	}
	return true
}

type xmlRelease struct {
	Version   string        `xml:"version,attr"`
	Urgency   string        `xml:"urgency,attr"`
	Location  []string      `xml:"location"`
	Checksums []xmlChecksum `xml:"checksum"`
	Sizes     []struct {
		Type  string `xml:"type,attr"`
		Value int64  `xml:",chardata"`
	} `xml:"size"`
	Artifacts []struct {
		Type      string        `xml:"type,attr"`
		Location  []string      `xml:"location"`
		Checksums []xmlChecksum `xml:"checksum"`
		Size      []struct {
			Type  string `xml:"type,attr"`
			Value int64  `xml:",chardata"`
		} `xml:"size"`
	} `xml:"artifacts>artifact"`
}

type xmlChecksum struct {
	Type   string `xml:"type,attr"`
	Target string `xml:"target,attr"`
	Value  string `xml:",chardata"`
}

// pick fills where the archive is and what it and its capsule must hash to, from the
// older layout (location and checksums in the release) or the newer (artifacts).
func (r xmlRelease) pick(rel *Release) {
	sums := func(list []xmlChecksum) {
		for _, c := range list {
			if c.Type != "sha256" {
				continue
			}
			v := strings.ToLower(strings.TrimSpace(c.Value))
			switch c.Target {
			case "container", "":
				if rel.Container == "" {
					rel.Container = v
				}
			case "content":
				rel.Content = v
			}
		}
	}
	if len(r.Location) > 0 {
		rel.Location = strings.TrimSpace(r.Location[0])
	}
	sums(r.Checksums)
	for _, s := range r.Sizes {
		if s.Type == "download" {
			rel.Size = s.Value
		}
	}
	for _, a := range r.Artifacts {
		if a.Type != "binary" || len(a.Location) == 0 {
			continue
		}
		rel.Location = strings.TrimSpace(a.Location[0])
		sums(a.Checksums)
		for _, s := range a.Size {
			if s.Type == "download" {
				rel.Size = s.Value
			}
		}
		break
	}
}
