package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func load(t *testing.T, text string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadConfig(path)
}

func mustLoad(t *testing.T, text string) *Config {
	t.Helper()
	cfg, err := load(t, text)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestWebUsersAreRead(t *testing.T) {
	cfg := mustLoad(t, "[web]\nlisten = \"127.0.0.1:1\"\n[[web.users]]\nusername = \"boss\"\npassword = \"pw\"\nrole = \"user\"\n")
	if len(cfg.Users) != 1 || cfg.Users[0] != (WebUser{"boss", "pw", "user"}) {
		t.Fatalf("users %+v", cfg.Users)
	}
	if cfg := mustLoad(t, ""); len(cfg.Users) != 0 {
		t.Errorf("invented users %+v", cfg.Users)
	}
	for _, bad := range []string{"username = \"a\"", "username = \"a\"\npassword = \"b\"\nrole = \"amdin\""} {
		if _, err := load(t, "[[web.users]]\n"+bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestKeepaliveZeroMeansOff(t *testing.T) {
	trunk := "[[trunks]]\nname = \"a\"\nprefix = \"90\"\nserver = \"x\"\nenabled = true\n"
	for _, tc := range []struct {
		name, text    string
		phones        Seconds
		trunkInterval time.Duration
	}{
		{"default", trunk, 30, 30 * time.Second},
		{"server off", "[server]\noptions_keepalive_seconds = 0\ntrunk_keepalive_seconds = 0\n" + trunk, KeepaliveOff, -time.Second},
		{"trunk overrides", "[server]\ntrunk_keepalive_seconds = 0\n" + trunk + "keepalive_seconds = 20\n", 30, 20 * time.Second},
		{"trunk off", trunk + "keepalive_seconds = 0\n", 30, -time.Second},
	} {
		cfg := mustLoad(t, tc.text)
		if cfg.Server.OptionsKeepaliveSeconds != tc.phones || cfg.Trunks[0].KeepaliveInterval() != tc.trunkInterval {
			t.Errorf("%s: phones %d, trunk %v", tc.name, cfg.Server.OptionsKeepaliveSeconds, cfg.Trunks[0].KeepaliveInterval())
		}
	}
	if _, err := load(t, "[server]\noptions_keepalive_seconds = -5\n"); err == nil {
		t.Error("negative interval accepted")
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	cfg, err := LoadConfig("../../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Users) != 1 {
		t.Errorf("users %+v", cfg.Users)
	}
}

func writeExt(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadExtensionsDefaults(t *testing.T) {
	dir := t.TempDir()
	// "enabled" and "call_waiting" appear, but not as keys.
	writeExt(t, dir, "101.toml", "extension = \"101\"\npassword = \"enabled\"\nvideo_enabled = true\n# call_waiting\n")
	writeExt(t, dir, "102.toml", "extension = \"102\"\npassword = \"x\"\nenabled = false\ncall_waiting = false\n")
	writeExt(t, dir, "example.toml", "extension = \"103\"\npassword = \"published\"\n")
	exts, err := LoadExtensions(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if e := exts["101"]; !e.Enabled || !e.CallWaiting || !e.VideoEnabled {
		t.Errorf("101: %+v", e)
	}
	if e := exts["102"]; e.Enabled || e.CallWaiting {
		t.Errorf("102: %+v", e)
	}
	if exts["103"] != nil {
		t.Error("the template became an extension")
	}
}

func TestSaveExtension(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{"", "../../etc/x", "a/b", "1.2", strings.Repeat("1", 40)} {
		if SaveExtension(dir, &Extension{Extension: bad}) == nil || DeleteExtensionFile(dir, bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	writeExt(t, dir, "alice.toml", "extension = \"101\"\npassword = \"old\"\n")
	if err := SaveExtension(dir, &Extension{Extension: "101", Password: "new", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	exts, err := LoadExtensions(dir, 0)
	if err != nil || len(exts) != 1 || exts["101"].Password != "new" {
		t.Fatalf("%+v %v", exts, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("left over files: %v", entries)
	}
	if info, _ := os.Stat(filepath.Join(dir, "101.toml")); info.Mode().Perm()&0o007 != 0 {
		t.Errorf("password file is world accessible: %v", info.Mode())
	}
	if err := DeleteExtensionFile(dir, "101"); err != nil {
		t.Fatal(err)
	}
}
