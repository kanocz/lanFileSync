package netcond

// ssid is empty on macOS for now. The system hands out the network name
// only to an app bundle holding the location permission, so wifi rules
// start matching once the menu bar app supplies it.
func ssid() string { return "" }
