# alinux

Arch Linux, as close to it as possible, with the few tools that make it easy to
install and keep: a settings tool, an update tool and an installer. For servers, cloud
machines, containers, and as the base of the other layers.

| Layer | Adds | Repository |
|---|---|---|
| alinux | `system-config`, `system-update`, `system-installer` | this one |
| blinux | sandboxes, two system copies checked in a VM, encryption, Secure Boot, hibernation, Go | [blinux](https://github.com/codemodify/blinux) |
| clinux | the desktop, Terminal, App Katalog | [clinux](https://github.com/codemodify/clinux) |

The tools here serve every layer. Each partition and folder they manage carries the
tool's name. alinux's disk is Arch's: a start-up partition (`system-esp`, 512 MiB) and one
root (`system-root`). Updates change it in place with pacman, and the kernel that ran
before stays, to start once with `system-update back` if the new one fails. blinux's disk
has two system copies and a data partition (`system-a`, `system-b`, `system-data`).

This is an early version for its developers. Do not install it on a disk whose
contents matter. The design and its state are in [design.md](design.md).

## Commands

| Command | Purpose |
|---|---|
| `system-config` | Show and change settings, see [docs/system-config.md](docs/system-config.md) |
| `system-config-tui` | The same in a window |
| `system-install-tui` | Install to a disk. The installer image opens it by itself |
| `system-install` | Install to a disk from the command line or a script |
| `sudo system-update` | Update. alinux: in place, with pacman. blinux: prepare a new system copy for the next restart |
| `sudo system-update back` | alinux: start the previous kernel once. blinux: return to the previous system |
| `system-update status` | Show the kernels or systems on this machine |
| `sudo system-firmware list` | Show the firmware UEFI can update. Updates from the makers (LVFS) come once goframework can check their signatures (R999, R1000) |
| `system-wired-auth@CARD` | Sign a cable card in to a company network (802.1X); Settings, Network starts it |

Extra Arch packages, such as drivers, are added with
`system-config do updates add name=PACKAGE`. The next update builds them into the new system.

## Layout

| Folder | Contents |
|---|---|
| `updater/` | Install, update and boot selection |
| `system-config/` | Settings: the engine, the Linux part, command line and window |
| `installer/` | The installer window and command |
| `packages/` | Arch packages in the system and on the installer image |
| `packaging/` | How alinux's own software becomes pacman packages |
| `iso/` | The installer image |
| `scripts/` | Builds and VM tests |

## Build and test

Needs an Arch machine with `archiso` and Go. Nothing runs as root.

```sh
(cd updater && go vet ./... && go test -race ./...)
(cd system-config && go vet ./... && go test -race ./...)
(cd installer && go vet ./... && go test -race ./...)

scripts/gos.sh scripts/build-iso.gos       # build/out/*.iso, from current Arch
```

The VM tests install an older Arch and update it, so their images use a past date.
They are written in Go Script (`*.gos`): run them with [gos](https://github.com/codemodify/gos)
at 85adf96 or later, which imports the machine helper, tests/vm, from this folder.
alinux's own layout, in a 4G machine:

```sh
scripts/gos.sh scripts/build-iso.gos --arch-date 2026-11-22
scripts/qemu-simple-e2e.gos --iso build/out/alinux-*.iso --out build/simple --update-date 2026-12-12
```

The two-copy layout, with a blinux image (`scripts/gos.sh ../blinux/scripts/build-iso.gos --arch-date
2026-11-22`, output in blinux's build/out). Its machine takes 8G of memory (the update is checked
in a container, not a machine): give the command at least 10G. `--encrypt --harden` adds the hard cases.

```sh
scripts/qemu-generation-e2e.gos --iso ../blinux/build/out/blinux-*.iso --out build/e2e \
  --layer ../blinux --system-date 2026-11-22 --update-date 2026-12-12
```

`--layer` names the layer that built the image: the test builds the update's packages with
its scripts/build-packages, so the update keeps that layer's own packages.

The settings test installs through the installer window, then changes settings from the
command line and the window. It works with either image:

```sh
scripts/qemu-settings-e2e.gos --iso build/out/*.iso --out build/settings
```

`system-config` and `installer` use goframework from a local checkout:
`$GOFRAMEWORK`, or `~/go/src/goframework.io`. `scripts/build-packages.gos` writes the
`go.work` files for it.

A distribution built on alinux or blinux is one file, see [distro-format.md](distro-format.md).
`scripts/build-iso.gos` and both VM tests accept it with `--distro`.

The build signs packages with a development key that it creates in `.dev-key`. That
folder is never committed, and the key is not meant for public releases.
`ALINUX_SIGNING_HOME` names the GnuPG folder of another key, a release key, which
the build then signs with; it never creates one there. Machines follow an update channel
when the definition file names one (`source`).
