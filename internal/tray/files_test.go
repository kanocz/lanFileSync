package tray

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kanocz/lanFileSync/internal/config"
)

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s: mode %v, want %v", filepath.Base(path), got, want)
	}
}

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
	wantMode(t, p, 0o600)
	wantMode(t, filepath.Dir(p), 0o700)
}

func TestEnsureConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lansync", "client.json")
	if err := ensureConfig(p); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(p); err != nil {
		t.Errorf("the example does not parse: %v", err)
	}
	wantMode(t, p, 0o600) // the file will hold the key
	wantMode(t, filepath.Dir(p), 0o700)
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
	// The desktop's own settings switch an entry off without deleting it.
	for _, off := range []string{"Hidden=true\n", "X-GNOME-Autostart-enabled=false\n"} {
		if err := os.WriteFile(p, append(b, off...), 0o644); err != nil {
			t.Fatal(err)
		}
		if autostartOn(p) {
			t.Errorf("on with %q", off)
		}
	}
	if err := setAutostart(p, nil); err != nil {
		t.Fatal(err)
	}
	if autostartOn(p) {
		t.Error("on after it was switched off")
	}
}

// Plasma replaces the text of the style element with this id, and nothing
// else: a colour written anywhere else would stay as it is.
func TestIconFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "icons")
	if err := writeIcons(dir); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for s, ic := range icons {
		for _, l := range ic.sign {
			if l.x1 == l.x2 && l.y1 == l.y2 {
				t.Errorf("%v: Plasma draws nothing for a line without length", s)
			}
		}
		b, err := os.ReadFile(iconFile(dir, s))
		if err != nil {
			t.Fatal(err)
		}
		var svg struct {
			Style struct {
				ID  string `xml:"id,attr"`
				CSS string `xml:",chardata"`
			} `xml:"style"`
			Shapes []struct {
				Class  string `xml:"class,attr"`
				Stroke string `xml:"stroke,attr"`
				D      string `xml:"d,attr"`
			} `xml:"path"`
		}
		if err := xml.Unmarshal(b, &svg); err != nil {
			t.Fatalf("%v: %v", s, err)
		}
		if svg.Style.ID != "current-color-scheme" || !strings.Contains(svg.Style.CSS, ".ColorScheme-Text") {
			t.Errorf("%v: Plasma would not recolour %s", s, b)
		}
		if len(svg.Shapes) == 0 {
			t.Errorf("%v: nothing drawn", s)
		}
		for _, p := range svg.Shapes {
			if p.Class != "ColorScheme-Text" || p.Stroke != "currentColor" {
				t.Errorf("%v: a shape with a colour of its own: %+v", s, p)
			}
			seen[p.D] = true
		}
	}
	if len(seen) != len(icons) {
		t.Errorf("%d different signs, want %d", len(seen), len(icons))
	}
}
