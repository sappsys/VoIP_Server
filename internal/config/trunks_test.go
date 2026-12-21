package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCfg(t *testing.T, dir, text string) string {
	t.Helper()
	p := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWebTrunksLoadAfterConfigTrunks(t *testing.T) {
	dir := t.TempDir()
	p := writeCfg(t, dir, "[[trunks]]\nname = \"File\"\nprefix = \"7\"\nserver = \"a.example\"\nenabled = true\n")
	if err := SaveTrunkFile(filepath.Join(dir, "trunks"), TrunkConfig{ID: 5, Name: "Web", Prefix: "9", Server: "b.example", Keepalive: "options", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Trunks) != 2 {
		t.Fatalf("trunks = %+v", cfg.Trunks)
	}
	file, web := cfg.Trunks[0], cfg.Trunks[1]
	if file.ID != 1 || file.Editable() || file.SourceLabel() != TrunkSourceConfig {
		t.Errorf("config.toml trunk = %+v", file)
	}
	if web.ID != 5 || !web.Editable() || web.SourceLabel() != TrunkSourceWeb || web.Transport != "udp" ||
		web.KeepaliveSeconds != cfg.Server.TrunkKeepaliveSeconds || web.RegisterExpirySeconds != 3600 {
		t.Errorf("web trunk defaults = %+v", web)
	}
	if cfg.NextTrunkID() != 6 {
		t.Errorf("NextTrunkID = %d, want 6", cfg.NextTrunkID())
	}
	if cfg.TrunksDir() != filepath.Join(dir, "trunks") {
		t.Errorf("TrunksDir = %q", cfg.TrunksDir())
	}
}

func TestTrunkFileIDsMustBeUniqueAndMatch(t *testing.T) {
	dir := t.TempDir()
	p := writeCfg(t, dir, "[[trunks]]\nname = \"File\"\nprefix = \"7\"\nserver = \"a.example\"\nenabled = true\n")
	tdir := filepath.Join(dir, "trunks")
	if err := SaveTrunkFile(tdir, TrunkConfig{ID: 1, Name: "Clash", Prefix: "9", Server: "b.example", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err == nil || !strings.Contains(err.Error(), "same id") {
		t.Fatalf("duplicate id: err = %v", err)
	}
	_ = os.Remove(filepath.Join(tdir, "trunk-1.toml"))
	if err := os.WriteFile(filepath.Join(tdir, "trunk-3.toml"), []byte("id = 4\nname = \"X\"\nprefix = \"9\"\nserver = \"b\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err == nil || !strings.Contains(err.Error(), "file name") {
		t.Fatalf("id/file mismatch: err = %v", err)
	}
}

func TestTrunkFileKeepaliveSeconds(t *testing.T) {
	dir := t.TempDir()
	p := writeCfg(t, dir, "")
	tdir := filepath.Join(dir, "trunks")
	// Written by hand, 0 means off, as in config.toml.
	if err := os.MkdirAll(tdir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, "trunk-1.toml"), []byte("id = 1\nname = \"X\"\nprefix = \"9\"\nserver = \"b\"\nkeepalive_seconds = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Trunks[0].KeepaliveSeconds != KeepaliveOff || !cfg.Trunks[0].Enabled {
		t.Errorf("hand-written trunk = %+v", cfg.Trunks[0])
	}
	// Saved by the web UI without an interval: the default, not off.
	if err := SaveTrunkFile(tdir, TrunkConfig{ID: 1, Name: "X", Prefix: "9", Server: "b", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(tdir, "trunk-1.toml"))
	if strings.Contains(string(data), "keepalive_seconds") || strings.Contains(string(data), "register_expiry_seconds") {
		t.Errorf("unset intervals were written:\n%s", data)
	}
	cfg, err = LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Trunks[0].KeepaliveSeconds != cfg.Server.TrunkKeepaliveSeconds {
		t.Errorf("saved without interval: %d, want default %d", cfg.Trunks[0].KeepaliveSeconds, cfg.Server.TrunkKeepaliveSeconds)
	}
}

func TestWithTrunkValidatesWithoutChangingConfig(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadConfig(writeCfg(t, dir, "[[trunks]]\nname = \"File\"\nprefix = \"7\"\nserver = \"a\"\nenabled = true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.WithTrunk(TrunkConfig{ID: 2, Name: "Dup", Prefix: "7", Server: "b"}); err == nil {
		t.Error("duplicate prefix accepted")
	}
	out, err := cfg.WithTrunk(TrunkConfig{ID: 2, Name: "New", Prefix: "8", Server: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Trunks) != 2 || len(cfg.Trunks) != 1 || out.Trunks[1].Transport != "udp" {
		t.Errorf("WithTrunk: out=%+v original=%+v", out.Trunks, cfg.Trunks)
	}
}

// keepalive = "register" was once the only way to register. Such a trunk now
// loads as register = true with the OPTIONS keepalive, and is saved that way.
func TestOldKeepaliveRegisterValue(t *testing.T) {
	dir := t.TempDir()
	trunks := filepath.Join(dir, "trunks")
	if err := os.MkdirAll(trunks, 0o750); err != nil {
		t.Fatal(err)
	}
	old := "id = 1\nname = \"Old\"\nprefix = \"9\"\nserver = \"a.example\"\nusername = \"u\"\nkeepalive = \"register\"\n"
	if err := os.WriteFile(filepath.Join(trunks, "trunk-1.toml"), []byte(old), 0o640); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[server]\nbind_port = 5060\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := cfg.TrunkByIDAny(1)
	if !ok || !tr.Register || tr.Keepalive != "options" || !tr.Registers() || !tr.Pings() {
		t.Fatalf("old trunk loaded as %+v", tr)
	}
	if err := SaveTrunkFile(trunks, TrunkConfig{ID: 2, Name: "N", Prefix: "8", Server: "b", Username: "u", Keepalive: "register", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(trunks, "trunk-2.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); !strings.Contains(s, "register = true") || !strings.Contains(s, `keepalive = "options"`) {
		t.Errorf("saved file:\n%s", s)
	}
}
