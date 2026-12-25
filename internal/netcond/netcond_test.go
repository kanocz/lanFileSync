package netcond

import (
	"context"
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"

	"github.com/kanocz/lanFileSync/internal/config"
)

const (
	A = "192.168.1.10:7443"
	B = "10.8.0.1:7443"
	C = "10.8.0.2:7443"
	D = "192.168.1.11:7443"
)

func iface(p2p bool, addrs ...string) Iface {
	i := Iface{Name: "if0", PointToPoint: p2p}
	for _, a := range addrs {
		i.Addrs = append(i.Addrs, netip.MustParseAddr(a))
	}
	return i
}

func TestPick(t *testing.T) {
	wifi := config.Rule{Wifi: "Home", Addr: A}
	vpn := config.Rule{VPN: "10.8.0.0/24", Addr: B}
	subnet := config.Rule{Subnet: "10.8.0.0/24", Addr: C}
	always := config.Rule{Addr: D}

	cases := []struct {
		name  string
		rules []config.Rule
		snap  Snapshot
		want  string
	}{
		{"wifi match", []config.Rule{wifi}, Snapshot{SSID: "Home"}, A},
		{"wifi other network", []config.Rule{wifi}, Snapshot{SSID: "Cafe"}, ""},
		{"wifi off", []config.Rule{wifi}, Snapshot{}, ""},
		{"falls through to vpn", []config.Rule{wifi, vpn},
			Snapshot{SSID: "Cafe", Ifaces: []Iface{iface(false, "192.168.1.77"), iface(true, "10.8.0.5")}}, B},
		{"vpn needs a tunnel interface", []config.Rule{vpn},
			Snapshot{Ifaces: []Iface{iface(false, "10.8.0.5")}}, ""},
		{"vpn other subnet", []config.Rule{vpn},
			Snapshot{Ifaces: []Iface{iface(true, "10.9.0.5")}}, ""},
		{"subnet takes any interface", []config.Rule{subnet},
			Snapshot{Ifaces: []Iface{iface(false, "10.8.0.5")}}, C},
		{"subnet no address", []config.Rule{subnet}, Snapshot{Ifaces: []Iface{iface(false, "172.16.0.5")}}, ""},
		{"unconditional", []config.Rule{always}, Snapshot{}, D},
		{"first match wins", []config.Rule{wifi, always}, Snapshot{SSID: "Home"}, A},
		{"later rule when first fails", []config.Rule{wifi, always}, Snapshot{SSID: "Cafe"}, D},
		{"no rules", nil, Snapshot{SSID: "Home"}, ""},
		{"ipv6 vpn", []config.Rule{{VPN: "fd00:8::/64", Addr: B}},
			Snapshot{Ifaces: []Iface{iface(true, "fd00:8::5")}}, B},
	}
	for _, c := range cases {
		if got := Pick(c.rules, c.snap); got != c.want {
			t.Errorf("%s: Pick = %q, want %q", c.name, got, c.want)
		}
	}
}

// attr encodes one netlink attribute, padded as the kernel pads it.
func attr(kind uint16, value string) string {
	b := binary.NativeEndian.AppendUint16(nil, uint16(4+len(value)))
	b = binary.NativeEndian.AppendUint16(b, kind)
	return string(b) + value + strings.Repeat("\x00", -len(value)&3)
}

func u32(v uint32) string { return string(binary.NativeEndian.AppendUint32(nil, v)) }

func TestStationSSID(t *testing.T) {
	const ap = 3
	joined := attr(nl80211AttrIfindex, u32(7))
	joining := attr(nl80211AttrIfindex, u32(8))
	station := attr(nl80211AttrIftype, u32(nl80211IftypeStation))
	home := attr(nl80211AttrSSID, "Home")
	for _, c := range []struct{ what, in, want string }{
		{"connected", joined + attr(4, "wlan0\x00") + station + attr(nl80211AttrSSID, "Дом 5G"), "Дом 5G"},
		{"flag bits in the type", joined + station + attr(nl80211AttrSSID|0x8000, "Home"), "Home"},
		{"not connected", joined + station, ""},
		{"the password is not accepted yet", joining + station + home, ""},
		{"no interface number", station + home, ""},
		{"this machine's own hotspot", joined + attr(nl80211AttrIftype, u32(ap)) + home, ""},
		{"empty", "", ""},
		{"cut off", (joined + station + home)[:22], ""},
		{"length below the header", joined + station + "\x01\x00\x34\x00", ""},
	} {
		if got := stationSSID([]byte(c.in), func(index int) bool { return index == 7 }); got != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
}

func TestProbeRuns(t *testing.T) {
	s := Probe()
	for _, i := range s.Ifaces {
		if i.Name == "" {
			t.Errorf("interface without a name: %+v", i)
		}
		for _, a := range i.Addrs {
			if a.IsLoopback() {
				t.Errorf("loopback address listed: %v", a)
			}
		}
	}
}

func TestEventsStartStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ch == nil {
		t.Fatal("nil channel")
	}
	cancel()
}
