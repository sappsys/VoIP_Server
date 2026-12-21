package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/sappsys/VoIP_Server/internal/config"
)

// Greetings are always in a backup, messages only on request.
func TestBackupGreetingsAndMessages(t *testing.T) {
	for _, messages := range []bool{false, true} {
		dir := t.TempDir()
		write := func(path, text string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cfgPath := filepath.Join(dir, "config.toml")
		write(cfgPath, "[database]\npath = \"data/pbx.db\"\n[paths]\nextensions_dir = \"extensions\"\n")
		write(filepath.Join(dir, "data", "pbx.db"), "db")
		cfg, err := config.LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		l := LayoutFrom(dir, cfgPath, cfg)
		write(l.Audio.Greeting("101"), "hello")
		write(l.Audio.Message("101", "m1.wav"), "message")
		write(l.Audio.MenuGreeting("700"), "menu")
		write(l.Audio.Recording("r.wav"), "call")
		data, err := Export(l, ExportOptions{IncludeVoicemail: messages}, nil)
		if err != nil {
			t.Fatal(err)
		}
		files, err := Unpack(bytes.NewReader(data), 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := files["voicemail/101/m1.wav"]; ok != messages {
			t.Fatalf("messages wanted %v, in archive %v", messages, ok)
		}
		write(l.Audio.Greeting("101"), "changed")
		write(l.Audio.Greeting("102"), "added later")
		write(l.Audio.Message("101", "m2.wav"), "newer")
		_ = os.Remove(l.Audio.MenuGreeting("700"))
		if err := Restore(l, files); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{l.Audio.Greeting("101"): "hello", l.Audio.Greeting("102"): "", l.Audio.MenuGreeting("700"): "menu",
			l.Audio.Message("101", "m1.wav"): "message", l.Audio.Message("101", "m2.wav"): "newer", l.Audio.Recording("r.wav"): "call"}
		if messages {
			want[l.Audio.Message("101", "m2.wav")] = ""
		}
		for path, text := range want {
			if got, _ := os.ReadFile(path); string(got) != text {
				t.Errorf("messages=%v: %s holds %q, want %q", messages, path, got, text)
			}
		}
	}
}
