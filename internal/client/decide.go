// Package client syncs local folders against a lansync server.
package client

import (
	"path"
	"regexp"
	"strings"
	"time"
)

// Action is what one sync pass does with one path.
type Action int

const (
	Nothing      Action = iota
	Upload              // send the local file to the server
	DeleteRemote        // delete the file on the server
	Download            // fetch the server's file
	DeleteLocal         // delete the local file
	SetBase             // both sides already agree; record it
	Conflict            // both sides changed; keep both
)

// Decide compares the local hash l and the server hash s against the
// base b, the hash both sides last agreed on. An empty string means
// "no file".
func Decide(l, b, s string) Action {
	switch {
	case l == s:
		if l == b {
			return Nothing
		}
		return SetBase
	case s == b: // only the local side moved
		if l == "" {
			return DeleteRemote
		}
		return Upload
	case l == b: // only the server moved
		if s == "" {
			return DeleteLocal
		}
		return Download
	case l == "": // deleted here, changed there: the change wins
		return Download
	case s == "": // changed here, deleted there: the change wins
		return Upload
	}
	return Conflict
}

// ConflictName returns the name under which the local side of a conflict
// is kept. The extension stays last so the file opens in the same app.
func ConflictName(rel, device string, t time.Time) string {
	dir, base := path.Split(rel)
	ext := path.Ext(base)
	if ext == base { // a dotfile such as ".profile" has no extension
		ext = ""
	}
	stem := strings.TrimSuffix(base, ext)
	return dir + stem + ".conflict-" + device + "-" + t.Format("20060102-150405") + ext
}

var conflictRE = regexp.MustCompile(`\.conflict-[A-Za-z0-9_-]+-\d{8}-\d{6}(\.[^./]*)?$`)

// IsConflictName reports whether rel looks like a name ConflictName made.
func IsConflictName(rel string) bool { return conflictRE.MatchString(rel) }
