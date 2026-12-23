// system-config-wui shows and changes the settings of this machine in a web browser.
// It draws what the settings engine describes, as system-config-tui does in a terminal
// and Settings in a window.
//
// The page is served on this machine only, at http://127.0.0.1:50190/ or, where that
// port is taken, at one the system chooses. It is for the person given its link: the
// link is good once, for ten minutes, and the browser exchanges it for a session. The
// links are signed with a key in the user's runtime folder, which only the user may
// read. Other sites' pages, and names other than this machine's, are refused.
//
//	system-config-wui        serve the page, and print its link
//	system-config-wui link   print a new link to the page being served
//
// From another machine, reach it through SSH: ssh -L 50190:127.0.0.1:50190 this-machine.
package main

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/codemodify/alinux/system-config/open"
	"goframework.io/app-spec/protocol/transport"
	httpserver "goframework.io/networking-http-server"
)

//go:embed web
var web embed.FS

// listen is where the page is served, unless the port is taken.
const listen = "127.0.0.1:50190"

const usage = `Usage:
  system-config-wui        serve the settings in a web browser, and print the link
  system-config-wui link   print a new link to the page being served

The page is served on this machine only. From another one, reach it through SSH:
  ssh -L 50190:127.0.0.1:50190 this-machine`

func main() {
	var err error
	switch {
	case len(os.Args) == 1:
		err = serve()
	case len(os.Args) == 2 && os.Args[1] == "link":
		var link string
		if link, err = newLink(); err == nil {
			fmt.Println(link)
		}
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "system-config-wui:", err)
		os.Exit(1)
	}
}

// runtime is the user's runtime folder, where the key and the page's address are.
func runtime() (string, error) {
	folder := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(folder) {
		return "", errors.New("XDG_RUNTIME_DIR is not set: log in first")
	}
	return folder, nil
}

// key is the key the links are signed with, made on first use.
func key(folder string) ([]byte, error) {
	path := filepath.Join(folder, "system-config-wui.key")
	if k, err := os.ReadFile(path); err == nil && len(k) >= 32 {
		return k, nil
	}
	k := make([]byte, 32)
	rand.Read(k)
	if err := os.WriteFile(path, k, 0o600); err != nil {
		return nil, err
	}
	return k, nil
}

// newLink is a new link to the page this user's server serves.
func newLink() (string, error) {
	folder, err := runtime()
	if err != nil {
		return "", err
	}
	address, err := os.ReadFile(filepath.Join(folder, "system-config-wui.address"))
	if err != nil {
		return "", errors.New("the page is not being served: run system-config-wui")
	}
	k, err := key(folder)
	if err != nil {
		return "", err
	}
	return httpserver.LaunchLink(k, "http://"+strings.TrimSpace(string(address))+"/")
}

func serve() error {
	folder, err := runtime()
	if err != nil {
		return err
	}
	k, err := key(folder)
	if err != nil {
		return err
	}
	s := &server{}
	if s.service, err = open.Settings(s.ask); err != nil {
		return err
	}
	l, err := transport.ListenLoopback(listen, filepath.Join(folder, "system-config-wui.address"))
	if err != nil {
		return err
	}
	handler, launch, err := page(s, l.Addr().String(), k)
	if err != nil {
		return err
	}
	link, err := launch.Link("http://" + l.Addr().String() + "/")
	if err != nil {
		return err
	}
	fmt.Println("Settings are at this link, good once for ten minutes:")
	fmt.Println(link)
	fmt.Println("system-config-wui link gives another.")
	web := &httpserver.Server{HTTP: &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}}
	stop, end := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer end()
	go func() {
		<-stop.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		web.Shutdown(ctx)
	}()
	return web.Serve(l)
}

// page is everything served at address: the page's files and its API, for a signed-in
// browser at this machine's names only, and only from the page's own origin.
func page(s *server, address string, k []byte) (http.Handler, *httpserver.Launch, error) {
	files, err := fs.Sub(web, "web")
	if err != nil {
		return nil, nil, err
	}
	front, err := httpserver.Page(files, httpserver.PageSettings{})
	if err != nil {
		return nil, nil, err
	}
	launch, err := httpserver.NewLaunch(httpserver.LaunchSettings{Cookie: "system-config-session", Key: k,
		Passive: func(r *http.Request) bool { return r.URL.Path == "/api/watch" }})
	if err != nil {
		return nil, nil, err
	}
	mux := http.NewServeMux()
	s.routes(mux)
	mux.Handle("/", front)
	var h http.Handler = launch.Require(mux)
	h = httpserver.SecurityHeaders("default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")(h)
	h = httpserver.Origins(httpserver.OriginsOf(address)...)(h)
	h = httpserver.Hosts(httpserver.LoopbackNames(address)...)(h)
	return h, launch, nil
}
