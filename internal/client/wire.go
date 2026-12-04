package client

import (
	"bytes"
	"encoding/json"

	"github.com/kanocz/lanFileSync/internal/config"
)

// WireEvent is one event as the macOS and Android apps receive it: a
// JSON object on one line. Empty fields are left out.
// cmd/lansync/testdata/ui-events.jsonl lists every line.
type WireEvent struct {
	Event     string          `json:"event"`
	Folder    string          `json:"folder,omitempty"`
	Path      string          `json:"path,omitempty"`
	Error     string          `json:"error,omitempty"`
	Server    string          `json:"server,omitempty"`
	Conflicts []string        `json:"conflicts,omitempty"`
	Folders   []config.Folder `json:"folders,omitempty"`
}

func (e Event) Wire() WireEvent {
	w := WireEvent{Event: e.Kind, Folder: e.Folder, Path: e.Path, Server: e.Server, Conflicts: e.Conflicts}
	if e.Err != nil {
		w.Error = e.Err.Error()
	}
	return w
}

// Line returns the event as JSON followed by a newline.
func (e WireEvent) Line() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // file names may hold <, > and &
	enc.Encode(e)
	return buf.Bytes()
}
