package client

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/kanocz/lanFileSync/internal/config"
)

// The fixture is the contract with the macOS and Android apps; their
// tests decode the same file.
func TestWireLines(t *testing.T) {
	const copyName = "db/passwords.conflict-mac-20261204-153000.kdbx"
	var buf bytes.Buffer
	buf.Write(WireEvent{Event: "hello", Folders: []config.Folder{
		{Name: "keepass", Path: "/Users/me/Sync/keepass"},
		{Name: "docs", Path: "/Users/me/Мои документы"},
	}}.Line())
	for _, e := range []Event{
		{Kind: "network", Server: "192.168.1.10:7443"},
		{Kind: "network"},
		{Kind: "syncing", Folder: "keepass"},
		{Kind: "synced", Folder: "keepass"},
		{Kind: "synced", Folder: "keepass", Conflicts: []string{copyName}},
		{Kind: "error", Folder: "keepass", Err: errors.New(`folder "keepass": connection refused`)},
		{Kind: "error", Folder: "docs", Path: "отчёт 1.txt", Err: errors.New("this name cannot be synced")},
		{Kind: "conflict", Folder: "keepass", Path: copyName},
	} {
		buf.Write(e.Wire().Line())
	}
	buf.Write(WireEvent{Event: "ask-ssid"}.Line())
	want, err := os.ReadFile("../../cmd/lansync/testdata/ui-events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
}
