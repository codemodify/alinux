package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// prepareStartUp makes the restart's two start-up images from alinux's own kernel:
// the one-time image that does the change, and the old alinux's, which starts it
// from its folder on the data partition. The loader's default then is the change:
// a power cut at any point after this starts it again.
func prepareStartUp(c *conversion) error {
	kernels, err := filepath.Glob("/usr/lib/modules/*/vmlinuz")
	if err != nil {
		return err
	}
	if len(kernels) != 1 {
		return fmt.Errorf("expected one installed kernel, found %d", len(kernels))
	}
	kver := filepath.Base(filepath.Dir(kernels[0]))
	conf, err := os.ReadFile("/etc/mkinitcpio.conf")
	if err != nil {
		return err
	}
	hooksLine := regexp.MustCompile(`(?m)^HOOKS=\((.*)\)\s*$`)
	m := hooksLine.FindSubmatch(conf)
	if m == nil {
		return errors.New("/etc/mkinitcpio.conf names no HOOKS")
	}
	// Both images start only this machine: its own drivers are enough.
	var hooks []string
	fields := strings.Fields(string(m[1]))
	after := "base"
	if strings.Contains(" "+string(m[1])+" ", " udev ") {
		after = "udev"
	}
	for _, h := range fields {
		if h == "autodetect" || h == "fsck" {
			continue
		}
		hooks = append(hooks, h)
		if h == after {
			hooks = append(hooks, "autodetect")
		}
	}
	cmdline, err := os.ReadFile("/etc/kernel/cmdline")
	if err != nil {
		return err
	}
	options := strings.Join(strings.Fields(string(cmdline)), " ")
	work := filepath.Join(convertDir, "start-up")
	if err = os.MkdirAll(work, 0700); err != nil {
		return err
	}
	images := []struct{ hook, options, uki string }{
		{"system-rootdir", options + " rootdir=" + oldFolder, "/boot/EFI/alinux-old/" + oldUKI},
		{"system-convert", "system.convert=1 console=tty0 console=ttyS0,115200", filepath.Join(convertESP, convertUKI)},
	}
	for _, i := range images {
		name := filepath.Join(work, i.hook)
		text := hooksLine.ReplaceAll(conf, []byte("HOOKS=("+strings.Join(append(append([]string(nil), hooks...), i.hook), " ")+")"))
		if err = durableWrite(name+".conf", text, 0644); err != nil {
			return err
		}
		if err = durableWrite(name+".cmdline", []byte(i.options+"\n"), 0644); err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(i.uki), 0755); err != nil {
			return err
		}
		if err = run("mkinitcpio", "-c", name+".conf", "-k", kver, "--cmdline", name+".cmdline", "-U", i.uki); err != nil {
			return fmt.Errorf("the start-up image %s: %w", filepath.Base(i.uki), err)
		}
	}
	entries := map[string]string{
		oldEntry:     "title alinux, before the change\nefi /EFI/alinux-old/" + oldUKI + "\n",
		convertEntry: "title Changing to " + c.Name + "\nefi " + strings.TrimPrefix(convertESP, "/boot") + "/" + convertUKI + "\n",
	}
	for name, text := range entries {
		if err = durableWrite(filepath.Join("/boot/loader/entries", name), []byte(text), 0644); err != nil {
			return err
		}
	}
	loader, err := os.ReadFile("/boot/loader/loader.conf")
	if err != nil {
		return err
	}
	if c.PrevLoader == "" || !strings.Contains(string(loader), convertEntry) {
		c.PrevLoader = string(loader)
	}
	if err = c.save(); err != nil {
		return err
	}
	// The firmware's own default would win over loader.conf.
	if err = removeLoaderEntryVariable("Default"); err != nil {
		return err
	}
	return writeLoaderDefault(convertEntry)
}

// convertResume runs at each start of alinux while a change is recorded.
func convertResume() error {
	c, err := readConversion()
	if errors.Is(err, os.ErrNotExist) || exists("/usr/lib/system-update/core-id") {
		return nil
	}
	if err != nil {
		return err
	}
	switch cmdline()["rootdir"] {
	case oldFolder:
		// The old alinux, from its folder: the new system did not start or pass.
		if c.Phase == "trial" || c.Phase == "offline" {
			if c.Error == "" {
				c.Error = c.Name + " did not start"
			}
			c.Phase, c.UndoStep, c.Attempts = "undo", "", 0
			if c.Reason == "" {
				c.Reason = c.Error
			}
			if err = c.save(); err != nil {
				return err
			}
		}
		if c.Phase == "undo" {
			fmt.Printf("system-convert: %s did not pass (%s). The change is undone at the next restart.\n", c.Name, c.Error)
			return writeLoaderDefault(convertEntry)
		}
	case "":
		switch c.Phase {
		case "prepared":
			fmt.Printf("system-convert: ready; %s starts after the next restart.\n", c.Name)
		case "failed", "undone":
			if c.Phase == "failed" && c.Step != "" && c.Step != "evacuate" {
				return nil
			}
			// What the change made on alinux goes: alinux has all its room back.
			for _, p := range []string{"/.evacuate", convertDir, "/boot/EFI/alinux-old", filepath.Join(convertESP, convertUKI), "/boot/loader/entries/" + convertEntry, "/boot/loader/entries/" + oldEntry} {
				if err = os.RemoveAll(p); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// convertTrial is the new system's first start after the change. It reports
// whether a change was under way: then the usual health check is not run.
func convertTrial(s Store) (bool, error) {
	c, err := readConversion()
	// The system the change made is running: the change is on trial, even if the
	// power went before the journal said so.
	if err != nil || c.Deployment == "" || cmdline()["system.deployment"] != c.Deployment || c.Phase != "trial" && c.Phase != "offline" {
		cleanupConverted()
		return false, nil
	}
	var d Deployment
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if d, err = healthChecks(s); err == nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		c.Phase, c.UndoStep, c.Attempts = "undo", "", 0
		c.Error = c.Name + " did not pass its checks: " + err.Error()
		c.Reason = c.Error
		_ = c.save()
		_ = writeLoaderDefault(oldEntry)
		_ = removeLoaderEntryVariable("Default")
		_ = run("systemctl", "reboot", "--no-block")
		return true, err
	}
	d.PhysicalHealthy = true
	if err = s.put(d); err != nil {
		return true, err
	}
	if err = (firmwareSelection{}).setDefault(d.ID); err != nil {
		return true, err
	}
	c.Phase = "done"
	if err = c.save(); err != nil {
		return true, err
	}
	record := map[string]string{"from": "alinux", "to": c.Target, "prepared": c.PreparedAt, "done": time.Now().UTC().Format(time.RFC3339)}
	if err = writeJSON(filepath.Join(Metadata, "converted.json"), record); err != nil {
		return true, err
	}
	// The old alinux goes, with its start-up files.
	trash := filepath.Join(Data, convertDir, "old")
	if old := filepath.Join(Data, oldFolder); exists(old) {
		if err = os.MkdirAll(filepath.Dir(trash), 0700); err != nil {
			return true, err
		}
		if err = os.Rename(old, trash); err != nil {
			return true, err
		}
	}
	for _, p := range []string{"/boot/loader/entries/" + oldEntry, "/boot/loader/entries/" + convertEntry, "/boot/EFI/alinux-old", "/boot/EFI/alinux-before", "/boot/vmlinuz-linux", "/boot/initramfs-linux.img", "/boot/initramfs-linux-fallback.img", "/boot/intel-ucode.img", "/boot/amd-ucode.img", convertESP} {
		if err = os.RemoveAll(p); err != nil {
			return true, err
		}
	}
	_ = os.Remove("/boot/EFI/Linux")
	if err = run("sync", "-f", "/boot"); err != nil {
		return true, err
	}
	fmt.Printf("system-convert: %s passed its checks; the old alinux is deleted\n", c.Name)
	if err = markBootHealthy(d.ID); err != nil {
		return true, err
	}
	cleanupConverted()
	return true, nil
}

// cleanupConverted deletes what is left of an old alinux, if a start was cut short.
func cleanupConverted() {
	p := filepath.Join(Data, convertDir)
	if exists(p) && !exists(convertJournal) {
		if err := os.RemoveAll(p); err != nil {
			fmt.Fprintln(os.Stderr, "system-convert: the old alinux could not all be deleted:", err)
		}
	}
}

// convertWatchdog sends a new system that never finished starting back to the old
// alinux, which undoes the change.
func convertWatchdog() (bool, error) {
	c, err := readConversion()
	if err != nil || c.Phase != "trial" {
		return false, nil
	}
	c.Phase, c.UndoStep, c.Attempts = "undo", "", 0
	c.Error = c.Name + " did not finish starting in time"
	c.Reason = c.Error
	_ = c.save()
	_ = writeLoaderDefault(oldEntry)
	_ = removeLoaderEntryVariable("Default")
	return true, run("systemctl", "reboot", "--no-block")
}
