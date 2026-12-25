//go:build !android

package tray

import (
	"context"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"

	"github.com/kanocz/lanFileSync/internal/client"
	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/netcond"
	"github.com/kanocz/lanFileSync/internal/watch"
)

// slots is the number of menu lines set aside for the status. The menu is
// built once and lines are shown, hidden and renamed: removing an item
// while it is being clicked would crash the tray library.
const slots = 40

// quitWait is how long leaving waits for a pass to end. A pass that is
// hashing a large file does not stop at once. Cutting it off is safe:
// files are put in place by a rename.
const quitWait = 2 * time.Second

type app struct {
	log       *slog.Logger
	cfgPath   string
	logPath   string
	autostart string   // the desktop entry that starts the tray at login
	argv      []string // the command that entry runs
	iconDir   string   // holds the icons as files, "" where only pixels are used
	conn      *dbus.Conn
	notify    func(client.Event)
	reload    chan struct{}

	mu     sync.Mutex // guards everything below
	st     status
	client *client.Client // nil while sync is stopped
	icon   summary
	items  []*systray.MenuItem
	shown  []entry
}

// Run syncs the folders of the config at cfgPath, or of the default one
// when it is "", and shows the state in the tray until ctx ends or the
// user quits. notify also receives every event.
func Run(ctx context.Context, cfgPath string, notify func(client.Event)) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	stateDir := os.Getenv("XDG_STATE_HOME")
	if stateDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		stateDir = filepath.Join(home, ".local", "state")
	}
	a := &app{
		cfgPath:   filepath.Join(cfgDir, "lansync", "client.json"),
		logPath:   filepath.Join(stateDir, "lansync", "lansync.log"),
		autostart: filepath.Join(cfgDir, "autostart", "lansync.desktop"),
		argv:      []string{exe, "tray"},
		notify:    notify,
		reload:    make(chan struct{}, 1),
		icon:      -1,
	}
	if cfgPath != "" {
		if a.cfgPath, err = filepath.Abs(cfgPath); err != nil {
			return err
		}
		a.argv = append(a.argv, "-c", a.cfgPath)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, busErr := dbus.SessionBus()
	if busErr == nil {
		// A second click on the launcher must not add a second icon.
		reply, err := conn.RequestName("com.github.kanocz.lansync", dbus.NameFlagDoNotQueue)
		if err == nil && reply != dbus.RequestNameReplyPrimaryOwner {
			return errors.New("lansync tray is already running")
		}
	}

	// A log that cannot be opened must not keep the client from running.
	var out io.Writer = os.Stderr
	f, logErr := openLog(a.logPath)
	if logErr == nil {
		defer f.Close()
		out = io.MultiWriter(f, os.Stderr)
	}
	stdlog.SetOutput(out) // the tray library writes there
	a.log = slog.New(slog.NewTextHandler(out, nil))
	if logErr != nil {
		a.log.Warn("no log file", "err", logErr)
	}

	if busErr != nil {
		a.log.Warn("no desktop session bus; syncing without an icon", "err", busErr)
		err := a.sync(ctx) // no menu, so nothing could reload a broken config
		if ctx.Err() == nil {
			a.log.Error("sync stopped", "err", err)
		}
		return err
	}
	var hosted bool
	conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, "org.kde.StatusNotifierWatcher").Store(&hosted)
	if !hosted {
		a.log.Warn("nothing on this desktop shows tray icons yet; syncing anyway (GNOME needs the AppIndicator extension)")
	}

	if onPlasma() {
		dir := filepath.Join(filepath.Dir(a.logPath), "icons")
		if err := writeIcons(dir); err != nil {
			a.log.Warn("no icon files; the icon keeps its colours", "err", err)
		} else {
			a.iconDir = dir
		}
	}
	a.conn = conn
	a.buildMenu(cancel)
	// Unlike systray.Run this start returns once the library has published
	// its own icon, so that ours can replace it.
	start, _ := systray.RunWithExternalLoop(nil, nil)
	start()
	if err := (item{a}).publish(conn); err != nil {
		a.log.Warn("icon not published", "err", err)
	}
	if a.iconDir != "" {
		go item{a}.repaint(ctx)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		a.loop(ctx)
	}()
	select {
	case <-ctx.Done():
	case <-conn.Context().Done(): // the desktop session ended
		cancel()
	}
	select {
	case <-done:
	case <-time.After(quitWait):
		a.log.Info("a pass was cut off")
	}
	return nil
}

// loop runs the client and starts it over on every reload.
func (a *app) loop(ctx context.Context) {
	for ctx.Err() == nil {
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			err := a.sync(runCtx)
			if runCtx.Err() != nil {
				return
			}
			a.log.Error("sync stopped", "err", err)
			a.update(func() {
				a.client = nil
				a.st.stop(err)
			})
		}()
		select {
		case <-ctx.Done():
		case <-a.reload:
		}
		stop()
		<-done
	}
}

func (a *app) sync(ctx context.Context) error {
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		return err
	}
	if err := cfg.ValidateClient(); err != nil {
		return fmt.Errorf("%s: %w", a.cfgPath, err)
	}
	c, err := client.New(cfg, a.log, a.event)
	if err != nil {
		return err
	}
	netEvents, err := netcond.Events(ctx)
	if err != nil {
		return fmt.Errorf("network change events: %w", err)
	}
	a.update(func() {
		a.client = c
		a.st.start(cfg.Folders)
	})
	return c.Run(ctx, client.RunDeps{Probe: netcond.Probe, NetEvents: netEvents, Watch: watch.Watch})
}

func (a *app) event(e client.Event) {
	a.update(func() { a.st.apply(e, time.Now()) })
	a.notify(e)
}

// buildMenu creates every menu item before the tray starts.
func (a *app) buildMenu(quit func()) {
	systray.SetTitle("lansync")
	for i := range slots {
		item := systray.AddMenuItem("", "")
		item.Hide()
		a.items = append(a.items, item)
		onClick(item, func() {
			a.mu.Lock()
			dir := ""
			if i < len(a.shown) {
				dir = a.shown[i].open
			}
			a.mu.Unlock()
			if dir != "" {
				a.open(dir)
			}
		})
	}
	systray.AddSeparator()
	onClick(systray.AddMenuItem("Sync Now", ""), a.syncNow)
	onClick(systray.AddMenuItem("Open Config", ""), func() {
		if err := ensureConfig(a.cfgPath); err != nil {
			a.log.Warn("config not created", "err", err)
		}
		a.open(a.cfgPath)
	})
	onClick(systray.AddMenuItem("Reload Config", ""), a.restart)
	onClick(systray.AddMenuItem("Open Log", ""), func() { a.open(a.logPath) })
	login := systray.AddMenuItemCheckbox("Launch at Login", "", autostartOn(a.autostart))
	onClick(login, func() {
		argv := a.argv
		if autostartOn(a.autostart) {
			argv = nil
		}
		if err := setAutostart(a.autostart, argv); err != nil {
			a.log.Warn("launch at login not changed", "err", err)
		}
		if autostartOn(a.autostart) {
			login.Check()
		} else {
			login.Uncheck()
		}
	})
	systray.AddSeparator()
	onClick(systray.AddMenuItem("Quit", ""), quit)
	a.update(func() {})
}

func onClick(item *systray.MenuItem, do func()) {
	go func() {
		for range item.ClickedCh {
			do()
		}
	}()
}

func (a *app) syncNow() {
	a.mu.Lock()
	c := a.client
	a.mu.Unlock()
	if c == nil {
		a.restart()
		return
	}
	c.SyncNow()
}

func (a *app) restart() {
	select {
	case a.reload <- struct{}{}:
	default: // one is already waiting
	}
}

// open shows a file or a directory in the program the desktop has for it.
func (a *app) open(path string) {
	go func() {
		if err := exec.Command("xdg-open", path).Run(); err != nil {
			a.log.Warn("not opened", "path", path, "err", err)
		}
	}()
}

// update changes the state and brings the icon and the menu in line.
func (a *app) update(change func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change()
	if len(a.items) == 0 {
		return // no tray on this machine
	}
	if s := a.st.summary(); s != a.icon {
		a.icon = s
		// An error means the bus is gone, and Run ends by itself then.
		a.conn.Emit(itemPath, itemIface+".NewIcon")
		a.conn.Emit(itemPath, itemIface+".NewToolTip")
	}
	lines := a.st.lines(slots)
	for i, item := range a.items {
		var was, now entry
		if i < len(a.shown) {
			was = a.shown[i]
		}
		if i < len(lines) {
			now = lines[i]
		}
		if was == now {
			continue
		}
		if now.title == "" {
			item.Hide()
			continue
		}
		if now.open == "" {
			item.Disable()
		} else {
			item.Enable()
		}
		item.SetTitle(label(now.title))
		if was.title == "" {
			item.Show()
		}
	}
	a.shown = lines
}
