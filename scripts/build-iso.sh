#!/usr/bin/env bash
# Build the terminal installer image. Needs archiso and user namespaces, not root.
#
#   scripts/build-iso.sh [--arch-date YYYY-MM-DD] [--version V] [--distro FILE [--packages DIR]]
#
# --arch-date uses the Arch Linux archive of that day instead of the current
# mirrors. Tests use it to install an older system and then update it.
# --version is the version of alinux's packages, see scripts/build-packages.gos.
# --distro makes the image of a spinoff, see scripts/build-packages.gos.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# ALINUX_BUILD puts the output elsewhere: a layer or spinoff building on alinux.
build="${ALINUX_BUILD:-$root/build}"
# mkarchiso leaves files owned by the namespace's mapped users.
remove_work() { unshare --user --map-auto --map-root-user -- rm -rf "$build/work"; }
if [[ "$EUID" -ne 0 ]]; then
  date="" distro=() version=()
  while (($#)); do
    case "$1" in
      --arch-date) [[ "${2:-}" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || { echo 'build-iso: --arch-date needs YYYY-MM-DD' >&2; exit 2; }; date="$2" ;;
      --distro|--packages) distro+=("$1" "${2:?}") ;;
      --version) version=("${2:?}") ;;
      *) sed -n '2,9s/^# \{0,1\}//p' "$0" >&2; exit 2 ;;
    esac
    shift 2
  done
  mkdir -p "$build"
  if [[ -n "$date" ]]; then
    printf 'Server = https://archive.archlinux.org/repos/%s/$repo/os/$arch\n' "${date//-//}" >"$build/mirrorlist"
  else
    grep -E '^Server' /etc/pacman.d/mirrorlist >"$build/mirrorlist"
  fi
  "$root/scripts/gos.sh" "$root/scripts/build-packages.gos" "${distro[@]}" "${version[@]}"
  # The offline package set is prepared as root of a private user namespace.
  unshare --user --map-root-user -- "$0" --stage
  remove_work
  rm -rf "$build/out"
  mkarchiso -v -w "$build/work" -o "$build/out" "$build/profile"
  remove_work
  ls -lh "$build/out"
  exit
fi
[[ "${1:-}" == --stage ]] || { echo 'build-iso: run as an ordinary user' >&2; exit 2; }

# A keyring of our own: neither the host's trust nor its files are changed.
rm -rf "$build/gnupg" "$build/keyrings"
mkdir -p "$build/keyrings" "$build/cache"
cp /usr/share/pacman/keyrings/archlinux* "$build/keyring"/system* "$build/keyrings/"
pacman-key --gpgdir "$build/gnupg" --init
pacman-key --gpgdir "$build/gnupg" --populate-from "$build/keyrings" --populate archlinux system
gpgconf --homedir "$build/gnupg" --kill all

# Our packages can be rebuilt under the same version; never use an older build.
rm -f "$build/cache"/system-*
for file in "$build/repository"/*.pkg.tar.zst*; do rm -f "$build/cache/${file##*/}"; done
rm -rf "$build/profile"
cp -a "$root/iso" "$build/profile"
cat >"$build/profile/pacman.conf" <<CONF
[options]
Architecture = x86_64
ParallelDownloads = 8
DisableDownloadTimeout
DisableSandbox
CacheDir = $build/cache
GPGDir = $build/gnupg
SigLevel = Required DatabaseOptional
LocalFileSigLevel = Required
[system]
SigLevel = Required
Server = file://$build/repository
[core]
Include = $build/mirrorlist
[extra]
Include = $build/mirrorlist
CONF
sed 's/#.*//' "$root/packages/live.txt" | awk 'NF { print $1 }' >"$build/profile/packages.x86_64"
install -Dm644 "$build/mirrorlist" "$build/profile/airootfs/usr/share/system-update/mirrorlist"

share="$build/profile/airootfs/usr/share/system-update"
mkdir -p "$share/offline-install/packages" "$share/repository"
cp -a "$build/repository/." "$share/repository/"

plan="$(mktemp -d "$build/plan.XXXXXX")"
trap 'rm -rf "$plan"' EXIT
mkdir -p "$plan/root" "$plan/db/local"
pac=(pacman --config "$build/profile/pacman.conf" --root "$plan/root" --dbpath "$plan/db" --logfile "$plan/log" --noconfirm)
"${pac[@]}" -Sy
# The layer the image installs when no spinoff is given: alinux, or blinux (ALINUX_LAYER).
system="${ALINUX_LAYER:-alinux}"
printf '%s\n' "$system" >"$share/layer"
if [[ -f "$build/distro.json" ]]; then
  system="$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$build/distro.json")"
  install -Dm644 "$build/distro.json" "$share/distro.json"
  # A spinoff's own installer: its packages join the image's, and the first console runs it.
  python3 -I -c '
import json, sys
installer = json.load(open(sys.argv[1])).get("installer")
if installer:
    with open(sys.argv[2], "a") as packages:
        packages.writelines(name + "\n" for name in installer["packages"])
    with open(sys.argv[3], "w") as command:
        command.write(installer["command"] + "\n")
' "$build/distro.json" "$build/profile/packages.x86_64" "$share/installer-command"
fi
# The image carries the name of what it installs: the layer, or the spinoff's.
name="$system"
[[ ! -f "$build/distro.json" ]] || name="$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["name"])' "$build/distro.json")"
[[ "$name" =~ ^[A-Za-z0-9][A-Za-z0-9\ ._+-]*$ ]] || { echo "build-iso: unusual name $name" >&2; exit 1; }
sed -i "s/alinux installer/$name installer/g; s/NAME=\\\\\"alinux\\\\\"/NAME=\\\\\"$name\\\\\"/" \
  "$build/profile/airootfs/etc/pacman.d/hooks/alinux-live-name.hook" "$build/profile/efiboot/loader/entries/01-alinux.conf" \
  "$build/profile/airootfs/etc/motd"
sed -i "s/^iso_name=.*/iso_name=\"$system\"/; s/^iso_application=.*/iso_application=\"$name installer\"/; s/^install_dir=.*/install_dir=\"$system\"/" "$build/profile/profiledef.sh"
# Drivers: the image carries every one any machine may need, and the installer gives
# a machine its own (system-update's hardware.go). Rules come with the packages: the
# image's system-update has alinux's, and a layer's or spinoff's are added here.
rules="$plan/hardware.d"
mkdir -p "$rules" "$build/profile/airootfs/usr/share/system-update/hardware.d"
cp "$root"/updater/hardware.d/*.rules "$rules/"
for file in "$build/repository"/*.pkg.tar.zst; do
  bsdtar -tf "$file" | grep -q '^usr/share/system-update/hardware.d/.*\.rules$' || continue
  [[ "${file##*/}" == system-update-[0-9]* ]] && continue
  bsdtar -xf "$file" -C "$build/profile/airootfs" 'usr/share/system-update/hardware.d/*.rules'
  cp "$build/profile/airootfs/usr/share/system-update/hardware.d"/*.rules "$rules/"
done
# Firmware is found by its owner; these packages hold all of it.
drivers=(linux-firmware wireless-regdb)
mapfile -t -O "${#drivers[@]}" drivers < <(sed 's/#.*//' "$rules"/*.rules | awk '$1 == "cpu" { for (i = 3; i <= NF; i++) print $i } $1 == "pci" { for (i = 4; i <= NF; i++) print $i }' | sort -u)
"${pac[@]}" -Sp --print-format '%l' "$system" "${drivers[@]}" >"$share/offline-install/package-urls.txt"
"${pac[@]}" -Sw "$system" "${drivers[@]}"
python3 -I - "$share/offline-install" "$plan/db/sync" "$build/cache" "$build/repository" <<'PY'
from hashlib import sha256
from pathlib import Path
from urllib.parse import unquote, urlparse
import json, shutil, sys

offline, sync, *sources = map(Path, sys.argv[1:])
hashes = {}
for url in (offline / "package-urls.txt").read_text().splitlines():
    name = Path(unquote(urlparse(url.strip()).path)).name
    for item in (name, name + ".sig"):
        found = next((s / item for s in sources if (s / item).is_file()), None)
        if not found:
            raise SystemExit(f"signed package file is missing: {item}")
        shutil.copy2(found, offline / "packages" / item)
    hashes[name] = sha256((offline / "packages" / name).read_bytes()).hexdigest()
(offline / "archives.json").write_text(json.dumps(hashes, indent=2, sort_keys=True) + "\n")
(offline / "repositories.json").write_text(json.dumps(
    {p.name: sha256(p.read_bytes()).hexdigest() for p in sorted(sync.iterdir())}, indent=2) + "\n")
print(f"Prepared {len(hashes)} signed packages for offline installation")
PY
# The installer resolves a machine's subset with pacman, from this list of them.
repo-add -q "$share/offline-install/packages/offline.db.tar.gz" "$share/offline-install/packages"/*.pkg.tar.zst
