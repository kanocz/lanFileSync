package netcond

import "encoding/binary"

// The part of the kernel's nl80211 interface that tells the Wi-Fi name.
// Here and not in ssid_linux.go so that its test runs everywhere.
const (
	nl80211AttrIftype    = 0x5
	nl80211AttrSSID      = 0x34
	nl80211IftypeStation = 2 // a client; a hotspot of this machine has another type
)

// nlAttrs splits a list of netlink attributes. It stops at the first one
// that does not fit.
func nlAttrs(b []byte) map[uint16][]byte {
	out := map[uint16][]byte{}
	for len(b) >= 4 {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 4 || n > len(b) {
			break
		}
		out[binary.NativeEndian.Uint16(b[2:])&0x3fff] = b[4:n] // the top two bits are flags
		b = b[min((n+3)&^3, len(b)):]
	}
	return out
}

// stationSSID returns the network one interface is connected to as a
// client, "" when there is none. b holds the interface's attributes.
func stationSSID(b []byte) string {
	a := nlAttrs(b)
	if t := a[nl80211AttrIftype]; len(t) != 4 || binary.NativeEndian.Uint32(t) != nl80211IftypeStation {
		return ""
	}
	return string(a[nl80211AttrSSID])
}
