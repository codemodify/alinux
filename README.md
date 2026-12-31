# alinux

alinux is Arch Linux, kept as close to Arch as possible, with its own tools to install
it, update it and change its settings. It is meant for servers, cloud machines and
containers, and it is the base of blinux and clinux.

alinux is part of **Coda Linux**, a family of three distributions. Each one contains the
one before it:

| Distribution | What it is | For | Repository |
|---|---|---|---|
| **alinux** | Arch Linux, with tools to install, update and configure it | servers, cloud machines, containers | this one |
| **blinux** | alinux, made hard to break: two system copies, sandboxed apps, encryption | machines used every day, from the terminal | [blinux](https://github.com/codemodify/blinux) |
| **clinux** | blinux, with a graphical desktop | desktop PCs and laptops | [clinux](https://github.com/codemodify/clinux) |

The tools in this repository serve all three.

> Early version, for developers. It has been tested in virtual machines only. Do not
> install it on a disk whose contents matter.

## Download, install, update

alinux is in **beta**. Get the installer image from the [latest release](https://github.com/codemodify/alinux/releases/latest): download all of its `.zip` parts into one folder and open the `.zip` with 7-Zip, Keka, The Unarchiver or `7z x`. Write the ISO to a USB stick and start the PC from it, with Secure Boot off (beta builds are signed with a development key). It installs from a text installer. x86_64 PCs with UEFI.

If the installer does not work on a PC, its logs are already on the stick: during the beta the installer image adds a partition named CODA-LOGS to the stick, in the room after the image, and keeps every start's logs there in a folder of its own, also when the PC hangs and is switched off. Plug the stick into any computer, copy the folder of that start, and attach it to an [issue](https://github.com/codemodify/alinux/issues). Ctrl+Alt+F2 opens a shell on the installer image.

Installed machines update with `sudo system-update`, then a restart. Updates come from this repository's [update channel](https://github.com/codemodify/alinux/releases/tag/channel) and from Arch.

## What an alinux machine has

- **Disk:** a boot partition (`system-esp`, 512 MiB) and one system partition
  (`system-root`).
- **Updates:** `system-update` updates the system in place with pacman. The kernel that
  ran before is kept, so a machine whose new kernel fails can start the old one once.
- **Settings:** `system-config` changes every setting from the command line, in a
  terminal window or in a web browser.

## Components

Each package below is built from this repository.

| Package | Program | What it does |
|---|---|---|
| `alinux` | | The complete alinux system: depends on everything else alinux installs |
| `system-update` | `system-update` | Updates the system, shows what is installed (`status`), and goes back to the previous kernel or system (`back`) |
| | `system-install` | Installs to a disk, from the command line or a script |
| | `system-convert` | Changes an installed system into the next distribution in place, keeping all files: alinux into blinux or clinux, and blinux into clinux |
| | initcpio hooks | Run at boot: `system-state` starts the right system copy and unlocks the data partition, `system-rootdir` starts a system kept in a folder, and `system-convert` does the offline part of a conversion |
| `system-config` | `system-config` | Shows and changes settings from the command line ([docs/system-config.md](docs/system-config.md)) |
| | `system-configd` | The service behind the settings: as root, it changes the machine's settings and decides who may; per user, it changes that person's own |
| | `system-config-tui` | The settings in a terminal window |
| | `system-config-wui` | The settings in a web browser |
| | `system-firmware` | Lists the firmware the machine can update, finds new versions from LVFS (checking their signatures) and installs them at the next start |
| | `system-fingerprint` | Fingerprint sign-in: finds the reader, keeps each person's fingers and answers the lock screen |
| | `system-wired-auth` | Signs a network cable in to a company network (802.1X) |
| | hardware rules | Name the drivers and firmware packages each kind of hardware needs (`hardware.d/`); updates add them when new hardware appears |
| `system-installer` | `system-install-tui` | The installer, in a terminal. The installer image opens it by itself |
| | `system-first-login` | Finishes an installation for each person at their first login |
| `system-keyring` | | The keys that sign alinux's packages |

Two more tools live here because they serve the build and the tests:

| Tool | What it does |
|---|---|
| `scripts/build-iso.gos` | Builds the installer image of alinux, blinux, clinux or any distribution defined by one file ([distro-format.md](distro-format.md)) |
| `tests/vm` | Starts and drives QEMU virtual machines for the tests |

## Folders

| Folder | Contents |
|---|---|
| `updater/` | `system-update`, `system-convert`, the initcpio hooks and the update services |
| `system-config/` | `system-config` and its programs, and the hardware rules |
| `installer/` | `system-install` and `system-install-tui` |
| `packages/` | The Arch packages in the system and on the installer image |
| `packaging/` | The PKGBUILD that turns this repository into the packages above |
| `iso/` | The installer image's files |
| `scripts/` | The image build and the VM tests, in Go Script |
| `tests/vm/` | The VM helper the tests use |
| `docs/` | Notes on `system-config` and on disk limits |

The design, and where it stands, is in [design.md](design.md).

## Build and test

You need an Arch machine with `archiso` and Go. Nothing runs as root.

```sh
(cd updater && go vet ./... && go test -race ./...)
(cd system-config && go vet ./... && go test -race ./...)
(cd installer && go vet ./... && go test -race ./...)

scripts/gos.sh scripts/build-iso.gos       # writes build/out/*.iso, from today's Arch
```

`system-config` and `installer` use goframework from a local checkout: `$GOFRAMEWORK`,
or `~/go/src/goframework.io`. `scripts/build-packages.gos` writes the `go.work` files for
it.

The VM tests are written in Go Script (`*.gos`). Run them with
[gos](https://github.com/codemodify/gos) (85adf96 or later). They install an older Arch
and update it, so they build images from a past date:

```sh
# alinux: install, then update in place (a 4G VM)
scripts/gos.sh scripts/build-iso.gos --arch-date 2026-11-22
scripts/qemu-simple-e2e.gos --iso build/out/alinux-*.iso --out build/simple --update-date 2026-12-12

# blinux's two system copies, with a blinux image built in ../blinux (an 8G VM;
# give the command at least 10G); --encrypt --harden adds the hard cases
scripts/qemu-generation-e2e.gos --iso ../blinux/build/out/blinux-*.iso --out build/e2e \
  --layer ../blinux --system-date 2026-11-22 --update-date 2026-12-12

# settings, from the command line and the window, with either image
scripts/qemu-settings-e2e.gos --iso build/out/*.iso --out build/settings

# changing a system into the next one in place
scripts/qemu-convert-e2e.gos --iso ALINUX_ISO --to BLINUX_ISO --out build/convert
scripts/qemu-layer-e2e.gos --iso BLINUX_ISO --to CLINUX_ISO --out build/layer
```

## Signing

The build signs packages with a development key that it creates in `.dev-key`. That
folder is never committed. The beta releases are signed with it; releases after the beta
will be signed with release keys that are published with them. To sign with a
release key, point `ALINUX_SIGNING_HOME` at its GnuPG folder; the build never creates a
key there. Machines follow an update channel when the distribution's file names one
(`source`).

## Releases

```sh
scripts/gos.sh scripts/release.gos [--layer blinux] VERSION CHANNEL_URL
```

makes `build/release/VERSION` (blinux's in blinux's folder): the update channel, to be
published at CHANNEL_URL, the installer image, whose machines follow that channel, and
signed checksums. clinux has its own release script.

## License

[The Free License](license).
