package tray

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kanocz/lanFileSync/internal/config"
)

func TestOpenLogStartsOverWhenLarge(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state", "lansync.log")
	for _, c := range []struct{ write, want string }{
		{"one\n", "one\n"},
		{strings.Repeat("x", maxLog), "one\n" + strings.Repeat("x", maxLog)},
		{"new\n", "new\n"}, // the file was over the limit
	} {
		f, err := openLog(p)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(c.write)
		f.Close()
		if b, _ := os.ReadFile(p); string(b) != c.want {
			t.Fatalf("log is %d bytes, want %d", len(b), len(c.want))
		}
	}
}

func TestEnsureConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lansync", "client.json")
	if err := ensureConfig(p); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(p); err != nil {
		t.Errorf("the example does not parse: %v", err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 { // the file will hold the key
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	os.WriteFile(p, []byte("mine"), 0o600)
	if err := ensureConfig(p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "mine" {
		t.Error("an existing config was overwritten")
	}
}

func TestAutostart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "autostart", "lansync.desktop")
	if autostartOn(p) {
		t.Error("on before it was switched on")
	}
	if err := setAutostart(p, []string{"/opt/my apps/lansync", "tray", "-c", `/home/me/50%/a"b$c\d.json`}); err != nil {
		t.Fatal(err)
	}
	if !autostartOn(p) {
		t.Error("off after it was switched on")
	}
	b, _ := os.ReadFile(p)
	want := `Exec="/opt/my apps/lansync" "tray" "-c" "/home/me/50%%/a\\"b\\$c\\\\d.json"` + "\n"
	if !strings.Contains(string(b), want) {
		t.Errorf("desktop entry:\n%s\nwant the line:\n%s", b, want)
	}
	if err := setAutostart(p, nil); err != nil {
		t.Fatal(err)
	}
	if autostartOn(p) {
		t.Error("on after it was switched off")
	}
}
