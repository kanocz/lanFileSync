package netcond

import (
	"log/slog"
	"os/exec"
	"sync"
)

var warnIw sync.Once

// IwPath finds the program that tells the Wi-Fi name. Without it wifi
// rules cannot match.
func IwPath() (string, error) {
	if p, err := exec.LookPath("iw"); err == nil {
		return p, nil
	}
	return exec.LookPath("/usr/sbin/iw") // Debian: not in the PATH of a desktop session
}

// ssid asks `iw` for the connected network. It needs no privileges.
func ssid() string {
	iw, err := IwPath()
	var out []byte
	if err == nil {
		out, err = exec.Command(iw, "dev").Output()
	}
	if err != nil {
		warnIw.Do(func() {
			slog.Warn("cannot read the Wi-Fi name; wifi rules will not match", "cmd", "iw dev", "err", err)
		})
		return ""
	}
	return parseIwSSID(string(out))
}
