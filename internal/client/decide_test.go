package client

import (
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	cases := []struct {
		l, b, s string
		want    Action
	}{
		{"a", "a", "a", Nothing},
		{"", "", "", Nothing},
		{"x", "a", "a", Upload},
		{"x", "", "", Upload},
		{"", "a", "a", DeleteRemote},
		{"a", "a", "y", Download},
		{"", "", "y", Download},
		{"a", "a", "", DeleteLocal},
		{"x", "a", "x", SetBase},
		{"x", "", "x", SetBase},
		{"", "a", "", SetBase},
		{"x", "a", "y", Conflict},
		{"x", "", "y", Conflict},
		{"", "a", "y", Download},
		{"x", "a", "", Upload},
	}
	for _, c := range cases {
		if got := Decide(c.l, c.b, c.s); got != c.want {
			t.Errorf("Decide(%q, %q, %q) = %v, want %v", c.l, c.b, c.s, got, c.want)
		}
	}
}

func TestConflictName(t *testing.T) {
	at := time.Date(2026, 12, 4, 15, 30, 0, 0, time.Local)
	cases := []struct{ rel, want string }{
		{"db/passwords.kdbx", "db/passwords.conflict-mac-20261204-153000.kdbx"},
		{"notes", "notes.conflict-mac-20261204-153000"},
		{"a.tar.gz", "a.tar.conflict-mac-20261204-153000.gz"},
		{"dir.d/notes", "dir.d/notes.conflict-mac-20261204-153000"},
		{".profile", ".profile.conflict-mac-20261204-153000"},
	}
	for _, c := range cases {
		if got := ConflictName(c.rel, "mac", at); got != c.want {
			t.Errorf("ConflictName(%q) = %q, want %q", c.rel, got, c.want)
		}
	}
}
