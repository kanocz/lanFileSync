package netcond

import "encoding/binary"

// The part of the kernel's nl80211 interface that tells the Wi-Fi name.
// Here and not in ssid_linux.go so that its test runs everywhere.
const (
	nl80211AttrIfindex   = 0x3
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
//
// The kernel gives the name as soon as the interface tries to connect. An
// access point that only shares the name with the home network refuses the
// password a few seconds later, so running must say that the interface is
// ready for use.
func stationSSID(b []byte, running func(index int) bool) string {
	a := nlAttrs(b)
	name := string(a[nl80211AttrSSID])
	if name == "" || number(a[nl80211AttrIftype]) != nl80211IftypeStation || !running(number(a[nl80211AttrIfindex])) {
		return ""
	}
	return name
}

// number reads a 32-bit attribute; one that is missing gives 0, which is
// neither a station nor an interface.
func number(b []byte) int {
	if len(b) != 4 {
		return 0
	}
	return int(binary.NativeEndian.Uint32(b))
}
