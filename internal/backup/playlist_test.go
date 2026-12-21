package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/sappsys/VoIP_Server/internal/config"
)

func TestBackupKeepsMOHPlaylist(t *testing.T) {
	setup := func(playlist string) Layout {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.toml")
		moh := filepath.Join(dir, "assets", "moh")
		if err := os.MkdirAll(moh, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string]string{cfgPath: "[server]\nbind_port = 5060\n", filepath.Join(moh, "a.wav"): "a", filepath.Join(moh, "b.wav"): "b"} {
			if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if playlist != "" {
			if err := os.WriteFile(filepath.Join(moh, config.MOHPlaylistFile), []byte(playlist), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := config.LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return LayoutFrom(dir, cfgPath, cfg)
	}
	restore := func(from, to Layout) string {
		archive, err := Export(from, ExportOptions{IncludeMOH: true}, func(path string) error { return os.WriteFile(path, []byte("db"), 0o600) })
		if err != nil {
			t.Fatal(err)
		}
		files, err := Unpack(bytes.NewReader(archive), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if err := Restore(to, files); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(to.MOHDir, config.MOHPlaylistFile))
		return string(data)
	}
	if got := restore(setup("b.wav\n"), setup("a.wav\n")); got != "b.wav\n" {
		t.Errorf("playlist after restore: %q", got)
	}
	if got := restore(setup(""), setup("a.wav\n")); got != "" {
		t.Errorf("a backup without a playlist left the old one: %q", got)
	}
}
