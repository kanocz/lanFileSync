package tray

import (
	"errors"
	"fmt"
	"image"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kanocz/lanFileSync/internal/client"
	"github.com/kanocz/lanFileSync/internal/config"
)

const server = "192.168.1.10:7443"

var t0 = time.Date(2026, 12, 24, 15, 4, 5, 0, time.Local)

// online is a status with two folders on a matching network.
func online(events ...client.Event) *status {
	s := &status{}
	s.start([]config.Folder{{Name: "keepass", Path: "/k"}, {Name: "docs", Path: "/d"}})
	s.apply(client.Event{Kind: "network", Server: server}, t0)
	for _, e := range events {
		s.apply(e, t0)
	}
	return s
}

func titles(es []entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.title)
	}
	return out
}

func TestSummaryAndHeadline(t *testing.T) {
	syncing := client.Event{Kind: "syncing", Folder: "keepass"}
	failed := client.Event{Kind: "error", Folder: "docs", Err: errors.New("boom")}
	stopped := online()
	stopped.stop(errors.New("no config"))
	for _, c := range []struct {
		name string
		s    *status
		sum  summary
		head string
	}{
		{"new", &status{}, sumStopped, "Sync stopped"},
		{"stopped", stopped, sumStopped, "Sync stopped"},
		{"no network", online(client.Event{Kind: "network"}), sumOffline, "No matching network"},
		{"idle", online(), sumOK, "Synced · " + server},
		{"back online after a cut pass and a failure", online(syncing, failed, client.Event{Kind: "network", Server: server}), sumOK, "Synced · " + server},
		{"a new pass after a failure", online(failed, client.Event{Kind: "syncing", Folder: "docs"}), sumSyncing, "Syncing… · " + server},
		{"failed, then synced", online(failed, client.Event{Kind: "synced", Folder: "docs"}), sumOK, "Synced · " + server},
		{"syncing", online(syncing), sumSyncing, "Syncing… · " + server},
		{"an error outranks progress elsewhere", online(failed, syncing), sumError, "Error · " + server},
		{"no network outranks an old error", online(failed, client.Event{Kind: "network"}), sumOffline, "No matching network"},
	} {
		if got := c.s.summary(); got != c.sum {
			t.Errorf("%s: summary = %v, want %v", c.name, got, c.sum)
		}
		if got := c.s.lines(100)[0].title; got != c.head {
			t.Errorf("%s: headline = %q, want %q", c.name, got, c.head)
		}
	}
}

func TestLines(t *testing.T) {
	const copyName = "db/a.conflict-mac-20261204-153000.kdbx"
	conflict := client.Event{Kind: "conflict", Folder: "keepass", Path: copyName}
	s := online(
		conflict, conflict, // listed once
		client.Event{Kind: "synced", Folder: "keepass", Conflicts: []string{copyName}},
		client.Event{Kind: "syncing", Folder: "docs"},
		client.Event{Kind: "error", Folder: "docs", Path: "b.txt", Err: errors.New("blocked")},
		client.Event{Kind: "error", Folder: "docs", Path: "A.txt", Err: errors.New("differs only by case")},
		client.Event{Kind: "synced", Folder: "nope"},
	)
	want := []entry{
		{title: "Error · " + server},
		{title: "keepass · 15:04:05"},
		{title: "docs · never"},
		{title: "    A.txt: differs only by case"},
		{title: "    b.txt: blocked"},
		{title: "Conflicts (1)"},
		{title: "keepass/" + copyName, open: "/k/db"},
	}
	if got := s.lines(100); !reflect.DeepEqual(got, want) {
		t.Errorf("lines:\n%q\nwant:\n%q", got, want)
	}

	// The next pass starts clean and finds the copy gone.
	s.apply(client.Event{Kind: "syncing", Folder: "docs"}, t0)
	s.apply(client.Event{Kind: "synced", Folder: "docs"}, t0)
	s.apply(client.Event{Kind: "synced", Folder: "keepass"}, t0)
	if got, want := titles(s.lines(100)), []string{"Synced · " + server, "keepass · 15:04:05", "docs · 15:04:05"}; !reflect.DeepEqual(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

func TestFailedFolderAndStoppedSync(t *testing.T) {
	s := online(client.Event{Kind: "error", Folder: "docs", Err: errors.New("connection refused")})
	if got := s.lines(100)[2].title; got != "docs · failed: connection refused" {
		t.Errorf("line = %q", got)
	}
	// The menu line has no room for the request in front of the cause.
	s = online(client.Event{Kind: "error", Folder: "docs", Err: fmt.Errorf("folder %q: %w", "docs",
		&url.Error{Op: "Get", URL: "https://" + server + "/v1/index?folder=docs", Err: errors.New("no route to host")})})
	if got := s.lines(100)[2].title; got != "docs · failed: no route to host" {
		t.Errorf("line = %q", got)
	}
	s.apply(client.Event{Kind: "syncing", Folder: "docs"}, t0)
	s.apply(client.Event{Kind: "error", Folder: "docs", Err: errors.New("boom")}, t0)
	if s.folders[1].syncing {
		t.Error("a failed pass still counts as running")
	}
	s.stop(errors.New("client.json: key: got 0 bytes"))
	if got, want := titles(s.lines(100)), []string{"Sync stopped", "client.json: key: got 0 bytes"}; !reflect.DeepEqual(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
	s.start([]config.Folder{{Name: "docs", Path: "/d"}})
	s.hint = "Wi-Fi name unavailable: install iw"
	if got, want := titles(s.lines(100)), []string{"No matching network", "Wi-Fi name unavailable: install iw", "docs · never"}; !reflect.DeepEqual(got, want) {
		t.Errorf("lines after a restart = %q, want %q", got, want)
	}
}

func TestLongListsAreCut(t *testing.T) {
	s := online()
	var copies []string
	for i := range 9 {
		s.apply(client.Event{Kind: "error", Folder: "docs", Path: fmt.Sprint("f", i), Err: errors.New("x")}, t0)
		copies = append(copies, fmt.Sprint("c", i))
	}
	got := titles(s.lines(100))
	if len(got) != 1+2+5+1 || got[len(got)-1] != "    … 4 more" {
		t.Errorf("skipped files are not cut to five: %q", got)
	}
	s.apply(client.Event{Kind: "synced", Folder: "keepass", Conflicts: copies}, t0)
	got = titles(s.lines(12))
	if len(got) != 12 || got[11] != "… 8 more" {
		t.Errorf("%d lines, last %q; want 12 ending in the count of the rest", len(got), got[len(got)-1])
	}
}

// In a menu label "_" marks the next letter as a shortcut and vanishes.
func TestLabel(t *testing.T) {
	if got := label("my_file__1"); got != "my__file____1" {
		t.Errorf("label = %q", got)
	}
	if got := label("a\nb\x00c"); got != "a b c" { // D-Bus takes no NUL: the whole menu would be lost
		t.Errorf("label = %q", got)
	}
	// The cause of an error is at the end, the folder at the start.
	long := label("docs: " + strings.Repeat("ж", 500) + ": 404 Not Found: unknown folder")
	if n := len([]rune(long)); n != maxLabel {
		t.Errorf("a long label has %d characters, want %d", n, maxLabel)
	}
	if !strings.HasPrefix(long, "docs: ") || !strings.HasSuffix(long, ": 404 Not Found: unknown folder") {
		t.Errorf("label = %q, want both ends kept", long)
	}
}

func TestIconsDiffer(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range []summary{sumStopped, sumOffline, sumError, sumSyncing, sumOK} {
		png := string(iconPNG(s))
		if !strings.HasPrefix(png, "\x89PNG") {
			t.Fatalf("icon %v is not a PNG", s)
		}
		seen[png] = true
		// The tray library garbles the colour of pixels in between.
		img, _, err := image.Decode(strings.NewReader(png))
		if err != nil {
			t.Fatal(err)
		}
		for y := range img.Bounds().Dy() {
			for x := range img.Bounds().Dx() {
				if _, _, _, a := img.At(x, y).RGBA(); a != 0 && a != 0xffff {
					t.Fatalf("icon %v: pixel %d,%d is half transparent", s, x, y)
				}
			}
		}
	}
	if len(seen) != 5 {
		t.Errorf("%d different icons, want 5", len(seen))
	}
}
