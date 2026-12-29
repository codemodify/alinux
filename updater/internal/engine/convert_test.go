package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCarryAccounts(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	write := func(root, name, text string) {
		if err := os.MkdirAll(filepath.Join(root, "etc"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "etc", name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(from, "passwd", "root:x:0:0::/root:/bin/bash\nuser:x:1000:1000::/home/user:/bin/bash\nnobody:x:65534:65534::/:/usr/bin/nologin\n")
	write(from, "shadow", "root:!*:1::::::\nuser:$6$hash:1::::::\n")
	write(from, "group", "root:x:0:root\nwheel:x:998:user\nuser:x:1000:\naudio:x:995:user\n")
	write(from, "gshadow", "root:::root\nwheel:!*::user\nuser:!*::\n")
	write(to, "passwd", "root:x:0:0::/root:/bin/bash\nsystemd-network:x:980:980::/:/usr/bin/nologin\n")
	write(to, "shadow", "root:!*:1::::::\n")
	write(to, "group", "root:x:0:root\nwheel:x:998:\nsystemd-network:x:980:\n")
	write(to, "gshadow", "root:::root\nwheel:!*::\n")
	if err := carryAccounts(from, to); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(to, "etc", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, want := range map[string][]string{
		"passwd":  {"user:x:1000:1000::/home/user:/bin/bash", "systemd-network:x:980"},
		"shadow":  {"user:$6$hash:"},
		"group":   {"wheel:x:998:user", "user:x:1000:"},
		"gshadow": {"wheel:!*::user", "user:!*::"},
	} {
		got := read(name)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s lacks %q:\n%s", name, w, got)
			}
		}
	}
	if strings.Contains(read("passwd"), "nobody") || strings.Contains(read("group"), "audio") {
		t.Error("system accounts or groups the new system lacks were carried")
	}
	if err := carryAccounts(from, to); err != nil {
		t.Fatal("a second run:", err)
	}
	if strings.Count(read("passwd"), "user:x:1000") != 1 || strings.Count(read("group"), "wheel:x:998:user") != 1 {
		t.Errorf("a second run doubled lines:\n%s\n%s", read("passwd"), read("group"))
	}
}
