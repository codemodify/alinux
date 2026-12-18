# Start the installer on the first console. Quitting it leaves a shell. A spinoff may
# have its own; if that one cannot start, the terminal installer is used.
if [[ "$(tty)" == /dev/tty1 && -z "${ALINUX_INSTALLER_SHOWN:-}" ]]; then
  export ALINUX_INSTALLER_SHOWN=1
  own=""
  [[ -r /usr/share/system-update/installer-command ]] && read -r own </usr/share/system-update/installer-command
  if [[ -z "$own" ]] || ! "$own"; then
    [[ -n "$own" ]] && printf '%s\n' "The installer $own did not work; this is the one in text."
    system-install-tui
  fi
fi
