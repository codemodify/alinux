package linux

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSoundPlugged(t *testing.T) {
	h, calls := host(t, nil, nil)
	dir := t.TempDir()
	check(t, os.WriteFile(filepath.Join(dir, "headset.device"), []byte("[Match]\nKind=speakers\nBus=usb\nVendor=046d\n[Device]\nDefault=yes\nVolume=40\n"), 0o644))
	check(t, os.WriteFile(filepath.Join(dir, "mic.device"), []byte("[Match]\nKind=microphone\nForm=internal\n[Device]\nMute=yes\n"), 0o644))
	s := &SoundPlugged{h: h, Dirs: []string{dir}}
	stream := `[
	 {"id":30,"type":"PipeWire:Interface:Device","info":{"props":{"device.bus":"pci","device.form-factor":"internal","device.product.name":"Built-in Audio"}}},
	 {"id":31,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"alsa_output.pci","device.id":30}}},
	 {"id":32,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Source","node.name":"alsa_input.pci","device.id":30,"device.form-factor":"internal"}}},
	 {"id":40,"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},"metadata":[]}
	]
	[
	 {"id":50,"type":"PipeWire:Interface:Device","info":{"props":{"device.bus":"usb","device.vendor.id":"0x046d","device.product.id":"0x0a44","device.vendor.name":"Logitech"}}},
	 {"id":51,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"alsa_output.usb","device.id":50}}}
	]
	[{"id":51,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"alsa_output.usb","device.id":50}}}]
	[{"id":51,"info":null},{"id":50,"info":null}]
	[
	 {"id":50,"type":"PipeWire:Interface:Device","info":{"props":{"device.bus":"usb","device.vendor.id":"0x046d"}}},
	 {"id":51,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"alsa_output.usb","device.id":50}}}
	]`
	if err := s.Follow(ctx, strings.NewReader(stream)); err != nil {
		t.Fatal(err)
	}
	want := []string{"wpctl set-mute 32 1", // the built-in microphone, at the start
		"wpctl set-default 51", "wpctl set-volume 51 40%", // the headset, plugged in
		"wpctl set-default 51", "wpctl set-volume 51 40%"} // pulled out and plugged in again; a mere change does nothing
	if !slices.Equal(*calls, want) {
		t.Fatal(*calls)
	}
}

func TestSoundProperties(t *testing.T) {
	p := soundProperties(map[string]any{"media.class": "Audio/Source", "node.name": "bluez_input.headset", "node.description": "WH-1000XM4"},
		map[string]any{"device.bus": "bluetooth", "device.form-factor": "headset"})
	if p["Kind"] != "microphone" || p["Model"] != "WH-1000XM4" || p["Bus"] != "bluetooth" || p["Form"] != "headset" || p["Vendor"] != "" {
		t.Fatal(p)
	}
}

func TestSoundList(t *testing.T) {
	nodes := soundNodes([]byte(`[{"id":30,"type":"PipeWire:Interface:Device","info":{"props":{"device.bus":"pci"}}},
		{"id":31,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"out","node.description":"Speakers","device.id":30}}},
		{"id":33,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Stream/Output/Audio","node.name":"firefox"}}}]`))
	if len(nodes) != 1 || nodes[0].id != 31 {
		t.Fatal(nodes)
	}
	got := []map[string]string{nodes[0].props}
	if got[0]["Kind"] != "speakers" || got[0]["Bus"] != "pci" || got[0]["Model"] != "Speakers" {
		t.Fatal(got)
	}
}
