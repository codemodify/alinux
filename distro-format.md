# Spinoff definition file

See [design.md](design.md). `tests/distro/` is a small example.

```sh
scripts/gos.sh scripts/build-iso.gos --distro distro.json --packages DIR # DIR: the spinoff's built packages
```

The build makes one more package, named after `id`. It holds this file and depends on
its `parent` layer and on `packages`. An installed system is that package with all it depends on,
so an update also brings a changed definition.

A spinoff keeps one `distro.json` at the root of its repository. system-update uses it to
build the installer image and to update installed machines.

```json
{
  "format": 1,
  "id": "clinux",
  "name": "clinux",
  "parent": "blinux",
  "summary": "Desktop",
  "packages": ["clinux-desktop"],
  "start": "graphical",
  "disk": { "system_gib": 6 },
  "defaults": { "hostname": "clinux", "language": "en_US.UTF-8" }
}
```

| Field | Required | Meaning |
|---|---|---|
| `format` | Yes | Version of this format. Currently 1. |
| `id` | Yes | Lowercase letters, digits and hyphens |
| `name` | Yes | Name shown to users |
| `parent` | No | The layer the spinoff is made on: `alinux` (default) or `blinux`. Its package is a dependency, and `/etc/os-release` names it in `ID_LIKE`. |
| `summary` | No | What the spinoff adds, in a few words, such as `Desktop`. The installer's progress names the spinoff's part with it: "Desktop (clinux)". Without it, the part is named by the `id`. |
| `packages` | Yes | Packages added to the parent layer's. May be empty. |
| `source.url` | With `source` | The update channel: the http or https address of the signed repository that `scripts/build-packages.gos` makes (its `build/repository`, published as it is). Updates take the layers' and the spinoff's packages from there. Without `source`, they take them from the copy the installer left on the machine. |
| `source.key` | With `source` | Fingerprint of the key that signs the channel (`scripts/build-packages.gos --print-key`). The build refuses another. |
| `source.secure_boot` | No | Certificate, in PEM, of the key that signs the installer image for Secure Boot (`system-update secure-boot release-key DIR NAME` prints it; `scripts/build-iso.gos` signs with the key that `ALINUX_SECURE_BOOT_KEY` names). Installation enrolls it beside the machine's own keys and Microsoft's; an update adds it to firmware that already holds the machine's keys. The distribution's signed images then start on its machines with Secure Boot on. |
| `start` | No | `terminal` (default) or `graphical` |
| `installer.packages` | With `installer` | Packages the spinoff's own installer needs on the installer image. Machines do not get them. |
| `installer.command` | With `installer` | Program the image's first console runs in place of the terminal installer: a name, or a path in `/usr/bin` or `/usr/lib`. If it fails, the terminal installer starts. |
| `disk.system_gib` | No | Size of each system copy, 4 to 200 GiB. Default 4. The disk needs both copies, 512 MiB to start from and 5 GiB of data. |
| `defaults` | No | Starting values for a new installation: `hostname`, `language`, and the first `user` and `password` that the installer's form starts with (the person may change them). The language is one that blinux builds into every system: for now only `en_US.UTF-8`, besides `C.UTF-8`. Updates never reapply them. |

Rules:

- An unknown field is an error.
- A spinoff's own package cannot have the name of an Arch or layer package.
- A spinoff cannot remove a layer's package.
- The file holds no scripts and no secrets.
- An own installer asks what `system-install` needs and runs it. A Go one can share
  `installer/install` with the terminal installer: the questions, their checks, and the
  machine they are carried out on.

A spinoff's packages may also provide:

| Path | Purpose |
|---|---|
| `/usr/lib/system-update/health.d/` | Extra checks for a new system, such as "the desktop started" |
| `/usr/lib/system-config/settings.d/` | Desktop settings for system-config |
| `/usr/share/system-sandbox/apps.d/` | Access profiles for apps |

The smallest valid file:

```json
{ "format": 1, "id": "testdistro", "name": "Test Distro", "packages": [] }
```
