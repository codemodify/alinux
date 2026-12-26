# evacuate: the end of an ext4 root emptied online

A prototype for changing alinux into blinux's layout in place (the owner, 2026-12-26:
prove it in a VM first). It empties the end of the mounted root, so that the shrink that
follows, from the installer image, has nothing to move. `scripts/qemu-convert-proto.gos`
builds the whole change around it.

    CGO_ENABLED=0 go build -o /tmp/evacuate .
    evacuate -dev /dev/vda2 -mnt / -size 22G [-dry] [-offline]

- **Data:** blocks past the end are moved with ext4's own atomic move
  (`EXT4_IOC_MOVE_EXT`). Free space past the end is taken first (`.evacuate/fence`), and
  taken again before each pass, so that nothing new lands there.
- **Inodes:** a file, link, device or folder whose inode lies past the end gets a new
  one before it: a copy renamed over it; a folder by a new folder its entries are
  renamed into. A new inode is checked before any data is copied into it; one past the
  end is kept aside (`.evacuate/hold`). Files with several names are given every name
  through a small journal (`.evacuate/link-*`).
- **Folder times** are kept in `.evacuate/times` while a folder is changed, and put back
  after a power cut by the next run.
- **Online,** what a running program holds (its sockets, a file it has open or mapped,
  such as udev's `hwdb.bin`) stays; `-offline`, run from the installer image, moves it.
- It **refuses, changing nothing,** a size the data does not fit in with 2% to spare.

## What was checked (2026-12-26, in QEMU)

- A 24 GiB test file system, 70% full, with about 50 000 inodes past a 20 GiB end, of
  every kind (folders, links, pipes, devices, set-id, attributes, holes, hard links):
  every file's checksum, and every name, mode, owner, time, link and attribute the
  same afterwards; fsck clean; `resize2fs` moved no inode.
- Power cuts at 10, 30, 60, 120 and 600 seconds into the inode passes, then the tool
  run again: the same checks, all passed. An earlier version lost one folder's times
  per cut; the times journal fixed that.
- A file system too full for the size: refused at once.
- `scripts/qemu-convert-proto.gos`: alinux installed, emptied online while it ran, two
  inodes udev held moved offline, shrunk with no inode moved, system-a and system-b
  made, the old alinux started from /alinux-old; 31 855 system files and 22 341 of the
  person's files match.

## What is left

- On a nearly full disk, new inodes land past the end often and each try costs a
  placeholder; it converges, but slowly (28 minutes at 77% before the fence was taken
  again each pass). A bigger margin than 2% may be the honest answer.
- It is a prototype: amd64 only (renameat2's number), no progress report, no tests of
  its own beyond the VM runs above.
