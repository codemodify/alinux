package firmware

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	zstd "goframework.io/codecs-compress-zstd"
)

// MetadataURL is where LVFS keeps what is new, and its signature beside it (.jcat).
const MetadataURL = "https://cdn.fwupd.org/downloads/firmware.xml.zst"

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
	Requires  []Requirement
}

// Requirement is what a release asks of the machine before it may be installed.
type Requirement struct {
	What    string // "vendor", "self" (the part's own version), "part" (another part's), "hardware"
	Compare string // eq, regex, ge, ...
	Version string // what is compared with, in the release's version form
	Class   string // the other part, for "part"
	IDs     []string
}

// Parse reads LVFS's metadata, zstd-packed, gzipped or plain, and keeps the capsule releases it can
// trust to be what they say: a component that asks for more than the machine's firmware
// table can tell (hardware ids, other parts, child devices) is left out.
func Parse(r io.Reader) ([]Release, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(data, []byte{0x28, 0xb5, 0x2f, 0xfd}) {
		if data, err = zstd.Decode(nil, data); err != nil {
			return nil, fmt.Errorf("firmware metadata: %w", err)
		}
	} else if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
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
		if c.Type != "firmware" {
			continue
		}
		requires, ok := c.requirements()
		if !ok {
			continue
		}
		format, protocol, known := "", "", true
		for _, v := range c.Custom {
			switch v.Key {
			case "LVFS::VersionFormat": // given twice, the last is the one the part uses
				format, known = v.Value, KnownFormat(v.Value)
			case "LVFS::UpdateProtocol":
				protocol = v.Value
			}
		}
		if protocol != CapsuleProtocol || !known {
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
				Summary: strings.TrimSpace(c.Summary), Requires: requires}
			r.pick(&rel)
			if rel.Location == "" || rel.Container == "" {
				continue // nothing to check the archive by
			}
			out = append(out, rel)
		}
	}
	return out, nil
}

// Newer is the newest release for each part that is newer than what it runs, that the
// firmware still takes, and whose requirements the machine meets, by part class. Parts
// with none are left out.
func Newer(parts []Part, releases []Release, m Machine) map[string]Release {
	out := map[string]Release{}
	ids := m.HardwareIDs()
	for _, p := range parts {
		for _, r := range releases {
			if !contains(r.Classes, p.Class) || r.Version <= p.Version || r.Version < p.Lowest {
				continue
			}
			if !r.met(p, parts, m, ids) {
				continue
			}
			if best, ok := out[p.Class]; !ok || r.Version > best.Version {
				out[p.Class] = r
			}
		}
	}
	return out
}

// Known names, by class, the parts the metadata has any release for. A part it does not
// name gets no updates through the service: its maker publishes none there.
func Known(parts []Part, releases []Release) map[string]string {
	out := map[string]string{}
	for _, p := range parts {
		for _, r := range releases {
			if contains(r.Classes, p.Class) {
				out[p.Class] = r.Name
				break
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
			Compare string `xml:"compare,attr"`
			Version string `xml:"version,attr"`
			Depth   string `xml:"depth,attr"`
		} `xml:",any"`
	} `xml:"requires"`
	Releases []xmlRelease `xml:"releases>release"`
	Custom   []struct {
		Key   string `xml:"key,attr"`
		Value string `xml:",chardata"`
	} `xml:"custom>value"`
}

// requirements reads what the component asks of the machine. A version of fwupd is no
// matter here; anything this updater cannot check leaves the component out (false).
func (c xmlComponent) requirements() ([]Requirement, bool) {
	if c.Requires == nil {
		return nil, true
	}
	var out []Requirement
	for _, r := range c.Requires.Items {
		text := strings.TrimSpace(r.Text)
		req := Requirement{Compare: r.Compare, Version: r.Version}
		switch {
		case r.XMLName.Local == "id" && text == "org.freedesktop.fwupd":
			continue
		case r.XMLName.Local == "hardware":
			req.What = "hardware"
			for _, id := range strings.Split(strings.ToLower(text), "|") {
				if IsGUID(id) {
					req.IDs = append(req.IDs, id)
				}
			}
			if len(req.IDs) == 0 {
				return nil, false
			}
		case r.XMLName.Local == "firmware" && r.Depth == "" && text == "vendor-id":
			req.What = "vendor"
		case r.XMLName.Local == "firmware" && r.Depth == "" && text == "":
			req.What = "self"
		case r.XMLName.Local == "firmware" && r.Depth == "" && IsGUID(strings.ToLower(text)):
			req.What, req.Class = "part", strings.ToLower(text)
		default:
			return nil, false
		}
		out = append(out, req)
	}
	return out, true
}

// met says whether the machine meets every requirement of the release, for part p.
func (r Release) met(p Part, parts []Part, m Machine, ids []string) bool {
	for _, q := range r.Requires {
		switch q.What {
		case "hardware":
			if !slices.ContainsFunc(q.IDs, func(id string) bool { return slices.Contains(ids, id) }) {
				return false
			}
		case "vendor":
			// The firmware's vendor id is its BIOS maker's, as fwupd names it; FMP parts have none.
			vendor, ok := m["BiosVendor"]
			if p.Kind == FMP || !ok || !matchVendor(q, "DMI:"+vendor) {
				return false
			}
		case "self":
			if !compareVersion(p.Version, q, r.Format) {
				return false
			}
		case "part":
			i := slices.IndexFunc(parts, func(o Part) bool { return o.Class == q.Class })
			if i < 0 || !compareVersion(parts[i].Version, q, r.Format) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func matchVendor(q Requirement, vendor string) bool {
	switch q.Compare {
	case "eq":
		return slices.Contains(strings.Split(q.Version, "|"), vendor)
	case "regex":
		re, err := regexp.Compile(q.Version)
		return err == nil && re.MatchString(vendor)
	}
	return false
}

// compareVersion compares a part's version with a requirement's. A version not in the
// release's form is read by its count of numbers ("0.0.00" is any version at all).
func compareVersion(have uint32, q Requirement, format string) bool {
	want, err := ParseVersion(q.Version, format)
	if err != nil {
		if want, err = ParseVersion(q.Version, ""); err != nil {
			return false
		}
	}
	switch q.Compare {
	case "eq":
		return have == want
	case "ne":
		return have != want
	case "lt":
		return have < want
	case "le":
		return have <= want
	case "gt":
		return have > want
	case "ge":
		return have >= want
	}
	return false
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
