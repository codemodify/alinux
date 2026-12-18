#!/usr/bin/env bash
# Runs Go Script (gos), which the build and test scripts are written in:
#
#   scripts/gos.sh scripts/build-packages.gos [OPTIONS]
#
# gos is built into build/tools from the commit below, and built again when it moves.
# blinux ships the same commit. GOS is the gos folder, by default next to this
# repository. Bash, because it makes gos.
set -euo pipefail
# This commit was tested: it imports local modules, which the tests use. Move it on
# deliberately, and test again.
gos_commit=85adf96
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tools="$root/build/tools"
if [[ ! -x "$tools/gos" || "$(cat "$tools/gos.commit" 2>/dev/null)" != "$gos_commit" ]]; then
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  git -C "$(realpath "${GOS:-$root/../gos}")" archive "$gos_commit" | tar -x -C "$work"
  mkdir -p "$tools"
  (cd "$work" && GOWORK=off CGO_ENABLED=0 GOPROXY=off go build -o "$tools/gos.new" .)
  mv "$tools/gos.new" "$tools/gos"
  echo "$gos_commit" >"$tools/gos.commit"
fi
exec "$tools/gos" "$@"
