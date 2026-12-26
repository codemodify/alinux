// Package vm is a disposable local QEMU machine for alinux's tests, and the guest
// agent (QGA) that runs commands in it.
//
// No host block devices are accepted. The output folder owns a newly made qcow2
// disk, the firmware's variables and the logs. Start from an image to install the
// machine, then from its disk to test the installed system. No host folder is
// shared with the machine.
//
// Scripts in Go Script import it from alinux's folder:
//
//	import "github.com/codemodify/alinux/tests/vm@../tests/vm"
package vm

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

// Config is the machine's vm.json. Tests may change it between starts: CPU, Video,
// Display and Devices are passed to QEMU as they are.
type Config struct {
	ISO        string   `json:"iso"`
	Firmware   string   `json:"firmware"`
	RAM        string   `json:"ram"`
	CPUs       int      `json:"cpus"`
	Runtime    string   `json:"runtime"`
	QGA        string   `json:"qga"`
	QMP        string   `json:"qmp"`
	SecureBoot bool     `json:"secure_boot"`
	CPU        string   `json:"cpu,omitempty"`
	Video      string   `json:"video,omitempty"`
	Display    string   `json:"display,omitempty"`
	Devices    []string `json:"devices,omitempty"`
	// Forward are QEMU's hostfwd rules, "tcp:127.0.0.1:13389-:3389": a port of this
	// computer that reaches one of the machine's.
	Forward []string `json:"forward,omitempty"`
}

// VM is a test machine whose files are in Out.
type VM struct {
	Out string
	// SecureBoot makes firmware that enforces Secure Boot once it has keys. It
	// starts in setup mode, with none, as a machine whose keys were cleared does.
	SecureBoot bool
	// GuestSource is the folder of tests/guest, the checker Check brings into the machine.
	GuestSource string
	// OnPassword types the disk password of an encrypted machine, when it asks.
	OnPassword func()
	// BeforeStart, when set, changes the machine's settings before each start, the
	// first too: a window, other devices.
	BeforeStart func(*Config)

	answered  int
	guestTool string
}

// New gives the machine in folder out. alinux is alinux's folder, for its checker.
func New(out, alinux string) (*VM, error) {
	abs, err := filepath.Abs(out)
	if err != nil {
		return nil, err
	}
	return &VM{Out: abs, GuestSource: filepath.Join(alinux, "tests/guest")}, nil
}

func (v *VM) path(name string) string { return filepath.Join(v.Out, name) }

// Config reads vm.json.
func (v *VM) Config() (Config, error) {
	var c Config
	data, err := os.ReadFile(v.path("vm.json"))
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(data, &c)
}

// SetConfig writes vm.json; the next Start uses it.
func (v *VM) SetConfig(c Config) error {
	return writeJSON(v.path("vm.json"), c)
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// Create makes the machine's folder, disk and firmware variables, then starts it
// from the image iso.
func (v *VM) Create(iso, size, ram string, cpus int) error {
	iso, err := filepath.Abs(iso)
	if err != nil {
		return err
	}
	if info, err := os.Stat(iso); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the image must be a regular file: %s", iso)
	}
	if err := os.Mkdir(v.Out, 0o700); err != nil {
		return err
	}
	runtime, err := os.MkdirTemp("", "system-qemu-")
	if err != nil {
		return err
	}
	code, variables, err := firmware(v.SecureBoot)
	if err != nil {
		return err
	}
	if err := copyFile(variables, v.path("OVMF_VARS.fd")); err != nil {
		return err
	}
	if err := run("qemu-img", "create", "-f", "qcow2", v.path("disk.qcow2"), size); err != nil {
		return err
	}
	c := Config{ISO: iso, Firmware: code, RAM: ram, CPUs: cpus, Runtime: runtime,
		QGA: filepath.Join(runtime, "qga.sock"), QMP: filepath.Join(runtime, "qmp.sock"), SecureBoot: v.SecureBoot}
	if err := v.SetConfig(c); err != nil {
		return err
	}
	return v.Start(true)
}

// firmware finds OVMF's code and the variables it starts with.
func firmware(secureBoot bool) (string, string, error) {
	kind := "CODE"
	if secureBoot {
		kind = "CODE.secboot"
	}
	for _, folder := range []string{"/usr/share/edk2/x64", "/usr/share/edk2-ovmf/x64", "/usr/share/OVMF"} {
		for _, suffix := range []string{".4m.fd", "_4M.fd", ".fd"} {
			code := filepath.Join(folder, "OVMF_"+kind+suffix)
			variables := filepath.Join(folder, "OVMF_VARS"+suffix)
			if isFile(code) && isFile(variables) {
				return code, variables, nil
			}
		}
	}
	return "", "", errors.New("OVMF firmware is required")
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o600)
}

func run(name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Start starts the machine, from its image when fromImage, else from its disk.
func (v *VM) Start(fromImage bool) error { return v.start(fromImage, false) }

// StartImage starts the machine from the installer image even when its disk holds a
// system: the image comes before the disk, for work on a disk nothing has mounted.
func (v *VM) StartImage() error { return v.start(true, true) }

func (v *VM) start(fromImage, imageFirst bool) error {
	c, err := v.Config()
	if err != nil {
		return err
	}
	if v.Running() {
		return errors.New("the test machine is already running")
	}
	if v.BeforeStart != nil {
		v.BeforeStart(&c)
		if err := v.SetConfig(c); err != nil {
			return err
		}
	}
	for _, path := range []string{c.QGA, c.QMP, v.path("qemu.pid")} {
		os.Remove(path)
	}
	v.answered = 0 // the console's log starts anew
	disk := v.path("disk.qcow2")
	if !isFile(disk) {
		return errors.New("the test disk must be a regular file")
	}
	machine := "q35,accel=kvm"
	if c.SecureBoot {
		machine = "q35,smm=on,accel=kvm"
	}
	serial := "serial-disk.log"
	if fromImage {
		serial = "serial-iso.log"
	}
	args := []string{"-name", "alinux-generation-test", "-machine", machine,
		"-cpu", or(c.CPU, "host"), "-smp", fmt.Sprint(c.CPUs), "-m", c.RAM,
		"-drive", "if=pflash,format=raw,readonly=on,file=" + c.Firmware,
		"-drive", "if=pflash,format=raw,file=" + v.path("OVMF_VARS.fd"),
		"-drive", "if=none,id=disk0,format=qcow2,cache=writeback,file=" + disk,
		"-device", "virtio-blk-pci,drive=disk0,bootindex=" + map[bool]string{false: "1", true: "2"}[imageFirst],
		"-device", or(c.Video, "virtio-vga"), "-display", or(c.Display, "none"), "-device", "virtio-serial-pci",
		"-chardev", "socket,path=" + c.QGA + ",server=on,wait=off,id=qga0",
		"-device", "virtserialport,chardev=qga0,name=org.qemu.guest_agent.0",
		"-netdev", netdev(c.Forward), "-device", "virtio-net-pci,netdev=net0",
		"-device", "i6300esb", "-watchdog-action", "reset",
		"-serial", "file:" + v.path(serial),
		"-qmp", "unix:" + c.QMP + ",server=on,wait=off",
		"-pidfile", v.path("qemu.pid"), "-daemonize"}
	args = append(args, c.Devices...)
	if c.SecureBoot {
		args = append(args, "-global", "driver=cfi.pflash01,property=secure,value=on")
	}
	// The disk comes first: an empty one does not start, so the image does, and once a
	// system is installed the restart the installer asks for starts it.
	if fromImage {
		args = append(args, "-drive", "if=none,id=cd0,media=cdrom,readonly=on,file="+c.ISO,
			"-device", "ide-cd,drive=cd0,bootindex="+map[bool]string{false: "2", true: "1"}[imageFirst])
	}
	if err := writeJSON(v.path("qemu-command.json"), append([]string{"qemu-system-x86_64"}, args...)); err != nil {
		return err
	}
	return run("qemu-system-x86_64", args...)
}

func or(value, otherwise string) string {
	if value == "" {
		return otherwise
	}
	return value
}

// Running tells whether QEMU answers.
func (v *VM) Running() bool {
	_, err := v.QMP("query-status", nil)
	return err == nil
}

// Wait waits for the guest agent to answer.
func (v *VM) Wait(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		v.Unlock()
		if _, last = v.QGA("guest-ping", nil); last == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("the guest agent did not answer: %v; see the serial logs in %s", last, v.Out)
}

// Unlock types the disk password (OnPassword) each time the console asks for it again.
func (v *VM) Unlock() {
	data, err := os.ReadFile(v.path("serial-disk.log"))
	if err != nil || v.OnPassword == nil {
		return
	}
	if asked := bytes.Count(data, []byte("The disk waits for its password")); asked > v.answered {
		time.Sleep(2 * time.Second)
		v.OnPassword()
		v.answered = asked
	}
}

// Result is what a command in the machine ended with.
type Result struct {
	Code   int
	Stdout []byte
	Stderr []byte
}

// Execute runs a program in the machine, with data on its input.
func (v *VM) Execute(args []string, data []byte, timeout time.Duration) (Result, error) {
	request := map[string]any{"path": args[0], "arg": args[1:], "capture-output": true}
	if data != nil {
		request["input-data"] = base64.StdEncoding.EncodeToString(data)
	}
	var started struct {
		PID int `json:"pid"`
	}
	if err := v.qgaInto("guest-exec", request, &started); err != nil {
		return Result{}, err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var status struct {
			Exited       bool   `json:"exited"`
			ExitCode     *int   `json:"exitcode"`
			Signal       int    `json:"signal"`
			Out          string `json:"out-data"`
			Err          string `json:"err-data"`
			OutTruncated bool   `json:"out-truncated"`
			ErrTruncated bool   `json:"err-truncated"`
		}
		if err := v.qgaInto("guest-exec-status", map[string]any{"pid": started.PID}, &status); err != nil {
			return Result{}, err
		}
		if status.Exited {
			if status.OutTruncated || status.ErrTruncated {
				return Result{}, errors.New("the guest agent cut the output short; send the command's logs to files")
			}
			r := Result{Code: 128 + status.Signal}
			if status.ExitCode != nil {
				r.Code = *status.ExitCode
			}
			var err error
			if r.Stdout, err = base64.StdEncoding.DecodeString(status.Out); err != nil {
				return r, err
			}
			r.Stderr, err = base64.StdEncoding.DecodeString(status.Err)
			return r, err
		}
		time.Sleep(500 * time.Millisecond)
	}
	return Result{}, fmt.Errorf("the guest command %d timed out; it may still be running", started.PID)
}

// GuestTool is where Check puts the checker in the machine.
const GuestTool = "/run/alinux-guest"

// Check runs tests/guest, the checker the tests bring into the machine, so that the
// system itself needs no scripting language. It is copied in once a start.
func (v *VM) Check(args []string, data []byte, timeout time.Duration) (Result, error) {
	if r, err := v.Execute([]string{"/usr/bin/test", "-x", GuestTool}, nil, 20*time.Second); err != nil {
		return r, err
	} else if r.Code != 0 {
		tool, err := v.buildGuestTool()
		if err != nil {
			return Result{}, err
		}
		if err := v.Upload(tool, GuestTool); err != nil {
			return Result{}, err
		}
		if _, err := v.Execute([]string{"/usr/bin/chmod", "755", GuestTool}, nil, 20*time.Second); err != nil {
			return Result{}, err
		}
	}
	return v.Execute(append([]string{GuestTool}, args...), data, timeout)
}

// buildGuestTool builds the checker once, for any Linux on x86-64, without C.
func (v *VM) buildGuestTool() (string, error) {
	if v.guestTool != "" {
		return v.guestTool, nil
	}
	out := filepath.Join(v.GuestSource, "../../build/guest/alinux-guest")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	c := exec.Command("go", "build", "-trimpath", "-o", out, ".")
	c.Dir = v.GuestSource
	c.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "GOPROXY=off", "GOWORK=off",
		"CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOFLAGS=-p=4", "GOMEMLIMIT=2GiB"}
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("building tests/guest: %w", err)
	}
	v.guestTool = filepath.Clean(out)
	return v.guestTool, nil
}

const chunk = 128 * 1024

// Upload copies a local file into the machine.
func (v *VM) Upload(local, guest string) (err error) {
	source, err := os.Open(local)
	if err != nil {
		return err
	}
	defer source.Close()
	var handle int
	if err := v.qgaInto("guest-file-open", map[string]any{"path": guest, "mode": "wb"}, &handle); err != nil {
		return err
	}
	defer func() {
		if _, closeErr := v.QGA("guest-file-close", map[string]any{"handle": handle}); err == nil {
			err = closeErr
		}
	}()
	buffer := make([]byte, chunk)
	for {
		n, readErr := source.Read(buffer)
		for offset := 0; offset < n; {
			var wrote struct {
				Count int `json:"count"`
			}
			request := map[string]any{"handle": handle, "buf-b64": base64.StdEncoding.EncodeToString(buffer[offset:n])}
			if err := v.qgaInto("guest-file-write", request, &wrote); err != nil {
				return err
			}
			if wrote.Count <= 0 {
				return errors.New("a file write into the machine made no progress")
			}
			offset += wrote.Count
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	_, err = v.QGA("guest-file-flush", map[string]any{"handle": handle})
	return err
}

// Download copies a file out of the machine into a new local file.
func (v *VM) Download(guest, local string) (err error) {
	var handle int
	if err := v.qgaInto("guest-file-open", map[string]any{"path": guest, "mode": "rb"}, &handle); err != nil {
		return err
	}
	defer func() {
		if _, closeErr := v.QGA("guest-file-close", map[string]any{"handle": handle}); err == nil {
			err = closeErr
		}
	}()
	destination, err := os.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := destination.Close(); err == nil {
			err = closeErr
		}
	}()
	for {
		var read struct {
			Count int    `json:"count"`
			Data  string `json:"buf-b64"`
			EOF   bool   `json:"eof"`
		}
		if err := v.qgaInto("guest-file-read", map[string]any{"handle": handle, "count": chunk}, &read); err != nil {
			return err
		}
		data, err := base64.StdEncoding.DecodeString(read.Data)
		if err != nil {
			return err
		}
		if _, err := destination.Write(data); err != nil {
			return err
		}
		if read.EOF {
			return nil
		}
		if read.Count <= 0 {
			return errors.New("a file read from the machine made no progress")
		}
	}
}

// Stop shuts the machine down, and ends QEMU if it does not.
func (v *VM) Stop() error {
	if !v.Running() {
		return nil
	}
	if _, err := v.QGA("guest-shutdown", nil); err != nil {
		if _, err := v.QMP("system_powerdown", nil); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(45 * time.Second)
	for v.Running() && time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
	}
	if v.Running() {
		_, err := v.QMP("quit", nil)
		return err
	}
	return nil
}

// Reboot asks the machine to restart.
func (v *VM) Reboot() error {
	_, err := v.QGA("guest-shutdown", map[string]any{"mode": "reboot"})
	return err
}

// QGA calls the guest agent.
func (v *VM) QGA(command string, arguments any) (json.RawMessage, error) {
	c, err := v.Config()
	if err != nil {
		return nil, err
	}
	return call(c.QGA, false, command, arguments)
}

// QMP calls QEMU itself.
func (v *VM) QMP(command string, arguments any) (json.RawMessage, error) {
	c, err := v.Config()
	if err != nil {
		return nil, err
	}
	return call(c.QMP, true, command, arguments)
}

func (v *VM) qgaInto(command string, arguments, into any) error {
	answer, err := v.QGA(command, arguments)
	if err != nil {
		return err
	}
	return json.Unmarshal(answer, into)
}

const lineLimit = 32 << 20

var lastID atomic.Int64

// call sends one command on a new connection and gives its answer.
func call(socket string, qmp bool, command string, arguments any) (json.RawMessage, error) {
	conn, err := net.DialTimeout("unix", socket, 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	reader := bufio.NewReaderSize(conn, 64*1024)

	type answer struct {
		ID     *string         `json:"id"`
		Return json.RawMessage `json:"return"`
		Error  json.RawMessage `json:"error"`
		QMP    json.RawMessage `json:"QMP"`
	}
	read := func() (answer, error) {
		for {
			line, err := readLine(reader)
			if err != nil {
				return answer{}, err
			}
			var a answer
			if json.Unmarshal(bytes.TrimLeft(line, "\xff"), &a) == nil {
				return a, nil
			}
		}
	}
	send := func(name string, args any) (json.RawMessage, error) {
		if args == nil {
			args = map[string]any{}
		}
		id := fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), lastID.Add(1))
		request, err := json.Marshal(map[string]any{"execute": name, "arguments": args, "id": id})
		if err != nil {
			return nil, err
		}
		if _, err := conn.Write(append(request, '\n')); err != nil {
			return nil, err
		}
		// The guest agent sends no answer to a shutdown, on purpose.
		if name == "guest-shutdown" {
			return nil, nil
		}
		for {
			a, err := read()
			if err != nil {
				return nil, err
			}
			if a.ID == nil || *a.ID != id {
				continue
			}
			if len(a.Error) > 0 {
				return nil, fmt.Errorf("%s: %s", name, a.Error)
			}
			return a.Return, nil
		}
	}

	if qmp {
		greeting, err := read()
		if err != nil {
			return nil, err
		}
		if len(greeting.QMP) == 0 {
			return nil, errors.New("QEMU did not greet")
		}
		if _, err := send("qmp_capabilities", nil); err != nil {
			return nil, err
		}
	} else {
		// Clears what a client that went away may have half sent.
		if _, err := conn.Write([]byte{0xff}); err != nil {
			return nil, err
		}
		if _, err := send("guest-sync-delimited", map[string]any{"id": time.Now().UnixNano() & (1<<53 - 1)}); err != nil {
			return nil, err
		}
	}
	return send(command, arguments)
}

func readLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		line = append(line, part...)
		if len(line) >= lineLimit {
			return nil, errors.New("an answer from the machine is too long")
		}
		if err == nil {
			return line, nil
		}
		if err != bufio.ErrBufferFull {
			if err == io.EOF {
				return nil, errors.New("the machine closed the connection")
			}
			return nil, err
		}
	}
}

// Guest runs a bash script in the machine and gives what it printed; a script that
// fails is an error with the end of its output.
func (v *VM) Guest(script string, data []byte, timeout time.Duration) (string, error) {
	r, err := v.Execute([]string{"/bin/bash", "-c", script}, data, timeout)
	if err != nil {
		return "", err
	}
	if r.Code != 0 {
		output := string(append(r.Stdout, r.Stderr...))
		if len(output) > 4000 {
			output = output[len(output)-4000:]
		}
		return "", fmt.Errorf("%q failed (%d): %s", script, r.Code, strings.TrimSpace(output))
	}
	return string(r.Stdout), nil
}

// Keys presses keys together on the machine's keyboard; the names are QEMU's
// (qcode): "ctrl", "s", "ret", "f10".
func (v *VM) Keys(names ...string) error {
	keys := make([]map[string]string, len(names))
	for i, name := range names {
		keys[i] = map[string]string{"type": "qcode", "data": name}
	}
	_, err := v.QMP("send-key", map[string]any{"keys": keys, "hold-time": 30})
	time.Sleep(120 * time.Millisecond)
	return err
}

// keyNames are the keys of characters that are not their own name.
var keyNames = map[rune]string{' ': "spc", '-': "minus", '=': "equal", '/': "slash", '.': "dot", '\n': "ret", '\t': "tab",
	',': "comma", ';': "semicolon", '\'': "apostrophe", '`': "grave_accent", '[': "bracket_left", ']': "bracket_right", '\\': "backslash"}

// shifted are the characters typed with Shift on a US keyboard, by the key's name.
var shifted = map[rune]string{'!': "1", '@': "2", '#': "3", '$': "4", '%': "5", '^': "6", '&': "7", '*': "8", '(': "9", ')': "0",
	'_': "minus", '+': "equal", '?': "slash", '>': "dot", '<': "comma", ':': "semicolon", '"': "apostrophe", '~': "grave_accent",
	'{': "bracket_left", '}': "bracket_right", '|': "backslash"}

// Type types text on the machine's keyboard, laid out as a US one: letters, digits,
// keyNames' characters and shifted ones.
func (v *VM) Type(text string) error {
	for _, c := range text {
		var err error
		switch {
		case unicode.IsUpper(c):
			err = v.Keys("shift", string(unicode.ToLower(c)))
		case keyNames[c] != "":
			err = v.Keys(keyNames[c])
		case shifted[c] != "":
			err = v.Keys("shift", shifted[c])
		default:
			err = v.Keys(string(c))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Screenshot saves what the machine's screen shows, as a PNG picture.
func (v *VM) Screenshot(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	_, err = v.QMP("screendump", map[string]any{"filename": path, "format": "png"})
	return err
}

func netdev(forward []string) string {
	s := "user,id=net0"
	for _, f := range forward {
		s += ",hostfwd=" + f
	}
	return s
}
