package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var goodKey = base64.StdEncoding.EncodeToString(make([]byte, 32))

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadExpandsHome(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	c, err := Load(write(t, `{"folders":[{"name":"kp","path":"~/Sync/kp"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Folders[0].Path; got != "/home/u/Sync/kp" {
		t.Fatalf("path = %q", got)
	}
}

func TestLoadUnknownField(t *testing.T) {
	if _, err := Load(write(t, `{"lisen":["192.168.1.10:7443"]}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func server() *Config {
	return &Config{
		Device:  "srv",
		Key:     goodKey,
		Listen:  []string{"192.168.1.10:7443"},
		Folders: []Folder{{Name: "kp", Path: "/srv/kp"}},
	}
}

func TestValidateServer(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Config)
		ok   bool
	}{
		{"base", func(*Config) {}, true},
		{"no listen", func(c *Config) { c.Listen = nil }, false},
		{"empty host", func(c *Config) { c.Listen = []string{":7443"} }, false},
		{"any v4", func(c *Config) { c.Listen = []string{"0.0.0.0:7443"} }, false},
		{"any v6", func(c *Config) { c.Listen = []string{"[::]:7443"} }, false},
		{"hostname", func(c *Config) { c.Listen = []string{"myhost:7443"} }, false},
		{"short key", func(c *Config) { c.Key = base64.StdEncoding.EncodeToString(make([]byte, 16)) }, false},
		{"key not base64", func(c *Config) { c.Key = "!!!" }, false},
		{"dup folder", func(c *Config) { c.Folders = append(c.Folders, Folder{"kp", "/srv/other"}) }, false},
		{"slash in name", func(c *Config) { c.Folders[0].Name = "a/b" }, false},
		{"empty name", func(c *Config) { c.Folders[0].Name = "" }, false},
		{"relative path", func(c *Config) { c.Folders[0].Path = "srv/kp" }, false},
		{"no folders", func(c *Config) { c.Folders = nil }, false},
	}
	for _, tc := range cases {
		c := server()
		tc.mut(c)
		if err := c.ValidateServer(); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok = %v", tc.name, err, tc.ok)
		}
	}
}

func client() *Config {
	return &Config{
		Device: "mac-1",
		Key:    goodKey,
		Servers: []Rule{
			{Wifi: "Home", Addr: "192.168.1.10:7443"},
			{VPN: "10.8.0.0/24", Addr: "10.8.0.1:7443"},
			{Subnet: "192.168.1.0/24", Addr: "192.168.1.10:7443"},
			{Addr: "192.168.1.10:7443"},
		},
		Folders: []Folder{{Name: "kp", Path: "/home/u/kp"}},
	}
}

func TestValidateClient(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Config)
		ok   bool
	}{
		{"base", func(*Config) {}, true},
		{"space in device", func(c *Config) { c.Device = "mac book" }, false},
		{"empty device", func(c *Config) { c.Device = "" }, false},
		{"no addr", func(c *Config) { c.Servers[0].Addr = "" }, false},
		{"addr without port", func(c *Config) { c.Servers[0].Addr = "192.168.1.10" }, false},
		{"two conditions", func(c *Config) { c.Servers[0].VPN = "10.8.0.0/24" }, false},
		{"vpn not cidr", func(c *Config) { c.Servers[1].VPN = "10.8.0.0" }, false},
		{"subnet not cidr", func(c *Config) { c.Servers[2].Subnet = "home" }, false},
		{"no servers", func(c *Config) { c.Servers = nil }, false},
		{"short key", func(c *Config) { c.Key = "AAAA" }, false},
		{"no folders", func(c *Config) { c.Folders = nil }, false},
	}
	for _, tc := range cases {
		c := client()
		tc.mut(c)
		if err := c.ValidateClient(); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok = %v", tc.name, err, tc.ok)
		}
	}
}

// The example configs must stay loadable: Load rejects unknown fields, so
// a renamed option would otherwise leave a broken example behind. As
// shipped they carry a placeholder key and must be refused until the
// owner pastes a real one.
func TestExamples(t *testing.T) {
	for name, validate := range map[string]func(*Config) error{
		"server.json": (*Config).ValidateServer,
		"client.json": (*Config).ValidateClient,
	} {
		c, err := Load(filepath.Join("..", "..", "dist", "examples", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := validate(c); err == nil || !strings.Contains(err.Error(), "lansync keygen") {
			t.Errorf("%s with the placeholder key: got %v, want an error naming lansync keygen", name, err)
		}
		c.Key = goodKey
		if err := validate(c); err != nil {
			t.Errorf("%s with a real key: %v", name, err)
		}
	}
}

func TestParse(t *testing.T) {
	if _, err := Parse([]byte(`{"device":"a","bogus":1}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	t.Setenv("HOME", "/home/u")
	body := `{"device":"a","folders":[{"name":"kp","path":"~/Sync/kp"}]}`
	got, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want, err := Load(write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %+v, Load = %+v", got, want)
	}
}

// A condition that is present but empty must not turn the rule into one
// that matches every network.
func TestParseRejectsEmptyCondition(t *testing.T) {
	for _, field := range []string{"wifi", "vpn", "subnet"} {
		for _, value := range []string{"", "  "} {
			body := `{"servers":[{"` + field + `":"` + value + `","addr":"192.168.1.10:7443"}]}`
			_, err := Parse([]byte(body))
			if err == nil || !strings.Contains(err.Error(), field) {
				t.Errorf("%s: err = %v, want one that names %s", body, err, field)
			}
		}
	}
	if _, err := Parse([]byte(`{"servers":[{"addr":"192.168.1.10:7443"}]}`)); err != nil {
		t.Errorf("rule without a condition rejected: %v", err)
	}
	if _, err := Parse([]byte(`{"servers":[{"wifi":"Home","addr":"192.168.1.10:7443","bogus":1}]}`)); err == nil {
		t.Error("unknown field inside a rule accepted")
	}
	c, err := Parse([]byte(`{"servers":[{"wifi":"Home","addr":"192.168.1.10:7443"}]}`))
	if err != nil || c.Servers[0] != (Rule{Wifi: "Home", Addr: "192.168.1.10:7443"}) {
		t.Errorf("Parse = %+v, %v", c, err)
	}
}
