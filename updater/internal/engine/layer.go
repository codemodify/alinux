package engine

// system-convert on blinux: the change to a layer on it, such as clinux, in place.
// The new system is made by blinux's own update, from the packages on the layer's
// installer image, is checked in a container, and starts on trial as any update
// does: if it does not pass, blinux starts again, as after any failed update.
//
// A layer may need bigger system copies than blinux has (clinux 6 GiB, blinux 4).
// Then the update writes an image file in place of the next slot, while the end of
// the data partition is emptied (package evacuate, as for alinux), and one restart
// does the rest: a one-time start-up image of blinux's own, run once the data
// partition's lock is open, shrinks the data partition with nothing left to move,
// makes the next slot again after it, as big as the layer needs, with the same
// partition id, and writes the image there. Once the new system has passed its
// checks, blinux's slot and the room the old slot left beside it become its other
// slot. Upgrades only, no way back down (the owner, 2026-12-29).

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/codemodify/alinux/updater/internal/evacuate"
)

const (
	// Apart from alinux's journal.json: every blinux reads that one at start.
	layerJournal = convertESP + "/layer.json"
	// On the data partition: the new system's image and the layer's packages.
	layerDir   = Data + "/.system-layer"
	layerImage = layerDir + "/system.img"
	layerRepo  = layerDir + "/repository"
)

// The restart's steps, in order. Before "partitions" the disk is laid out as before.
var layerSteps = []string{"evacuate", "shrink", "partitions", "system", "start"}

// layerBuild makes blinux's update build another layer: its packages come from the
// layer's image, and with core set it writes that image file in place of the slot.
type layerBuild struct {
	distro   Distro
	archives func(work string) ([]string, error)
	core     string
}

var changing *layerBuild

// coreDevice is where a system's slot is read: its partition, or while a change to
// a layer builds a bigger one, the image that stands in for it.
func coreDevice(i Installation, d Deployment) (string, error) {
	if changing != nil && changing.core != "" {
		return changing.core, nil
	}
	return resolvePartition(i, d.PartUUID)
}

// layerChange is the journal of one change, on the start-up partition.
type layerChange struct {
	Schema int    `json:"schema"`
	Target string `json:"target"`
	Name   string `json:"name"`
	From   string `json:"from"`
	// Phase: preparing, prepared (the restart does the rest), offline, trial, done
	// (the new system passed), finished, kept (it did not pass: blinux stays),
	// stopped (before the restart) or failed (at the restart).
	Phase    string `json:"phase"`
	Step     string `json:"step,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	Error    string `json:"error,omitempty"`

	DiskUUID    string `json:"disk_uuid"`
	Data        string `json:"data_partuuid"`
	DataNumber  int    `json:"data_number"`
	DataStart   uint64 `json:"data_start"`   // in 512-byte sectors
	DataSectors uint64 `json:"data_sectors"` // before the change
	Room        uint64 `json:"room"`         // bytes the data partition gives up; 0: none
	KeepBytes   uint64 `json:"keep_bytes"`   // the data file system's new size
	Locked      bool   `json:"locked"`
	// The slot the new system goes into, and where it was before.
	Slot        string `json:"slot"`
	SlotUUID    string `json:"slot_partuuid"`
	SlotNumber  int    `json:"slot_number"`
	SlotStart   uint64 `json:"slot_start"`
	SlotSectors uint64 `json:"slot_sectors"`
	// The slot the old system runs from.
	Other       string `json:"other"`
	OtherUUID   string `json:"other_partuuid"`
	OtherNumber int    `json:"other_number"`
	ImageHash   string `json:"image_hash,omitempty"`
	Deployment  string `json:"deployment,omitempty"`
	Previous    string `json:"previous"` // the old system's deployment
	PreparedAt  string `json:"prepared_at"`
}

func readLayerChange() (layerChange, error) {
	var c layerChange
	err := readJSON(layerJournal, &c)
	return c, err
}

func (c *layerChange) save() error {
	c.Schema = Schema
	if err := writeJSON(layerJournal, c); err != nil {
		return err
	}
	syscall.Sync()
	return nil
}

// layerPlan is what the person is shown before anything changes.
type layerPlan struct {
	here, target Distro
	c            layerChange
	disk         string
	fsDev        string // the data file system's device: the partition, or its opened lock
	slotBytes    uint64 // the layer's
	hasBytes     uint64 // the next slot's now
	used, free   uint64
	inTail       evacuate.Result
}

var layerTools = []string{"bwrap", "unshare", "bsdtar", "fallocate", "mkfs.ext4", "sgdisk", "resize2fs", "e2fsck", "dumpe2fs", "mkinitcpio", "pacman-key", "partx", "lsblk", "findmnt", "systemd-nspawn"}

func layerPrepare(src *imageSource, here, target Distro, yes bool) error {
	if target.Parent != here.ID {
		return fmt.Errorf("the image installs %s, which is made on %s, not on %s", target.Name, target.Parent, here.Name)
	}
	s := Store{Metadata}
	lock, err := s.lockAfterStart(startCheck, time.Second)
	if err != nil {
		return err
	}
	defer lock.Close()
	layerSettle(s)
	if c, err := readLayerChange(); err == nil && c.Phase != "stopped" && c.Phase != "kept" && c.Phase != "failed" && c.Phase != "finished" {
		return fmt.Errorf("a change to %s is already under way (%s): see system-convert status", c.Name, c.Phase)
	}
	st, err := s.state()
	if err != nil {
		return err
	}
	if err = reconcileBoot(s, &st); err != nil {
		return err
	}
	p, err := planLayer(s, st, here, target)
	if err != nil {
		return err
	}
	p.show()
	if !yes {
		fmt.Println("\nNothing has changed. Run again with --yes to go ahead.")
		return nil
	}
	return p.prepare(s, st, src)
}

func planLayer(s Store, st State, here, target Distro) (layerPlan, error) {
	p := layerPlan{here: here, target: target}
	var missing []string
	for _, t := range layerTools {
		if _, err := exec.LookPath(t); err != nil {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		return p, fmt.Errorf("these programs are needed first: %s", strings.Join(missing, " "))
	}
	// The restart runs system-convert from blinux's own start-up image: it must be
	// this one, and the image's step must be there.
	self, err := os.Executable()
	if err != nil {
		return p, err
	}
	if a, err := hashFile(self); err != nil {
		return p, err
	} else if b, err := hashFile("/usr/bin/system-convert"); err != nil || a != b {
		return p, errors.New("run the system's own /usr/bin/system-convert: update this system first")
	}
	if !exists("/usr/lib/initcpio/install/system-convert") || !exists("/usr/lib/initcpio/hooks/system-convert") {
		return p, errors.New("this system has no start-up step for the change: update it first")
	}
	if st.Pending != "" {
		return p, errors.New("an update waits for the next restart: restart first")
	}
	i, err := s.installation()
	if err != nil {
		return p, err
	}
	r, err := running(s)
	if err != nil {
		return p, err
	}
	if !r.PhysicalHealthy || st.Confirmed != r.ID {
		return p, errors.New("this system has not passed its checks at start: the change starts from a system that has")
	}
	slot, err := s.coreTarget(st, r)
	if err != nil {
		return p, err
	}
	c := &p.c
	c.Target, c.Name, c.From, c.DiskUUID, c.Data, c.Previous = target.ID, target.Name, here.ID, i.DiskUUID, i.Data, r.ID
	c.Slot, c.SlotUUID, c.Other, c.OtherUUID = slot, i.Slots[slot], r.Slot, i.Slots[r.Slot]
	dataPart, err := resolvePartition(i, i.Data)
	if err != nil {
		return p, err
	}
	slotPart, err := resolvePartition(i, c.SlotUUID)
	if err != nil {
		return p, err
	}
	otherPart, err := resolvePartition(i, c.OtherUUID)
	if err != nil {
		return p, err
	}
	if p.disk, err = parentDisk(dataPart); err != nil {
		return p, err
	}
	geometry := func(part string) (number int, start, sectors uint64, err error) {
		name := filepath.Base(part)
		if number, err = sysInt("/sys/class/block/" + name + "/partition"); err != nil {
			return
		}
		var v int
		if v, err = sysInt("/sys/class/block/" + name + "/start"); err != nil {
			return
		}
		start = uint64(v)
		if v, err = sysInt("/sys/class/block/" + name + "/size"); err != nil {
			return
		}
		return number, start, uint64(v), nil
	}
	if c.DataNumber, c.DataStart, c.DataSectors, err = geometry(dataPart); err != nil {
		return p, err
	}
	if c.SlotNumber, c.SlotStart, c.SlotSectors, err = geometry(slotPart); err != nil {
		return p, err
	}
	var otherStart, otherSectors uint64
	if c.OtherNumber, otherStart, otherSectors, err = geometry(otherPart); err != nil {
		return p, err
	}
	p.slotBytes = uint64(target.Disk.SystemGiB) << 30
	p.hasBytes = c.SlotSectors * 512
	if p.hasBytes >= p.slotBytes {
		return p, nil // a usual update, from the image: the slot is big enough
	}
	// The new slot goes after the data partition: nothing may be there.
	if out, _ := output("lsblk", "-n", "-r", "-o", "NAME,TYPE", p.disk); true {
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && f[1] == "part" {
				if st, err := sysInt("/sys/class/block/" + f[0] + "/start"); err == nil && uint64(st) > c.DataStart {
					return p, fmt.Errorf("another partition (%s) follows the data partition: not yet supported", f[0])
				}
			}
		}
	}
	// The two old slots become the other one later: they must lie side by side.
	if otherStart+otherSectors != c.SlotStart && c.SlotStart+c.SlotSectors != otherStart {
		return p, errors.New("the two system partitions are not side by side: not yet supported")
	}
	if p.fsDev, err = output("findmnt", "-n", "-o", "SOURCE", Data); err != nil || p.fsDev == "" {
		return p, fmt.Errorf("the data partition is not mounted at %s", Data)
	}
	c.Locked = p.fsDev != dataPart
	if c.Locked && p.fsDev != "/dev/mapper/"+mappedData {
		return p, fmt.Errorf("the data partition is mounted from %s, not from its lock", p.fsDev)
	}
	if fstype, _ := output("findmnt", "-n", "-o", "FSTYPE", Data); fstype != "ext4" {
		return p, fmt.Errorf("the data file system is %s: only ext4 can be shrunk", fstype)
	}
	fsBytes, err := fsSize(p.fsDev)
	if err != nil {
		return p, err
	}
	c.Room = p.slotBytes
	// The new slot starts on a whole MiB, as sgdisk puts it: up to one more MiB goes.
	c.KeepBytes = (fsBytes-c.Room)/convertAlign*convertAlign - convertAlign
	var sf syscall.Statfs_t
	if err = syscall.Statfs(Data, &sf); err != nil {
		return p, err
	}
	p.used = (sf.Blocks - sf.Bfree) * uint64(sf.Bsize)
	p.free = sf.Bavail * uint64(sf.Bsize)
	// Before the restart: the image, the work of the update (4 GB, as an update
	// asks), and room for the evacuation to work in.
	if need := p.used + p.slotBytes + 4<<30 + c.KeepBytes/50; need > c.KeepBytes {
		return p, fmt.Errorf("not enough room: %s needs %s more on the data partition; free %s first", target.Name, gib(c.Room+p.slotBytes+4<<30), gib(need-c.KeepBytes))
	}
	var esp syscall.Statfs_t
	if err = syscall.Statfs("/boot", &esp); err != nil {
		return p, err
	}
	if espFree := esp.Bavail * uint64(esp.Bsize); espFree < 160<<20 {
		return p, fmt.Errorf("the start-up partition has %d MB free; the change needs 160 MB", espFree>>20)
	}
	p.inTail, err = evacuate.Run(evacuate.Options{Dev: p.fsDev, Mount: Data, Keep: c.KeepBytes, Dry: true})
	return p, err
}

// fsSize is an ext4 file system's size in bytes, from its superblock.
func fsSize(dev string) (uint64, error) {
	out, err := output("dumpe2fs", "-h", dev)
	if err != nil {
		return 0, err
	}
	var count, size uint64
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		switch strings.TrimSpace(k) {
		case "Block count":
			count = n
		case "Block size":
			size = n
		}
	}
	if count == 0 || size == 0 {
		return 0, fmt.Errorf("the file system on %s has no size", dev)
	}
	return count * size, nil
}

func (p layerPlan) show() {
	fmt.Printf("Change this machine from %s to %s\n\n", p.here.Name, p.target.Name)
	fmt.Printf("  Kept:      every file, account, setting and app\n")
	if p.c.Room == 0 {
		fmt.Printf("  Steps:     1. %s built while you work, as an update is\n", p.target.Name)
		fmt.Printf("             2. at the next restart %s starts on trial\n", p.target.Name)
	} else {
		room := "the end of the data partition is already empty"
		if !p.inTail.Empty() {
			room = fmt.Sprintf("parts of %d files are moved forward while you work", p.inTail.Files+p.inTail.Inodes)
		}
		fmt.Printf("  Disk:      %s needs system copies of %s (%s has %s); the data partition gives %s (%s used)\n",
			p.target.Name, gib(p.slotBytes), p.here.Name, gib(p.hasBytes), gib(p.c.Room), gib(p.used))
		fmt.Printf("  Room:      %s\n", room)
		fmt.Printf("  Steps:     1. room made and %s built while you work\n", p.target.Name)
		fmt.Printf("             2. one restart: the disk is laid out and %s starts on trial\n", p.target.Name)
	}
	fmt.Printf("             3. once it passes its checks, %s is deleted\n", p.here.Name)
	fmt.Printf("  If %s does not pass, %s starts again.\n", p.target.Name, p.here.Name)
	fmt.Printf("  This is an upgrade only: there is no way back down afterwards.\n")
}

// prepare is the part before the restart.
func (p layerPlan) prepare(s Store, st State, src *imageSource) (result error) {
	c := p.c
	c.Phase, c.PreparedAt = "preparing", time.Now().UTC().Format(time.RFC3339)
	if err := os.MkdirAll(convertESP, 0700); err != nil {
		return err
	}
	if err := c.save(); err != nil {
		return err
	}
	defer func() {
		if result == nil {
			return
		}
		c.Phase, c.Error = "stopped", result.Error()
		_ = c.save()
		// A trial the update chose whose slot is not made: it is not started.
		if c.Room > 0 && c.Deployment != "" {
			_ = removeLoaderEntryVariable("OneShot")
			if st, err := s.state(); err == nil && st.Pending == c.Deployment {
				st.Pending = ""
				if st.Fallback == st.Confirmed {
					st.Fallback = ""
				}
				setOperationResult(&st, "failed", result.Error())
				_ = s.save(st)
			}
		}
		layerTidy(&c)
	}()
	if err := os.MkdirAll(layerDir, 0700); err != nil {
		return err
	}
	steps := 2
	if c.Room > 0 {
		steps = 4
	}
	step := 0
	say := func(what string) {
		step++
		fmt.Printf("\n%d/%d %s\n", step, steps, what)
	}
	if c.Room > 0 {
		say("Making room at the end of the data partition")
		log, err := os.Create(filepath.Join(convertESP, "evacuate.log"))
		if err != nil {
			return err
		}
		r, err := evacuate.Run(evacuate.Options{Dev: p.fsDev, Mount: Data, Keep: c.KeepBytes, Log: log})
		log.Close()
		if err != nil {
			return fmt.Errorf("making room: %w", err)
		}
		fmt.Printf("    done; %d left for the restart\n", r.Inodes+r.Files+r.Folders)
		say("Preparing the restart")
		if err = layerStartUp(&c); err != nil {
			return err
		}
	}
	say("Building " + c.Name)
	b := &layerBuild{distro: p.target}
	if c.Room > 0 {
		b.core = layerImage
		_ = os.Remove(layerImage)
		if err := run("fallocate", "-l", strconv.FormatUint(p.slotBytes, 10), layerImage); err != nil {
			return err
		}
	}
	keyring, err := imageKeyring(src)
	if err != nil {
		return err
	}
	b.archives = func(work string) ([]string, error) { return imageArchives(work, src, p.target) }
	savedKeyring, savedYes := pacmanKeyring, assumeYes
	pacmanKeyring, assumeYes, changing = keyring, true, b
	err = update(s, st, "system")
	pacmanKeyring, assumeYes, changing = savedKeyring, savedYes, nil
	if err != nil {
		return err
	}
	if st, err = s.state(); err != nil {
		return err
	}
	c.Deployment = st.Pending
	if c.Room > 0 {
		// The update chose its trial for the next start: the restart's step comes
		// first, and chooses it again once the slot is there.
		if err = removeLoaderEntryVariable("OneShot"); err != nil {
			return err
		}
	}
	if err = c.save(); err != nil {
		return err
	}
	// The layer's own packages, for its updates: they replace blinux's once it passes.
	if err = os.RemoveAll(layerRepo); err != nil {
		return err
	}
	if err = copyTree(filepath.Join(src.root, "usr/share/system-update/repository"), layerRepo); err != nil {
		return err
	}
	if c.Room == 0 {
		c.Phase = "trial"
		if err = c.save(); err != nil {
			return err
		}
		say("Ready. Restart when it suits you: " + c.Name + " starts on trial.")
		return nil
	}
	say("Setting the restart")
	if c.ImageHash, err = hashFile(layerImage); err != nil {
		return err
	}
	if err = layerDefault(convertEntry); err != nil {
		return err
	}
	c.Phase = "prepared"
	if err = c.save(); err != nil {
		return err
	}
	fmt.Printf("    Ready. Restart when it suits you: the restart takes a minute longer than usual, then %s starts.\n", c.Name)
	return nil
}

// imageKeyring is a keyring of the image's signing keys, which know the layer's.
func imageKeyring(src *imageSource) (string, error) {
	keyring := filepath.Join(layerDir, "gnupg")
	if err := os.RemoveAll(keyring); err != nil {
		return "", err
	}
	if err := os.MkdirAll(keyring, 0700); err != nil {
		return "", err
	}
	if err := run("pacman-key", "--gpgdir", keyring, "--init"); err != nil {
		return "", err
	}
	if err := run("pacman-key", "--gpgdir", keyring, "--populate-from", filepath.Join(src.root, "usr/share/pacman/keyrings"), "--populate"); err != nil {
		return "", err
	}
	return keyring, nil
}

// imageArchives are the packages of the layer, with this machine's drivers, from its
// image: the set it was made and tested with.
func imageArchives(work string, src *imageSource, target Distro) ([]string, error) {
	hardware, err := readHardwareList(hardwareList)
	if err != nil || len(hardware) == 0 {
		hardware, err = detectHardware(installedOwners)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Warning: some drivers were not found:", err)
		}
	}
	offline := filepath.Join(src.root, "usr/share/system-update/offline-install")
	keep, err := offlineSelection(work, offline, append([]string{target.ID}, hardware...))
	if err != nil {
		return nil, err
	}
	planParts(target, work, hardware)
	return acquireOffline(work, packageCache(""), offline, keep)
}

// layerStartUp makes the one-time start-up image from the running system's kernel
// and start-up steps, with the change's step after the one that opens the data
// partition's lock, and its boot entry.
func layerStartUp(c *layerChange) error {
	kver := runningKernel()
	kernel := filepath.Join("/usr/lib/modules", kver, "vmlinuz")
	if kver == "" || !exists(kernel) {
		return errors.New("the running kernel's files are not found")
	}
	conf, err := os.ReadFile("/etc/mkinitcpio.conf")
	if err != nil {
		return err
	}
	hooksLine := regexp.MustCompile(`(?m)^HOOKS=\((.*)\)\s*$`)
	m := hooksLine.FindSubmatch(conf)
	if m == nil {
		return errors.New("/etc/mkinitcpio.conf names no HOOKS")
	}
	var hooks []string
	for _, h := range strings.Fields(string(m[1])) {
		if h == "autodetect" || h == "fsck" || h == "system-convert" {
			continue
		}
		hooks = append(hooks, h)
		if h == "udev" {
			hooks = append(hooks, "autodetect") // it starts only this machine
		}
	}
	if !strings.Contains(" "+strings.Join(hooks, " ")+" ", " system-state ") {
		return errors.New("the start-up steps do not open the data partition (system-state)")
	}
	hooks = append(hooks, "system-convert")
	// The data partition is found from the system's partition, as at every start.
	root := cmdline()["root"]
	if root == "" {
		return errors.New("the kernel's command line names no root")
	}
	work := filepath.Join(layerDir, "start-up")
	if err = os.MkdirAll(work, 0700); err != nil {
		return err
	}
	name := filepath.Join(work, "system-convert")
	if err = durableWrite(name+".conf", hooksLine.ReplaceAll(conf, []byte("HOOKS=("+strings.Join(hooks, " ")+")")), 0644); err != nil {
		return err
	}
	if err = durableWrite(name+".cmdline", []byte("root="+root+" system.convert=1 console=tty0 console=ttyS0,115200\n"), 0644); err != nil {
		return err
	}
	uki := filepath.Join(convertESP, convertUKI)
	if err = run("mkinitcpio", "-c", name+".conf", "-k", kver, "--cmdline", name+".cmdline", "-U", uki); err != nil {
		return fmt.Errorf("the start-up image: %w", err)
	}
	if withSecureBoot(secureBootKeys) {
		if err = signEFI(secureBootKeys, uki); err != nil {
			return err
		}
	}
	text := "title Changing to " + c.Name + "\nefi " + strings.TrimPrefix(convertESP, "/boot") + "/" + convertUKI + "\n"
	return durableWrite(filepath.Join("/boot/loader/entries", convertEntry), []byte(text), 0644)
}

// layerDefault makes entry the loader's default, in its file and the firmware's
// variable, as system-update does.
func layerDefault(entry string) error {
	if err := writeLoaderEntryVariable("Default", entry); err != nil {
		return err
	}
	return writeLoaderDefault(entry)
}

// The restart's part, run by the one-time start-up image.

func layerOffline() error {
	c, err := readLayerChange()
	if err != nil {
		fmt.Fprintln(os.Stderr, "system-convert: the journal is unreadable:", err)
		_ = os.Remove(filepath.Join("/boot/loader/entries", convertEntry))
		return removeLoaderEntryVariable("Default")
	}
	switch c.Phase {
	case "prepared", "offline":
		return c.forward()
	}
	// Chosen in the menu by hand, or the change is over: the system the machine had.
	return layerDefault(entryID(c.Previous))
}

func (c *layerChange) forward() error {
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
	for _, step := range layerSteps {
		if stepIndex(layerSteps, c.Step) >= stepIndex(layerSteps, step) {
			continue
		}
		fmt.Printf("system-convert: %s\n", step)
		if err = c.step(step, d); err != nil {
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

func (c *layerChange) retry(step string, err error) error {
	c.Error = step + ": " + err.Error()
	_ = c.save()
	return fmt.Errorf("%s (try %d of 3)", c.Error, c.Attempts)
}

// giveUp starts the old system again. Its slot was never touched; a data file system
// shrunk before the partitions changed grows back. The trial it does not start is
// dropped by the old system's own updater, as any trial that did not happen.
func (c *layerChange) giveUp(cause error) error {
	c.Error = cause.Error()
	c.Phase = "failed"
	if err := c.save(); err != nil {
		return err
	}
	if c.Step == "shrink" {
		if d, err := c.devices(); err == nil {
			if err = fsck(d.fs); err == nil {
				_ = run("resize2fs", d.fs)
			}
		}
	}
	_ = removeLoaderEntryVariable("OneShot")
	return layerDefault(entryID(c.Previous))
}

type layerDevices struct{ disk, data, fs string }

func (c *layerChange) devices() (layerDevices, error) {
	var d layerDevices
	esp, err := partitionNamed("system-esp")
	if err != nil {
		return d, err
	}
	if d.disk, err = parentDisk(esp); err != nil {
		return d, err
	}
	if id, err := diskGUID(d.disk); err != nil || !strings.EqualFold(id, c.DiskUUID) {
		return d, fmt.Errorf("the disk %s is not the one the change was planned for", d.disk)
	}
	if d.data, err = partitionNumber(d.disk, c.DataNumber); err != nil {
		return d, err
	}
	if id, err := partitionGUID(d.disk, c.DataNumber); err != nil || !strings.EqualFold(id, c.Data) {
		return d, errors.New("the data partition is not the one the change was planned for")
	}
	d.fs = d.data
	if c.Locked {
		d.fs = "/dev/mapper/" + mappedData
		if !exists(d.fs) {
			return d, errors.New("the data partition's lock was not opened")
		}
	}
	return d, nil
}

// layout is the data partition's new length and the new slot's place, in sectors:
// the slot as late on the disk as a whole MiB allows, the data partition up to it.
func (c *layerChange) layout() (newData, slotStart, slotSectors uint64) {
	slotSectors = c.Room / 512
	slotStart = (c.DataStart + c.DataSectors - slotSectors) / 2048 * 2048
	return slotStart - c.DataStart, slotStart, slotSectors
}

func (c *layerChange) step(step string, d layerDevices) error {
	newData, slotStart, slotSectors := c.layout()
	switch step {
	case "evacuate":
		if err := fsck(d.fs); err != nil {
			return err
		}
		return withMounted(d.fs, func(top string) error {
			// What running programs held is moved now; nothing else runs. What it does
			// is kept on the start-up partition, with the part before the restart's.
			log, err := os.OpenFile(filepath.Join(convertESP, "evacuate-offline.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
			if err != nil {
				return err
			}
			defer log.Close()
			fmt.Fprintf(log, "-- try %d\n", c.Attempts)
			// A run can leave a file it made anew where the end was: the next one moves it.
			var left evacuate.Result
			for run := 0; run < 3; run++ {
				if _, err := evacuate.Run(evacuate.Options{Dev: d.fs, Mount: top, Keep: c.KeepBytes, Offline: true, Log: log}); err != nil {
					return err
				}
				if left, err = evacuate.Run(evacuate.Options{Dev: d.fs, Mount: top, Keep: c.KeepBytes, Dry: true, Log: log}); err != nil {
					return err
				}
				if left.Empty() {
					break
				}
			}
			if !left.Empty() {
				return fmt.Errorf("%d files are still past the end", left.Files+left.Inodes+left.Folders)
			}
			return os.RemoveAll(filepath.Join(top, ".evacuate"))
		})
	case "shrink":
		if err := fsck(d.fs); err != nil {
			return err
		}
		return run("resize2fs", "-p", d.fs, strconv.FormatUint(c.KeepBytes>>10, 10)+"K")
	case "partitions":
		n, s := strconv.Itoa(c.DataNumber), strconv.Itoa(c.SlotNumber)
		if last, err := sgdiskField([]string{"-i", n, d.disk}, "Last sector:"); err != nil {
			return err
		} else if v, _ := strconv.ParseUint(last, 10, 64); v != c.DataStart+newData-1 {
			if err = run("sgdisk", "-d", n, "-n", fmt.Sprintf("%s:%d:%d", n, c.DataStart, c.DataStart+newData-1), "-u", n+":"+c.Data, "-t", n+":8300", "-c", n+":system-data", d.disk); err != nil {
				return err
			}
		}
		if first, err := sgdiskField([]string{"-i", s, d.disk}, "First sector:"); err != nil {
			return err
		} else if v, _ := strconv.ParseUint(first, 10, 64); v != slotStart {
			if err = run("sgdisk", "-d", s, "-n", fmt.Sprintf("%s:%d:%d", s, slotStart, slotStart+slotSectors-1), "-u", s+":"+c.SlotUUID, "-t", s+":8300", "-c", s+":system-"+c.Slot, d.disk); err != nil {
				return err
			}
		}
		// The kernel takes the data partition's new end before the slot after it.
		for _, nr := range []string{n, s} {
			if err := run("partx", "-u", "--nr", nr, d.disk); err != nil {
				return fmt.Errorf("the kernel did not take partition %s: %w", nr, err)
			}
		}
		return rereadPartitions(d.disk)
	case "system":
		dev, err := partitionNumber(d.disk, c.SlotNumber)
		if err != nil {
			return err
		}
		if size, err := sysInt("/sys/class/block/" + filepath.Base(dev) + "/size"); err != nil || uint64(size) != slotSectors {
			return fmt.Errorf("the new system partition is not %s", gib(c.Room))
		}
		return withMounted(d.fs, func(top string) error {
			return writeImage(filepath.Join(top, strings.TrimPrefix(layerImage, Data)), dev, c.ImageHash)
		})
	case "start":
		// The old system stays the default until the new one passes, as after an update.
		if err := layerDefault(entryID(c.Previous)); err != nil {
			return err
		}
		return writeLoaderEntryVariable("OneShot", entryID(c.Deployment))
	}
	return fmt.Errorf("unknown step %s", step)
}

// layerFinish runs on the new system once it has passed its checks: the old one goes,
// and its slot, with the room the old slot left beside it, becomes the other slot.
func layerFinish(s Store) {
	c, err := readLayerChange()
	if err != nil || c.Deployment == "" || cmdline()["system.deployment"] != c.Deployment || c.Phase != "trial" && c.Phase != "done" {
		return
	}
	if err = c.finish(s); err != nil {
		c.Error = err.Error()
		_ = c.save()
		fmt.Fprintln(os.Stderr, "system-convert: finishing the change:", err)
	}
}

func (c *layerChange) finish(s Store) error {
	st, err := s.state()
	if err != nil || st.Confirmed != c.Deployment {
		return err
	}
	c.Phase = "done"
	if err = c.save(); err != nil {
		return err
	}
	// The layer's packages, for its updates.
	if exists(layerRepo) {
		old := filepath.Join(layerDir, "repository-before")
		if err = os.RemoveAll(old); err != nil {
			return err
		}
		if exists(ownRepository) {
			if err = os.Rename(ownRepository, old); err != nil {
				return err
			}
		}
		if err = os.Rename(layerRepo, ownRepository); err != nil {
			return err
		}
	}
	// The old system is gone: no way back down.
	if err = retireOldSlot(s, &st, c.Other); err != nil {
		return err
	}
	if err = c.mergeSlots(); err != nil {
		return err
	}
	record := map[string]string{"from": c.From, "to": c.Target, "prepared": c.PreparedAt, "done": time.Now().UTC().Format(time.RFC3339)}
	if err = writeJSON(filepath.Join(Metadata, "converted.json"), record); err != nil {
		return err
	}
	c.Phase, c.Error = "finished", ""
	if err = c.save(); err != nil {
		return err
	}
	layerTidy(c)
	fmt.Printf("system-convert: %s passed its checks; %s is deleted\n", c.Name, c.From)
	return nil
}

// mergeSlots grows the old system's slot, which keeps its id, over the free room
// beside it: where a slot was before it moved after the data partition, now or at a
// try before. The next update writes the system there.
func (c *layerChange) mergeSlots() error {
	part, err := resolvePartition(Installation{DiskUUID: c.DiskUUID}, c.OtherUUID)
	if err != nil {
		return err
	}
	if mountedDevice(part) {
		return errors.New("the old system's partition is in use")
	}
	disk, err := parentDisk(part)
	if err != nil {
		return err
	}
	at := func(name, what string) uint64 {
		v, _ := sysInt("/sys/class/block/" + name + "/" + what)
		return uint64(v)
	}
	start := at(filepath.Base(part), "start")
	end := start + at(filepath.Base(part), "size")
	from, to := uint64(2048), at(filepath.Base(disk), "size")-34 // past the table, before its copy
	parts, _ := filepath.Glob("/sys/class/block/" + filepath.Base(disk) + "/*/partition")
	for _, p := range parts {
		name := filepath.Base(filepath.Dir(p))
		if "/dev/"+name == part {
			continue
		}
		s, e := at(name, "start"), at(name, "start")+at(name, "size")
		if e <= start && e > from {
			from = e
		}
		if s >= end && s < to {
			to = s
		}
	}
	from = (from + 2047) / 2048 * 2048
	if from >= start && to <= end {
		return nil // no room beside it
	}
	from, to = min(from, start), max(to, end)
	// Whatever a power cut left of the old system, it is not started again.
	n := strconv.Itoa(c.OtherNumber)
	if err = run("sgdisk", "-d", n, "-n", fmt.Sprintf("%s:%d:%d", n, from, to-1), "-u", n+":"+c.OtherUUID, "-t", n+":8300", "-c", n+":system-"+c.Other, disk); err != nil {
		return err
	}
	if err = run("partx", "-u", "--nr", n, disk); err != nil {
		return err
	}
	_ = run("udevadm", "settle")
	return nil
}

// layerSettle notices a change that ended while the old system ran: one that did
// not pass its trial, or whose restart was chosen away from.
func layerSettle(s Store) {
	c, err := readLayerChange()
	if err != nil {
		return
	}
	switch c.Phase {
	case "preparing", "prepared", "offline", "trial", "failed":
	default:
		return
	}
	running := cmdline()["system.deployment"]
	if running == c.Deployment || running != c.Previous {
		return
	}
	st, err := s.state()
	if err != nil || c.Deployment != "" && st.Pending == c.Deployment {
		return // the trial is still to come
	}
	switch {
	case c.Phase == "trial":
		c.Phase = "kept"
		if c.Error == "" {
			c.Error = c.Name + " did not pass its checks"
		}
	case c.Phase != "failed":
		c.Phase = "stopped"
		if c.Error == "" {
			c.Error = "the restart did not run the change"
		}
	}
	_ = c.save()
	layerTidy(&c)
}

// layerTidy deletes what the change made that is no longer needed. A data partition
// already given up for the bigger slot stays so: the next try uses that slot.
func layerTidy(c *layerChange) {
	for _, p := range []string{layerDir, filepath.Join(Data, ".evacuate"), filepath.Join(convertESP, convertUKI), filepath.Join("/boot/loader/entries", convertEntry)} {
		if err := os.RemoveAll(p); err != nil {
			fmt.Fprintln(os.Stderr, "system-convert:", err)
		}
	}
	if c.Phase == "stopped" || c.Phase == "failed" || c.Phase == "kept" {
		if b, err := os.ReadFile("/boot/loader/loader.conf"); err == nil && strings.Contains(string(b), convertEntry) && c.Previous != "" {
			_ = layerDefault(entryID(c.Previous))
		}
	}
	_ = run("sync")
}

func layerStatus() error {
	if s := (Store{Metadata}); exists(Metadata) {
		if lock, err := s.lock(); err == nil {
			layerSettle(s)
			lock.Close()
		}
	}
	c, err := readLayerChange()
	if err != nil {
		return err
	}
	words := map[string]string{
		"preparing": "being prepared",
		"prepared":  "ready: it happens at the next restart",
		"offline":   "under way at start-up",
		"trial":     "starting " + c.Name + " on trial",
		"done":      "finishing",
		"finished":  "done",
		"kept":      c.Name + " did not pass: this is " + c.From + " again",
		"stopped":   "stopped before the restart: nothing changed",
		"failed":    "stopped at the restart: this is " + c.From + " again",
	}
	fmt.Printf("Change to %s: %s\n", c.Name, words[c.Phase])
	if c.Error != "" && c.Phase != "finished" {
		fmt.Println("Reason:", c.Error)
	}
	return nil
}
