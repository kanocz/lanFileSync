package netcond

import (
	"context"
	"net/netip"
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

func TestParseIw(t *testing.T) {
	out := "phy#0\n\tInterface wlan0\n\t\tifindex 3\n\t\twdev 0x1\n\t\taddr aa:bb:cc:dd:ee:ff\n" +
		"\t\tssid My Home WiFi\n\t\ttype managed\n\t\tchannel 36 (5180 MHz), width: 80 MHz\n"
	if got := parseIwSSID(out); got != "My Home WiFi" {
		t.Errorf("ssid = %q", got)
	}
	notConnected := "phy#0\n\tInterface wlan0\n\t\tifindex 3\n\t\ttype managed\n"
	if got := parseIwSSID(notConnected); got != "" {
		t.Errorf("ssid when not connected = %q", got)
	}
	// iw prints bytes outside printable ASCII as \xNN.
	escaped := "\tInterface wlan0\n\t\tssid \\xd0\\x94\\xd0\\xbe\\xd0\\xbc 5G\n"
	if got := parseIwSSID(escaped); got != "Дом 5G" {
		t.Errorf("escaped ssid = %q", got)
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
