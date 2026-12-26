package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// alinux is as close to Arch as it can be: a start-up partition and one root, updated
// in place by pacman. The kernel that ran before an update is kept, with its modules,
// so that a machine the new one does not start on can start the old one once
// ("system-update back"). blinux and the systems made on it have two system copies,
// each checked in a container before it is used; the rest of this package is about those.
//
// The start-up partition holds systemd-boot and one start-up image (UKI) per kernel,
// which systemd-boot finds without entries: the current one and the previous one.

const (
	currentUKI  = "alinux.efi"
	previousUKI = "alinux-previous.efi"
	// keptKernel holds the previous kernel's modules while pacman replaces them, and
	// its version.
	keptKernel = "/var/lib/system-update/kernel"
)

// twoCopies tells the layouts apart: blinux's and its spinoffs', or alinux's.
func (d Distro) twoCopies() bool { return d.ID == "blinux" || d.Parent == "blinux" }

// simpleMinimum is the smallest disk for alinux's layout: the start-up partition, the
// system and room for in-place updates.
func (d Distro) simpleMinimum() int64 { return 512<<20 + int64(d.Disk.SystemGiB+4)<<30 }

// installSimple erases the disk and installs alinux's layout on it.
func installSimple(distro Distro, diskPath, user, password string, machine machineSettings) error {
	progress.step("disk")
	fmt.Println("Erasing explicitly selected installation disk:", diskPath)
	if err := run("sgdisk", "--zap-all", diskPath); err != nil {
		return err
	}
	if err := run("sgdisk", "-n", "1:0:+512M", "-t", "1:EF00", "-c", "1:system-esp", "-n", "2:0:0", "-t", "2:8300", "-c", "2:system-root", diskPath); err != nil {
		return err
	}
	if err := run("partprobe", diskPath); err != nil {
		return err
	}
	if err := run("udevadm", "settle"); err != nil {
		return err
	}
	parts, err := partitionsByLabel(diskPath)
	if err != nil {
		return err
	}
	esp, rootDev := parts["system-esp"], parts["system-root"]
	if esp == "" || rootDev == "" {
		return fmt.Errorf("the new partitions of %s are not found", diskPath)
	}
	if err = run("mkfs.fat", "-F32", esp); err != nil {
		return err
	}
	if err = run("mkfs.ext4", "-F", "-L", "system-root", rootDev); err != nil {
		return err
	}
	rootUUID, err := output("blkid", "-s", "UUID", "-o", "value", rootDev)
	if err != nil {
		return err
	}
	espUUID, err := output("blkid", "-s", "UUID", "-o", "value", esp)
	if err != nil {
		return err
	}
	runtime, err := os.MkdirTemp("/run", "system-install-")
	if err != nil {
		return err
	}
	defer os.Remove(runtime)
	root := filepath.Join(runtime, "root")
	if err = os.Mkdir(root, 0755); err != nil {
		return err
	}
	defer os.Remove(root)
	if err = run("mount", rootDev, root); err != nil {
		return err
	}
	defer func() { _ = run("umount", "-R", root) }()
	work := filepath.Join(root, ".system-install")
	if err = os.Mkdir(work, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	fmt.Println("Installing", distro.Name+"; logs:", work)
	// The image carries every driver; the system gets its own machine's.
	const offline = "/usr/share/system-update/offline-install"
	progress.step("packages")
	hardware, err := detectHardware(installedOwners)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Warning: some drivers were not found:", err)
	}
	keep, err := offlineSelection(work, offline, append([]string{distro.ID}, hardware...))
	if err != nil {
		return err
	}
	planParts(distro, work, hardware)
	archives, err := acquireOffline(work, filepath.Join(work, "cache"), offline, keep)
	if err != nil {
		return err
	}
	if err = assemble(root, work, archives, false); err != nil {
		return err
	}
	progress.step("account")
	if err = sandbox(root, "/usr/bin/useradd", "--create-home", "--groups", "wheel", "--shell", "/bin/bash", user); err != nil {
		return err
	}
	if err = lingerWithTerminal(root, user); err != nil {
		return err
	}
	c := sandboxCommand(context.Background(), root, "/usr/bin/chpasswd")
	c.Stdin, c.Stderr = strings.NewReader(user+":"+password+"\n"), os.Stderr
	if err = c.Run(); err != nil {
		return fmt.Errorf("setting the password failed: %w", err)
	}
	if err = sandbox(root, "/usr/bin/passwd", "--lock", "root"); err != nil {
		return err
	}
	conf, err := os.ReadFile(filepath.Join(root, "etc/pacman.conf"))
	if err != nil {
		return err
	}
	files := map[string]string{
		"etc/sudoers.d/system-wheel":            "%wheel ALL=(ALL:ALL) ALL\n",
		"etc/systemd/network/20-system.network": "# system-config: default\n[Match]\nName=en* eth* wl*\n[Network]\nDHCP=yes\n",
		"etc/iwd/main.conf":                     "[General]\nEnableNetworkConfiguration=false\n",
		"usr/lib/os-release":                    distro.osRelease(),
		"etc/fstab":                             "UUID=" + rootUUID + " / ext4 rw,relatime 0 1\nUUID=" + espUUID + " /boot vfat rw,umask=0077 0 2\n",
		"etc/kernel/cmdline":                    "root=UUID=" + rootUUID + " rw quiet\n",
		"etc/mkinitcpio.d/linux.preset":         "# system-update: the start-up image systemd-boot finds; the one before is kept as " + previousUKI + "\nPRESETS=('default')\nALL_kver='/boot/vmlinuz-linux'\ndefault_uki='/boot/EFI/Linux/" + currentUKI + "'\n",
		"etc/pacman.conf":                       withOwnRepository(string(conf), distro.server()),
		// Every driver the image may need is in the start-up image: it starts on
		// another machine too.
		"etc/mkinitcpio.conf": "MODULES=()\nBINARIES=()\nFILES=()\nHOOKS=(base udev microcode modconf kms keyboard keymap block filesystems fsck)\nCOMPRESSION=\"zstd\"\n",
	}
	for p, content := range files {
		mode := os.FileMode(0644)
		if strings.Contains(p, "sudoers") {
			mode = 0440
		}
		if err = durableWrite(filepath.Join(root, p), []byte(content), mode); err != nil {
			return err
		}
	}
	if err = writeHardwareList(filepath.Join(root, hardwareList), hardware); err != nil {
		return err
	}
	if err = machine.write(root); err != nil {
		return err
	}
	if err = sandbox(root, "/usr/bin/systemd-machine-id-setup"); err != nil {
		return err
	}
	// The same services as the two-copy layout's, but its own checks: the firewall from the
	// first start, logs rotated, Bluetooth when a desktop brings it. Not the QEMU guest agent:
	// its udev rule starts it in a VM, and a real machine would wait for its device.
	for _, unit := range []string{"systemd-networkd.service", "systemd-resolved.service", "iwd.service", "systemd-timesyncd.service",
		"system-configd.service", "system-config-firewall.service", "logrotate.timer", "bluetooth.service"} {
		if exists(filepath.Join(root, "usr/lib/systemd/system", unit)) {
			if err = sandbox(root, "/usr/bin/systemctl", "enable", unit); err != nil {
				return err
			}
		}
	}
	if err = sandbox(root, "/usr/bin/systemctl", "set-default", distro.target()); err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(root, "etc/resolv.conf")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err = os.Symlink("/run/systemd/resolve/stub-resolv.conf", filepath.Join(root, "etc/resolv.conf")); err != nil {
		return err
	}
	if err = copyTree("/usr/share/system-update/repository", filepath.Join(root, ownRepository)); err != nil {
		return err
	}
	// The start-up partition, with the kernel where the kernel package puts it.
	boot := filepath.Join(root, "boot")
	if err = os.RemoveAll(boot); err != nil {
		return err
	}
	if err = os.Mkdir(boot, 0755); err != nil {
		return err
	}
	if err = run("mount", "-o", "umask=0077", esp, boot); err != nil {
		return err
	}
	kernel, err := installedKernel(root)
	if err != nil {
		return err
	}
	if err = copyFile(filepath.Join(root, "usr/lib/modules", kernel, "vmlinuz"), filepath.Join(boot, "vmlinuz-linux")); err != nil {
		return err
	}
	progress.step("boot")
	if err = os.MkdirAll(filepath.Join(boot, "EFI/Linux"), 0755); err != nil {
		return err
	}
	if err = sandbox(root, "/usr/bin/mkinitcpio", "-P"); err != nil {
		return err
	}
	if err = run("bootctl", "--esp-path="+boot, "--no-variables", "install"); err != nil {
		return err
	}
	if err = durableWrite(filepath.Join(boot, "loader/loader.conf"), []byte("default "+currentUKI+"\ntimeout 3\n"), 0644); err != nil {
		return err
	}
	if err = os.RemoveAll(work); err != nil {
		return err
	}
	if err = run("sync", "-f", root); err != nil {
		return err
	}
	fmt.Println(distro.Name+" is installed. Remove the installer and reboot; log in as", user)
	return nil
}

// partitionsByLabel names a disk's partitions by their GPT names.
func partitionsByLabel(disk string) (map[string]string, error) {
	out, err := output("lsblk", "-n", "-r", "-o", "PATH,PARTLABEL", disk)
	if err != nil {
		return nil, err
	}
	parts := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			parts[f[1]] = f[0]
		}
	}
	return parts, nil
}

// withOwnRepository puts the layers' and the spinoff's repository before Arch's, so
// that their packages win.
func withOwnRepository(conf, server string) string {
	own := "[system]\nSigLevel = Required\nServer = " + server + "\n\n"
	if strings.Contains(conf, "\n[system]\n") {
		return conf
	}
	if i := strings.Index(conf, "\n[core]"); i >= 0 {
		return conf[:i+1] + own + conf[i+1:]
	}
	return conf + "\n" + own
}

// installedKernel is the version of the kernel the linux package installed under root.
func installedKernel(root string) (string, error) {
	if root == "/" {
		// The previous kernel's modules, put back, look like a package's: pacman knows.
		out, err := output("pacman", "-Qlq", "linux")
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(out, "\n") {
			if v, ok := strings.CutPrefix(line, "/usr/lib/modules/"); ok {
				if v, ok = strings.CutSuffix(v, "/vmlinuz"); ok && !strings.Contains(v, "/") {
					return v, nil
				}
			}
		}
		return "", errors.New("the linux package has no kernel")
	}
	dirs, err := filepath.Glob(filepath.Join(root, "usr/lib/modules/*/pkgbase"))
	if err != nil {
		return "", err
	}
	for _, p := range dirs {
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) == "linux" {
			return filepath.Base(filepath.Dir(p)), nil
		}
	}
	return "", errors.New("no kernel of the linux package is installed")
}

func runningKernel() string {
	out, _ := output("uname", "-r")
	return out
}

// simpleMain is system-update on alinux's layout.
func simpleMain(d Distro, intent string, asJSON bool) error {
	switch intent {
	case "status":
		return simpleStatus(asJSON)
	case "back":
		if err := rootOnly(); err != nil {
			return err
		}
		if !exists("/boot/EFI/Linux/" + previousUKI) {
			return errors.New("there is no previous kernel to go back to")
		}
		if err := run("bootctl", "set-oneshot", previousUKI); err != nil {
			return err
		}
		fmt.Println("The previous kernel starts at the next restart, once. An update makes it current again.")
		return nil
	}
	if err := rootOnly(); err != nil {
		return err
	}
	seeds, err := packageSeeds()
	if err != nil {
		return err
	}
	seeds = append(seeds, updateHardware("/var/cache/system-update/packages")...)
	yes := []string{}
	if assumeYes {
		yes = append(yes, "--noconfirm")
	}
	before := runningKernel()
	// The keys first, as Arch advises: new packages may be signed by new packagers.
	if err = run("pacman", append([]string{"-Sy", "--needed", "archlinux-keyring", "system-keyring"}, yes...)...); err != nil {
		return err
	}
	if err = run("pacman", append(append([]string{"-Su", "--needed"}, yes...), seeds...)...); err != nil {
		return err
	}
	if after, _ := installedKernel("/"); after != "" && after != before {
		fmt.Println("A new kernel,", after+", starts at the next restart. The one running now stays as the previous one.")
	}
	return nil
}

func simpleStatus(asJSON bool) error {
	var out struct {
		Running  *systemInfo `json:"running,omitempty"`
		Next     *systemInfo `json:"next,omitempty"`
		Previous *systemInfo `json:"previous,omitempty"`
		Working  bool        `json:"working"`
	}
	info := func(version string) *systemInfo {
		st, err := os.Stat(filepath.Join("/usr/lib/modules", version))
		if version == "" || err != nil {
			return nil
		}
		return &systemInfo{version, st.ModTime()}
	}
	running := runningKernel()
	out.Running = info(running)
	if installed, _ := installedKernel("/"); installed != running {
		out.Next = info(installed)
	}
	if b, err := os.ReadFile(filepath.Join(keptKernel, "previous")); err == nil && exists("/boot/EFI/Linux/"+previousUKI) {
		if v := strings.TrimSpace(string(b)); v != running {
			out.Previous = info(v)
		}
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	fmt.Println("Running kernel:", running)
	if out.Next != nil {
		fmt.Println("After the next restart:", out.Next.Kernel)
	}
	if out.Previous != nil {
		fmt.Println("Previous kernel (system-update back):", out.Previous.Kernel)
	}
	return nil
}

// kernelHook keeps the previous kernel on alinux's layout, around pacman's change of
// the linux package: before it, the running kernel's start-up image and modules are
// saved; after it, the modules are put back where the old kernel looks for them, and
// those of older kernels go.
func kernelHook(when string) error {
	d, err := readDistro("/" + distroFile)
	if err != nil || d.twoCopies() {
		return err // two copies: every system is built whole, nothing to keep
	}
	running := runningKernel()
	saved := filepath.Join(keptKernel, "modules")
	switch when {
	case "pre":
		installed, _ := installedKernel("/")
		if running == "" || installed != running || !exists(filepath.Join("/usr/lib/modules", running)) {
			return nil // the running kernel is already the previous one, or gone
		}
		if err = os.RemoveAll(saved); err != nil {
			return err
		}
		if err = os.MkdirAll(saved, 0700); err != nil {
			return err
		}
		if err = run("cp", "-a", filepath.Join("/usr/lib/modules", running), saved+"/"); err != nil {
			return err
		}
		if exists("/boot/EFI/Linux/" + currentUKI) {
			if err = copyFile("/boot/EFI/Linux/"+currentUKI, "/boot/EFI/Linux/"+previousUKI); err != nil {
				return err
			}
		}
		return durableWrite(filepath.Join(keptKernel, "previous"), []byte(running+"\n"), 0644)
	case "post":
		b, err := os.ReadFile(filepath.Join(keptKernel, "previous"))
		if err != nil {
			return nil
		}
		previous := strings.TrimSpace(string(b))
		if p := filepath.Join("/usr/lib/modules", previous); previous != "" && !exists(p) && exists(filepath.Join(saved, previous)) {
			if err = run("cp", "-a", filepath.Join(saved, previous), "/usr/lib/modules/"); err != nil {
				return err
			}
		}
		// Kernels that are neither a package's nor the previous one.
		installed, _ := installedKernel("/")
		dirs, _ := filepath.Glob("/usr/lib/modules/*")
		for _, dir := range dirs {
			v := filepath.Base(dir)
			if v == installed || v == previous || v == running {
				continue
			}
			if err := exec.Command("pacman", "-Qqo", dir).Run(); err != nil {
				_ = os.RemoveAll(dir)
			}
		}
		return nil
	}
	return errors.New("expected pre or post")
}
