package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// buildConverted makes the new system in an image file on the running root, and its
// data (accounts, settings, the update's state) in convertDir/data, which becomes
// the top of the data partition at the restart.
func buildConverted(p convertPlan, c *conversion, src *imageSource) error {
	image := filepath.Join(convertDir, "system-a.img")
	work := filepath.Join(convertDir, "work")
	data := filepath.Join(convertDir, "data")
	for _, d := range []string{work, data} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return err
		}
	}
	if err := os.Chmod(data, 0755); err != nil {
		return err
	}
	// A build stopped half way starts again.
	for _, p := range []string{image, filepath.Join(data, "update"), filepath.Join(data, "state")} {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	if err := run("fallocate", "-l", strconv.FormatUint(p.slot, 10), image); err != nil {
		return err
	}
	if err := run("mkfs.ext4", "-q", "-F", "-L", "system-a", image); err != nil {
		return err
	}
	base, err := os.MkdirTemp("/run", "system-convert-")
	if err != nil {
		return err
	}
	defer os.Remove(base)
	root := filepath.Join(base, "root")
	if err = os.Mkdir(root, 0755); err != nil {
		return err
	}
	defer os.Remove(root)
	if err = run("mount", "-o", "loop", image, root); err != nil {
		return err
	}
	defer func() { _ = run("umount", "-R", root) }()
	for _, d := range []string{"system-data", "boot"} {
		if err = os.MkdirAll(filepath.Join(root, d), 0755); err != nil {
			return err
		}
	}
	if err = run("mount", "--bind", data, filepath.Join(root, "system-data")); err != nil {
		return err
	}
	if err = run("mount", "--bind", "/boot", filepath.Join(root, "boot")); err != nil {
		return err
	}
	// The image knows the new layer's signing keys; alinux's keyring may not.
	keyring := filepath.Join(work, "gnupg")
	if err = os.RemoveAll(keyring); err != nil {
		return err
	}
	// The image's own is made when it starts; here it is made from its keys the same way.
	if err = os.MkdirAll(keyring, 0700); err != nil {
		return err
	}
	if err = run("pacman-key", "--gpgdir", keyring, "--init"); err != nil {
		return err
	}
	if err = run("pacman-key", "--gpgdir", keyring, "--populate-from", filepath.Join(src.root, "usr/share/pacman/keyrings"), "--populate"); err != nil {
		return err
	}
	saved := pacmanKeyring
	pacmanKeyring = keyring
	defer func() { pacmanKeyring = saved }()

	// The drivers this machine was found to need.
	hardware, err := readHardwareList(hardwareList)
	if err != nil || len(hardware) == 0 {
		hardware, err = detectHardware(installedOwners)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Warning: some drivers were not found:", err)
		}
	}
	offline := filepath.Join(src.root, "usr/share/system-update/offline-install")
	keep, err := offlineSelection(work, offline, append([]string{p.target.ID}, hardware...))
	if err != nil {
		return err
	}
	planParts(p.target, work, hardware)
	archives, err := acquireOffline(work, filepath.Join(data, "cache/arch"), offline, keep)
	if err != nil {
		return err
	}
	if err = assemble(root, work, archives, false); err != nil {
		return err
	}
	if err = checkOwnPrograms(root); err != nil {
		return err
	}
	// What a new installation starts with; alinux's own settings then go over it.
	for p, content := range map[string]string{"etc/systemd/network/20-system.network": "# system-config: default\n[Match]\nName=en* eth* wl*\n[Network]\nDHCP=yes\n", "etc/iwd/main.conf": "[General]\nEnableNetworkConfiguration=false\n"} {
		if err = durableWrite(filepath.Join(root, p), []byte(content), 0644); err != nil {
			return err
		}
	}
	if err = carryAccounts("/", root); err != nil {
		return fmt.Errorf("accounts: %w", err)
	}
	if err = carrySettings("/", root); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	// The loader already on the start-up partition stays; it is signed with the
	// machine's own keys, which are made now, on the data partition.
	keys := filepath.Join(root, secureBootKeys)
	if !exists(keys) {
		if err = makeSecureBootKeys(keys); err != nil {
			return err
		}
	}
	if err = signLoader(keys, "/boot"); err != nil {
		return err
	}
	i := Installation{Schema: Schema, DiskUUID: p.diskUUID, ESP: p.espUUID, Data: p.rootUUID, Slots: map[string]string{"a": c.SlotA, "b": c.SlotB}}
	if c.Deployment, err = initializeAt(root, i, "a"); err != nil {
		return err
	}
	overrides := filepath.Join(data, "state/etc-overrides")
	if err = writeHardwareList(filepath.Join(overrides, strings.TrimPrefix(hardwareList, "/etc/")), hardware); err != nil {
		return err
	}
	if err = copyTree(filepath.Join(src.root, "usr/share/system-update/repository"), filepath.Join(root, ownRepository)); err != nil {
		return err
	}
	transaction := filepath.Join(data, "update/initial-transaction")
	for _, name := range []string{"archives.json", "repositories.json", "package-urls.txt"} {
		if err = copyFile(filepath.Join(work, name), filepath.Join(transaction, name)); err != nil {
			return err
		}
	}
	if err = run("umount", "-R", root); err != nil {
		return err
	}
	if err = os.RemoveAll(work); err != nil {
		return err
	}
	if err = run("sync"); err != nil {
		return err
	}
	if c.ImageHash, err = hashFile(image); err != nil {
		return err
	}
	return c.save()
}

// carryAccounts adds the people's accounts of the system at from to the new system
// at to: their passwd and shadow lines, their own groups, and their membership of
// the groups both systems have (wheel, for administration).
func carryAccounts(from, to string) error {
	read := func(root, name string) ([][]string, error) {
		b, err := os.ReadFile(filepath.Join(root, "etc", name))
		if err != nil {
			return nil, err
		}
		var rows [][]string
		for _, line := range strings.Split(string(b), "\n") {
			if line != "" {
				rows = append(rows, strings.Split(line, ":"))
			}
		}
		return rows, nil
	}
	write := func(name string, rows [][]string, mode os.FileMode) error {
		var b strings.Builder
		for _, r := range rows {
			b.WriteString(strings.Join(r, ":") + "\n")
		}
		return durableWrite(filepath.Join(to, "etc", name), []byte(b.String()), mode)
	}
	person := func(id string) bool {
		n, err := strconv.Atoi(id)
		return err == nil && n >= 1000 && n < 60000
	}
	oldPasswd, err := read(from, "passwd")
	if err != nil {
		return err
	}
	newPasswd, err := read(to, "passwd")
	if err != nil {
		return err
	}
	has := func(rows [][]string, name string) bool {
		return slices.ContainsFunc(rows, func(r []string) bool { return r[0] == name })
	}
	var people []string
	gids := map[string]bool{}
	for _, r := range oldPasswd {
		if len(r) == 7 && person(r[2]) {
			if !has(newPasswd, r[0]) {
				newPasswd = append(newPasswd, r)
			}
			people = append(people, r[0])
			gids[r[3]] = true
		}
	}
	if len(people) == 0 {
		return errors.New("no person's account was found")
	}
	oldShadow, err := read(from, "shadow")
	if err != nil {
		return err
	}
	newShadow, err := read(to, "shadow")
	if err != nil {
		return err
	}
	for _, r := range oldShadow {
		if slices.Contains(people, r[0]) && !has(newShadow, r[0]) {
			newShadow = append(newShadow, r)
		}
	}
	for _, name := range []string{"group", "gshadow"} {
		oldRows, err := read(from, name)
		if err != nil {
			if name == "gshadow" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		newRows, err := read(to, name)
		if err != nil {
			return err
		}
		const members = 3 // the last field of both: name:password:gid or admins:members
		ownGroup := map[string]bool{}
		if name == "group" {
			for _, r := range oldRows {
				if len(r) == 4 && gids[r[2]] {
					ownGroup[r[0]] = true
				}
			}
		} else {
			grp, _ := read(from, "group")
			for _, r := range grp {
				if len(r) == 4 && gids[r[2]] {
					ownGroup[r[0]] = true
				}
			}
		}
		for _, r := range oldRows {
			if len(r) <= members {
				continue
			}
			if ownGroup[r[0]] {
				if !has(newRows, r[0]) {
					newRows = append(newRows, r)
				}
				continue
			}
			// Membership of a group the new system has too.
			for _, m := range strings.Split(r[members], ",") {
				if !slices.Contains(people, m) {
					continue
				}
				for j, nr := range newRows {
					if nr[0] == r[0] && len(nr) > members {
						list := []string{}
						if nr[members] != "" {
							list = strings.Split(nr[members], ",")
						}
						if !slices.Contains(list, m) {
							newRows[j][members] = strings.Join(append(list, m), ",")
						}
					}
				}
			}
		}
		mode := os.FileMode(0644)
		if name == "gshadow" {
			mode = 0600
		}
		if err = write(name, newRows, mode); err != nil {
			return err
		}
	}
	if err = write("passwd", newPasswd, 0644); err != nil {
		return err
	}
	if err = write("shadow", newShadow, 0600); err != nil {
		return err
	}
	for _, name := range []string{"subuid", "subgid"} {
		if src := filepath.Join(from, "etc", name); exists(src) {
			if err = copyFile(src, filepath.Join(to, "etc", name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// carrySettings copies the machine's own settings: its name, identity, language,
// keyboard, time zone, networks, Wi-Fi, Bluetooth pairings, SSH host keys and
// system-config's state. Package defaults stay the new system's own.
func carrySettings(from, to string) error {
	for _, p := range []string{"etc/machine-id", "etc/hostname", "etc/locale.conf", "etc/vconsole.conf", "etc/localtime", "etc/systemd/network", "etc/iwd", "etc/system-update.d/extra-packages.txt"} {
		src := filepath.Join(from, p)
		info, err := os.Lstat(src)
		if err != nil {
			continue
		}
		dst := filepath.Join(to, p)
		if info.IsDir() {
			err = copyTree(src, dst)
		} else {
			if err = os.Remove(dst); err != nil && !os.IsNotExist(err) {
				return err
			}
			err = copyFile(src, dst)
		}
		if err != nil {
			return err
		}
	}
	keys, err := filepath.Glob(filepath.Join(from, "etc/ssh/ssh_host_*"))
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err = copyFile(k, filepath.Join(to, "etc/ssh", filepath.Base(k))); err != nil {
			return err
		}
	}
	for _, p := range sharedVarPaths {
		src := filepath.Join(from, "var", p)
		if p == "log" || !exists(src) {
			continue
		}
		if err = copyTree(src, filepath.Join(to, "var", p)); err != nil {
			return err
		}
	}
	return nil
}
