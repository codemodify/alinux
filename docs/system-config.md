# system-config

`system-config` shows and changes a machine's settings, so that nobody has to edit a
system file. `system-config-tui` is the same in a window in the terminal, and
`system-config-wui serve` the same in a web browser on this machine: it prints a link
that signs in once, and answers only the browser given it (127.0.0.1, port 50190).

```sh
system-config                                   # the areas
system-config show network                      # what is set now
system-config choices language keyboard         # what a setting accepts
system-config set time zone=Europe/Lisbon
system-config do network/wifi/Home join         # asks for the password
system-config show hardware                     # what the machine is made of
system-config watch network                     # now, and each change from here on
system-config find night light                  # search every setting, by its words
system-config history                           # every change, newest first
system-config undo                              # reverse the newest one
system-config export setup.json                 # without passwords
system-config import setup.json
```

`system-config --help` lists the rest. `--json` is for scripts.

## What to expect

- **Anyone can look. A change needs an administrator** (a member of `wheel`), whose password is asked for. Making the machine sleep, restart or turn off needs only being at it.
  After three wrong passwords the account is locked for ten minutes, as with `sudo`.
  The windows mark what will ask with a lock before you click, and say how long an
  approval still holds: five minutes, for the program that obtained it.
- **Try before you keep.** `--try` (and Try beside Apply) changes a setting for this
  session only: it goes back at the end of the session unless it is kept.
- **The same as a command.** Beside Apply the windows show the `system-config` command
  that makes the change set, to copy into a script.
- **Links.** Each page ends with links to the pages people look for next, and a link
  `settings:PAGE` or `settings:PAGE/SECTION` (as `settings:power/battery`) opens Settings
  there from any app, notice or terminal (`clinux-settings`, `system-config-tui` and the
  web Settings' `#PAGE/SECTION` take the same).
- **A change that could cut you off reverses itself.** This covers network connections,
  the firewall, airplane mode and screens. Confirm it within 60 seconds (20 for screens), or the old
  setting returns, even if the interface is gone or the settings service stops meanwhile.
- **Open windows stay true.** A page follows what changes, whether another program, a
  key or a plugged-in device did it, usually within two seconds.
- **Hand edits are respected.** If someone edited the file behind a setting, the change
  is refused until you agree to replace it (`--replace`).
- **Some changes are final:** removing a user, changing a password, setting the clock,
  and creating or removing a sandbox. The history says so.
- **The firewall is on** in a new installation, and nothing is open.
- **VPN.** The VPN page adds a WireGuard connection from the provider's `.conf`, through
  systemd-networkd alone, or an OpenVPN one from its `.ovpn` where OpenVPN is installed
  (clinux has it). A file is read by the window, or by the command (`config=@FILE`),
  with your own rights, and its keys are never shown or recorded. Company Wi-Fi
  (802.1X: PEAP, TTLS, or a certificate) is joined from the Wi-Fi list: Connect asks
  how the network signs in. Company cable networks (wired 802.1X) are not there yet.
- **Keyboard shortcuts.** One page has every shortcut of the desktop, by group, with the
  keys that do it now; give one other keys, several, or none, and put all back as they
  came. Your own shortcuts start a program. The desktop refuses two things on the same
  keys and says which has them already. Only a desktop that tells of its shortcuts
  (clinux) has the page.
- **Accessibility.** One page has high contrast, less motion, a colour filter (greys,
  colours turned round, or for each kind of colour blindness), sticky, slow and bounce
  keys, and mono sound. The colour filter and the keys are the desktop's (clinux); mono
  sound is WirePlumber's, saved for the next login.
- **Privacy.** Which apps may use the microphone, the camera and your folders, each
  kind of access with its apps; the camera is access of its own, off until it is
  granted. Apps outside a sandbox reach all you can. clinux's panel shows when an app
  uses the microphone or a camera.
- **Health.** The machine at a glance: services stopped by a failure, room on the disk,
  errors since the start, the battery's wear, warmth, memory, and how long it has run;
  "Needs a look" marks what does. Its errors, its whole log since the start, and each
  service's log are a click away. Showing a log changes nothing and is never recorded;
  an administrator needs no password for it.
- **Networks.** A Wi-Fi network the machine knows is public or not: on a public one
  the firewall lets nothing in, ports opened and remote shells included. Networks with
  no password are public until said otherwise; cables never are. One paid by the
  amount is marked by /run/system-config/metered, for programs that download by
  themselves. The hotspot shares the other connection over the Wi-Fi, while it is on.
- **Formats.** Dates, numbers and money as a country writes them, apart from the
  desktop's language, from the next login.
- **Clean-up.** The Disks page says what downloaded packages, old logs, crash reports,
  the Trash and the small pictures of files take, and cleans each when asked.

## How it is built

| Folder | Contents |
|---|---|
| `settings/` | The words every part uses: area, section, record, field, action |
| `engine/` | Checks, history, undo, automatic reversal, export and import |
| `internal/linux/` | The only code that knows Linux, one file per area |
| `internal/approve/` | Who may change the machine: root; the person at the machine to make it sleep, restart or turn off; anyone else with an administrator's password, asked over the interface's own connection and checked with PAM. An approval holds for that program five minutes. No polkit. |
| `rpc/`, `cmd/system-configd/` | The two services and their sockets |
| `open/`, `form/` | For interfaces: opening the settings, and forms drawn from descriptions |
| `cmd/system-config/`, `cmd/system-config-tui/`, `cmd/system-config-wui/` | The command line, the window in the terminal, and the web page |

Screens, mouse, dark or light look, sound, disks and apps belong to the logged-in user. A second service,
`system-configd user`, runs as that user from login on and answers nobody else. Their
changes are numbered `u1`, `u2` and so on. Without that service, as for root, the
interface does the work itself.

Screens and the mouse are set through the window manager. `internal/linux/desktop.go` says
what one must offer. `direct.go` does it for one that takes settings itself, through the
socket `desktop-settings` in the session's folder, as CodaLinux's own does; what to say
there is written in that file. `hyprland.go` does it for Hyprland, whose own settings file
must load what was set, with the line given there. These two areas are only there where a
window manager is installed, and only answer while it runs.

When to lock and darken the screen is the desktop's own, told with the rest of its settings
over that socket. Under Hyprland it is done by hypridle. The distribution runs it as
`hypridle.service` with the rules from `~/.config/system-config/hypridle.conf`, or from
`/usr/share/system-config/hypridle.conf` where a person has set none.

An interface does not read an area again and again: it asks the service to `watch` one,
gets it as it is, and then each time it looks different. The service reads a watched area
once for all who watch it, every two seconds, or less often where reading is slow. Nothing
is read while nobody watches.

Printers are there where CUPS is installed. They are used over IPP, without drivers. Finding
them on the network is off at first, as it needs an opening in the firewall: port 5353,
only for what devices send to everyone on the network.

A new setting is added in `internal/linux/` only. Both interfaces then show it.

What a person sees is not the areas but pages in four groups: This Machine (About, then
the hardware), Desktop, Apps and System, as `settings/layout.go` says (the owner's,
2026-12-22). A page takes sections from
one area or several: Monitors is the screens, their brightness and night light. `rpc.Pages`
puts pages over the two services; old area names still open their page. `system-config
find` and the Settings window's search box look through every page.

Some settings live with the desktop rather than here. The accent colour, high contrast and
less motion are kept in `~/.config/clinux/`, where clinux's shell, the desktop portal, serves
them to every app; less motion and the fonts go to goframework's look as well. The default apps
are kept in the person's `mimeapps.list` through `clinux-open`, and the apps run at login are
the freedesktop autostart entries.

Every peripheral is described by the services, and the windows only draw it: a device's
model, maker, connection and battery, and its own settings (a keyboard's language, a
tablet pen's pressure and buttons, a mouse's speed). Screens come with where they stand,
drawn as boxes to drag (a section with `arrange`, and its `hidden` x and y), which one is
the main one, and Identify, which shows each screen's name on it. Bluetooth looks for new
devices for two minutes and lists them under Nearby, to pair in place.

## Not there yet

Printers that need a driver, a recovery key for the encrypted disk, company cable networks (wired 802.1X), a screen reader, privacy by permission (which apps may use the microphone, camera or files), and operating systems other than Linux.
