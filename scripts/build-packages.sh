#!/usr/bin/env bash
# Build alinux's signed packages into a pacman repository folder.
#
#   scripts/build-packages.sh [--distro FILE] [--packages DIR]... [VERSION]
#   scripts/build-packages.sh --print-key
#
# --distro adds a spinoff: FILE is its definition, see distro-format.md. Each --packages
# DIR holds packages built elsewhere that join the repository: a spinoff's own, or the
# blinux layer's. Output: build/repository, signed with the key in the GnuPG
# folder ALINUX_SIGNING_HOME. Without it, the first run creates a development key in
# .dev-key, which is never committed; it is not a key for public releases. A definition
# with an update channel must name the key that signs. --print-key prints that key's
# fingerprint.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
distro="" own=() print_key=""
while [[ "${1:-}" == --* ]]; do
  case "$1" in
    --print-key) print_key=1; shift ;;
    --distro) distro="$(realpath -e "${2:?}")"; shift 2 ;;
    --packages) own+=("$(realpath -e "${2:?}")"); shift 2 ;;
    *) echo "build-packages: unknown option $1" >&2; exit 2 ;;
  esac
done
version="${1:-0.1.$(git -C "$root" rev-list --count HEAD)}"
[[ "$version" =~ ^[0-9][0-9.]*$ ]] || { echo "build-packages: invalid version $version" >&2; exit 2; }
# ALINUX_BUILD puts the output elsewhere: a layer or spinoff building on alinux.
build="${ALINUX_BUILD:-$root/build}"
export GNUPGHOME="${ALINUX_SIGNING_HOME:-$root/.dev-key}"
if [[ -z "${ALINUX_SIGNING_HOME:-}" && ! -d "$GNUPGHOME" ]]; then
  install -dm700 "$GNUPGHOME"
  gpg --batch --quiet --passphrase '' --quick-generate-key 'alinux development packages' ed25519 sign never
fi
key="$(gpg --batch --list-secret-keys --with-colons | awk -F: '$1 == "fpr" { print $10; exit }')"
[[ -n "$key" ]] || { echo "build-packages: no signing key in $GNUPGHOME" >&2; exit 1; }
if [[ -n "$print_key" ]]; then
  echo "$key"
  exit
fi
if [[ -n "$distro" ]]; then
  signs="$(python3 -I -c 'import json, sys; print((json.load(open(sys.argv[1])).get("source") or {}).get("key", ""))' "$distro")"
  [[ -z "$signs" || "$signs" == "$key" ]] || { echo "build-packages: the update channel names the key $signs, but $key signs" >&2; exit 1; }
fi

mkdir -p "$build/keyring" "$build/repository"
gpg --batch --yes --output "$build/keyring/system.gpg" --export "$key"
printf '%s:4:\n' "$key" >"$build/keyring/system-trusted"

# The settings and installer programs build against the local goframework until the
# version they need is published.
framework="${GOFRAMEWORK:-$HOME/go/src/goframework.io}"
for module in system-config installer; do
  python3 "$framework/tools/app-workspace.py" "$root/$module" >/dev/null
done
(cd "$root/installer" && go work use ../system-config)

work="$(mktemp -d "$build/makepkg.XXXXXX")"
trap 'rm -rf "$work"; gpgconf --kill all 2>/dev/null || true' EXIT
cp "$root/packaging/PKGBUILD" "$root/packaging/system-keyring.install" "$work/"
mkdir "$work/out"
(cd "$work" && ALINUX_SOURCE="$root" ALINUX_VERSION="$version" ALINUX_KEYRING="$build/keyring" \
  PKGDEST="$work/out" SRCDEST="$work" BUILDDIR="$work/tmp" PACKAGER='alinux development' PKGEXT=.pkg.tar.zst \
  makepkg --nodeps --sign --key "$key" --noconfirm)


# Packages built elsewhere: a spinoff's own, or the blinux layer's.
for dir in "${own[@]}"; do
  for file in "$dir"/*.pkg.tar.zst; do
    name="$(pacman -Qqp "$file")"
    # A name that Arch or alinux uses would be a different package on each machine.
    if compgen -G "$work/out/$name-[0-9]*" >/dev/null || pacman -Si "$name" >/dev/null 2>&1; then
      echo "build-packages: the package $name exists already" >&2; exit 1
    fi
    cp "$file" "$work/out/"
    gpg --batch --yes --local-user "$key" --detach-sign "$work/out/$(basename "$file")"
  done
done

# A spinoff is one more package: its definition, and dependencies on everything in it.
rm -f "$build/distro.json"
if [[ -n "$distro" ]]; then
  # The check also fills in what the definition leaves out.
  (cd "$root/updater" && CGO_ENABLED=0 GOWORK=off go run ./cmd/system-update internal-distro "$distro") >"$build/distro.json"
  mkdir "$work/distro"
  cp "$root/packaging/distro/PKGBUILD" "$work/distro/"
  (cd "$work/distro" && DISTRO_FILE="$build/distro.json" ALINUX_VERSION="$version" PKGDEST="$work/out" SRCDEST="$work" \
    BUILDDIR="$work/tmp-distro" PACKAGER='alinux development' PKGEXT=.pkg.tar.zst \
    makepkg --nodeps --sign --key "$key" --noconfirm)
fi

# Only the newest set is offered. Machines keep the previous packages themselves.
rm -f "$build/repository"/*
mv "$work/out"/* "$build/repository/"
(cd "$build/repository" && repo-add --quiet --sign --key "$key" system.db.tar.gz ./*.pkg.tar.zst)
printf 'alinux packages %s: %s\n' "$version" "$build/repository"
