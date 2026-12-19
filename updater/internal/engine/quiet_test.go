package engine

import (
	"strings"
	"testing"
)

func TestWithoutOptional(t *testing.T) {
	var out strings.Builder
	q := &withoutOptional{w: &out}
	in := "(1/2) installing xdg-utils\nOptional dependencies for xdg-utils\n    kde-cli-tools: for KDE Plasma5 support\n    exo: for Xfce support\n(2/2) installing gtk3\nOptional dependencies for gtk3\n\tpython: for gtk3-demo\n:: Running post-transaction hooks...\nlast"
	for _, part := range []string{in[:20], in[20:61], in[61:]} { // pieces that cut lines
		q.Write([]byte(part))
	}
	q.Close()
	want := "(1/2) installing xdg-utils\n(2/2) installing gtk3\n:: Running post-transaction hooks...\nlast"
	if out.String() != want {
		t.Fatalf("%q", out.String())
	}
}
