package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// verifyNonceFile holds, in the container that checks a new system, the word that
// proves the result is that check's.
const verifyNonceFile = "/run/system-verify/nonce"

// verifyDeploymentFile names, in that container, the system being checked.
const verifyDeploymentFile = "/run/system-verify/deployment"

// verifyNonce is the check's word in the container that checks a new system, or
// nothing on a machine started for real.
func verifyNonce() string {
	b, err := os.ReadFile(verifyNonceFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// verifyContainer starts the new system in a container (systemd-nspawn), on a copy of
// this machine's state, and has it run its health checks once it has started. Its
// kernel is not tried here: the boot counter does that on the real machine, which
// returns to this system if the new one does not start.
func verifyContainer(s Store, i Installation, d *Deployment, work string) (result error) {
	dev, err := resolvePartition(i, d.PartUUID)
	if err != nil {
		return err
	}
	// Candidate root is unmounted; a retained running root must be immutable.
	if mountedDevice(dev) {
		opts, err := output("findmnt", "-n", "-o", "OPTIONS", "-S", dev)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(opts, "\n") {
			if !strings.Contains(","+line+",", ",ro,") {
				return errors.New("cannot verify a mutable core backing device")
			}
		}
	}
	actualHash, err := hashFile(dev)
	if err != nil {
		return err
	}
	if d.CoreHash != "" && actualHash != d.CoreHash {
		return errors.New("core payload changed before verification")
	}
	d.CoreHash = actualHash
	dir := filepath.Join(work, "verify")
	if err = os.RemoveAll(dir); err != nil {
		return err
	}
	root, data, talk := filepath.Join(dir, "root"), filepath.Join(dir, "data"), filepath.Join(dir, "talk")
	for _, p := range []string{root, data, talk} {
		if err = os.MkdirAll(p, 0700); err != nil {
			return err
		}
	}
	dataSize, err := fixtureDataSize(*d)
	if err != nil {
		return err
	}
	if err = requireSpace(work, uint64(dataSize+(512<<20)), 4096, "the container check"); err != nil {
		return err
	}
	// Read-only, its journal untouched: the bytes stay the ones just hashed.
	if err = run("mount", "-o", "ro,noload", dev, root); err != nil {
		return err
	}
	defer func() { _ = run("umount", root) }()
	if err = fixtureState(s, *d, data); err != nil {
		return err
	}
	defer os.RemoveAll(data)
	state := filepath.Join(data, "state")
	stateID := d.StateOrCore()
	if err = mergeAccounts(filepath.Join(state, "etc-overrides"), filepath.Join(state, "cores", stateID, "account-additions")); err != nil {
		return err
	}
	nonce := newID()
	if err = os.WriteFile(filepath.Join(talk, "nonce"), []byte(nonce+"\n"), 0600); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(talk, "deployment"), []byte(d.ID+"\n"), 0600); err != nil {
		return err
	}
	// Once the new system has started, it checks itself, says how it went, and stops.
	units := filepath.Join(dir, "units")
	if err = os.MkdirAll(filepath.Join(units, "multi-user.target.wants"), 0755); err != nil {
		return err
	}
	unit := "[Unit]\nDescription=Check this new system\nAfter=multi-user.target system-update-health.service\n\n" +
		"[Service]\nType=oneshot\nExecStart=/bin/sh -c '/usr/bin/system-update internal-verify >/run/system-verify/result 2>&1; systemctl --no-block poweroff'\n"
	if err = os.WriteFile(filepath.Join(units, "system-verify.service"), []byte(unit), 0644); err != nil {
		return err
	}
	if err = os.Symlink("../system-verify.service", filepath.Join(units, "multi-user.target.wants/system-verify.service")); err != nil {
		return err
	}
	args := []string{"--quiet", "--boot", "--register=no", "--private-network", "--read-only",
		"--machine=system-verify", "--directory=" + root,
		"--overlay=+/etc:" + filepath.Join(state, "etc-overrides") + ":/etc",
		"--bind=" + data + ":/system-data",
		"--bind=" + filepath.Join(state, "cores", stateID, "var") + ":/var",
		"--bind=" + filepath.Join(data, "home") + ":/home",
		"--bind=" + filepath.Join(data, "srv") + ":/srv",
		"--bind=" + talk + ":/run/system-verify",
		"--bind-ro=" + units + ":/run/systemd/system"}
	for _, shared := range []string{"lib/iwd", "lib/bluetooth", "lib/systemd/rfkill", "lib/system-config", "log"} {
		args = append(args, "--bind="+filepath.Join(state, "shared/var", shared)+":/var/"+shared)
	}
	log, err := os.OpenFile(filepath.Join(dir, "container.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "systemd-nspawn", args...)
	c.Stdout, c.Stderr = log, log
	// Told to stop, systemd-nspawn shuts the container down; it is killed only if
	// that does not end it.
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	c.WaitDelay = 30 * time.Second
	waited := c.Run()
	said, _ := os.ReadFile(filepath.Join(talk, "result"))
	if strings.Contains(string(said), "SYSTEM_VERIFIED "+d.ID+" "+nonce) {
		return writeJSON(filepath.Join(dir, "result.json"), map[string]any{"deployment": d.ID, "nonce": nonce, "passed": true, "core_hash": d.CoreHash, "boot_hashes": d.BootHashes, "time": time.Now().UTC()})
	}
	if ctx.Err() != nil {
		waited = errors.New("it did not finish in 7 minutes")
	}
	why := strings.TrimSpace(string(said))
	if waited != nil {
		why = strings.TrimSpace(waited.Error() + " " + why)
	}
	if why == "" {
		why = "it said nothing"
	}
	return fmt.Errorf("the new system did not pass its check in a container: %s; see %s", why, filepath.Join(dir, "container.log"))
}

// mergeAccounts adds to a copy of the machine's account files the accounts a new
// system brings, as the boot does (the system-state hook): those it lacks, by name.
func mergeAccounts(etc, additions string) error {
	for _, name := range []string{"passwd", "shadow", "group", "gshadow"} {
		have, err := os.ReadFile(filepath.Join(etc, name))
		if err != nil {
			return err
		}
		add, err := os.ReadFile(filepath.Join(additions, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		names := map[string]bool{}
		for _, line := range strings.Split(string(have), "\n") {
			if n, _, ok := strings.Cut(line, ":"); ok {
				names[n] = true
			}
		}
		text := string(have)
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		for _, line := range strings.Split(string(add), "\n") {
			if n, _, ok := strings.Cut(line, ":"); ok && !names[n] {
				text += line + "\n"
				names[n] = true
			}
		}
		if err = os.WriteFile(filepath.Join(etc, name), []byte(text), 0600); err != nil {
			return err
		}
	}
	return nil
}

func fixtureDataSize(d Deployment) (int64, error) {
	paths := []string{Data + "/state/etc-overrides", filepath.Join(Data, "state/cores", d.StateOrCore())}
	var used int64
	for _, path := range paths {
		text, err := output("du", "-sx", "--block-size=1", path)
		if err != nil {
			return 0, err
		}
		fields := strings.Fields(text)
		if len(fields) < 1 {
			return 0, errors.New("cannot size verification state")
		}
		n, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			return 0, err
		}
		used += n
	}
	// Filesystem metadata, copied defaults and VM runtime writes need headroom.
	size := ((used + used/2 + (1 << 30) - 1) >> 30) << 30
	if size < 2<<30 {
		size = 2 << 30
	}
	return size, nil
}

func fixtureState(s Store, d Deployment, data string) error {
	state := filepath.Join(data, "state")
	for _, p := range []string{"etc-overrides", "etc-work", "shared/var/lib/iwd", "shared/var/lib/bluetooth", "shared/var/lib/systemd/rfkill", "shared/var/lib/system-config", "shared/var/log", "cores/" + d.StateOrCore() + "/var"} {
		if err := os.MkdirAll(filepath.Join(state, p), 0755); err != nil {
			return err
		}
	}
	before, err := treeHash(Data + "/state/etc-overrides")
	if err != nil {
		return err
	}
	if err = copyTree(Data+"/state/etc-overrides", filepath.Join(state, "etc-overrides")); err != nil {
		return err
	}
	after, err := treeHash(Data + "/state/etc-overrides")
	if err != nil {
		return err
	}
	if before != after {
		return errors.New("machine configuration changed during snapshot; retry verification")
	}
	varSrc := filepath.Join(Data, "state/cores", d.StateOrCore(), "var")
	varDst := filepath.Join(state, "cores", d.StateOrCore(), "var")
	if err = run("rsync", "-aHAX", "--numeric-ids", "--exclude=/cache/", "--exclude=/log/", "--exclude=/tmp/", "--exclude=/lib/iwd/", "--exclude=/lib/bluetooth/", "--exclude=/lib/systemd/rfkill/", "--exclude=/lib/system-config/", varSrc+"/", varDst+"/"); err != nil {
		return err
	}
	if err = copyTree(filepath.Join(Data, "state/cores", d.StateOrCore(), "accounts"), filepath.Join(state, "cores", d.StateOrCore(), "accounts")); err != nil {
		return err
	}
	if err = copyTree(filepath.Join(Data, "state/cores", d.StateOrCore(), "account-additions"), filepath.Join(state, "cores", d.StateOrCore(), "account-additions")); err != nil {
		return err
	}
	for _, p := range []string{"lib/iwd", "lib/bluetooth", "lib/systemd/rfkill", "lib/system-config", "log", "cache", "tmp"} {
		if err = os.MkdirAll(filepath.Join(varDst, p), 0755); err != nil {
			return err
		}
	}
	for _, path := range []string{filepath.Join(data, "home"), filepath.Join(data, "srv")} {
		if err = os.MkdirAll(path, 0755); err != nil {
			return err
		}
	}
	passwd, err := os.ReadFile(filepath.Join(state, "etc-overrides/passwd"))
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(passwd), "\n") {
		f := strings.Split(line, ":")
		if len(f) != 7 || !strings.HasPrefix(f[5], "/home/") {
			continue
		}
		uid, e := strconv.Atoi(f[2])
		if e != nil {
			return e
		}
		gid, e := strconv.Atoi(f[3])
		if e != nil {
			return e
		}
		home := filepath.Join(data, "home", filepath.Base(f[5]))
		if err = os.MkdirAll(home, 0700); err != nil {
			return err
		}
		if err = os.Chown(home, uid, gid); err != nil {
			return err
		}
	}
	vmStore := Store{filepath.Join(data, "update")}
	if err = vmStore.put(d); err != nil {
		return err
	}
	i, err := s.installation()
	if err != nil {
		return err
	}
	if err = writeJSON(filepath.Join(vmStore.Root, "installation.json"), i); err != nil {
		return err
	}
	return vmStore.save(State{Schema: Schema, Confirmed: d.ID})
}
