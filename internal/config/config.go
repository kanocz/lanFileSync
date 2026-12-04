// Package config loads and validates the JSON config of one device.
package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Config struct {
	Device  string   `json:"device"`
	Key     string   `json:"key"`     // base64 of 32 random bytes, see `lansync keygen`
	Listen  []string `json:"listen"`  // server: literal ip:port to bind
	Servers []Rule   `json:"servers"` // client: first matching rule wins
	Folders []Folder `json:"folders"`
}

// Rule names a server address and the network condition under which the
// client may use it. At most one of Wifi, VPN, Subnet is set; none means
// the rule always matches.
type Rule struct {
	Wifi   string `json:"wifi,omitempty"`
	VPN    string `json:"vpn,omitempty"`
	Subnet string `json:"subnet,omitempty"`
	Addr   string `json:"addr"`
}

// UnmarshalJSON refuses a condition that is present but empty. Left
// alone it would read as no condition at all, and a wifi rule whose name
// was never filled in would match every network.
func (r *Rule) UnmarshalJSON(data []byte) error {
	var raw struct {
		Wifi   *string `json:"wifi"`
		VPN    *string `json:"vpn"`
		Subnet *string `json:"subnet"`
		Addr   string  `json:"addr"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*r = Rule{Addr: raw.Addr}
	for _, c := range []struct {
		name string
		from *string
		to   *string
	}{{"wifi", raw.Wifi, &r.Wifi}, {"vpn", raw.VPN, &r.VPN}, {"subnet", raw.Subnet, &r.Subnet}} {
		if c.from == nil {
			continue
		}
		if strings.TrimSpace(*c.from) == "" {
			return fmt.Errorf("rule for %q: %s is empty; leave it out for a rule that always matches", raw.Addr, c.name)
		}
		*c.to = *c.from
	}
	return nil
}

type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse reads a config from its JSON text. An unknown field is an error:
// a misspelled name would otherwise be ignored without a word.
func Parse(data []byte) (*Config, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	for i, fo := range c.Folders {
		if rest, ok := strings.CutPrefix(fo.Path, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			c.Folders[i].Path = filepath.Join(home, rest)
		}
	}
	return &c, nil
}

func (c *Config) KeyBytes() ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(c.Key)
	if err == nil && len(k) != 32 {
		err = fmt.Errorf("got %d bytes, want 32", len(k))
	}
	if err != nil {
		return nil, fmt.Errorf("key: %w; generate one with `lansync keygen`", err)
	}
	return k, nil
}

// The device name ends up in conflict file names, the folder name in URLs.
var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func (c *Config) validateCommon() error {
	if _, err := c.KeyBytes(); err != nil {
		return err
	}
	if len(c.Folders) == 0 {
		return errors.New("folders: none configured")
	}
	seen := map[string]bool{}
	for _, f := range c.Folders {
		if !nameRE.MatchString(f.Name) {
			return fmt.Errorf("folder name %q: want letters, digits, _ or -", f.Name)
		}
		if seen[f.Name] {
			return fmt.Errorf("folder name %q: used twice", f.Name)
		}
		seen[f.Name] = true
		if !filepath.IsAbs(f.Path) {
			return fmt.Errorf("folder %q: path %q is not absolute", f.Name, f.Path)
		}
	}
	return nil
}

func (c *Config) ValidateServer() error {
	if err := c.validateCommon(); err != nil {
		return err
	}
	if len(c.Listen) == 0 {
		return errors.New("listen: no addresses; there is no default, name each address to bind")
	}
	for _, l := range c.Listen {
		ap, err := netip.ParseAddrPort(l)
		if err != nil {
			return fmt.Errorf("listen %q: want a literal ip:port: %w", l, err)
		}
		if ap.Addr().IsUnspecified() {
			return fmt.Errorf("listen %q: binding every interface is not allowed", l)
		}
	}
	return nil
}

func (c *Config) ValidateClient() error {
	if err := c.validateCommon(); err != nil {
		return err
	}
	if !nameRE.MatchString(c.Device) {
		return fmt.Errorf("device %q: want letters, digits, _ or -", c.Device)
	}
	if len(c.Servers) == 0 {
		return errors.New("servers: no rules")
	}
	for i, r := range c.Servers {
		if _, port, err := net.SplitHostPort(r.Addr); err != nil || port == "" {
			return fmt.Errorf("servers[%d]: addr %q: want host:port", i, r.Addr)
		}
		conds := 0
		for _, v := range []string{r.Wifi, r.VPN, r.Subnet} {
			if v != "" {
				conds++
			}
		}
		if conds > 1 {
			return fmt.Errorf("servers[%d]: more than one of wifi, vpn, subnet", i)
		}
		for _, cidr := range []string{r.VPN, r.Subnet} {
			if cidr == "" {
				continue
			}
			if _, err := netip.ParsePrefix(cidr); err != nil {
				return fmt.Errorf("servers[%d]: %q is not a CIDR: %w", i, cidr, err)
			}
		}
	}
	return nil
}
