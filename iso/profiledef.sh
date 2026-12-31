#!/usr/bin/env bash
# shellcheck disable=SC2034
iso_name="alinux"
iso_label="ALINUX_$(date --date="@${SOURCE_DATE_EPOCH:-$(date +%s)}" +%Y%m)"
iso_publisher="alinux <https://github.com/codemodify/alinux>"
iso_application="alinux installer"
iso_version="$(date --date="@${SOURCE_DATE_EPOCH:-$(date +%s)}" +%Y.%m.%d)"
install_dir="alinux"
buildmodes=('iso')
bootmodes=('uefi.systemd-boot')
pacman_conf="pacman.conf"
airootfs_image_type="squashfs"
# The image is mostly packages that are already compressed.
airootfs_image_tool_options=('-comp' 'zstd' '-b' '1M')
file_permissions=(
  ["/usr/local/bin/system-install-logs"]="0:0:755"
)
