// Package netcond decides whether the device is on a network where the
// server may be contacted, and at which address.
package netcond

import (
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/kanocz/lanFileSync/internal/config"
)

// Iface is one interface that is up, other than loopback.
type Iface struct {
	Name         string
	PointToPoint bool // true for WireGuard and other tunnels
	Addrs        []netip.Addr
}

// Snapshot is the network state the rules are checked against.
type Snapshot struct {
	SSID   string // "" when Wi-Fi is off or the name is not available
	Ifaces []Iface
}

// Pick returns the address of the first rule that matches s, or "" when
// none does. In that case the client must not open any connection.
func Pick(rules []config.Rule, s Snapshot) string {
	for _, r := range rules {
		var ok bool
		switch {
		case r.Wifi != "":
			ok = s.SSID == r.Wifi
		case r.VPN != "":
			ok = s.hasAddr(r.VPN, true)
		case r.Subnet != "":
			ok = s.hasAddr(r.Subnet, false)
		default:
			ok = true
		}
		if ok {
			return r.Addr
		}
	}
	return ""
}

// hasAddr reports whether some interface holds an address inside cidr.
// With tunnelOnly, ordinary Wi-Fi and Ethernet interfaces do not count,
// so a foreign network that happens to use the VPN's subnet is no match.
func (s Snapshot) hasAddr(cidr string, tunnelOnly bool) bool {
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		return false
	}
	for _, i := range s.Ifaces {
		if tunnelOnly && !i.PointToPoint {
			continue
		}
		for _, a := range i.Addrs {
			if p.Contains(a) {
				return true
			}
		}
	}
	return false
}

// Probe reads the current network state.
func Probe() Snapshot {
	s := Snapshot{SSID: ssid()}
	ifs, err := net.Interfaces()
	if err != nil {
		return s
	}
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		out := Iface{Name: i.Name, PointToPoint: i.Flags&net.FlagPointToPoint != 0}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(n.IP); ok {
					out.Addrs = append(out.Addrs, ip.Unmap())
				}
			}
		}
		if len(out.Addrs) > 0 { // an interface without addresses matches no rule
			s.Ifaces = append(s.Ifaces, out)
		}
	}
	return s
}

// parseIwSSID extracts the network name from the output of `iw dev`.
func parseIwSSID(out string) string {
	for line := range strings.SplitSeq(out, "\n") {
		raw, ok := strings.CutPrefix(strings.TrimLeft(line, " \t"), "ssid ")
		if !ok {
			continue
		}
		// iw prints bytes outside printable ASCII as \xNN.
		if s, err := strconv.Unquote(`"` + strings.ReplaceAll(raw, `"`, `\"`) + `"`); err == nil {
			return s
		}
		return raw
	}
	return ""
}
