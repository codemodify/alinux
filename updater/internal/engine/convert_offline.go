package engine

// The restart's part of system-convert. The one-time start-up image runs it, from
// memory, with nothing mounted from the disk: each step is written to the journal
// when it is done, and each can run again after a power cut. Three failed tries
// undo the change, back to the alinux the machine had.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/codemodify/alinux/updater/internal/evacuate"
)

// The steps forward, in order. Before "shrink" the disk is as alinux left it.
var offlineSteps = []string{"evacuate", "shrink", "partitions", "format", "system", "folders", "data", "start"}

// The steps back. Each looks at the disk and does only what is needed.
var undoSteps = []string{"data", "folders", "partitions", "grow", "start"}

// The new system's folders on the data partition, moved there by the "data" step.
var convertedData = []string{"state", "update", "cache", "repository", "secure-boot"}

// Kept at the top of the data partition when alinux's folders move.
var convertKept = []string{"home", "srv", "lost+found", oldFolder, strings.TrimPrefix(convertDir, "/")}

const convertMount = "/run/system-convert/data"

func stepIndex(steps []string, step string) int { return slices.Index(steps, step) }

func convertOffline() error {
	if err := offlineMounts(); err != nil {
		return err
	}
	if exists(layerJournal) {
		return layerOffline()
	}
	c, err := readConversion()
	if err != nil {
		// Nothing to go on: start what the machine had.
		fmt.Fprintln(os.Stderr, "system-convert: the journal is unreadable:", err)
		return rescueDefault()
	}
	switch c.Phase {
	case "prepared", "offline":
		return c.forward()
	case "undo":
		return c.backward()
	default:
		// Chosen in the menu by hand, or a step after this one did not finish.
		return c.defaultFor()
	}
}

func (c *conversion) forward() error {
	c.Phase = "offline"
	c.Attempts++
	if err := c.save(); err != nil {
		return err
	}
	if c.Attempts > 3 {
		return c.giveUp(fmt.Errorf("the change failed three times: %s", c.Error))
	}
	d, err := c.devices()
	if err != nil {
		return c.retry("the disk", err)
	}
	for _, step := range offlineSteps {
		if stepIndex(offlineSteps, c.Step) >= stepIndex(offlineSteps, step) {
			continue
		}
		fmt.Printf("system-convert: %s\n", step)
		if err = c.offlineStep(step, d); err != nil {
			if step == "evacuate" {
				// The disk is as alinux left it: start alinux again.
				return c.giveUp(fmt.Errorf("%s: %w", step, err))
			}
			return c.retry(step, err)
		}
		c.Step = step
		if step == "start" {
			c.Phase, c.Attempts = "trial", 0
		}
		if err = c.save(); err != nil {
			return err
		}
	}
	fmt.Printf("system-convert: %s starts now, on trial\n", c.Name)
	return nil
}

// retry records a failure: the next start runs the step again.
func (c *conversion) retry(step string, err error) error {
	c.Error = step + ": " + err.Error()
	_ = c.save()
	return fmt.Errorf("%s (try %d of 3)", c.Error, c.Attempts)
}

// giveUp undoes the change, or, before anything changed, starts alinux again.
func (c *conversion) giveUp(cause error) error {
	c.Error = cause.Error()
	if c.Step == "" || c.Step == "evacuate" {
		c.Phase = "failed"
		if err := c.save(); err != nil {
			return err
		}
		return c.defaultFor()
	}
	c.Phase, c.Attempts, c.Reason = "undo", 0, c.Error
	if err := c.save(); err != nil {
		return err
	}
	return c.backward()
}

// devices are this conversion's disk and partitions, as the kernel names them now.
type convertDevices struct{ disk, root, a, b string }

func (c *conversion) devices() (convertDevices, error) {
	var d convertDevices
	esp, err := partitionNamed("system-esp")
	if err != nil {
		return d, err
	}
	d.disk, err = parentDisk(esp)
	if err != nil {
		return d, err
	}
	if id, err := diskGUID(d.disk); err != nil || !strings.EqualFold(id, c.DiskUUID) {
		return d, fmt.Errorf("the disk %s is not the one the change was planned for", d.disk)
	}
	d.root, err = partitionNumber(d.disk, c.RootNumber)
	if err != nil {
		return d, err
	}
	if id, err := partitionGUID(d.disk, c.RootNumber); err != nil || !strings.EqualFold(id, c.Root) {
		return d, errors.New("the root partition is not the one the change was planned for")
	}
	d.a, _ = partitionNumber(d.disk, c.SlotANumber)
	d.b, _ = partitionNumber(d.disk, c.SlotBNumber)
	return d, nil
}

func (c *conversion) offlineStep(step string, d convertDevices) error {
	switch step {
	case "evacuate":
		if err := fsck(d.root); err != nil {
			return err
		}
		return withMounted(d.root, func(top string) error {
			// What running programs held is moved now; nothing else runs.
			if _, err := evacuate.Run(evacuate.Options{Dev: d.root, Mount: top, Keep: c.KeepBytes, Offline: true, Log: io.Discard}); err != nil {
				return err
			}
			left, err := evacuate.Run(evacuate.Options{Dev: d.root, Mount: top, Keep: c.KeepBytes, Dry: true, Log: io.Discard})
			if err != nil {
				return err
			}
			if !left.Empty() {
				return fmt.Errorf("%d files are still past the end", left.Files+left.Inodes+left.Folders)
			}
			return os.RemoveAll(filepath.Join(top, ".evacuate"))
		})
	case "shrink":
		if err := fsck(d.root); err != nil {
			return err
		}
		return run("resize2fs", "-p", d.root, strconv.FormatUint(c.KeepBytes>>10, 10)+"K")
	case "partitions":
		keep := c.KeepBytes / 512
		if size, err := sysInt("/sys/class/block/" + filepath.Base(d.root) + "/size"); err != nil {
			return err
		} else if uint64(size) != keep {
			n := strconv.Itoa(c.RootNumber)
			if err = run("sgdisk", "-d", n, "-n", fmt.Sprintf("%s:%d:%d", n, c.RootStart, c.RootStart+keep-1), "-u", n+":"+c.Root, "-t", n+":8300", "-c", n+":system-data", d.disk); err != nil {
				return err
			}
		}
		start := c.RootStart + keep
		slot := c.SlotBytes / 512
		for i, p := range []struct {
			n          int
			uuid, name string
		}{{c.SlotANumber, c.SlotA, "system-a"}, {c.SlotBNumber, c.SlotB, "system-b"}} {
			first := start + uint64(i)*slot
			if id, _ := partitionGUID(d.disk, p.n); strings.EqualFold(id, p.uuid) {
				continue
			}
			n := strconv.Itoa(p.n)
			if err := run("sgdisk", "-n", fmt.Sprintf("%s:%d:%d", n, first, first+slot-1), "-u", n+":"+p.uuid, "-t", n+":8300", "-c", n+":"+p.name, d.disk); err != nil {
				return err
			}
		}
		return rereadPartitions(d.disk)
	case "format":
		// The data partition keeps per-sandbox disk limits, as a new one has.
		return run("tune2fs", "-L", "system-data", "-O", "quota,project", "-Q", "prjquota", d.root)
	case "system":
		d.a, _ = partitionNumber(d.disk, c.SlotANumber)
		d.b, _ = partitionNumber(d.disk, c.SlotBNumber)
		return withMounted(d.root, func(top string) error {
			if d.a == "" || d.b == "" {
				return errors.New("the system partitions are not there")
			}
			if err := writeImage(filepath.Join(top, convertDir, "system-a.img"), d.a, c.ImageHash); err != nil {
				return err
			}
			return run("mkfs.ext4", "-q", "-F", "-L", "system-b", d.b)
		})
	case "folders":
		return withMounted(d.root, func(top string) error {
			old := filepath.Join(top, oldFolder)
			if err := os.MkdirAll(old, 0755); err != nil {
				return err
			}
			entries, err := os.ReadDir(top)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if slices.Contains(convertKept, e.Name()) || e.Name() == ".evacuate" {
					continue
				}
				if err = os.Rename(filepath.Join(top, e.Name()), filepath.Join(old, e.Name())); err != nil {
					return err
				}
			}
			// The old alinux's start-up image mounts these there. alinux may have a
			// /system-data of its own (its package repository): then it is the mount point.
			if !exists(filepath.Join(old, "system-data")) && !c.DataPlaceholder {
				c.DataPlaceholder = true
				if err = c.save(); err != nil {
					return err
				}
			}
			for _, p := range []string{"home", "srv", "system-data"} {
				if err = os.MkdirAll(filepath.Join(old, p), 0755); err != nil {
					return err
				}
			}
			return syncDir(top)
		})
	case "data":
		return withMounted(d.root, func(top string) error {
			from := filepath.Join(top, convertDir, "data")
			for _, name := range convertedData {
				src := filepath.Join(from, name)
				if !exists(src) {
					continue
				}
				if err := os.Rename(src, filepath.Join(top, name)); err != nil {
					return err
				}
			}
			return syncDir(top)
		})
	case "start":
		// alinux's own start-up images would start a system that is no longer there.
		before := filepath.Join("/boot/EFI", "alinux-before")
		if err := os.MkdirAll(before, 0755); err != nil {
			return err
		}
		uki, _ := filepath.Glob("/boot/EFI/Linux/*.efi")
		for _, f := range uki {
			if err := os.Rename(f, filepath.Join(before, filepath.Base(f))); err != nil {
				return err
			}
		}
		// The new system starts once; if it does not pass, the old alinux does.
		if err := writeLoaderDefault(oldEntry); err != nil {
			return err
		}
		_ = removeLoaderEntryVariable("Default")
		return writeLoaderEntryVariable("OneShot", entryID(c.Deployment))
	}
	return fmt.Errorf("unknown step %s", step)
}

// backward undoes the change, step by step, back to the alinux the machine had.
func (c *conversion) backward() error {
	c.Attempts++
	if err := c.save(); err != nil {
		return err
	}
	if c.Attempts > 3 {
		// Something stops even the way back. The old alinux still starts from its
		// folder, if the folders moved; the person and the journal say what happened.
		c.Phase = "failed"
		c.Error = "the change could not be undone: " + c.Error
		_ = c.save()
		return c.startWhatIsThere()
	}
	d, err := c.devices()
	if err != nil {
		return c.retry("the disk", err)
	}
	for _, step := range undoSteps {
		if stepIndex(undoSteps, c.UndoStep) >= stepIndex(undoSteps, step) {
			continue
		}
		fmt.Printf("system-convert: undo, %s\n", step)
		if err = c.undoStep(step, d); err != nil {
			return c.retry("undo, "+step, err)
		}
		c.UndoStep = step
		if step == "start" {
			c.Phase, c.Attempts = "undone", 0
		}
		if err = c.save(); err != nil {
			return err
		}
	}
	fmt.Println("system-convert: undone; alinux starts as it was")
	return nil
}

func (c *conversion) undoStep(step string, d convertDevices) error {
	moved := stepIndex(offlineSteps, c.Step) >= stepIndex(offlineSteps, "folders")
	switch step {
	case "data":
		if err := fsck(d.root); err != nil {
			return err
		}
		return withMounted(d.root, func(top string) error {
			if moved {
				for _, name := range convertedData {
					if err := os.RemoveAll(filepath.Join(top, name)); err != nil {
						return err
					}
				}
			}
			return os.RemoveAll(filepath.Join(top, convertDir))
		})
	case "folders":
		return withMounted(d.root, func(top string) error {
			old := filepath.Join(top, oldFolder)
			entries, err := os.ReadDir(old)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			for _, e := range entries {
				src := filepath.Join(old, e.Name())
				dst := filepath.Join(top, e.Name())
				placeholder := e.Name() == "home" || e.Name() == "srv" || e.Name() == "system-data" && c.DataPlaceholder
				if placeholder {
					if err = os.Remove(src); err == nil || errors.Is(err, os.ErrNotExist) {
						continue
					}
					// Something was written under a mount point: kept, in sight.
					dst = filepath.Join(top, oldFolder+"-"+e.Name())
					fmt.Printf("system-convert: %s/%s was not empty; it is kept as /%s\n", oldFolder, e.Name(), filepath.Base(dst))
				}
				if err = os.Rename(src, dst); err != nil {
					return err
				}
			}
			if err = os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return syncDir(top)
		})
	case "partitions":
		for _, n := range []struct {
			n    int
			uuid string
		}{{c.SlotANumber, c.SlotA}, {c.SlotBNumber, c.SlotB}} {
			if id, _ := partitionGUID(d.disk, n.n); strings.EqualFold(id, n.uuid) {
				if err := run("sgdisk", "-d", strconv.Itoa(n.n), d.disk); err != nil {
					return err
				}
			}
		}
		size, err := sysInt("/sys/class/block/" + filepath.Base(d.root) + "/size")
		if err != nil {
			return err
		}
		n := strconv.Itoa(c.RootNumber)
		if uint64(size) != c.RootSectors {
			if err = run("sgdisk", "-d", n, "-n", fmt.Sprintf("%s:%d:%d", n, c.RootStart, c.RootStart+c.RootSectors-1), "-u", n+":"+c.Root, "-t", n+":8300", "-c", n+":system-root", d.disk); err != nil {
				return err
			}
		} else if err = run("sgdisk", "-c", n+":system-root", d.disk); err != nil {
			return err
		}
		return rereadPartitions(d.disk)
	case "grow":
		if err := fsck(d.root); err != nil {
			return err
		}
		if err := run("resize2fs", d.root); err != nil {
			return err
		}
		return run("tune2fs", "-L", c.RootLabel, d.root)
	case "start":
		before := "/boot/EFI/alinux-before"
		uki, _ := filepath.Glob(filepath.Join(before, "*.efi"))
		for _, f := range uki {
			if err := os.Rename(f, filepath.Join("/boot/EFI/Linux", filepath.Base(f))); err != nil {
				return err
			}
		}
		_ = os.Remove(before)
		if err := durableWrite("/boot/loader/loader.conf", []byte(c.PrevLoader), 0644); err != nil {
			return err
		}
		_ = removeLoaderEntryVariable("Default")
		_ = removeLoaderEntryVariable("OneShot")
		// The new system's start-up files, and the menu's entries for the change.
		for _, p := range []string{"/boot/loader/entries/" + entryID(c.Deployment), "/boot/loader/entries/" + convertEntry, "/boot/loader/entries/" + oldEntry, "/boot/EFI/alinux-old", "/boot/system/" + c.Deployment} {
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		}
		return run("sync")
	}
	return fmt.Errorf("unknown step %s", step)
}

// startWhatIsThere, when even the way back stopped, starts the alinux whose folders
// are there: in /alinux-old, or back at the top of the disk.
func (c *conversion) startWhatIsThere() error {
	d, err := c.devices()
	if err != nil {
		return c.defaultFor()
	}
	atTop := false
	_ = withMounted(d.root, func(top string) error {
		atTop = exists(filepath.Join(top, "usr/lib/os-release")) && !exists(filepath.Join(top, oldFolder, "usr"))
		return nil
	})
	if !atTop {
		return c.defaultFor()
	}
	fmt.Println("system-convert: alinux's folders are back in place; it starts as before")
	return c.undoStep("start", d)
}

// defaultFor makes the loader start what fits the journal's phase.
func (c *conversion) defaultFor() error {
	switch {
	case c.Phase == "done":
		return writeLoaderDefault(entryID(c.Deployment))
	case c.Phase == "trial" || stepIndex(offlineSteps, c.Step) >= stepIndex(offlineSteps, "folders"):
		return writeLoaderDefault(oldEntry)
	case c.PrevLoader != "":
		if err := durableWrite("/boot/loader/loader.conf", []byte(c.PrevLoader), 0644); err != nil {
			return err
		}
		return os.Remove("/boot/loader/entries/" + convertEntry)
	}
	return rescueDefault()
}

// rescueDefault starts whichever alinux is there, without a journal to go on.
func rescueDefault() error {
	if exists("/boot/loader/entries/" + oldEntry) {
		return writeLoaderDefault(oldEntry)
	}
	return writeLoaderDefault("alinux.efi")
}

func writeLoaderDefault(entry string) error {
	if err := durableWrite("/boot/loader/loader.conf", []byte("default "+entry+"\ntimeout 3\neditor no\n"), 0644); err != nil {
		return err
	}
	return run("sync")
}

// offlineMounts gives the start-up image the firmware's variables and the start-up
// partition, at /boot as on a running system.
func offlineMounts() error {
	vars := "/sys/firmware/efi/efivars"
	if entries, err := os.ReadDir(vars); err != nil || len(entries) == 0 {
		if err = syscall.Mount("efivarfs", vars, "efivarfs", 0, ""); err != nil {
			return fmt.Errorf("the firmware's variables: %w", err)
		}
	}
	if out, _ := output("findmnt", "-n", "-o", "SOURCE", "/boot"); out != "" {
		return nil
	}
	esp, err := partitionNamed("system-esp")
	if err != nil {
		return err
	}
	if err = os.MkdirAll("/boot", 0755); err != nil {
		return err
	}
	return syscall.Mount(esp, "/boot", "vfat", 0, "umask=0077")
}

func withMounted(dev string, f func(top string) error) (err error) {
	if err = os.MkdirAll(convertMount, 0755); err != nil {
		return err
	}
	if err = syscall.Mount(dev, convertMount, "ext4", 0, ""); err != nil {
		return fmt.Errorf("mounting %s: %w", dev, err)
	}
	defer func() {
		syscall.Sync()
		if e := syscall.Unmount(convertMount, 0); err == nil && e != nil {
			err = fmt.Errorf("unmounting %s: %w", dev, e)
		}
	}()
	return f(convertMount)
}

func fsck(dev string) error {
	err := run("e2fsck", "-f", "-y", dev)
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && exit.ExitCode() <= 1 {
		return nil // errors found and fixed
	}
	return err
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// writeImage copies the new system's image into its partition and reads it back.
func writeImage(image, dev, want string) error {
	in, err := os.Open(image)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dev, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err = io.CopyBuffer(out, in, make([]byte, 4<<20)); err != nil {
		out.Close()
		return err
	}
	if err = out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	_ = os.WriteFile("/proc/sys/vm/drop_caches", []byte("3"), 0)
	info, err := in.Stat()
	if err != nil {
		return err
	}
	check, err := os.Open(dev)
	if err != nil {
		return err
	}
	defer check.Close()
	h := sha256.New()
	if _, err = io.CopyBuffer(h, io.LimitReader(check, info.Size()), make([]byte, 4<<20)); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return errors.New("the system partition does not read back as written")
	}
	return nil
}

// Partitions, as the kernel shows them, without udev's links.

func partitionNamed(name string) (string, error) {
	uevents, _ := filepath.Glob("/sys/class/block/*/uevent")
	var found []string
	for _, u := range uevents {
		b, err := os.ReadFile(u)
		if err == nil && slices.Contains(strings.Split(string(b), "\n"), "PARTNAME="+name) {
			found = append(found, "/dev/"+filepath.Base(filepath.Dir(u)))
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%d partitions are named %s", len(found), name)
	}
	return found[0], nil
}

func parentDisk(part string) (string, error) {
	p, err := filepath.EvalSymlinks("/sys/class/block/" + filepath.Base(part))
	if err != nil {
		return "", err
	}
	return "/dev/" + filepath.Base(filepath.Dir(p)), nil
}

func partitionNumber(disk string, n int) (string, error) {
	parts, _ := filepath.Glob("/sys/class/block/" + filepath.Base(disk) + "/*/partition")
	for _, p := range parts {
		if v, err := sysInt(p); err == nil && v == n {
			return "/dev/" + filepath.Base(filepath.Dir(p)), nil
		}
	}
	return "", fmt.Errorf("partition %d of %s is not there", n, disk)
}

func sgdiskField(args []string, label string) (string, error) {
	out, err := output("sgdisk", args...)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), label); ok {
			return strings.Fields(v)[0], nil
		}
	}
	return "", errors.New(strings.TrimSpace(label) + " not found")
}

func diskGUID(disk string) (string, error) {
	return sgdiskField([]string{"-p", disk}, "Disk identifier (GUID):")
}

func partitionGUID(disk string, n int) (string, error) {
	return sgdiskField([]string{"-i", strconv.Itoa(n), disk}, "Partition unique GUID:")
}

// rereadPartitions has the kernel take the disk's new partition table, one partition
// at a time: the start-up partition stays mounted, as it holds the journal.
func rereadPartitions(disk string) error {
	if err := run("partx", "-u", disk); err != nil {
		return fmt.Errorf("the kernel did not take the new partition table: %w", err)
	}
	_ = run("udevadm", "settle")
	// The partitions' device files come back a moment after the kernel's change.
	parts, _ := filepath.Glob("/sys/class/block/" + filepath.Base(disk) + "/*/partition")
	for _, p := range parts {
		dev := "/dev/" + filepath.Base(filepath.Dir(p))
		for i := 0; i < 100 && !exists(dev); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if !exists(dev) {
			return fmt.Errorf("%s did not appear", dev)
		}
	}
	return nil
}

// freePartitionNumbers are the first two numbers no partition of disk has.
func freePartitionNumbers(disk string) (int, int, error) {
	var free []int
	for n := 1; n <= 128 && len(free) < 2; n++ {
		if _, err := partitionNumber(disk, n); err != nil {
			free = append(free, n)
		}
	}
	if len(free) < 2 {
		return 0, 0, errors.New("the disk has no room for two more partitions")
	}
	return free[0], free[1], nil
}

// The boot loader's variables (https://systemd.io/BOOT_LOADER_INTERFACE/), written
// without bootctl: the start-up image has none.

const loaderVendor = "4a67b082-0a4c-41cf-b6c7-440b29bb8c4f"

func loaderVariablePath(name string) string {
	return "/sys/firmware/efi/efivars/LoaderEntry" + name + "-" + loaderVendor
}

func writeLoaderEntryVariable(name, value string) error {
	p := loaderVariablePath(name)
	_ = setImmutable(p, false)
	b := binary.LittleEndian.AppendUint32(nil, 7) // non-volatile, boot and run time
	for _, w := range utf16.Encode([]rune(value)) {
		b = binary.LittleEndian.AppendUint16(b, w)
	}
	b = append(b, 0, 0)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func removeLoaderEntryVariable(name string) error {
	p := loaderVariablePath(name)
	_ = setImmutable(p, false)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// setImmutable changes efivarfs's guard against removing a variable by mistake.
func setImmutable(path string, on bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	const getFlags, setFlags, immutable = 0x80086601, 0x40086602, 0x10
	var flags int32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), getFlags, uintptr(unsafe.Pointer(&flags))); e != 0 {
		return e
	}
	if on {
		flags |= immutable
	} else {
		flags &^= immutable
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), setFlags, uintptr(unsafe.Pointer(&flags))); e != 0 {
		return e
	}
	return nil
}
