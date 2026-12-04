package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/kanocz/lanFileSync/internal/client"
	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/netcond"
	"github.com/kanocz/lanFileSync/internal/watch"
)

// uiLink is the line protocol between the core and the menu bar app:
// one JSON object per line, commands on stdin, events on stdout.
// testdata/ui-events.jsonl lists every event line.
type uiLink struct {
	mu   sync.Mutex
	out  *json.Encoder
	ssid string
	net  chan struct{} // the Wi-Fi name was reported; it may have changed
}

// uiEvent is one line to the shell. Empty fields are left out.
type uiEvent struct {
	Event     string          `json:"event"`
	Folder    string          `json:"folder,omitempty"`
	Path      string          `json:"path,omitempty"`
	Error     string          `json:"error,omitempty"`
	Server    string          `json:"server,omitempty"`
	Conflicts []string        `json:"conflicts,omitempty"`
	Folders   []config.Folder `json:"folders,omitempty"`
}

// uiCommand is one line from the shell.
type uiCommand struct {
	SSID *string `json:"ssid"` // current Wi-Fi name, "" when there is none
	Sync bool    `json:"sync"` // run a pass now
}

func newUILink(out io.Writer) *uiLink {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	return &uiLink{out: enc, net: make(chan struct{}, 1)}
}

func (u *uiLink) write(e uiEvent) {
	u.mu.Lock()
	defer u.mu.Unlock()
	// A failed write means the shell is gone; stdin closes with it and
	// ends the run.
	u.out.Encode(e)
}

// hello tells the shell the config was accepted and which folders it names.
func (u *uiLink) hello(folders []config.Folder) {
	u.write(uiEvent{Event: "hello", Folders: folders})
}

func (u *uiLink) emit(e client.Event) {
	out := uiEvent{Event: e.Kind, Folder: e.Folder, Path: e.Path, Server: e.Server, Conflicts: e.Conflicts}
	if e.Err != nil {
		out.Error = e.Err.Error()
	}
	u.write(out)
}

// probe is netcond.Probe with the Wi-Fi name the shell sent. macOS
// gives that name only to the app bundle, not to this process.
func (u *uiLink) probe() netcond.Snapshot {
	s := netcond.Probe()
	u.mu.Lock()
	s.SSID = u.ssid
	u.mu.Unlock()
	return s
}

// read handles the shell's commands until in ends. onSSID runs after
// every Wi-Fi name. A line that does not parse is logged and skipped.
func (u *uiLink) read(in io.Reader, log *slog.Logger, onSSID, syncNow func()) {
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		var cmd uiCommand
		if err := json.Unmarshal(sc.Bytes(), &cmd); err != nil {
			log.Warn("line from the shell ignored", "line", sc.Text(), "err", err)
			continue
		}
		if cmd.SSID != nil {
			u.mu.Lock()
			u.ssid = *cmd.SSID
			u.mu.Unlock()
			select {
			case u.net <- struct{}{}:
			default:
			}
			onSSID()
		}
		if cmd.Sync {
			syncNow()
		}
	}
	if err := sc.Err(); err != nil {
		log.Warn("reading from the shell", "err", err)
	}
}

// either signals whenever a or b does.
func either(ctx context.Context, a, b <-chan struct{}) <-chan struct{} {
	out := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-a:
			case <-b:
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out
}

// runUI is the client loop driven by the menu bar app. It opens no
// connection before the shell has sent the Wi-Fi name, and it ends when
// in closes: a core that outlived its shell would keep an outdated name.
func runUI(ctx context.Context, cfg *config.Config, log *slog.Logger, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	u := newUILink(out)
	c, err := client.New(cfg, log, u.emit)
	if err != nil {
		return err
	}
	u.hello(cfg.Folders)

	named, eof := make(chan struct{}), make(chan struct{})
	var once sync.Once
	go func() {
		u.read(in, log, func() { once.Do(func() { close(named) }) }, c.SyncNow)
		close(eof)
		cancel()
	}()
	select {
	case <-named:
	case <-ctx.Done():
	}
	if ctx.Err() == nil {
		netEvents, nerr := netcond.Events(ctx)
		if nerr != nil {
			return fmt.Errorf("network change events: %w", nerr)
		}
		err = c.Run(ctx, client.RunDeps{Probe: u.probe, NetEvents: either(ctx, netEvents, u.net), Watch: watch.Watch})
	}
	select {
	case <-eof:
		return nil
	default:
		return err
	}
}
