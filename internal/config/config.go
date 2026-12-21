package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// DefaultMaxCallsPerExtension is applied when an extension omits max_simultaneous_calls
// and when [limits] max_calls_per_extension is unset.
const DefaultMaxCallsPerExtension = 5

type Config struct {
	Server    ServerConfig    `toml:"server"`
	NAT       NATConfig       `toml:"nat"`
	Logging   LoggingConfig   `toml:"logging"`
	Media     MediaConfig     `toml:"media"`
	Limits    LimitsConfig    `toml:"limits"`
	Web       WebConfig       `toml:"web"`
	Database  DatabaseConfig  `toml:"database"`
	Paths     PathsConfig     `toml:"paths"`
	Features  FeaturesConfig  `toml:"features"`
	Sounds    SoundsConfig    `toml:"sounds"`
	Tones     TonesConfig     `toml:"tones"`
	Voicemail VoicemailConfig `toml:"voicemail"`
	Security  SecurityConfig  `toml:"security"`
	Trunks    []TrunkConfig   `toml:"trunks"`
	// Users are the [[web.users]] entries (Web.Users).
	Users []WebUser `toml:"-"`

	trunksDir string // resolved Paths.TrunksDir
}

type ServerConfig struct {
	BindHost     string   `toml:"bind_host"`
	BindPort     int      `toml:"bind_port"`
	Transport    string   `toml:"transport"`  // udp, tcp, or comma-separated (e.g. "udp,tcp")
	Transports   []string `toml:"transports"` // optional list; overrides transport when set
	ExternalHost string   `toml:"external_host"`
	Realm        string   `toml:"realm"`
	MOHDir       string   `toml:"moh_dir"`
	MOHFile      string   `toml:"moh_file"` // deprecated: parent directory used when moh_dir is empty
	// OptionsKeepaliveSeconds sends SIP OPTIONS to registered phones. Default 30; 0 in
	// the file disables it.
	OptionsKeepaliveSeconds Seconds `toml:"options_keepalive_seconds"`
	// TrunkKeepaliveSeconds is the default interval for trunks with keepalive=options,
	// with the same meaning of 0.
	TrunkKeepaliveSeconds Seconds `toml:"trunk_keepalive_seconds"`
	// RegisterMinExpiry rejects shorter REGISTER Expires values (seconds).
	RegisterMinExpiry int `toml:"register_min_expiry"`
	// RegisterMaxExpiry caps REGISTER Expires (seconds).
	RegisterMaxExpiry int `toml:"register_max_expiry"`
	// PreserveContactHost keeps the Contact host from the phone instead of rewriting private IPs to the packet source.
	PreserveContactHost bool `toml:"preserve_contact_host"`
}

// MediaConfig controls SDP codec offers for SIP calls.
type MediaConfig struct {
	// Codecs is an ordered list of codec IDs (e.g. PCMU, G722, G729).
	// Empty uses the built-in default set.
	Codecs []string `toml:"codecs"`
	// RTPPortStart and RTPPortEnd (inclusive) are the UDP ports used for audio and
	// video. Both 0 lets the system choose.
	RTPPortStart int `toml:"rtp_port_start"`
	RTPPortEnd   int `toml:"rtp_port_end"`
}

// minRTPPorts is room for one video call: RTP and RTCP, audio and video, two legs.
const minRTPPorts = 8

func (m MediaConfig) validate() error {
	if m.RTPPortStart == 0 && m.RTPPortEnd == 0 {
		return nil
	}
	if m.RTPPortStart < 1024 || m.RTPPortEnd > 65535 || m.RTPPortStart%2 != 0 {
		return fmt.Errorf("media: rtp_port_start must be an even port from 1024 and rtp_port_end at most 65535")
	}
	if m.RTPPortEnd-m.RTPPortStart+1 < minRTPPorts {
		return fmt.Errorf("media: the RTP port range needs at least %d ports (4 per audio call)", minRTPPorts)
	}
	return nil
}

type LimitsConfig struct {
	MaxCalls             int `toml:"max_calls"`
	MaxExtensions        int `toml:"max_extensions"`
	MaxCallsPerExtension int `toml:"max_calls_per_extension"`
	DialTimeoutSeconds   int `toml:"dial_timeout_seconds"`
	RingTimeoutSeconds   int `toml:"ring_timeout_seconds"`
}

type WebConfig struct {
	Listen          string    `toml:"listen"`
	SessionSecret   string    `toml:"session_secret"`
	SessionTTLHours int       `toml:"session_ttl_hours"`
	Users           []WebUser `toml:"users"`
}

type WebUser struct {
	Username string `toml:"username"`
	Password string `toml:"password"`
	Role     string `toml:"role"`
}

type DatabaseConfig struct {
	Path string `toml:"path"`
}

type PathsConfig struct {
	ExtensionsDir string `toml:"extensions_dir"`
	// TrunksDir holds trunks added in the web UI, one file each (default "trunks").
	TrunksDir string `toml:"trunks_dir"`
	// PhonebookDir holds static remote-phonebook XML files served under /phonebook/.
	// The database-backed directory.xml is always available regardless of this setting.
	PhonebookDir string `toml:"phonebook_dir"`
}

// SoundsConfig configures voice prompt WAV files played to callers.
// Dir is the base directory; the other fields are filenames relative to Dir
// (or absolute paths). Empty filename disables that prompt.
type SoundsConfig struct {
	Dir         string `toml:"dir"`
	Busy        string `toml:"busy"`         // deprecated: busy uses [tones] region busy tone
	WrongNumber string `toml:"wrong_number"` // invalid/unknown number dialed
	ConfPIN     string `toml:"conf_pin"`     // prompt for conference PIN
	ConfPINBad  string `toml:"conf_pin_bad"` // conference PIN incorrect
	Unavailable string `toml:"unavailable"`  // extension unregistered/unavailable
	Extension   string `toml:"extension"`    // prompt for extension digits (park retrieve)
}

// VoicemailConfig limits what callers can leave.
type VoicemailConfig struct {
	MaxMessageSeconds int `toml:"max_message_seconds"`
	MaxMessages       int `toml:"max_messages"` // per mailbox
}

// SecurityConfig describes how numbers are written where the PBX is.
type SecurityConfig struct {
	// CountryCode, without + or 00, makes +44 20… and 0044 20… the same number as
	// 020… when callers are blocked and outside calls are limited. The default is
	// 44 with the UK tone plan, otherwise none.
	CountryCode string `toml:"country_code"`
	// EmergencyNumbers can be dialled by every extension, whatever its limits.
	EmergencyNumbers []string `toml:"emergency_numbers"`
}

type TrunkConfig struct {
	ID        int    `toml:"id"`
	Name      string `toml:"name"`
	Prefix    string `toml:"prefix"`
	Server    string `toml:"server"`
	Username  string `toml:"username"`
	Password  string `toml:"password"`
	Transport string `toml:"transport"`
	// InboundHosts are further hosts, addresses or networks (CIDR) the provider sends
	// calls from. Calls from Server are always accepted.
	InboundHosts []string `toml:"inbound_hosts,omitempty"`
	// Register sends REGISTER to the provider, which is how it learns where to
	// send this account's calls. Needs username.
	Register bool `toml:"register"`
	// Keepalive is the OPTIONS ping: options (default) or off. It checks the
	// provider answers and keeps a NAT mapping open; it is not a registration.
	// The old value "register" means register = true with the OPTIONS ping.
	Keepalive string `toml:"keepalive"`
	// KeepaliveSeconds is the OPTIONS ping interval (default:
	// server.trunk_keepalive_seconds; 0 in the file disables it).
	KeepaliveSeconds Seconds `toml:"keepalive_seconds"`
	// RegisterExpirySeconds is the REGISTER Expires sent to the provider (default 3600).
	RegisterExpirySeconds int  `toml:"register_expiry_seconds"`
	Enabled               bool `toml:"enabled"`
	// File is the trunk file of a trunk added in the web UI; empty for config.toml.
	File string `toml:"-"`
}

// MOHPlaylistFile, in the hold music directory, names the WAV files to play, one per
// line in playing order. Without it every WAV file there is played. A line MOHRandomLine
// asks for random order.
const (
	MOHPlaylistFile = "playlist.txt"
	MOHRandomLine   = "#random"
)

// Seconds is an interval for which 0 in the file means off. The zero value means
// "not set", so that it can get a default.
type Seconds int

const KeepaliveOff Seconds = -1

func (k *Seconds) UnmarshalTOML(v any) error {
	n, ok := v.(int64)
	if !ok || n < 0 {
		return fmt.Errorf("keepalive interval must be a number >= 0, not %v", v)
	}
	if *k = Seconds(n); n == 0 {
		*k = KeepaliveOff
	}
	return nil
}

type Extension struct {
	Extension            string `toml:"extension"`
	DisplayName          string `toml:"display_name"`
	Password             string `toml:"password"`
	Enabled              bool   `toml:"enabled"`
	CallWaiting          bool   `toml:"call_waiting"`
	MaxSimultaneousCalls int    `toml:"max_simultaneous_calls"`
	VideoEnabled         bool   `toml:"video_enabled"`
	Voicemail            bool   `toml:"voicemail"`
	DND                  bool   `toml:"dnd"`

	// VoicemailPIN opens the mailbox from another phone. Without one the mailbox
	// can only be opened from the extension's own phone and in the web UI.
	VoicemailPIN string `toml:"voicemail_pin,omitempty"`
	// Where calls go instead: any number the PBX can dial, trunk prefix included.
	ForwardAlways   string `toml:"forward_always,omitempty"`
	ForwardBusy     string `toml:"forward_busy,omitempty"` // also do not disturb
	ForwardNoAnswer string `toml:"forward_no_answer,omitempty"`
	ForwardOffline  string `toml:"forward_offline,omitempty"` // phone not registered
	// RingSeconds is how long the phone rings (0 = limits.ring_timeout_seconds).
	RingSeconds int `toml:"ring_seconds,omitempty"`
	// OutsideCalls limits calls over trunks: "" (all), "none", "only" or "except"
	// the numbers in OutsideNumbers, which are the first digits of a number.
	OutsideCalls   string   `toml:"outside_calls,omitempty"`
	OutsideNumbers []string `toml:"outside_numbers,omitempty"`
	// RecordCalls records this extension's calls: "" (only on request), "outside"
	// (calls over trunks) or "all".
	RecordCalls string `toml:"record_calls,omitempty"`
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return nil, err
	}
	cfg.Users = cfg.Web.Users
	if cfg.Paths.TrunksDir == "" {
		cfg.Paths.TrunksDir = "trunks"
	}
	cfg.trunksDir = cfg.Paths.TrunksDir
	if !filepath.IsAbs(cfg.trunksDir) {
		cfg.trunksDir = filepath.Join(filepath.Dir(path), cfg.trunksDir)
	}
	for i := range cfg.Trunks { // before web trunks are added, as before
		if cfg.Trunks[i].ID == 0 {
			cfg.Trunks[i].ID = i + 1
		}
	}
	webTrunks, err := LoadTrunkFiles(cfg.trunksDir)
	if err != nil {
		return nil, err
	}
	cfg.Trunks = append(cfg.Trunks, webTrunks...)
	setDefaults(&cfg)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func setDefaults(cfg *Config) {
	if cfg.Server.BindHost == "" {
		cfg.Server.BindHost = "0.0.0.0"
	}
	if cfg.Server.BindPort == 0 {
		cfg.Server.BindPort = 5060
	}
	if cfg.Server.Transport == "" && len(cfg.Server.Transports) == 0 {
		cfg.Server.Transport = "udp"
	}
	if cfg.Server.Realm == "" {
		cfg.Server.Realm = "voip.local"
	}
	if cfg.Server.RegisterMinExpiry == 0 {
		cfg.Server.RegisterMinExpiry = 60
	}
	if cfg.Server.RegisterMaxExpiry == 0 {
		cfg.Server.RegisterMaxExpiry = 3600
	}
	if cfg.Server.OptionsKeepaliveSeconds == 0 {
		cfg.Server.OptionsKeepaliveSeconds = 30
	}
	if cfg.Server.TrunkKeepaliveSeconds == 0 {
		cfg.Server.TrunkKeepaliveSeconds = 30
	}
	if cfg.Logging.Level == "" {
		cfg.Logging.Level = "info"
	}
	if cfg.Server.MOHDir == "" {
		if cfg.Server.MOHFile != "" {
			cfg.Server.MOHDir = filepath.Dir(cfg.Server.MOHFile)
		} else {
			cfg.Server.MOHDir = "assets/moh"
		}
	}
	if cfg.Limits.MaxCalls == 0 {
		cfg.Limits.MaxCalls = 200
	}
	if cfg.Limits.MaxExtensions == 0 {
		cfg.Limits.MaxExtensions = 400
	}
	if cfg.Limits.MaxCallsPerExtension == 0 {
		cfg.Limits.MaxCallsPerExtension = DefaultMaxCallsPerExtension
	}
	if cfg.Limits.DialTimeoutSeconds == 0 {
		cfg.Limits.DialTimeoutSeconds = 15
	}
	if cfg.Limits.RingTimeoutSeconds == 0 {
		cfg.Limits.RingTimeoutSeconds = 30
	}
	if cfg.Web.Listen == "" {
		cfg.Web.Listen = "0.0.0.0:7030"
	}
	if cfg.Web.SessionTTLHours == 0 {
		cfg.Web.SessionTTLHours = 24
	}
	if cfg.Database.Path == "" {
		cfg.Database.Path = "data/pbx.db"
	}
	if cfg.Paths.ExtensionsDir == "" {
		cfg.Paths.ExtensionsDir = "extensions"
	}
	if cfg.Paths.PhonebookDir == "" {
		cfg.Paths.PhonebookDir = "phonebook"
	}
	if cfg.Voicemail.MaxMessageSeconds <= 0 {
		cfg.Voicemail.MaxMessageSeconds = 180
	}
	if cfg.Voicemail.MaxMessages <= 0 {
		cfg.Voicemail.MaxMessages = 100
	}
	setSoundDefaults(&cfg.Sounds)
	setFeatureDefaults(&cfg.Features)
	setNATDefaults(cfg)
	cfg.Tones.ApplyDefaults()
	if cfg.Security.CountryCode == "" && strings.EqualFold(cfg.Tones.Region, "uk") {
		cfg.Security.CountryCode = "44"
	}
	if cfg.Security.EmergencyNumbers == nil {
		cfg.Security.EmergencyNumbers = []string{"999", "112", "911"}
	}
	for i := range cfg.Trunks {
		if cfg.Trunks[i].ID == 0 {
			cfg.Trunks[i].ID = i + 1
		}
		cfg.applyTrunkDefaults(&cfg.Trunks[i])
	}
}

func (c *Config) applyTrunkDefaults(t *TrunkConfig) {
	if t.Transport == "" {
		t.Transport = "udp"
	}
	if mode, _ := NormalizeTrunkKeepalive(t.Keepalive); mode == "register" {
		t.Register, t.Keepalive = true, "options"
	}
	if t.KeepaliveSeconds == 0 {
		t.KeepaliveSeconds = c.Server.TrunkKeepaliveSeconds
	}
	if t.RegisterExpirySeconds == 0 {
		t.RegisterExpirySeconds = 3600
	}
}

func (c *Config) Validate() error {
	if err := validateSIPTransports(c.Server.SIPTransports()); err != nil {
		return fmt.Errorf("server: %w", err)
	}
	if err := c.validateNAT(); err != nil {
		return err
	}
	if err := c.validateFeatures(); err != nil {
		return err
	}
	if err := c.Media.validate(); err != nil {
		return err
	}
	if err := c.Tones.Validate(); err != nil {
		return err
	}
	if strings.Trim(c.Security.CountryCode, "0123456789") != "" {
		return fmt.Errorf("security.country_code: digits only, without + or 00")
	}
	if c.Server.RegisterMaxExpiry < c.Server.RegisterMinExpiry {
		return fmt.Errorf("server.register_max_expiry must be >= register_min_expiry")
	}
	users := map[string]bool{}
	for _, u := range c.Users {
		if u.Username == "" || u.Password == "" || users[u.Username] {
			return fmt.Errorf("web.users: every user needs a unique username and a password")
		}
		users[u.Username] = true
		if u.Role != "" && u.Role != "admin" && u.Role != "user" {
			return fmt.Errorf("web.users: %s: role must be admin or user", u.Username)
		}
	}
	if len(c.Trunks) > 10 {
		return fmt.Errorf("maximum 10 trunks allowed")
	}
	seen := map[string]bool{}
	ids := map[int]string{}
	for _, t := range c.Trunks {
		if other, dup := ids[t.ID]; dup {
			return fmt.Errorf("trunks %q and %q have the same id %d", other, t.Name, t.ID)
		}
		ids[t.ID] = t.Name
		if t.Prefix == "" {
			return fmt.Errorf("trunk %q: prefix required", t.Name)
		}
		if seen[t.Prefix] {
			return fmt.Errorf("duplicate trunk prefix %q", t.Prefix)
		}
		seen[t.Prefix] = true
		for _, h := range t.InboundHosts {
			if _, _, err := net.ParseCIDR(h); strings.Contains(h, "/") && err != nil {
				return fmt.Errorf("trunk %q: inbound_hosts: %w", t.Name, err)
			}
		}
		if _, err := NormalizeTrunkKeepalive(t.Keepalive); err != nil {
			return fmt.Errorf("trunk %q: %w", t.Name, err)
		}
		if t.Registers() && t.Username == "" {
			return fmt.Errorf("trunk %q: register requires username", t.Name)
		}
		if t.RegisterExpirySeconds < 0 {
			return fmt.Errorf("trunk %q: register_expiry_seconds must be >= 0", t.Name)
		}
		if t.RegisterExpirySeconds > 0 && t.RegisterExpirySeconds < c.Server.RegisterMinExpiry {
			return fmt.Errorf("trunk %q: register_expiry_seconds must be >= %d", t.Name, c.Server.RegisterMinExpiry)
		}
	}
	return nil
}

func (c *Config) ResolvePath(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(filepath.Dir(c.Database.Path), "..", rel)
}

// exampleExtension is the documented template. It has a published password, so it
// never becomes an extension.
const exampleExtension = "example.toml"

var extensionPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// ValidExtension reports whether ext can be an extension, and thus a file name.
func ValidExtension(ext string) bool { return extensionPattern.MatchString(ext) }

func LoadExtensions(dir string, defaultMaxSimCalls int) (map[string]*Extension, error) {
	if defaultMaxSimCalls <= 0 {
		defaultMaxSimCalls = DefaultMaxCallsPerExtension
	}
	out := make(map[string]*Extension)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".toml" || e.Name() == exampleExtension {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var ext Extension
		md, err := toml.Decode(string(data), &ext)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if !ValidExtension(ext.Extension) {
			return nil, fmt.Errorf("%s: missing or invalid extension %q", path, ext.Extension)
		}
		if ext.MaxSimultaneousCalls == 0 {
			ext.MaxSimultaneousCalls = defaultMaxSimCalls
		}
		if ext.DisplayName == "" {
			ext.DisplayName = ext.Extension
		}
		if !md.IsDefined("enabled") {
			ext.Enabled = true
		}
		if !md.IsDefined("call_waiting") {
			ext.CallWaiting = true
		}
		out[ext.Extension] = &ext
	}
	return out, nil
}

// SaveExtension writes the file of an extension. The old file stays intact until the
// new one is complete, also if the power fails in between.
func SaveExtension(dir string, ext *Extension) error {
	if !ValidExtension(ext.Extension) {
		return fmt.Errorf("invalid extension %q: use letters, digits, - and _", ext.Extension)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".extension-*") // mode 0600: it contains a password
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = toml.NewEncoder(f).Encode(ext)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	files, err := extensionFiles(dir, ext.Extension)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, ext.Extension+".toml")
	if err := os.Chmod(f.Name(), 0o640); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	for _, old := range files { // same extension under another file name
		if old != path {
			if err := os.Remove(old); err != nil {
				return err
			}
		}
	}
	return nil
}

// DeleteExtensionFile removes every file that defines ext.
func DeleteExtensionFile(dir, ext string) error {
	if !ValidExtension(ext) {
		return fmt.Errorf("invalid extension %q", ext)
	}
	files, err := extensionFiles(dir, ext)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return os.ErrNotExist
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	return nil
}

func extensionFiles(dir, ext string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".toml" || e.Name() == exampleExtension {
			continue
		}
		path := filepath.Join(dir, e.Name())
		var have Extension
		_, err := toml.DecodeFile(path, &have)
		if err == nil && have.Extension == ext || e.Name() == ext+".toml" {
			out = append(out, path)
		}
	}
	return out, nil
}

func (c *Config) TrunkByPrefix(prefix string) *TrunkConfig {
	for i := range c.Trunks {
		t := &c.Trunks[i]
		if t.Enabled && t.Prefix == prefix {
			return t
		}
	}
	return nil
}

func (c *Config) TrunkByID(id int) *TrunkConfig {
	for i := range c.Trunks {
		t := &c.Trunks[i]
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (c *Config) EnabledTrunks() []TrunkConfig {
	var out []TrunkConfig
	for _, t := range c.Trunks {
		if t.Enabled {
			out = append(out, t)
		}
	}
	return out
}

// NormalizeTrunkKeepalive returns options (default), off, or the old value register.
func NormalizeTrunkKeepalive(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "options":
		return "options", nil
	case "register":
		return "register", nil
	case "off", "none", "disabled":
		return "off", nil
	default:
		return "", fmt.Errorf("keepalive must be options or off")
	}
}

// Registers reports whether the trunk registers with its provider.
func (t *TrunkConfig) Registers() bool {
	mode, _ := NormalizeTrunkKeepalive(t.Keepalive)
	return t.Register || mode == "register"
}

// Pings reports whether the trunk sends OPTIONS keepalives.
func (t *TrunkConfig) Pings() bool {
	mode, err := NormalizeTrunkKeepalive(t.Keepalive)
	return err == nil && mode != "off" && t.KeepaliveInterval() >= 0
}

// KeepaliveInterval returns the OPTIONS ping interval for a trunk; negative is off.
func (t *TrunkConfig) KeepaliveInterval() time.Duration {
	sec := t.KeepaliveSeconds
	if sec == 0 {
		sec = 30
	}
	return time.Duration(sec) * time.Second
}

// RegisterExpiry returns the REGISTER lifetime requested for a trunk.
func (t *TrunkConfig) RegisterExpiry() time.Duration {
	sec := t.RegisterExpirySeconds
	if sec <= 0 {
		sec = 3600
	}
	return time.Duration(sec) * time.Second
}
