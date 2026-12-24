// Package tray shows the state of the sync client as a tray icon with a
// menu on Linux desktops.
package tray

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kanocz/lanFileSync/internal/client"
	"github.com/kanocz/lanFileSync/internal/config"
)

// summary is what the icon shows.
type summary int

const (
	sumStopped summary = iota // no usable config
	sumOffline                // no network rule matches
	sumError
	sumSyncing
	sumOK
)

type folder struct {
	name, path string
	syncing    bool
	failed     string // why the last pass did not finish; the client retries
	lastSync   time.Time
	conflicts  []string          // conflict copies in the folder, relative paths
	skipped    map[string]string // path -> reason, files the pass could not sync
}

// status is everything the menu shows, built only from the client's events.
type status struct {
	running bool
	problem string // why sync is not running
	hint    string // something the user has to fix for the network rules to work
	server  string // "" while no network rule matches
	folders []folder
}

func (s *status) start(folders []config.Folder) {
	*s = status{running: true}
	for _, f := range folders {
		s.folders = append(s.folders, folder{name: f.Name, path: f.Path})
	}
}

func (s *status) stop(err error) { *s = status{problem: err.Error()} }

func (s *status) apply(e client.Event, now time.Time) {
	if e.Kind == "network" {
		s.server = e.Server
		// Passes in flight were cut off; failures belong to the old network.
		for i := range s.folders {
			s.folders[i].syncing, s.folders[i].failed = false, ""
		}
		return
	}
	i := slices.IndexFunc(s.folders, func(f folder) bool { return f.name == e.Folder })
	if i < 0 {
		return
	}
	f := &s.folders[i]
	switch e.Kind {
	case "syncing":
		f.syncing, f.failed, f.skipped = true, "", nil
	case "synced":
		f.syncing, f.failed, f.lastSync, f.conflicts = false, "", now, e.Conflicts
	case "error":
		if e.Path == "" {
			err := e.Err
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err // without the request's URL, which fills the line
			}
			f.syncing, f.failed = false, err.Error()
			return
		}
		if f.skipped == nil {
			f.skipped = map[string]string{}
		}
		f.skipped[e.Path] = e.Err.Error()
	case "conflict":
		if !slices.Contains(f.conflicts, e.Path) {
			f.conflicts = append(slices.Clone(f.conflicts), e.Path)
		}
	}
}

func (s *status) summary() summary {
	switch {
	case !s.running:
		return sumStopped
	case s.server == "":
		return sumOffline
	case slices.ContainsFunc(s.folders, func(f folder) bool { return f.failed != "" || len(f.skipped) > 0 }):
		return sumError
	case slices.ContainsFunc(s.folders, func(f folder) bool { return f.syncing }):
		return sumSyncing
	}
	return sumOK
}

func (s *status) headline() string {
	switch s.summary() {
	case sumStopped:
		return "Sync stopped"
	case sumOffline:
		return "No matching network"
	case sumError:
		return "Error · " + s.server
	case sumSyncing:
		return "Syncing… · " + s.server
	}
	return "Synced · " + s.server
}

// entry is one line of the menu's upper part.
type entry struct {
	title string
	open  string // directory a click opens, "" for plain text
}

const maxSkipped = 5 // skipped files listed per folder

// lines returns the upper part of the menu, at most limit entries.
func (s *status) lines(limit int) []entry {
	out := []entry{{title: s.headline()}}
	if s.problem != "" {
		out = append(out, entry{title: s.problem})
	}
	if s.hint != "" {
		out = append(out, entry{title: s.hint})
	}
	var copies []entry
	for _, f := range s.folders {
		state := "never"
		if f.failed != "" {
			state = "failed: " + f.failed
		} else if !f.lastSync.IsZero() {
			state = f.lastSync.Format("15:04:05")
		}
		out = append(out, entry{title: f.name + " · " + state})
		for i, p := range slices.Sorted(maps.Keys(f.skipped)) {
			if i == maxSkipped {
				out = append(out, entry{title: fmt.Sprintf("    … %d more", len(f.skipped)-maxSkipped)})
				break
			}
			out = append(out, entry{title: "    " + p + ": " + f.skipped[p]})
		}
		for _, c := range f.conflicts {
			copies = append(copies, entry{title: f.name + "/" + c, open: filepath.Dir(filepath.Join(f.path, c))})
		}
	}
	if len(copies) > 0 {
		out = append(out, entry{title: fmt.Sprintf("Conflicts (%d)", len(copies))})
		out = append(out, copies...)
	}
	if len(out) > limit {
		rest := len(out) - limit + 1
		out = append(out[:limit-1], entry{title: fmt.Sprintf("… %d more", rest)})
	}
	return out
}

const maxLabel = 120 // characters; an error text can be long

// label makes text safe for a menu, where "_" marks a shortcut letter. A
// long text loses its middle: the folder stands at the start, the cause
// of an error at the end.
func label(s string) string {
	r := []rune(strings.Join(strings.FieldsFunc(s, unicode.IsControl), " "))
	if len(r) > maxLabel {
		const head = maxLabel / 3
		r = slices.Concat(r[:head], []rune("…"), r[len(r)-(maxLabel-head-1):])
	}
	return strings.ReplaceAll(string(r), "_", "__")
}
