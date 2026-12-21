package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Trunks added in the web UI live in one file each in the trunks directory
// (paths.trunks_dir, default "trunks" next to config.toml), so that the server
// never rewrites config.toml. Trunks written in config.toml are shown but not
// changed by the web UI.

// TrunkSourceConfig and TrunkSourceWeb name where a trunk is defined.
const (
	TrunkSourceConfig = "config.toml"
	TrunkSourceWeb    = "web"
)

// SourceLabel says where the trunk is defined.
func (t TrunkConfig) SourceLabel() string {
	if t.File != "" {
		return TrunkSourceWeb
	}
	return TrunkSourceConfig
}

// Editable reports whether the web UI may change or delete the trunk.
func (t TrunkConfig) Editable() bool { return t.File != "" }

// TrunksDir is the resolved directory of web-managed trunk files.
func (c *Config) TrunksDir() string { return c.trunksDir }

// trunkFile is the on-disk form. keepalive_seconds is left out unless set:
// 0 in a file means "off", which the web UI expresses as keepalive = "off".
type trunkFile struct {
	ID                    int      `toml:"id"`
	Name                  string   `toml:"name"`
	Prefix                string   `toml:"prefix"`
	Server                string   `toml:"server"`
	Username              string   `toml:"username,omitempty"`
	Password              string   `toml:"password,omitempty"`
	Transport             string   `toml:"transport"`
	InboundHosts          []string `toml:"inbound_hosts,omitempty"`
	Register              bool     `toml:"register"`
	Keepalive             string   `toml:"keepalive"`
	KeepaliveSeconds      int      `toml:"keepalive_seconds,omitzero"`
	RegisterExpirySeconds int      `toml:"register_expiry_seconds,omitzero"`
	Enabled               bool     `toml:"enabled"`
}

var trunkFileName = regexp.MustCompile(`^trunk-([0-9]+)\.toml$`)

func trunkFilePath(dir string, id int) string {
	return filepath.Join(dir, "trunk-"+strconv.Itoa(id)+".toml")
}

// LoadTrunkFiles reads the web-managed trunks. A missing directory is no trunks.
func LoadTrunkFiles(dir string) ([]TrunkConfig, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []TrunkConfig
	for _, e := range entries {
		m := trunkFileName.FindStringSubmatch(e.Name())
		if e.IsDir() || m == nil {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var t TrunkConfig
		md, err := toml.Decode(string(data), &t)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if strconv.Itoa(t.ID) != m[1] {
			return nil, fmt.Errorf("%s: id %d does not match the file name", path, t.ID)
		}
		if !md.IsDefined("enabled") {
			t.Enabled = true
		}
		t.File = path
		out = append(out, t)
	}
	return out, nil
}

// SaveTrunkFile writes a web-managed trunk. Like an extension file it holds a
// password, so it is not world-readable, and it is replaced atomically.
func SaveTrunkFile(dir string, t TrunkConfig) error {
	if t.ID <= 0 {
		return fmt.Errorf("trunk id must be positive")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".trunk-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	keepalive, _ := NormalizeTrunkKeepalive(t.Keepalive)
	if keepalive == "register" {
		keepalive = "options"
	}
	file := trunkFile{
		ID: t.ID, Name: t.Name, Prefix: t.Prefix, Server: t.Server,
		Username: t.Username, Password: t.Password, Transport: t.Transport,
		InboundHosts: t.InboundHosts, Register: t.Registers(), Keepalive: keepalive,
		KeepaliveSeconds:      max(0, int(t.KeepaliveSeconds)),
		RegisterExpirySeconds: t.RegisterExpirySeconds,
		Enabled:               t.Enabled,
	}
	err = toml.NewEncoder(f).Encode(file)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0o640); err != nil {
		return err
	}
	return os.Rename(f.Name(), trunkFilePath(dir, t.ID))
}

// DeleteTrunkFile removes a web-managed trunk.
func DeleteTrunkFile(dir string, id int) error {
	return os.Remove(trunkFilePath(dir, id))
}

// ValidTrunkPrefix reports whether the router sends calls with this prefix to a trunk.
func ValidTrunkPrefix(p string) bool { return len(p) == 2 && p >= "90" && p <= "99" }

// FreeTrunkPrefixes returns the dial prefixes that no trunk other than except uses.
func (c *Config) FreeTrunkPrefixes(except int) []string {
	used := map[string]bool{}
	for _, t := range c.Trunks {
		if t.ID != except {
			used[t.Prefix] = true
		}
	}
	var free []string
	for n := 90; n <= 99; n++ {
		if p := strconv.Itoa(n); !used[p] {
			free = append(free, p)
		}
	}
	return free
}

// NextTrunkID returns an ID no trunk uses yet. IDs are never reused while the
// trunk exists, so its inbound route stays with it.
func (c *Config) NextTrunkID() int {
	next := 1
	for _, t := range c.Trunks {
		if t.ID >= next {
			next = t.ID + 1
		}
	}
	return next
}

// ParseInboundHosts splits a comma- or space-separated list.
func ParseInboundHosts(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		out = append(out, f)
	}
	return out
}

// WithTrunk returns a copy of the configuration in which t replaces the trunk
// with its ID, or is added, with defaults applied and everything validated.
// The receiver is not changed.
func (c *Config) WithTrunk(t TrunkConfig) (*Config, error) {
	out := *c
	out.Trunks = make([]TrunkConfig, 0, len(c.Trunks)+1)
	replaced := false
	for _, old := range c.Trunks {
		if old.ID == t.ID {
			old, replaced = t, true
		}
		out.Trunks = append(out.Trunks, old)
	}
	if !replaced {
		out.Trunks = append(out.Trunks, t)
	}
	for i := range out.Trunks {
		if out.Trunks[i].ID == t.ID {
			out.applyTrunkDefaults(&out.Trunks[i])
		}
	}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return &out, nil
}

// TrunkByIDAny finds a trunk by ID, enabled or not.
func (c *Config) TrunkByIDAny(id int) (TrunkConfig, bool) {
	for _, t := range c.Trunks {
		if t.ID == id {
			return t, true
		}
	}
	return TrunkConfig{}, false
}
