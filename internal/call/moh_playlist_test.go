package call

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func wavBytes(format, channels, bits uint16, rate uint32, data []byte) []byte {
	b := []byte("RIFF")
	b = binary.LittleEndian.AppendUint32(b, uint32(36+len(data)))
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, format)
	b = binary.LittleEndian.AppendUint16(b, channels)
	b = binary.LittleEndian.AppendUint32(b, rate)
	b = binary.LittleEndian.AppendUint32(b, rate*uint32(channels*bits/8))
	b = binary.LittleEndian.AppendUint16(b, channels*bits/8)
	b = binary.LittleEndian.AppendUint16(b, bits)
	b = append(b, "data"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

func TestMOHPlaylistChoosesAndOrders(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a.wav", "b.wav", "c.wav"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, want ...string) {
		t.Helper()
		tracks, err := MOHTracks(dir)
		if err != nil {
			t.Fatal(err)
		}
		for i := range tracks {
			tracks[i] = filepath.Base(tracks[i])
		}
		if !slices.Equal(tracks, want) {
			t.Errorf("%s: %v, want %v", what, tracks, want)
		}
	}
	check("no playlist", "a.wav", "b.wav", "c.wav")
	if err := SaveMOHPlaylist(dir, []string{"c.wav", "a.wav"}, false); err != nil {
		t.Fatal(err)
	}
	check("playlist", "c.wav", "a.wav")
	if err := os.WriteFile(filepath.Join(dir, "playlist.txt"), []byte("gone.wav\r\n../a.wav\r\nb.wav\r\nb.wav\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("missing, foreign and repeated names", "b.wav")
	if err := SaveMOHPlaylist(dir, []string{"gone.wav"}, false); err != nil {
		t.Fatal(err)
	}
	check("nothing left of the playlist", "a.wav", "b.wav", "c.wav")
	if left, _ := filepath.Glob(filepath.Join(dir, ".playlist-*")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestInspectWAV(t *testing.T) {
	second := make([]byte, 16000)
	good := wavBytes(1, 1, 16, 8000, second)
	for _, tc := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"mono", good, true},
		{"stereo", wavBytes(1, 2, 16, 44100, second), true},
		{"empty file", nil, false},
		{"text", []byte("this is not music at all, only some words in a file"), false},
		{"header only", good[:20], false},
		{"no audio", wavBytes(1, 1, 16, 8000, nil), false},
		{"cut short", good[:8000], false},
		{"8-bit", wavBytes(1, 1, 8, 8000, second), false},
		{"a-law", wavBytes(6, 1, 8, 8000, second), false},
		{"six channels", wavBytes(1, 6, 16, 48000, second), false},
		{"no channels", wavBytes(1, 0, 16, 8000, second), false},
		{"no rate", wavBytes(1, 1, 16, 0, second), false},
	} {
		p := filepath.Join(t.TempDir(), "x.wav")
		if err := os.WriteFile(p, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := InspectWAV(p)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %+v, %v", tc.name, info, err)
		}
		if tc.name == "mono" && info.Duration != time.Second {
			t.Errorf("duration %v, want 1s", info.Duration)
		}
	}
}

func TestTrackOrderRandom(t *testing.T) {
	tracks := []string{"a", "b", "c", "d"}
	next := trackOrder(tracks, true)
	last, firsts, orders := "", map[string]bool{}, map[string]bool{}
	for range 300 {
		seen, order := map[string]bool{}, ""
		for range tracks {
			n := next()
			if n == last {
				t.Fatalf("%s twice running", n)
			}
			seen[n], last, order = true, n, order+n
		}
		if len(seen) != len(tracks) {
			t.Fatalf("round %s leaves tracks out", order)
		}
		orders[order] = true
		firsts[trackOrder(tracks, true)()] = true
	}
	if len(orders) < 12 || len(firsts) != len(tracks) {
		t.Errorf("%d different rounds, %d different first tracks", len(orders), len(firsts))
	}
	if !slices.Equal(tracks, []string{"a", "b", "c", "d"}) {
		t.Error("the list itself was shuffled")
	}
	one := trackOrder([]string{"a"}, true)
	if one() != "a" || one() != "a" {
		t.Error("a single track must repeat")
	}
}

// Whatever the shuffle, the one readable track must be found: else the tone takes over.
func TestRandomPlaylistSkipsBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	good, bad1, bad2 := filepath.Join(dir, "a.wav"), filepath.Join(dir, "b.wav"), filepath.Join(dir, "c.wav")
	writeConstantWAV(t, good, 1000, 160)
	for _, p := range []string{bad1, bad2} {
		if err := os.WriteFile(p, []byte("not audio"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	src := playlistSource([]string{good, bad1, bad2}, true, nil)
	for i := range 200 {
		if src(160) == nil {
			t.Fatalf("music ended at frame %d", i)
		}
	}
}
