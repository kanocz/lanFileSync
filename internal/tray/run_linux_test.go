//go:build !android

package tray

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/kanocz/lanFileSync/internal/client"
)

// menuEntry is one line of the menu as a panel reads it over D-Bus.
type menuEntry struct {
	id    int32
	title string
}

func readMenu(t *testing.T, o dbus.BusObject) []menuEntry {
	t.Helper()
	var rev uint32
	var layout struct {
		ID       int32
		Props    map[string]dbus.Variant
		Children []dbus.Variant
	}
	if err := o.Call("com.canonical.dbusmenu.GetLayout", 0, int32(0), int32(-1), []string{}).Store(&rev, &layout); err != nil {
		t.Fatal(err)
	}
	var out []menuEntry
	for _, c := range layout.Children {
		f := c.Value().([]any)
		props := f[1].(map[string]dbus.Variant)
		if v, ok := props["visible"]; ok && v.Value() == false {
			continue
		}
		title, _ := props["label"].Value().(string)
		out = append(out, menuEntry{f[0].(int32), title})
	}
	return out
}

// Without a desktop there is no menu to show the error, so it has to be
// both returned and in the log file.
func TestNoSessionBus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "none"))
	t.Setenv("XDG_STATE_HOME", dir)
	cfg := filepath.Join(dir, "client.json")
	if err := os.WriteFile(cfg, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := Run(t.Context(), cfg, nil)
	if err == nil {
		t.Fatal("Run took a broken config")
	}
	log, _ := os.ReadFile(filepath.Join(dir, "lansync", "lansync.log"))
	if !strings.Contains(string(log), "sync stopped") || !strings.Contains(string(log), "unexpected EOF") {
		t.Errorf("Run = %v, but the log says only:\n%s", err, log)
	}
}

// Only Plasma is given a file: it alone is known to recolour one.
func TestIconName(t *testing.T) {
	for desktop, want := range map[string]bool{"KDE": true, "ubuntu:GNOME": false, "XFCE": false, "": false} {
		t.Setenv("XDG_CURRENT_DESKTOP", desktop)
		if got := onPlasma(); got != want {
			t.Errorf("%q: %v, want %v", desktop, got, want)
		}
	}
	all, _ := item{&app{icon: sumOK}}.GetAll("")
	if name := all["IconName"].Value(); name != "" {
		t.Errorf("IconName %q without an icon file, want none so that the pixels are used", name)
	}
}

var trayRan bool

// TestTray drives the whole tray over a private session bus. It opens no
// connection: the only rule names a Wi-Fi network that is not there.
func TestTray(t *testing.T) {
	if trayRan {
		t.Skip("the tray library runs once per process")
	}
	trayRan = true
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	bus := exec.Command(bin, "--session", "--nofork", "--print-address=1")
	out, err := bus.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.Start(); err != nil {
		t.Fatal(err)
	}
	defer bus.Process.Kill()
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", strings.TrimSpace(addr))
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_CURRENT_DESKTOP", "KDE")
	cfg := filepath.Join(dir, "client.json")
	good := fmt.Sprintf(`{"device":"t","key":%q,"servers":[{"wifi":"Nowhere","addr":"127.0.0.1:1"}],"folders":[{"name":"docs","path":%q}]}`,
		base64.StdEncoding.EncodeToString(make([]byte, 32)), t.TempDir())
	if err := os.WriteFile(cfg, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}

	ended := make(chan error, 1)
	go func() { ended <- Run(t.Context(), cfg, func(client.Event) {}) }()
	conn, err := dbus.Connect(strings.TrimSpace(addr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	item := conn.Object("com.github.kanocz.lansync", "/StatusNotifierItem")
	menu := conn.Object("com.github.kanocz.lansync", "/StatusNotifierItem/menu")

	// wait returns once the menu starts with the headline and both forms of
	// the published icon belong to the state.
	wait := func(headline string, s summary) {
		t.Helper()
		var title, name string
		var fill []byte
		for range 100 {
			time.Sleep(20 * time.Millisecond)
			v, err := item.GetProperty("org.kde.StatusNotifierItem.IconPixmap")
			if err != nil {
				continue // not published yet
			}
			title = readMenu(t, menu)[0].title
			pix := v.Value().([][]any)[0]
			w := int(pix[0].(int32))
			at := 4 * (w*w/8 + w/2) // above the sign: the plain colour of the disc
			fill = pix[2].([]byte)[at : at+4]
			c := icons[s].fill
			if v, err = item.GetProperty("org.kde.StatusNotifierItem.IconName"); err != nil {
				continue
			}
			name, _ = v.Value().(string)
			if title == headline && slices.Equal(fill, []byte{c.A, c.R, c.G, c.B}) && name == iconFile(filepath.Join(dir, "lansync", "icons"), s) {
				if _, err := os.Stat(name); err != nil {
					t.Error(err)
				}
				return
			}
		}
		t.Fatalf("headline %q, icon %q, colour %x; want %q and the icon of state %v", title, name, fill, headline, s)
	}
	click := func(title string) {
		t.Helper()
		m := readMenu(t, menu)
		i := slices.IndexFunc(m, func(e menuEntry) bool { return e.title == title })
		if i < 0 {
			t.Fatalf("no %q in %q", title, m)
		}
		if err := menu.Call("com.canonical.dbusmenu.Event", 0, m[i].id, "clicked", dbus.MakeVariant(0), uint32(0)).Err; err != nil {
			t.Fatal(err)
		}
	}

	wait("No matching network", sumOffline)
	if err := Run(t.Context(), cfg, nil); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second tray: %v, want a refusal", err)
	}
	os.WriteFile(cfg, []byte("{"), 0o600)
	click("Reload Config")
	wait("Sync stopped", sumStopped)
	if m := readMenu(t, menu); !strings.Contains(m[1].title, "client.json") {
		t.Errorf("the menu does not say why sync stopped: %q", m)
	}
	os.WriteFile(cfg, []byte(good), 0o600)
	click("Sync Now") // starts a stopped client
	wait("No matching network", sumOffline)

	// What KDE sends when the user picks another colour scheme.
	if err := conn.AddMatchSignal(dbus.WithMatchMember("NewIcon")); err != nil {
		t.Fatal(err)
	}
	signals := make(chan *dbus.Signal, 10)
	conn.Signal(signals)
	conn.Emit("/KGlobalSettings", "org.kde.KGlobalSettings.notifyChange", int32(0), int32(0))
	for again := false; !again; {
		select {
		case s := <-signals:
			again = s.Name == "org.kde.StatusNotifierItem.NewIcon"
		case <-time.After(3 * time.Second):
			t.Fatal("the icon was not announced again after a change of colours")
		}
	}

	entry := filepath.Join(dir, "autostart", "lansync.desktop")
	click("Launch at Login")
	for range 50 {
		if autostartOn(entry) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !autostartOn(entry) {
		t.Error(`"Launch at Login" wrote no entry`)
	}
	click("Quit")
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("Run = %v", err)
		}
	case <-time.After(quitWait + time.Second):
		t.Error("Run went on after Quit")
	}
}
