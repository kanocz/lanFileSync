//go:build !android

package tray

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	itemPath  = "/StatusNotifierItem"
	itemIface = "org.kde.StatusNotifierItem"
)

// item answers the panel's questions about the icon in place of the tray
// library, which can publish pixels but not a file. Pixels keep their
// colours on every panel; Plasma recolours a file to match the other icons.
type item struct{ a *app }

// publish takes the icon over from the library, which must have started.
func (i item) publish(conn *dbus.Conn) error {
	if err := conn.Export(i, itemPath, "org.freedesktop.DBus.Properties"); err != nil {
		return err
	}
	return conn.Emit(itemPath, itemIface+".NewIcon")
}

// repaint announces the icon again when the user picks other colours, until
// ctx ends. Plasma 5 keeps the old ones otherwise, and a white icon stays
// on a white panel. Plasma 6 needs no reminder.
func (i item) repaint(ctx context.Context) {
	// Not the shared connection: the tray library reads all its signals and
	// stops looking for a restarted panel at the first one it does not know.
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return
	}
	defer conn.Close()
	if err := conn.AddMatchSignal(dbus.WithMatchInterface("org.kde.KGlobalSettings"), dbus.WithMatchMember("notifyChange")); err != nil {
		return
	}
	signals := make(chan *dbus.Signal, 10)
	conn.Signal(signals)
	for range signals { // closed with the connection
		// ponytail: a fixed pause for the panel to load the new colours;
		// it sends no signal when it is done.
		time.Sleep(time.Second)
		i.a.conn.Emit(itemPath, itemIface+".NewIcon")
	}
}

func (i item) GetAll(string) (map[string]dbus.Variant, *dbus.Error) {
	i.a.mu.Lock()
	icon, dir, headline := i.a.icon, i.a.iconDir, i.a.st.headline()
	i.a.mu.Unlock()
	name := ""
	if dir != "" {
		name = iconFile(dir, icon)
	}
	size, argb := iconARGB(icon)
	type toolTip struct {
		Icon   string
		Pixmap []systray.PX
		Title  string
		Text   string
	}
	out := map[string]dbus.Variant{}
	for k, v := range map[string]any{
		"Category":      "ApplicationStatus",
		"Id":            "lansync",
		"Title":         "lansync",
		"Status":        "Active",
		"IconName":      name, // when it is empty the panel takes the pixels
		"IconPixmap":    []systray.PX{{W: size, H: size, Pix: argb}},
		"IconThemePath": "",
		"ItemIsMenu":    true,
		"Menu":          dbus.ObjectPath("/StatusNotifierItem/menu"),
		"ToolTip":       toolTip{Title: headline},
	} {
		out[k] = dbus.MakeVariant(v)
	}
	return out, nil
}

func (i item) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	all, _ := i.GetAll(iface)
	v, ok := all[name]
	if !ok {
		return v, prop.ErrPropNotFound
	}
	return v, nil
}

func (i item) Set(string, string, dbus.Variant) *dbus.Error { return prop.ErrReadOnly }

// onPlasma reports whether the desktop is KDE Plasma.
func onPlasma() bool {
	return slices.Contains(strings.Split(os.Getenv("XDG_CURRENT_DESKTOP"), ":"), "KDE")
}
