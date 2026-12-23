package names

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNames(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(localeSources+"/en_US", "LC_IDENTIFICATION\ntitle      \"English locale for the USA\"\nlanguage   \"American English\"\nterritory  \"United States\"\nEND LC_IDENTIFICATION\n")
	write(localeSources+"/de_DE", "LC_IDENTIFICATION\nlanguage   \"German\"\nterritory  \"Germany\"\nEND LC_IDENTIFICATION\n")
	write(localeSources+"/de_AT", "LC_IDENTIFICATION\nlanguage   \"German\"\nterritory  \"Austria\"\nEND LC_IDENTIFICATION\n")
	write(layoutList, "! model\n  pc105           Generic 105-key PC\n\n! layout\n  us              English (US)\n  de              German\n\n! variant\n  dvorak          us: English (Dvorak)\n")
	got := map[string]string{}
	for _, o := range Languages(root, []string{"C.UTF-8", "en_US.UTF-8", "de_DE.UTF-8", "de_AT.UTF-8", "xx_YY.UTF-8"}) {
		got[o.Value] = o.Label()
	}
	for code, want := range map[string]string{"en_US.UTF-8": "American English", "de_DE.UTF-8": "German (Germany)", "de_AT.UTF-8": "German (Austria)", "xx_YY.UTF-8": "xx_YY.UTF-8"} {
		if got[code] != want {
			t.Errorf("%s: %q, want %q", code, got[code], want)
		}
	}
	keys := Keyboards(root, []string{"us", "de-latin1", "pc105"})
	if keys[0].Label() != "English (US)" || keys[1].Label() != "de-latin1" || keys[2].Label() != "pc105" {
		t.Errorf("keyboards: %v", keys)
	}
	if models := KeyboardModels(root); len(models) != 1 || models[0].Value != "pc105" || models[0].Label() != "Generic 105-key PC" {
		t.Errorf("models: %v", models)
	}
}
