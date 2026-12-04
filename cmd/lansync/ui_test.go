package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanocz/lanFileSync/internal/client"
	"github.com/kanocz/lanFileSync/internal/config"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// testdata/ui-events.jsonl is the contract with the menu bar app; its
// Swift tests decode the same file.
func TestUIEventLines(t *testing.T) {
	const copyName = "db/passwords.conflict-mac-20261204-153000.kdbx"
	var buf bytes.Buffer
	u := newUILink(&buf)
	u.hello([]config.Folder{
		{Name: "keepass", Path: "/Users/me/Sync/keepass"},
		{Name: "docs", Path: "/Users/me/Мои документы"},
	})
	for _, e := range []client.Event{
		{Kind: "network", Server: "192.168.1.10:7443"},
		{Kind: "network"},
		{Kind: "syncing", Folder: "keepass"},
		{Kind: "synced", Folder: "keepass"},
		{Kind: "synced", Folder: "keepass", Conflicts: []string{copyName}},
		{Kind: "error", Folder: "keepass", Err: errors.New(`folder "keepass": connection refused`)},
		{Kind: "error", Folder: "docs", Path: "отчёт 1.txt", Err: errors.New("this name cannot be synced")},
		{Kind: "conflict", Folder: "keepass", Path: copyName},
	} {
		u.emit(e)
	}
	u.askSSID()
	want, err := os.ReadFile("testdata/ui-events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestUIRead(t *testing.T) {
	u := newUILink(io.Discard)
	var names []string
	syncs := 0
	in := "{\"ssid\":\"Home\"}\nnot json\n{\"sync\":true}\n{}\n{\"ssid\":\"\"}\n"
	u.read(strings.NewReader(in), quiet,
		func() { names = append(names, u.probe().SSID) },
		func() { syncs++ })
	if !slices.Equal(names, []string{"Home", ""}) {
		t.Errorf("Wi-Fi names seen = %q, want [Home, empty]", names)
	}
	if syncs != 1 {
		t.Errorf("%d sync requests, want 1", syncs)
	}
	select {
	case <-u.net:
	default:
		t.Error("a new Wi-Fi name raised no network signal")
	}
}

// lockedBuffer is a bytes.Buffer safe to read while runUI writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// uiRun starts runUI against a plain TCP listener standing in for the
// server and reports every connection the core opens.
type uiRun struct {
	in       *io.PipeWriter
	out      lockedBuffer
	accepted chan struct{}
	done     chan error
}

func startUI(t *testing.T, rule config.Rule) *uiRun {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &uiRun{accepted: make(chan struct{}, 100), done: make(chan error, 1)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			r.accepted <- struct{}{}
			c.Close()
		}
	}()
	rule.Addr = ln.Addr().String()
	cfg := &config.Config{
		Device:  "mac",
		Key:     base64.StdEncoding.EncodeToString(make([]byte, 32)),
		Servers: []config.Rule{rule},
		Folders: []config.Folder{{Name: "docs", Path: t.TempDir()}},
	}
	pr, pw := io.Pipe()
	r.in = pw
	ctx, cancel := context.WithCancel(context.Background())
	go func() { r.done <- runUI(ctx, cfg, quiet, pr, &r.out) }()
	t.Cleanup(func() {
		cancel()
		pw.Close()
		ln.Close()
	})
	return r
}

func TestUIWaitsForSSID(t *testing.T) {
	r := startUI(t, config.Rule{}) // a rule that always matches
	select {
	case <-r.accepted:
		t.Fatal("a connection was opened before the shell sent the Wi-Fi name")
	case <-time.After(300 * time.Millisecond):
	}
	if !strings.HasPrefix(r.out.String(), `{"event":"hello","folders":[{"name":"docs",`) {
		t.Errorf("output does not start with hello: %q", r.out.String())
	}
	io.WriteString(r.in, "{\"ssid\":\"\"}\n")
	select {
	case <-r.accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("no connection after the Wi-Fi name arrived")
	}
}

// When the shell dies its end of the pipe closes; the core must not go
// on syncing with a Wi-Fi name nobody updates any more.
func TestUIStopsOnEOF(t *testing.T) {
	r := startUI(t, config.Rule{Wifi: "Nowhere"})
	io.WriteString(r.in, "{\"ssid\":\"Cafe\"}\n")
	time.Sleep(100 * time.Millisecond)
	r.in.Close()
	select {
	case err := <-r.done:
		if err != nil {
			t.Errorf("runUI = %v, want nil when stdin closes", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runUI kept running after stdin closed")
	}
	if !strings.Contains(r.out.String(), "{\"event\":\"network\"}\n") {
		t.Errorf("no network event without a server: %q", r.out.String())
	}
	select {
	case <-r.accepted:
		t.Error("a connection was opened on a network no rule allows")
	default:
	}
}

func TestUIStopsOnEOFBeforeSSID(t *testing.T) {
	r := startUI(t, config.Rule{})
	r.in.Close()
	select {
	case err := <-r.done:
		if err != nil {
			t.Errorf("runUI = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runUI kept waiting for a Wi-Fi name after stdin closed")
	}
}

// output returns the event names written so far.
func eventNames(out string) []string {
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		_, rest, _ := strings.Cut(line, `{"event":"`)
		name, _, _ := strings.Cut(rest, `"`)
		names = append(names, name)
	}
	return names
}

func signalled(ch <-chan struct{}, within time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(within):
		return false
	}
}

// After a kernel network event the name the core holds may be out of
// date. It asks the shell, and a shell that does not answer in time
// (hung, or its Wi-Fi notifications broken) loses the name: no name, no
// wifi rule, no connection.
func TestUINameExpiresWithoutAnswer(t *testing.T) {
	old := nameTimeout
	nameTimeout = 100 * time.Millisecond
	defer func() { nameTimeout = old }()

	var out lockedBuffer
	u := newUILink(&out)
	kernel := make(chan struct{}, 1)
	net := u.netEvents(t.Context(), kernel, quiet)
	u.read(strings.NewReader("{\"ssid\":\"Home\"}\n"), quiet, func() {}, func() {})
	if !signalled(net, time.Second) {
		t.Fatal("the first name raised no network signal")
	}

	kernel <- struct{}{}
	if !signalled(net, time.Second) {
		t.Fatal("a kernel event raised no network signal")
	}
	time.Sleep(20 * time.Millisecond) // the question is written right after the signal
	if got := eventNames(out.String()); !slices.Equal(got, []string{"ask-ssid"}) {
		t.Fatalf("events = %v, want one ask-ssid", got)
	}
	if u.probe().SSID != "Home" {
		t.Fatal("the name was dropped before the shell had time to answer")
	}
	if !signalled(net, time.Second) {
		t.Fatal("no network signal when the name expired")
	}
	if got := u.probe().SSID; got != "" {
		t.Fatalf("name = %q after an unanswered question, want none", got)
	}
}

func TestUINameKeptWhenAnswered(t *testing.T) {
	old := nameTimeout
	nameTimeout = 100 * time.Millisecond
	defer func() { nameTimeout = old }()

	u := newUILink(io.Discard)
	kernel := make(chan struct{}, 1)
	net := u.netEvents(t.Context(), kernel, quiet)
	answer := func() { u.read(strings.NewReader("{\"ssid\":\"Home\"}\n"), quiet, func() {}, func() {}) }
	answer()

	// Twice: an answer to the first question must not cover the second.
	for range 2 {
		kernel <- struct{}{}
		time.Sleep(20 * time.Millisecond)
		answer()
		time.Sleep(200 * time.Millisecond)
		if got := u.probe().SSID; got != "Home" {
			t.Fatalf("name = %q although the shell answered in time", got)
		}
	}
	kernel <- struct{}{}
	time.Sleep(200 * time.Millisecond)
	if got := u.probe().SSID; got != "" {
		t.Fatalf("name = %q after the third, unanswered question", got)
	}
	for signalled(net, 0) {
	}
}

// A name that changes while the core runs must reach the client loop:
// leaving the allowed Wi-Fi ends with a network event that names no server.
func TestUINameChangeReachesRun(t *testing.T) {
	r := startUI(t, config.Rule{Wifi: "Home"})
	io.WriteString(r.in, "{\"ssid\":\"Home\"}\n")
	if !signalled(r.accepted, 2*time.Second) {
		t.Fatal("no connection on the allowed Wi-Fi")
	}
	io.WriteString(r.in, "{\"ssid\":\"\"}\n")
	deadline := time.Now().Add(3 * time.Second)
	for !strings.HasSuffix(r.out.String(), "{\"event\":\"network\"}\n") {
		if time.Now().After(deadline) {
			t.Fatalf("the client loop never learned the Wi-Fi was gone: %q", r.out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
