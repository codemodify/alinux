package linux

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBatteryCritical(t *testing.T) {
	supply := func(h *Host, name string, values map[string]string) {
		dir := filepath.Join(h.Root, "sys/class/power_supply", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for k, v := range values {
			if err := os.WriteFile(filepath.Join(dir, k), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name     string
		supplies map[string]map[string]string
		want     bool
	}{
		{"no battery", nil, false},
		{"nearly empty", map[string]map[string]string{"BAT0": {"type": "Battery", "capacity": "2", "status": "Discharging"}}, true},
		{"plugged in", map[string]map[string]string{"BAT0": {"type": "Battery", "capacity": "2", "status": "Discharging"}, "AC": {"type": "Mains", "online": "1"}}, false},
		{"charging", map[string]map[string]string{"BAT0": {"type": "Battery", "capacity": "2", "status": "Charging"}}, false},
		{"enough", map[string]map[string]string{"BAT0": {"type": "Battery", "capacity": "40", "status": "Discharging"}}, false},
		{"second battery full", map[string]map[string]string{"BAT0": {"type": "Battery", "capacity": "1", "status": "Discharging"}, "BAT1": {"type": "Battery", "capacity": "80", "status": "Discharging"}}, false},
		{"a mouse", map[string]map[string]string{"hid": {"type": "Battery", "scope": "Device", "capacity": "1", "status": "Discharging"}}, false},
	} {
		h := &Host{Root: t.TempDir()}
		for name, values := range c.supplies {
			supply(h, name, values)
		}
		if got := batteryCritical(h); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
