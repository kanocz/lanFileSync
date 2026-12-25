package tray

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kanocz/lanFileSync/dist/examples"
)

const maxLog = 1 << 20 // a larger log is emptied at start

// openLog opens the log for appending.
func openLog(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLog {
		flags |= os.O_TRUNC
	}
	return os.OpenFile(path, flags, 0o600)
}

// iconFile is where the icon of a state is stored. Plasma remembers the
// drawing by this path, so a changed drawing needs a new name.
func iconFile(dir string, s summary) string {
	return filepath.Join(dir, "lansync-"+icons[s].name+".svg")
}

// writeIcons stores the icons of all states in dir.
func writeIcons(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for s := range icons {
		if err := os.WriteFile(iconFile(dir, s), []byte(iconSVG(s)), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// ensureConfig writes the example config where there is none.
func ensureConfig(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// The file will hold the shared key: owner only, from the start.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.Write(examples.Client)
	return errors.Join(err, f.Close())
}

// autostartOn reports whether the desktop runs the entry at login. Its
// own settings may switch an entry off and leave the file in place.
func autostartOn(entry string) bool {
	b, err := os.ReadFile(entry)
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		switch strings.TrimSpace(line) {
		case "Hidden=true", "X-GNOME-Autostart-enabled=false":
			return false
		}
	}
	return true
}

// setAutostart makes the desktop run argv at login; a nil argv ends that.
func setAutostart(entry string, argv []string) error {
	if argv == nil {
		return os.Remove(entry)
	}
	// Two layers of the desktop entry format: quoting inside Exec, then
	// the escape that applies to every string value.
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`, `%`, `%%`)
	var args []string
	for _, a := range argv {
		args = append(args, `"`+quote.Replace(a)+`"`)
	}
	exec := strings.ReplaceAll(strings.Join(args, " "), `\`, `\\`)
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		return err
	}
	return os.WriteFile(entry, []byte("[Desktop Entry]\nType=Application\nName=lansync\nExec="+exec+"\nTerminal=false\n"), 0o644)
}
