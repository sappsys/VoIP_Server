package call

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func writeConstantWAV(t *testing.T, path string, value int16, samples int) {
	t.Helper()
	data := make([]byte, samples*2)
	for i := range samples {
		binary.LittleEndian.PutUint16(data[i*2:], uint16(value))
	}
	h := make([]byte, 44)
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+len(data)))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], 8000)
	binary.LittleEndian.PutUint32(h[28:], 16000)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(len(data)))
	if err := os.WriteFile(path, append(h, data...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// REQ-HOLD-2: hold music goes through all tracks and starts over; a broken file
// does not stop it.
func TestREQ_HOLD_PlaylistOrder(t *testing.T) {
	dir := t.TempDir()
	a, broken, b := filepath.Join(dir, "a.wav"), filepath.Join(dir, "b.wav"), filepath.Join(dir, "c.wav")
	writeConstantWAV(t, a, 1000, 320)
	writeConstantWAV(t, b, 2000, 160)
	if err := os.WriteFile(broken, []byte("not audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := playlistSource([]string{a, broken, b}, false, nil)
	for i, want := range []int16{1000, 1000, 2000, 1000, 1000, 2000} {
		f := src(160)
		if f == nil {
			t.Fatalf("frame %d: music ended", i)
		}
		if got := f[80]; got < want-50 || got > want+50 {
			t.Errorf("frame %d: sample %d, want %d", i, got, want)
		}
	}
	if playlistSource([]string{broken}, false, nil)(160) != nil {
		t.Error("a playlist without usable track must end, so that the tone takes over")
	}
}
