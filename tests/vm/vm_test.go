package vm

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAgent answers as the guest agent does, with files kept in memory.
type fakeAgent struct {
	mu    sync.Mutex
	files map[string]*bytes.Buffer
	open  map[int]string
	next  int
	keys  []string // what send-key pressed, each press its keys joined with +
}

func (f *fakeAgent) serve(t *testing.T, socket string, qmp bool) {
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go f.answer(conn, qmp)
		}
	}()
}

func (f *fakeAgent) answer(conn net.Conn, qmp bool) {
	defer conn.Close()
	if qmp {
		conn.Write([]byte(`{"QMP": {"version": {}}}` + "\n"))
	}
	lines := bufio.NewReader(conn)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			return
		}
		var request struct {
			Execute   string         `json:"execute"`
			Arguments map[string]any `json:"arguments"`
			ID        string         `json:"id"`
		}
		if json.Unmarshal(bytes.TrimLeft(line, "\xff"), &request) != nil {
			continue
		}
		// events and other clients' answers come first, and are left alone
		conn.Write([]byte(`{"event": "SOMETHING"}` + "\n" + `{"return": {}, "id": "other"}` + "\n"))
		answer := f.handle(request.Execute, request.Arguments)
		data, _ := json.Marshal(map[string]any{"return": answer, "id": request.ID})
		if request.Execute == "guest-sync-delimited" {
			conn.Write([]byte{0xff})
		}
		conn.Write(append(data, '\n'))
	}
}

func (f *fakeAgent) handle(command string, args map[string]any) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch command {
	case "send-key":
		var names []string
		for _, key := range args["keys"].([]any) {
			names = append(names, key.(map[string]any)["data"].(string))
		}
		f.keys = append(f.keys, strings.Join(names, "+"))
	case "guest-exec":
		input, _ := base64.StdEncoding.DecodeString(args["input-data"].(string))
		f.files["stdout"] = bytes.NewBuffer(bytes.ToUpper(input))
		return map[string]any{"pid": 7}
	case "guest-exec-status":
		return map[string]any{"exited": true, "exitcode": 3,
			"out-data": base64.StdEncoding.EncodeToString(f.files["stdout"].Bytes())}
	case "guest-file-open":
		f.next++
		path := args["path"].(string)
		if args["mode"] == "wb" {
			f.files[path] = new(bytes.Buffer)
		}
		f.open[f.next] = path
		return f.next
	case "guest-file-write":
		data, _ := base64.StdEncoding.DecodeString(args["buf-b64"].(string))
		if len(data) > 1000 {
			data = data[:1000] // the agent may take part of it
		}
		f.files[f.open[int(args["handle"].(float64))]].Write(data)
		return map[string]any{"count": len(data)}
	case "guest-file-read":
		data := f.files[f.open[int(args["handle"].(float64))]].Next(int(args["count"].(float64)))
		return map[string]any{"count": len(data), "buf-b64": base64.StdEncoding.EncodeToString(data), "eof": len(data) == 0}
	}
	return map[string]any{}
}

func TestMachineTalk(t *testing.T) {
	out := filepath.Join(t.TempDir(), "machine")
	sockets, err := os.MkdirTemp("", "vm-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockets) })
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	v, err := New(out, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := Config{QGA: filepath.Join(sockets, "qga"), QMP: filepath.Join(sockets, "qmp"), Devices: []string{"-device", "x"}}
	if err := v.SetConfig(c); err != nil {
		t.Fatal(err)
	}
	if v.Running() {
		t.Fatal("a machine with no QEMU runs")
	}
	agent := &fakeAgent{files: map[string]*bytes.Buffer{}, open: map[int]string{}}
	agent.serve(t, c.QGA, false)
	agent.serve(t, c.QMP, true)
	if !v.Running() {
		t.Fatal("QEMU's answer was not seen")
	}
	if err := v.Wait(5 * time.Second); err != nil {
		t.Fatal(err)
	}

	r, err := v.Execute([]string{"/bin/cat"}, []byte("hello"), 5*time.Second)
	if err != nil || r.Code != 3 || string(r.Stdout) != "HELLO" {
		t.Fatalf("got %+v, %v", r, err)
	}
	if _, err := v.Guest("false", []byte("x"), 5*time.Second); err == nil || !strings.Contains(err.Error(), "failed (3)") {
		t.Fatalf("a failing script gave %v", err)
	}

	local := filepath.Join(t.TempDir(), "file")
	data := bytes.Repeat([]byte("0123456789"), 30000) // several chunks, each written in parts
	if err := os.WriteFile(local, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.Upload(local, "/tmp/file"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(agent.files["/tmp/file"].Bytes(), data) {
		t.Fatal("the upload changed the file")
	}
	back := filepath.Join(t.TempDir(), "back")
	if err := v.Download("/tmp/file", back); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(back); !bytes.Equal(got, data) {
		t.Fatal("the download changed the file")
	}
	if err := v.Download("/tmp/file", back); err == nil {
		t.Fatal("a download wrote over a file")
	}
	if err := v.Type("Ab 7.\n"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(agent.keys, " "); got != "shift+a b spc 7 dot ret" {
		t.Fatalf("typing pressed %s", got)
	}
	if got, err := v.Config(); err != nil || len(got.Devices) != 2 {
		t.Fatalf("vm.json lost the devices: %+v %v", got, err)
	}
}
