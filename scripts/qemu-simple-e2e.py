#!/usr/bin/env python3
"""alinux's layout in a virtual machine: installed from an image of an older Arch day,
then updated in place to a later day with another kernel, started on it, and taken
back once to the kernel before, which must still find its modules.

  scripts/build-iso.sh --arch-date 2026-11-01
  scripts/qemu-simple-e2e.py --iso build/out/alinux-*.iso --out build/simple \\
      --update-date 2026-12-10

The two-copy layout (blinux and its spinoffs) has its own test, qemu-generation-e2e.py,
run with a blinux image. Needs KVM; one VM, 4 GiB of memory.
"""
from __future__ import annotations

import argparse
import datetime
import importlib.util
import json
import secrets
import shlex
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location("system_qemu_fixture", ROOT / "scripts/qemu-test.py")
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)


class Test:
    def __init__(self, args):
        self.args, self.out = args, args.out
        self.vm = fixture.VM(args.out)
        self.password = secrets.token_urlsafe(18)

    def note(self, text):
        print("alinux-simple-e2e:", text, flush=True)

    def guest(self, script, timeout=120, data=None):
        code, out, err = self.vm.execute(["/bin/bash", "-c", script], data=data, timeout=timeout)
        if code:
            raise AssertionError(f"{script!r} failed ({code}): {(out + err).decode(errors='replace')[-4000:]}")
        return out.decode()

    def logged(self, script, name, timeout, data=None):
        try:
            return self.guest(f"({script}) >/tmp/{name} 2>&1", timeout, data)
        finally:
            try:
                self.vm.download(f"/tmp/{name}", str(self.out / name))
            except (OSError, RuntimeError):
                pass

    def status(self):
        return json.loads(self.guest("system-update status --json"))

    def restart(self):
        self.vm.stop()
        self.vm.start()
        self.vm.wait(self.args.boot_timeout)

    def run(self):
        self.note("start the installer image")
        self.vm.create(str(self.args.iso), "32G", "4G", 4)  # makes the output folder
        self.vm.wait(self.args.boot_timeout)

        self.note("install: a start-up partition and one root")
        self.logged(f"system-install --disk /dev/vda --user {self.args.user} --yes --password-stdin", "install.log",
                    self.args.install_timeout, (self.password + "\n").encode())
        self.restart()
        labels = self.guest("lsblk -n -r -o PARTLABEL /dev/vda").split()
        assert labels == ["system-esp", "system-root"], f"partitions: {labels}"
        assert self.guest("findmnt -n -o SOURCE /").strip().endswith("vda2"), "the root is not the second partition"
        first = self.status()
        assert first["running"] and "previous" not in first and "next" not in first, first
        before = first["running"]["kernel"]
        drivers = self.guest("cat /etc/system-update.d/hardware.txt")
        assert "ucode" in drivers, f"no microcode for this machine's processor: {drivers}"
        assert "linux-firmware " not in self.guest("pacman -Qq | tr '\\n' ' '"), "every firmware was installed"
        self.guest(f"passwd -S {self.args.user} | grep -q ' P '")

        self.note(f"update in place to Arch of {self.args.update_date}")
        mirror = "Server = https://archive.archlinux.org/repos/" + self.args.update_date.strftime("%Y/%m/%d") + "/$repo/os/$arch"
        self.guest(f"echo {shlex.quote(mirror)} >/etc/pacman.d/mirrorlist")
        self.logged("system-update --yes", "update.log", self.args.update_timeout)
        waiting = self.status()
        assert waiting.get("next") and waiting["next"]["kernel"] != before, \
            f"no new kernel; choose dates on both sides of a kernel update: {waiting}"
        after = waiting["next"]["kernel"]
        self.restart()
        updated = self.status()
        assert updated["running"]["kernel"] == after and updated["previous"]["kernel"] == before, updated
        self.guest(f"test -d /usr/lib/modules/{before}/kernel && test -f /boot/EFI/Linux/alinux-previous.efi")

        self.note("back, once, to the kernel before")
        self.logged("system-update back --yes", "back.log", 120)
        self.restart()
        back = self.status()
        assert back["running"]["kernel"] == before, back
        # Its modules are where it looks for them.
        self.guest("modprobe dummy && lsmod | grep -q '^dummy '")

        self.note("the next start is the new kernel again")
        self.restart()
        assert self.status()["running"]["kernel"] == after
        self.note("passed")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--iso", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True, help="a new folder")
    parser.add_argument("--update-date", type=datetime.date.fromisoformat, required=True,
                        help="a later Arch archive day, with another kernel than the image's")
    parser.add_argument("--user", default="alinux-test")
    parser.add_argument("--boot-timeout", type=int, default=420)
    parser.add_argument("--install-timeout", type=int, default=3600)
    parser.add_argument("--update-timeout", type=int, default=3600)
    parser.add_argument("--keep", action="store_true", help="leave the VM running, also after a failure")
    args = parser.parse_args()
    test = Test(args)
    try:
        test.run()
    finally:
        if not args.keep:
            test.vm.stop()


if __name__ == "__main__":
    main()
