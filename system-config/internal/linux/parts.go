package linux

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/codemodify/alinux/system-config/fingerprint"
	"github.com/codemodify/alinux/system-config/settings"
)

func hasProgram(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// Machine are the settings only an administrator changes.
func Machine(h *Host) []settings.Part {
	parts := []settings.Part{machine{h}, health{h}, deviceSecurity{h}, hardware{h}, network{h}, proxy{h}, vpn{h}, cleanup{h}}
	if _, err := os.Stat("/usr/lib/bluetooth/bluetoothd"); err == nil { // a desktop brings Bluetooth; alinux alone has none
		parts = append(parts, bluetooth{h})
	}
	parts = append(parts, clock{h}, language{h, hasProgram(diskTool)}, users{h}, groups{h}, power{h, hasProgram(diskTool)}, disks{h}, firewall{h}, remote{h}, graphics{h}, services{h})
	if _, err := exec.LookPath("lpadmin"); err == nil {
		parts = append(parts, printers{h, &foundPrinters{}})
	}
	if hasProgram(diskTool) {
		parts = append(parts, encryption{h}, updates{h})
	}
	if h.exists(efiDirectory) { // a machine started by UEFI; the BIOS kind has no table
		parts = append(parts, firmwarePage{h})
	}
	return parts
}

// User are the settings of the user who runs the interface.
func User(h *Host) []settings.Part {
	var parts []settings.Part
	var d desktop
	for _, program := range []string{"clinux-display", "hyprctl"} {
		if _, err := exec.LookPath(program); err == nil {
			d = running{h}
			parts = append(parts, screens{h, d}, pointer{h, d})
			break
		}
	}
	if d != nil {
		parts = append(parts, look{h: h, d: d, style: true, accent: hasProgram("clinux-shell"), config: userConfig()}, atLogin{h: h, config: userConfig()})
		parts = append(parts, shortcuts{h, d})
	}
	if hasProgram("clinux-shell") {
		parts = append(parts, notices{h: h, config: userConfig()}, seeing{h: h, config: userConfig()}, applets{h: h, config: userConfig(), data: userData()}, widgets{h: h, config: userConfig(), data: userData()}, dock{h: h, config: userConfig()}, panel{h: h, config: userConfig()}, experience{h: h, d: d, config: userConfig()})
		if d != nil {
			parts = append(parts, showing{h, d})
		}
	}
	if hasProgram("clinux-lock") {
		parts = append(parts, signin{h: h, state: userState(), fingers: fingerprint.Client{}})
	}
	if hasProgram(opener) {
		parts = append(parts, defaults{h})
	}
	if d != nil && hasProgram("localedef") {
		parts = append(parts, speech{h: h, config: userConfig(), data: userData()})
	}
	parts = append(parts, newOwnDevices(h, d), newPeripherals(h, d))
	// Sound comes with a desktop; alinux alone has none.
	if hasProgram("pw-dump") && hasProgram("wpctl") {
		parts = append(parts, sound{h})
	}
	if _, err := exec.LookPath(sandboxTool); err == nil {
		parts = append(parts, apps{h})
	}
	home, _ := os.UserHomeDir()
	return append(parts, space{h: h, data: userData(), home: home})
}

// userConfig is the folder of the user's settings, XDG_CONFIG_HOME.
func userConfig() string {
	if c := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(c) {
		return c
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config")
}

// userData is the folder of the user's own data, XDG_DATA_HOME.
func userData() string {
	if c := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(c) {
		return c
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

// userState is the folder of what the user's programs keep, XDG_STATE_HOME.
func userState() string {
	if c := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(c) {
		return c
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state")
}
