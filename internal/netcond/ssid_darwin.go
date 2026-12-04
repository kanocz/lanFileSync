package netcond

// ssid is empty on macOS. The system hands out the network name only to
// an app bundle holding the location permission. The menu bar app reads
// it and passes it to `lansync client -ui`; in every other mode wifi
// rules do not match on a Mac.
func ssid() string { return "" }
