package netcond

import (
	"log/slog"
	"os/exec"
	"sync"
)

var warnIw sync.Once

// ssid asks `iw` for the connected network. It needs no privileges.
func ssid() string {
	iw := "iw"
	if _, err := exec.LookPath(iw); err != nil {
		iw = "/usr/sbin/iw" // Debian: not in the PATH of a desktop session
	}
	out, err := exec.Command(iw, "dev").Output()
	if err != nil {
		warnIw.Do(func() {
			slog.Warn("cannot read the Wi-Fi name; wifi rules will not match", "cmd", "iw dev", "err", err)
		})
		return ""
	}
	return parseIwSSID(string(out))
}
