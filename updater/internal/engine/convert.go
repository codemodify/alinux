package engine

// system-convert turns an alinux machine into blinux or a layer on it, in place: the
// person's files stay where they are on the disk. The root partition is adopted as
// the data partition. Its last few GiB are emptied while alinux runs (package
// evacuate), the new system is built into an image file meanwhile, and at one
// restart a one-time start-up image (the system-convert initcpio hook) shrinks the
// file system with nothing to move, makes the two system partitions, writes the
// image into the first one and moves alinux's own folders into /alinux-old. The new
// system then starts once, on trial; when it passes its checks the old alinux is
// deleted, and if it does not, the machine starts the old alinux from its folder and
// the change is undone at the next restart. Upgrades only (the owner, 2026-12-29).

import (
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/codemodify/alinux/updater/internal/evacuate"
)

const (
	// On the root that becomes the data partition: the new system's image, the work
	// folder, and what goes to the top of the data partition at the restart.
	convertDir = "/.system-convert"
	// On the start-up partition: what the start-up step reads and records.
	convertESP     = "/boot/system-convert"
	convertJournal = convertESP + "/journal.json"
	convertUKI     = "convert.efi"
	oldUKI         = "alinux-old.efi"
	convertEntry   = "system-convert.conf"
	oldEntry       = "alinux-old.conf"
	// The folder the old alinux moves into, on the data partition.
	oldFolder = "alinux-old"
	// Slack between the data partition and the system copies, and the room the
	// evacuation keeps to work in, past what the 2% margin asks.
	convertAlign = 1 << 20
)

// conversion is the journal of one change, kept on the start-up partition: every
// step reads it, and writes it before and after what it does.
type conversion struct {
	Schema int    `json:"schema"`
	Target string `json:"target"` // the distribution's id, such as blinux
	Name   string `json:"name"`
	// Phase: prepared (online part done), offline (the restart's steps under way),
	// trial (the new system starts once), done, or undo / failed.
	Phase string `json:"phase"`
	// Step is the last step of the restart's part that finished, in offlineSteps.
	Step     string `json:"step,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	Error    string `json:"error,omitempty"`

	DiskUUID    string `json:"disk_uuid"`
	ESP         string `json:"esp_partuuid"`
	Root        string `json:"root_partuuid"` // becomes the data partition, same PARTUUID
	RootNumber  int    `json:"root_number"`
	RootStart   uint64 `json:"root_start"`   // in 512-byte sectors
	RootSectors uint64 `json:"root_sectors"` // before the change
	KeepBytes   uint64 `json:"keep_bytes"`   // the data partition's new size
	SlotBytes   uint64 `json:"slot_bytes"`
	SlotA       string `json:"slot_a_partuuid"`
	SlotB       string `json:"slot_b_partuuid"`
	ImageHash   string `json:"image_hash"`
	Deployment  string `json:"deployment"`
	// The two new partitions' numbers, the first free ones when it was planned.
	SlotANumber int    `json:"slot_a_number"`
	SlotBNumber int    `json:"slot_b_number"`
	RootLabel   string `json:"root_label"`          // the file system's, before
	PrevLoader  string `json:"previous_loader"`     // alinux's loader.conf
	UndoStep    string `json:"undo_step,omitempty"` // the last step back that finished
	Reason      string `json:"reason,omitempty"`    // why it is being undone
	// DataPlaceholder: the change made alinux-old/system-data; alinux had none.
	DataPlaceholder bool   `json:"data_placeholder,omitempty"`
	PreparedAt      string `json:"prepared_at"`
}

func readConversion() (conversion, error) {
	var c conversion
	err := readJSON(convertJournal, &c)
	return c, err
}

func (c *conversion) save() error {
	c.Schema = Schema
	if err := writeJSON(convertJournal, c); err != nil {
		return err
	}
	// A FAT boot partition may hold a rename in memory: the power can go any moment.
	syscall.Sync()
	return nil
}

// ConvertMain runs system-convert.
func ConvertMain(args []string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Print(convertUsage)
		return nil
	}
	if len(args) > 0 {
		switch args[0] {
		case "status":
			return convertStatus()
		case "internal-offline": // the one-time start-up image runs this
			return convertOffline()
		case "internal-resume": // at each start of the old alinux
			return convertResume()
		}
	}
	return convertPrepare(args)
}

const convertUsage = `Usage: system-convert --image FILE [--yes]
       system-convert status

Changes this machine into the system on an installer image, keeping every file,
account and setting: alinux into blinux or a layer on it such as clinux, and
blinux into a layer on it.

  --image FILE  the installer image of the system to change to (its .iso file)
  --yes         go ahead after showing the plan; without it, only the plan is shown

The machine keeps working while the room is made and the new system is built.
It then needs one restart. The new system starts once on trial: if it passes its
checks it stays and the old system is deleted; if not, the old system starts again.
Only upgrades: there is no way back down afterwards.
`

// convertPlan is what the person is shown before anything changes.
type convertPlan struct {
	target     Distro
	disk       string
	diskUUID   string
	esp, root  string // partition device paths
	rootUUID   string
	espUUID    string
	number     int
	start      uint64
	sectors    uint64
	rootBytes  uint64
	keep       uint64
	slot       uint64
	used       uint64
	free       uint64
	room       string
	inTail     evacuate.Result
	imageBytes uint64
	slotA      int // the new partitions' numbers
	slotB      int
	label      string
}

// convertTools are the programs the change runs on alinux.
var convertTools = []string{"bwrap", "unshare", "bsdtar", "rsync", "mkfs.ext4", "fallocate", "sgdisk", "resize2fs", "tune2fs", "e2fsck", "mkinitcpio", "pacman-key", "lsblk", "findmnt"}

func convertPrepare(args []string) error {
	fs := flag.NewFlagSet("system-convert", flag.ContinueOnError)
	image := fs.String("image", "", "installer image of the system to change to")
	yes := fs.Bool("yes", false, "go ahead after showing the plan")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := rootOnly(); err != nil {
		return err
	}
	if *image == "" {
		return errors.New("name the installer image of the system to change to: --image FILE")
	}
	if c, err := readConversion(); err == nil && c.Phase != "undone" && (c.Phase != "failed" || c.Step != "" && c.Step != "evacuate") {
		return fmt.Errorf("a change to %s is already under way (%s): see system-convert status", c.Name, c.Phase)
	}
	here, err := readDistro("/" + distroFile)
	src, err := openImage(*image)
	if err != nil {
		return err
	}
	defer src.close()
	target, err := readDistro(filepath.Join(src.root, imageDistroFile))
	if err != nil {
		return fmt.Errorf("the image's system: %w", err)
	}
	if here.twoCopies() {
		return layerPrepare(src, here, target, *yes)
	}
	if !target.twoCopies() {
		return fmt.Errorf("the image installs %s, which is not an upgrade of alinux", target.Name)
	}
	p, err := planConversion(target)
	if err != nil {
		return err
	}
	p.show()
	if !*yes {
		fmt.Println("\nNothing has changed. Run again with --yes to go ahead.")
		return nil
	}
	return p.prepare(src)
}

// planConversion checks the machine and finds the room.
func planConversion(target Distro) (convertPlan, error) {
	p := convertPlan{target: target}
	var missing []string
	for _, t := range convertTools {
		if _, err := exec.LookPath(t); err != nil {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		return p, fmt.Errorf("these programs are needed first: %s", strings.Join(missing, " "))
	}
	if !exists("/sys/firmware/efi/efivars") {
		return p, errors.New("the machine did not start through UEFI: the new system needs it")
	}
	parts, err := labelledParts()
	if err != nil {
		return p, err
	}
	p.esp, p.root = parts["system-esp"], parts["system-root"]
	if p.esp == "" || p.root == "" {
		return p, errors.New("this disk is not laid out as alinux's installer does it (system-esp and system-root)")
	}
	if dev, _ := output("findmnt", "-n", "-o", "SOURCE", "/"); dev != p.root {
		return p, errors.New("the running root is not the system-root partition")
	}
	if fstype, _ := output("findmnt", "-n", "-o", "FSTYPE", "/"); fstype != "ext4" {
		return p, fmt.Errorf("the root file system is %s: only ext4 can be changed in place", fstype)
	}
	if dev, _ := output("findmnt", "-n", "-o", "SOURCE", "/boot"); dev != p.esp {
		return p, errors.New("the start-up partition is not mounted at /boot")
	}
	if out, _ := output("findmnt", "-n", "-r", "-o", "TARGET,SOURCE", "--real"); true {
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && strings.HasPrefix(f[1], "/dev/") && !strings.HasPrefix(f[1], "/dev/loop") && f[0] != "/" && f[0] != "/boot" && !strings.HasPrefix(f[0], "/run/") {
				return p, fmt.Errorf("%s is a separate partition (%s): only one root and the start-up partition can be changed in place", f[0], f[1])
			}
		}
	}
	if p.disk, err = output("lsblk", "-n", "-d", "-p", "-o", "PKNAME", p.root); err != nil || p.disk == "" {
		return p, fmt.Errorf("the root's disk is not found: %v", err)
	}
	if p.diskUUID, err = output("lsblk", "-n", "-d", "-o", "PTUUID", p.disk); err != nil {
		return p, err
	}
	if p.rootUUID, err = output("lsblk", "-n", "-d", "-o", "PARTUUID", p.root); err != nil {
		return p, err
	}
	if p.espUUID, err = output("lsblk", "-n", "-d", "-o", "PARTUUID", p.esp); err != nil {
		return p, err
	}
	if p.label, err = output("lsblk", "-n", "-d", "-o", "LABEL", p.root); err != nil {
		return p, err
	}
	if p.slotA, p.slotB, err = freePartitionNumbers(p.disk); err != nil {
		return p, err
	}
	// The start-up partition holds the new system's start-up image and two small
	// ones for the change, besides alinux's own.
	var esp syscall.Statfs_t
	if err = syscall.Statfs("/boot", &esp); err != nil {
		return p, err
	}
	if espFree := esp.Bavail * uint64(esp.Bsize); espFree < 160<<20 {
		return p, fmt.Errorf("the start-up partition has %d MB free; the change needs 160 MB", espFree>>20)
	}
	name := filepath.Base(p.root)
	if p.number, err = sysInt("/sys/class/block/" + name + "/partition"); err != nil {
		return p, err
	}
	start, err := sysInt("/sys/class/block/" + name + "/start")
	if err != nil {
		return p, err
	}
	size, err := sysInt("/sys/class/block/" + name + "/size")
	if err != nil {
		return p, err
	}
	p.start, p.sectors = uint64(start), uint64(size)
	p.rootBytes = p.sectors * 512
	// The partitions after the root, if any, would be in the way.
	if out, _ := output("lsblk", "-n", "-r", "-o", "NAME,TYPE", p.disk); true {
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && f[1] == "part" && f[0] != name && f[0] != filepath.Base(p.esp) {
				if s, err := sysInt("/sys/class/block/" + f[0] + "/start"); err == nil && uint64(s) > p.start {
					return p, fmt.Errorf("another partition (%s) follows the root: not yet supported", f[0])
				}
			}
		}
	}
	p.slot = uint64(target.Disk.SystemGiB) << 30
	p.keep = (p.rootBytes - 2*p.slot - 2*convertAlign) / convertAlign * convertAlign
	var sf syscall.Statfs_t
	if err = syscall.Statfs("/", &sf); err != nil {
		return p, err
	}
	p.used = (sf.Blocks - sf.Bfree) * uint64(sf.Bsize)
	p.free = sf.Bavail * uint64(sf.Bsize)
	p.imageBytes = p.slot
	// What the new system needs before the restart: its image, the packages it is
	// made from, and room for the evacuation to work in.
	need := p.used + p.imageBytes + 3<<30 + p.keep/50
	if p.rootBytes <= 2*p.slot+(8<<30) || need > p.keep {
		return p, fmt.Errorf("not enough room: %s used, and %s needs %s for its two system copies and %s to build the first one; free %s first",
			gib(p.used), target.Name, gib(2*p.slot), gib(p.imageBytes+3<<30), gib(need-min(need, p.keep)))
	}
	p.inTail, err = evacuate.Run(evacuate.Options{Dev: p.root, Mount: "/", Keep: p.keep, Dry: true})
	if err != nil {
		return p, err
	}
	if p.inTail.Empty() {
		p.room = "the end of the disk is already empty: nothing is moved"
	} else {
		p.room = fmt.Sprintf("the last %s of the disk holds parts of %d files; they are moved forward while you work", gib(p.rootBytes-p.keep), p.inTail.Files+p.inTail.Inodes)
	}
	return p, nil
}

func (p convertPlan) show() {
	fmt.Printf("Change this machine to %s\n\n", p.target.Name)
	fmt.Printf("  Disk:      %s, %s for alinux now (%s used)\n", p.disk, gib(p.rootBytes), gib(p.used))
	fmt.Printf("  Room:      %s for two system copies of %s; %s\n", gib(2*p.slot), gib(p.slot), p.room)
	fmt.Printf("  Kept:      every file, account and setting; /home stays where it is\n")
	fmt.Printf("  Steps:     1. room made and %s built while you work\n", p.target.Name)
	fmt.Printf("             2. one restart: the disk is laid out and %s starts on trial\n", p.target.Name)
	fmt.Printf("             3. once it passes its checks, the old alinux is deleted\n")
	fmt.Printf("  If %s does not pass, the old alinux starts again and the change is undone.\n", p.target.Name)
	fmt.Printf("  This is an upgrade only: there is no way back down afterwards.\n")
}

// prepare is the online part: everything before the restart.
func (p convertPlan) prepare(src *imageSource) error {
	c := conversion{Target: p.target.ID, Name: p.target.Name, Phase: "preparing", DiskUUID: p.diskUUID, ESP: p.espUUID, Root: p.rootUUID,
		RootNumber: p.number, RootStart: p.start, RootSectors: p.sectors, KeepBytes: p.keep, SlotBytes: p.slot,
		SlotA: newPartUUID(), SlotB: newPartUUID(), SlotANumber: p.slotA, SlotBNumber: p.slotB, RootLabel: p.label, PreparedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := os.MkdirAll(convertESP, 0700); err != nil {
		return err
	}
	if err := c.save(); err != nil {
		return err
	}
	fail := func(err error) error {
		c.Phase, c.Error = "failed", err.Error()
		_ = c.save()
		return err
	}
	fmt.Println("\n1/4 Making room at the end of the disk")
	log, err := os.Create(filepath.Join(convertESP, "evacuate.log"))
	if err != nil {
		return fail(err)
	}
	r, err := evacuate.Run(evacuate.Options{Dev: p.root, Mount: "/", Keep: p.keep, Log: log})
	log.Close()
	if err != nil {
		return fail(fmt.Errorf("making room: %w", err))
	}
	// What a running program holds is moved at the restart, when nothing runs.
	fmt.Printf("    done; %d left for the restart\n", r.Inodes+r.Files+r.Folders)

	fmt.Println("2/4 Building", p.target.Name)
	if err = buildConverted(p, &c, src); err != nil {
		return fail(err)
	}
	fmt.Println("3/4 Preparing the restart")
	if err = prepareStartUp(&c); err != nil {
		return fail(err)
	}
	c.Phase = "prepared"
	if err = c.save(); err != nil {
		return fail(err)
	}
	if err = run("sync"); err != nil {
		return err
	}
	fmt.Printf("4/4 Ready. Restart when it suits you: the restart takes a few minutes longer than usual, then %s starts.\n", p.target.Name)
	return nil
}

// imageSource is an installer image, opened: root is its live system's files.
type imageSource struct {
	root   string
	mounts []string
}

func (s *imageSource) close() {
	for i := len(s.mounts) - 1; i >= 0; i-- {
		_ = run("umount", s.mounts[i])
		_ = os.Remove(s.mounts[i])
	}
}

// openImage mounts an installer image and its live system read-only.
func openImage(path string) (*imageSource, error) {
	s := &imageSource{}
	base, err := os.MkdirTemp("/run", "system-convert-image-")
	if err != nil {
		return nil, err
	}
	iso := filepath.Join(base, "iso")
	live := filepath.Join(base, "live")
	for _, d := range []string{iso, live} {
		if err = os.Mkdir(d, 0700); err != nil {
			return nil, err
		}
	}
	if err = run("mount", "-o", "ro,loop", path, iso); err != nil {
		return nil, fmt.Errorf("the image %s: %w", path, err)
	}
	s.mounts = append(s.mounts, iso)
	sfs, _ := filepath.Glob(filepath.Join(iso, "*/x86_64/airootfs.sfs"))
	if len(sfs) != 1 {
		s.close()
		return nil, errors.New("this is not an installer image: its live system is not found")
	}
	if err = run("mount", "-o", "ro,loop", "-t", "squashfs", sfs[0], live); err != nil {
		s.close()
		return nil, err
	}
	s.mounts = append(s.mounts, live)
	s.root = live
	return s, nil
}

func labelledParts() (map[string]string, error) {
	out, err := output("lsblk", "-n", "-r", "-p", "-o", "PATH,TYPE,PARTLABEL")
	if err != nil {
		return nil, err
	}
	parts := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && f[1] == "part" {
			if _, dup := parts[f[2]]; dup {
				return nil, fmt.Errorf("two partitions are named %s", f[2])
			}
			parts[f[2]] = f[0]
		}
	}
	return parts, nil
}

func sysInt(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

func gib(b uint64) string {
	if b < 10<<30 {
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d GB", b>>30)
}

func newPartUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func convertStatus() error {
	if exists(layerJournal) {
		return layerStatus()
	}
	c, err := readConversion()
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("No change of system is under way.")
		return nil
	}
	if err != nil {
		return err
	}
	words := map[string]string{
		"preparing": "being prepared",
		"prepared":  "ready: it happens at the next restart",
		"offline":   "under way at start-up",
		"trial":     "starting " + c.Name + " on trial",
		"done":      "done",
		"undo":      "being undone at the next restart",
		"undone":    "undone: this is alinux again",
		"failed":    "stopped",
	}
	fmt.Printf("Change to %s: %s\n", c.Name, words[c.Phase])
	if c.Reason != "" {
		fmt.Println("Reason:", c.Reason)
	} else if c.Error != "" && c.Phase != "undone" && c.Phase != "done" {
		fmt.Println("Reason:", c.Error)
	}
	return nil
}
