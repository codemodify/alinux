// system-fingerprint is alinux's fingerprint service (serve, as root, from
// system-fingerprint.service) and its command line: the readers on USB, a person's
// fingers enrolled, checked and forgotten. The lock screen and Settings ask the service
// on its socket.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/codemodify/alinux/system-config/fingerprint"
	usb "goframework.io/system-usb"
)

// virtualControl is where root's "touch" reaches the virtual reader.
var virtualControl = filepath.Join(filepath.Dir(fingerprint.Socket), "virtual")

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	c := fingerprint.Client{}
	var err error
	switch arg := func(i int) string {
		if len(os.Args) > i {
			return os.Args[i]
		}
		return ""
	}; os.Args[1] {
	case "serve":
		err = serve(ctx)
	case "readers":
		readers, e := found()
		if e != nil {
			fail(e)
		}
		if len(readers) == 0 {
			fmt.Println("No fingerprint reader is plugged in.")
		}
		for _, r := range readers {
			fmt.Println(r)
		}
	case "status":
		st, e := c.Status(ctx)
		if e != nil {
			fail(e)
		}
		for _, r := range st.Readers {
			fmt.Println("found:", r)
		}
		if st.Reader == "" {
			fmt.Println("No reader can be used.")
			return
		}
		fmt.Println("in use:", st.Reader)
		fmt.Println("your fingers:", strings.Join(st.Fingers, ", "))
	case "enroll":
		if arg(2) == "" {
			usage()
		}
		fmt.Println("Touch the reader with your", strings.ReplaceAll(arg(2), "-", " "), "several times.")
		err = c.Enroll(ctx, arg(2), func(done, of int) { fmt.Printf("%d of %d\n", done, of) })
		if err == nil {
			fmt.Println("Enrolled.")
		}
	case "verify":
		fmt.Println("Touch the reader.")
		var finger string
		if finger, err = c.Verify(ctx); err == nil {
			fmt.Println("Your", strings.ReplaceAll(finger, "-", " "))
		}
	case "delete":
		err = c.Delete(ctx, arg(2))
	case "touch":
		err = touch(arg(2))
	case "probe":
		err = probe()
	default:
		usage()
	}
	if err != nil {
		fail(err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: system-fingerprint readers | probe | status | enroll FINGER | verify | delete [FINGER] | serve | touch NAME")
	fmt.Fprintln(os.Stderr, "fingers:", strings.Join(fingerprint.Fingers, " "))
	os.Exit(2)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "system-fingerprint:", err)
	if errors.Is(err, fingerprint.ErrNoMatch) {
		os.Exit(3)
	}
	os.Exit(1)
}

func found() ([]fingerprint.Reader, error) {
	devices, err := usb.Devices()
	if err != nil {
		return nil, err
	}
	return fingerprint.Find(devices), nil
}

// probe opens the reader straight (as root, with the service stopped) and says what it is.
func probe() error {
	devices, err := usb.Devices()
	if err != nil {
		return err
	}
	d, err := fingerprint.Open(devices)
	if err != nil {
		return err
	}
	defer d.Close()
	fmt.Println(d.Name(), "is ready:", d.Stages(), "touches to enrol")
	if f, ok := d.(interface{ Firmware() string }); ok {
		fmt.Println("firmware", f.Firmware())
	}
	return nil
}

// serve answers on the socket until stopped.
func serve(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(fingerprint.Socket), 0o755); err != nil {
		return err
	}
	var virtual *fingerprint.Virtual
	if _, err := os.Stat(fingerprint.VirtualFile); err == nil {
		virtual = fingerprint.NewVirtual()
		go control(ctx, virtual)
		log.Print("the virtual reader is on (", fingerprint.VirtualFile, ")")
	}
	s := &fingerprint.Service{
		Store: fingerprint.Store{Folder: fingerprint.Folder},
		Readers: func() []fingerprint.Reader {
			r, _ := found()
			return r
		},
		Open: func() (fingerprint.Device, error) {
			if virtual != nil {
				return virtual, nil
			}
			devices, err := usb.Devices()
			if err != nil {
				return nil, err
			}
			return fingerprint.Open(devices)
		},
		Peer: fingerprint.PeerUID,
	}
	if readers, err := found(); err == nil {
		for _, r := range readers {
			log.Print("found ", r)
		}
	}
	go watch(ctx)
	os.Remove(fingerprint.Socket)
	l, err := net.Listen("unix", fingerprint.Socket)
	if err != nil {
		return err
	}
	if err := os.Chmod(fingerprint.Socket, 0o666); err != nil { // each person asks for their own
		return err
	}
	return s.Serve(ctx, l)
}

// watch says when a reader is plugged in or out.
func watch(ctx context.Context) {
	events, err := usb.Watch(ctx)
	if err != nil {
		log.Printf("readers plugged in later are not seen: %v", err)
		return
	}
	for e := range events {
		if e.Kind == usb.Added {
			for _, r := range fingerprint.Find([]usb.Device{e.Device}) {
				log.Print("plugged in: ", r)
			}
		}
	}
}

// control takes root's touches for the virtual reader, a name a line.
func control(ctx context.Context, v *fingerprint.Virtual) {
	os.Remove(virtualControl)
	l, err := net.Listen("unix", virtualControl)
	if err != nil {
		log.Print(err)
		return
	}
	os.Chmod(virtualControl, 0o600)
	go func() { <-ctx.Done(); l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		name, _ := bufio.NewReader(c).ReadString('\n')
		if v.Touch(strings.TrimSpace(name)) {
			c.Write([]byte("touched\n"))
		} else {
			c.Write([]byte("nobody waits for a finger\n"))
		}
		c.Close()
	}
}

func touch(name string) error {
	if name == "" {
		usage()
	}
	c, err := net.Dial("unix", virtualControl)
	if err != nil {
		return fmt.Errorf("no virtual reader: %w", err)
	}
	defer c.Close()
	fmt.Fprintln(c, name)
	said, _ := bufio.NewReader(c).ReadString('\n')
	if strings.TrimSpace(said) != "touched" {
		return errors.New(strings.TrimSpace(said))
	}
	return nil
}
