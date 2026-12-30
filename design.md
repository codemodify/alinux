# alinux design

On 2026-12-17 the owner split the system into three layers, each in its own repository:
alinux (Arch with system-config, system-update and system-installer), blinux (sandboxes,
two system copies, encryption, Secure Boot, hibernation, Go) and clinux (the desktop).
This document comes from the time when alinux and blinux were one; the sandbox part now
lives in blinux's repository. The two system copies, encryption, Secure Boot and
hibernation below are blinux's; alinux's own layout is in "alinux's layout".

Approved by the owner as the starting point, 2026-12-13. The code comes from a
prototype in the sibling repository `codalinux`.

**State:** steps 1 and 2 work in a virtual machine: install from a window without a
network, change settings, update, reject a bad update, go back. Nothing has run on a
physical machine yet. Bluetooth and sound are tested only against stand-ins. clinux
is built on it through a definition file. Printing is tested
with a stand-in. Disk encryption and hibernation work in a virtual machine. Secure Boot
works in a virtual machine, with keys of the machine's own.

## Goals

1. A machine that is hard to break. A bad system update can always be undone.
2. The latest Arch Linux for the system.
3. Apps installed into sandboxes, also the latest from Arch.
4. One tool to configure the machine, without knowing its system files.
5. An easy installation.
6. Small and quick to install: only what a minimal robust system needs, like an
   advanced Arch Linux that anyone could put KDE on by hand (the owner, 2026-12-16).
   Sound, Bluetooth, removable disks, battery and brightness come with a desktop. Only
   English is built, besides C.UTF-8. Tools nothing in alinux uses (Python, man
   pages, editors beyond nano) are left for the person to add.

The first version is for the owner and other developers. Simpler interfaces for
everyday users come later.

## Two projects

| | alinux | clinux and other spinoffs |
|---|---|---|
| Provides | A complete OS, used from a terminal | A desktop experience on top |
| System | Install, boot, update, go back | Extra packages and defaults |
| Apps | Sandboxes | App store, ready-made choices |
| Settings | Engine, command line, terminal UI | Graphical and web UIs |
| Installer | Engine, command line, terminal UI | Graphical UI |
| Desktop | None | Window manager, shell, tools, apps |

alinux works alone and never names a spinoff or a desktop. A spinoff is one
[definition file](distro-format.md) plus its own packages. A small test spinoff
keeps this true.

## alinux's layout

alinux stays as close to Arch as it can. Its disk is a start-up partition (512 MiB,
`system-esp`) and one root (`system-root`), with no encryption. systemd-boot starts a
unified kernel image, which mkinitcpio rebuilds when pacman changes the kernel.
`system-update` updates the system in place with pacman, keys first, then the system's
packages, the administrator's extra packages and the machine's drivers. Before pacman
replaces the kernel, a pacman hook keeps the running kernel's image as
`alinux-previous.efi`, with its modules, which are put back after the change.
`system-update back` starts that kernel once. The minimum disk is the system size plus
4.5 GiB: 8.5 GiB by default.

## System updates (blinux)

The disk holds two complete systems and a separate data area. The running system is
read-only. An update:

1. downloads the current Arch packages and shows the changes;
2. builds a new system in the copy that is not in use;
3. starts it in a container and checks that its services come up;
4. tries it once, at the next restart the user chooses;
5. keeps it if the checks pass, and otherwise returns to the old system.

If Arch is broken on a given day, the machine stays on its working system.

The trial start in step 4 counts its tries: a system that does not reach a working
start in time is dropped, and the old one starts again.

### Going back

Automatic checks catch a system that does not start properly. They miss faults such
as broken suspend or unreliable Wi-Fi. The user needs one command to return to the
previous system after an update was accepted: `system-update back`.

- Going back keeps homes, apps and machine settings.
- The rejected set of package versions is not offered again until something in it
  changes.
- One earlier system is kept, so this goes back one step.
- Data that system services wrote to `/var` since the update is not carried back.
  The command says so before it continues.

### Extra system software

Some software cannot run in a sandbox: graphics drivers, VPNs, printer drivers. The
user keeps a list of extra Arch packages in `/etc/system-update.d/extra-packages.txt`. Each update builds them into the new
system, with the same checks and the same way back.

### The machine's own drivers

A system carries only the drivers of its own machine: its processor's microcode, the
firmware its devices load, and what a layer adds for a kind of device, such as a
desktop's graphics drivers. The installer image carries all of them, and the
installer gives the system the ones its machine needs. Every update looks again, so
a new device gets its driver with the next update. Firmware is found by asking each
loaded driver what it loads, and then finding the package that holds that file.
Microcode and other drivers come from rules files in
`/usr/share/system-config/hardware.d`, which packages bring (`system-config/hardware.d`
has alinux's); `system-config drivers` reads the machine and the rules, and
system-update finds the packages that hold the firmware. What was found is in `/etc/system-update.d/hardware.txt`. If a later
search fails, the last list stands.

### Device files

A device can have settings of its own, the way systemd has unit files: a file in
`/etc/system-config/devices/NAME.device` names the devices it is for under `[Match]`
and what to do with them under `[Device]`. Every key of `[Match]` must fit, with `*`
and `?` as wildcards; files are read in name order and a later one wins. system-configd
listens to the kernel's own device messages (no udev rules), and applies a file when
its device appears. The keys a drive has are Kind (disk), Label, Format, UUID, Model,
Maker, Serial and Bus (usb, sata, ...). The first setting is `Open=yes`: the drive
opens for the person at the screen, at /run/media/USER/LABEL, as Open in the settings
does. A drive pulled out while open is let go of, and its folder removed.
`system-config devices` lists every device (drives, and PCI and USB devices) with the
keys a file can match it by, the files that fit it and what they give it. PCI and USB
devices have Kind (display, network, sound, storage, input, camera, bluetooth, ...),
Bus, Slot, Vendor, Product, Maker, Model, Serial and Driver. Drives are read from the
kernel's files and udev's records, as lsblk reads them, with no program run.

Input devices are read from the kernel's files too, and named by what they can do, as
udev does: keyboard, mouse, touchpad, touchscreen, tablet, or keys (a power button).
Their keys are Kind, Model (the name the device gives), Vendor, Product, Bus and Event.
A desktop's window manager reads the files for them: Speed (-100 to 100), Flat,
LeftHanded, Natural and Tap change what is set for every mouse and touchpad, for that
one device. The person's own files, in ~/.config/system-config/devices, come after the
machine's, so theirs win in their session.

Speakers and microphones are PipeWire's, in the person's session: their own
system-configd follows PipeWire and applies the files to each one when it appears, at
login or when a USB or Bluetooth headset comes. Their keys are Kind (speakers or
microphone), Name, Model, Maker, Vendor, Product, Bus and Form (headset, internal, ...);
the settings are Default=yes, Volume (0 to 150) and Mute.

People do not have to write files: Devices in their settings lists the mice,
touchpads, speakers, microphones and drives there now, with the settings each can
have, "as for all" until one is set. A change writes a file in the person's folder,
named for the device, and takes effect at once; setting all back removes it. A drive
of the person's own opens through the machine's settings service, as Open does, so
the machine never reads files from a person's home.

    # /etc/system-config/devices/photos.device
    [Match]
    Kind=disk
    Label=PHOTOS
    Serial=4C530001*

    [Device]
    Open=yes

### Our own software

Arch does not carry alinux's or a spinoff's programs. Each project publishes them
as signed packages at a download address. An update takes them together with the
Arch packages. Until real machines exist, a local folder serves this purpose.

Our programs should avoid linking to Arch libraries, so that an Arch change cannot
break them. The sandbox tool links to pacman's library today and should stop.

## Disk (blinux)

| Part | Default size | Holds |
|---|---|---|
| Boot | 512 MiB | Boot loader and one start-up image per system |
| System A and B | 4 GiB each (clinux: 6) | One complete system each |
| Data | Remainder | Homes, settings, sandboxes, downloads |

**Encryption** is a question of the installer, answered yes unless the person says no.
It covers the data part (LUKS2). The two systems hold nothing private and stay readable,
so a bad update can be detected and undone before anyone types a password. The early
boot asks for the disk password, with the keyboard layout stored in the lock itself. It
begins as the user's password and is changed separately.

**Secure Boot** uses keys of the machine's own, never a vendor's. The installer makes
them in the data part (so an encrypted disk keeps them locked too) and signs the boot
loader with them. Each new system also gets a unified kernel image, its kernel, early
boot and command line in one file, signed with them. Firmware in setup mode is given the
keys at the end of the installation, with Microsoft's, which the firmware of most graphics
cards needs; from the next start it runs only what this machine signed. Otherwise the
machine starts as before, and `system-update secure-boot enroll` gives them later, once
the firmware's own keys are cleared. A distribution may name the certificate of its
release key (`source.secure_boot`): installation enrolls it too, and an update adds it to
firmware that holds the machine's keys, so its signed installer images start on its
machines for a reinstall or a repair, with Secure Boot on (the owner, 2026-12-25). A new
machine, with its maker's keys, still starts the image with Secure Boot off, or in setup
mode.

**Hibernation** is a switch in the settings. It reserves a file in the data part as big
as the memory, so the saved programs are as protected as the files are. The early boot
continues them before any partition is mounted. A waiting update keeps its turn.

Some of the layout serves what is hard to add to an installed machine:

- Password hashes live only in the data part, never in the system copies.
- A trial start uses the same kernel command line as an accepted system, because
  the signed image holds that line.
- The data part is formatted for per-sandbox disk limits, which may ship later.

### Changing alinux into blinux (system-convert)

`system-convert --image FILE` changes an installed alinux into blinux, or a layer on it
such as clinux, in place: files, accounts and settings stay, and nothing is copied off
the disk. Upgrades only; there is no way back down afterwards (the owner, 2026-12-29).
It shows its plan first and changes nothing without `--yes`.

alinux's root partition becomes the data part, with the same partition id. While alinux
runs, the end of its file system is emptied, a few GiB for the two system copies (ext4's
own atomic moves; nothing is ever in only one place), and the new system is built into an
image file in what is kept. Then one restart, through a one-time start-up image made from
alinux's own kernel. With nothing mounted, it shrinks the file system (nothing is left to
move), makes the two system partitions after it, writes the image into the first, and
moves alinux's own folders into `/alinux-old`; `/home` and `/srv` stay where they are.
Each step is written to a journal on the boot partition, and each can run again after a
power cut. Three failed tries undo the change.

The new system then starts once, on trial, while the loader's default is the old alinux,
started from its folder. If the new system passes its checks it becomes the default and
the old alinux is deleted. If it does not, or never finishes starting, the old alinux
starts, and the next restart undoes the change: the partitions as they were, the file
system grown back, every folder in its place.

On blinux, `system-convert --image FILE` changes the machine into a layer on it, such
as clinux. The new system is made by blinux's own update, from the packages on the
image, checked in a container, and started on trial as any update is: if it does not
pass, blinux starts again. A layer may need bigger system copies (clinux 6 GiB, blinux
4). Then the update writes an image file instead of the next slot, while the end of the
data partition is emptied, and one restart, through a one-time start-up image of
blinux's own that runs once the data partition's lock is open, shrinks the data
partition, makes the next slot again after it with the same partition id, and writes
the image there. Once the new system passes, blinux is deleted, and its slot grows over
the room the moved slot left beside it. A failed try keeps the bigger slot: the next
try is a plain update from the image.

## Sandboxed apps

An environment holds one or more apps with private data. Apps cannot change their
own installed files or reach the user's files without permission.

**Access is asked once, at installation.** For Firefox: internet, screen, sound and
the Downloads folder. The user approves the whole list in one step and can change
it later.

Arch packages do not say what access an app needs. alinux therefore keeps small
profiles for common apps. For an app without a profile, it proposes access from what
the package contains. A graphical app, for example, is offered the screen. Nothing
is granted without approval.

Other changes to the prototype:

- Installed apps appear in the desktop's launcher.
- Graphics acceleration works. Today the permission omits files that drivers need.
- Memory and processor limits can be changed. Today memory is fixed at 2 GB.
- A network change no longer disconnects running apps.

## system-config

A user states what they want, such as "join this Wi-Fi network". The tool knows how
to do it on this machine.

```
command line    terminal UI    graphical and web UIs (spinoffs)
        \            |            /
              settings engine
                     |
      a part for each operating system or desktop
```

- **One description of every setting.** The engine describes each field, its limits
  and its help text. All interfaces draw from that. The prototype builds each page
  by hand in each interface.
- **Portable by design.** Settings never mention systemd, file paths or Linux. The
  Linux part is written now. FreeBSD and others are not started until Linux works
  well. The tool does not depend on the rest of alinux.
- **It owns every setting**, screens, mouse and keyboard included. A spinoff adds
  interfaces, not settings of its own. The window manager is reached through a small
  adapter, so another one needs only another adapter.
- **Two services.** One runs as root for the machine. One runs as each user, for what is
  theirs: screens, mouse, sound, sandboxes. Every interface talks to both as if they
  were one.
- **It reports as well as sets:** what the machine is made of, and each change as it
  happens, whoever made it.
- **Undo.** Each change can be reversed. A network change reverts by itself unless
  the user confirms it.
- **Export and import.** A machine's setup can be saved and applied to another.
  Passwords and keys are left out.
- **Hand edits are respected.** If someone changed a system file directly, the tool
  shows that and asks before replacing it.
- **Safe access.** Only a fixed list of operations runs as root, and each needs
  administrator approval.

First areas: network, users, time, language, disks, power, sound, Bluetooth,
printers, firewall and services. Sound, Bluetooth, removable disks and printers show
only where a desktop or the person has installed what they need. It is also the front for system updates, extra
system software and sandboxes.

Anything outside these areas is added by need. It is not a generic file editor.

## Installer

One engine with a command line and a terminal UI. It works without a network. It
asks for the disk, the user, the language and whether to encrypt, and shows what
will be erased before doing anything. Spinoffs may add a graphical UI. Interfaces
share the approach used by system-config.

While it installs, every interface shows the same steps and one bar, not a log:
Prepare disk; Install OS (Verify + unpack packages, then one part per layer, such
as "Base system (alinux)", "Sandboxes (blinux)", "Desktop (clinux)", then Set up
account and Set up boot); Done. The log stays behind a Details button and opens by
itself when a step fails, which is marked with ×. The engine sends these steps as
JSON lines on `system-install --progress-fd N`: one plan of steps with weights,
then step starts and counts (updater/internal/engine/progress.go). The exit status is the outcome. The shared model is
installer/install/steps.go.

## The clinux desktop

The desktop is designed in the clinux repository. Its direction affects alinux
only through the settings part described above.

- **Window behavior is ours, in Go:** layouts, shortcuts, focus, decorations, shell.
- **It is written from scratch**, straight to the graphics card, with no other compositor
  underneath (the owner, 2026-12-14). The owner's `worldr` project is the example for
  that part. The plan is in clinux, `docs/window-manager.md`.
- **Blur and similar effects are required** (the owner, 2026-12-13).
- A restart of our window manager should not close the user's apps.
- It replaced Hyprland in clinux on 2026-12-15. alinux's system-config still drives
  Hyprland for anyone who installs it on alinux.

## Order of work

| Step | Done when |
|---|---|
| 1. alinux alone | In a VM, with no manual steps: install, update, reject a bad update, go back |
| 2. Settings and installer | A terminal user can set up and run the machine without editing a system file |
| 3. clinux with Hyprland | The owner uses it every day on a real machine |
| 4. Window manager in Go | It replaces Hyprland on that machine |

The app sandbox changes belong to step 3, when desktop apps are first used daily.
Window manager experiments can start earlier but must not delay steps 1 to 3.

Prototype installations are not migrated.
