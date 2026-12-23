package settings

import "slices"

// Group is a heading of pages, such as Hardware.
type Group struct {
	ID    string
	Title string
	Pages []Page
}

// Page is what an interface shows as one page: the sections of one or more areas,
// in order. The areas stay as the engines know them; a page only gathers them.
type Page struct {
	ID    string
	Title string
	Help  string
	From  []From
	// Was are the IDs it had before, still understood: "screens" for Monitors.
	Was []string
	// Devices pages are about devices a machine may not have, as a drawing tablet: an
	// interface may leave them out while there is none (Area.Absent).
	Devices bool
	// Related are the IDs of pages people look for next, shown as links at its end
	// (Area.Related).
	Related []string
}

// From is an area a page shows; only some of its sections, if Sections is set, or
// all but some, if Except is set.
type From struct {
	Area     string
	Sections []string
	Except   []string
}

// Shows says whether the page shows this section of the area.
func (f From) Shows(section string) bool {
	if len(f.Sections) > 0 {
		return slices.Contains(f.Sections, section)
	}
	return !slices.Contains(f.Except, section)
}

func all(area string) From                        { return From{Area: area} }
func only(area string, sections ...string) From   { return From{Area: area, Sections: sections} }
func except(area string, sections ...string) From { return From{Area: area, Except: sections} }

// Layout is how the settings are grouped, in the order shown (the owner, 2026-12-22,
// twice): the machine first, About it ahead of its parts; the desktop and how it
// reads; apps; then the system's own settings, which few change. A group or a page
// with nothing on this machine is left out.
var Layout = []Group{
	{ID: "hardware", Title: "This Machine", Pages: []Page{
		{ID: "about", Title: "About", Help: "Its name, what it runs, and what it is made of", From: []From{all("machine"), except("hardware", "usb")}, Was: []string{"machine", "hardware"}, Related: []string{"health", "updates", "users"}},
		{ID: "health", Title: "Health", Help: "How it is doing: failures, room on the disk, errors, the battery's wear, warmth, and what protects it", From: []From{all("health"), all("security")}, Related: []string{"services", "disks", "power", "updates", "encryption", "firewall"}},
		{ID: "keyboard", Title: "Keyboard", Help: "The keyboards plugged in, their model, Num Lock and key repeat", From: []From{only("peripherals", "keyboards"), only("input", "keys")}, Related: []string{"shortcuts", "language", "accessibility"}},
		{ID: "mouse", Title: "Mouse", Help: "Each mouse: speed, scrolling, left-handed", From: []From{only("peripherals", "mice")}, Was: []string{"input", "peripherals"}, Related: []string{"cursor", "touchpad"}},
		{ID: "touchpad", Title: "Touchpad", Help: "Each touchpad: tapping, scrolling, off while typing", From: []From{only("peripherals", "touchpads")}, Devices: true, Related: []string{"mouse", "cursor"}},
		{ID: "touchscreen", Title: "Touchscreen", Help: "Each touchscreen", From: []From{only("peripherals", "touchscreens")}, Devices: true, Related: []string{"monitors"}},
		{ID: "tablet", Title: "Drawing tablet", Help: "Each drawing tablet and its pen", From: []From{only("peripherals", "tablets")}, Devices: true, Related: []string{"monitors"}},
		{ID: "controllers", Title: "Game controllers", Help: "Gamepads, joysticks and wheels plugged in", From: []From{only("peripherals", "controllers")}, Devices: true, Related: []string{"bluetooth"}},
		{ID: "monitors", Title: "Monitors", Help: "Resolution, size of text, brightness, night light, and how screens stand together", From: []From{only("screens", "screens"), only("power", "screen"), only("look", "night")}, Was: []string{"screens"}, Related: []string{"wallpaper", "fonts", "power", "lock"}},
		{ID: "network", Title: "Network", Help: "Wi-Fi, cable, addresses and proxy", From: []From{all("network"), all("proxy")}, Related: []string{"vpn", "firewall", "bluetooth"}},
		{ID: "vpn", Title: "VPN", Help: "Connections to private networks through the internet: WireGuard and OpenVPN", From: []From{all("vpn")}, Related: []string{"network", "firewall"}},
		{ID: "bluetooth", Title: "Bluetooth", Help: "Headphones, keyboards and other devices", From: []From{all("bluetooth")}, Devices: true, Related: []string{"sound", "devices"}},
		{ID: "sound", Title: "Sound", Help: "Speakers, microphone and volume", From: []From{except("sound", "hearing")}, Related: []string{"bluetooth", "notifications"}},
		{ID: "disks", Title: "Disks", Help: "Space, USB drives, and making room", From: []From{all("disks"), all("cleanup"), all("space")}, Related: []string{"encryption", "devices"}},
		{ID: "devices", Title: "USB and devices", Help: "What is plugged in, and settings kept for each device", From: []From{only("hardware", "usb"), all("devices")}, Related: []string{"printers", "disks", "bluetooth"}},
		{ID: "printers", Title: "Printers", Help: "Printers on the network and on USB", From: []From{all("printers")}, Related: []string{"devices", "network"}},
		{ID: "power", Title: "Power", Help: "Battery, sleep, restart, hibernation", From: []From{except("power", "screen")}, Related: []string{"monitors", "lock"}},
	}},
	{ID: "desktop", Title: "Desktop", Pages: []Page{
		{ID: "experience", Title: "Experience", Help: "The desktop as one you know, in one choice", From: []From{all("experience")}, Related: []string{"panel", "theme", "shortcuts"}},
		{ID: "theme", Title: "Theme", Help: "One look for everything, dark or light, and the accent colour", From: []From{only("look", "everything"), only("look", "style"), only("look", "accent"), only("look", "frames")}, Was: []string{"look"}, Related: []string{"wallpaper", "fonts", "accessibility"}},
		{ID: "cursor", Title: "Pointer", Help: "The size of the mouse pointer", From: []From{only("input", "cursor")}, Related: []string{"mouse", "accessibility"}},
		{ID: "fonts", Title: "Fonts", Help: "Size of text, and its faces", From: []From{only("look", "fonts")}, Related: []string{"theme", "accessibility", "monitors"}},
		{ID: "wallpaper", Title: "Wallpaper", Help: "What is behind the windows", From: []From{only("look", "wallpaper")}, Related: []string{"theme", "lock"}},
		{ID: "animations", Title: "Animations", Help: "How windows come and go", From: []From{only("look", "effects")}, Related: []string{"accessibility"}},
		{ID: "shortcuts", Title: "Keyboard shortcuts", Help: "Every shortcut of the desktop in one place, and your own", From: []From{all("shortcuts")}, Related: []string{"keyboard", "accessibility"}},
		{ID: "panel", Title: "Panel", Help: "Where the panel is, how it shows, and what is on it", From: []From{all("panel")}, Related: []string{"applets", "notifications"}},
		{ID: "dock", Title: "Dock", Help: "The apps kept and those open, on an edge of their own", From: []From{all("dock")}, Related: []string{"panel", "experience"}},
		{ID: "applets", Title: "Panel add-ons", Help: "Programs that show something on the panel, drawn as the desktop draws its own", From: []From{all("applets")}, Related: []string{"notifications", "permissions"}},
		{ID: "widgets", Title: "Widgets", Help: "What shows besides the panel: on the desktop, on the lock screen, and on the board at the side", From: []From{all("widgets")}, Related: []string{"panel", "applets"}},
		{ID: "notifications", Title: "Notifications", Help: "Do not disturb, and which apps may show theirs", From: []From{all("notifications")}, Related: []string{"sound"}},
		{ID: "signin", Title: "Sign-in options", Help: "A PIN and fingers, to unlock the screen", From: []From{all("signin")}, Related: []string{"lock", "users"}},
		{ID: "lock", Title: "Lock screen", Help: "When the screen locks and goes dark", From: []From{only("screens", "lock")}, Related: []string{"power", "users"}},
		{ID: "accessibility", Title: "Accessibility", Help: "High contrast, less motion, colour filters, sticky, slow and bounce keys, and mono sound", From: []From{all("accessibility"), only("look", "colours"), only("input", "typing"), only("sound", "hearing")}, Was: []string{"seeing"}, Related: []string{"theme", "fonts", "cursor", "animations", "keyboard"}},
		{ID: "language", Title: "Languages", Help: "The desktop's language, and the languages to type in. The system itself stays in English", From: []From{all("speech"), only("input", "languages"), all("language")}, Related: []string{"keyboard", "time"}},
	}},
	{ID: "apps", Title: "Apps", Pages: []Page{
		{ID: "permissions", Title: "Permissions", Help: "Each app runs in a place of its own, and reaches only what you allow", From: []From{only("apps", "access")}, Was: []string{"apps"}, Related: []string{"privacy", "install", "defaults"}},
		{ID: "privacy", Title: "Privacy", Help: "Which apps may use the microphone, the camera and your folders", From: []From{only("apps", "privacy-microphone"), only("apps", "privacy-camera"), only("apps", "privacy-files"), only("apps", "privacy-location")}, Related: []string{"permissions", "sound"}},
		{ID: "install", Title: "Install", Help: "Apps from Arch, each in a sandbox of its own; App Katalog has more", From: []From{only("apps", "install")}, Related: []string{"permissions", "updates"}},
		{ID: "defaults", Title: "Default", Help: "The apps that open links and files of each kind", From: []From{all("defaults")}, Related: []string{"install"}},
		{ID: "login", Title: "Run at Login", Help: "The apps that start with the desktop", From: []From{all("login")}, Related: []string{"services"}},
	}},
	{ID: "system", Title: "System", Pages: []Page{
		{ID: "time", Title: "Date and time", Help: "Time zone and clock", From: []From{all("time")}, Related: []string{"language"}},
		{ID: "users", Title: "Users", Help: "Who can log in, and who may change the machine", From: []From{all("users")}, Related: []string{"groups", "lock", "encryption"}},
		{ID: "groups", Title: "Groups", Help: "Groups of users, to share files and access among them", From: []From{all("groups")}, Related: []string{"users"}},
		{ID: "updates", Title: "Updates", Help: "New versions, going back, and extra system software", From: []From{all("updates")}, Related: []string{"install", "encryption"}},
		{ID: "backup", Title: "Backup", Help: "Copies of your files on a drive or a network folder, encrypted, by day, week and month", From: []From{all("backup")}, Related: []string{"disks", "updates"}},
		{ID: "firmware", Title: "Firmware", Help: "Updates from the makers of the machine's parts: its board, disks and docks", From: []From{all("firmware")}, Related: []string{"updates", "health"}},
		{ID: "encryption", Title: "Disk encryption", Help: "Protects your files if the machine is lost", From: []From{all("encryption")}, Related: []string{"disks", "users"}},
		{ID: "firewall", Title: "Firewall", Help: "What other machines can reach here", From: []From{all("firewall")}, Related: []string{"network", "vpn", "remote", "graphics"}},
		{ID: "remote", Title: "Remote Shell Terminal", Help: "Log in to this machine's terminal from another machine", From: []From{all("remote")}, Related: []string{"firewall", "graphics", "users"}},
		{ID: "graphics", Title: "Remote Shell Graphics", Help: "See and use this machine's desktop from another machine", From: []From{all("graphics"), all("showing")}, Related: []string{"remote", "firewall"}},
		{ID: "services", Title: "Services", Help: "Background programs that start with the machine", From: []From{all("services")}, Related: []string{"health", "login", "firewall"}},
	}},
	{ID: "sharing", Title: "Sharing"},
}

// PageOf finds a page by its ID or one it had, with its group.
func PageOf(id string) (Group, Page, bool) {
	for _, g := range Layout {
		for _, p := range g.Pages {
			if p.ID == id {
				return g, p, true
			}
		}
	}
	for _, g := range Layout {
		for _, p := range g.Pages {
			if slices.Contains(p.Was, id) {
				return g, p, true
			}
		}
	}
	return Group{}, Page{}, false
}

// Placed says whether some page shows the area: an area no page names is shown as
// it is, after the pages, so that nothing an engine has goes missing.
func Placed(area string) bool {
	for _, g := range Layout {
		for _, p := range g.Pages {
			if slices.ContainsFunc(p.From, func(f From) bool { return f.Area == area }) {
				return true
			}
		}
	}
	return false
}
