package recording

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func constant(v int16) []int16 {
	pcm := make([]int16, 160)
	for i := range pcm {
		pcm[i] = v
	}
	return pcm
}

func newTestWriter(t *testing.T) (*Writer, *time.Time, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "call.wav")
	w, err := Create(path)
	if err != nil {
		t.Fatal(err)
	}
	now := w.start
	w.now = func() time.Time { return now }
	return w, &now, path
}

func samples(t *testing.T, path string) []int16 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b[:4]) != "RIFF" || string(b[36:40]) != "data" || int(binary.LittleEndian.Uint32(b[40:])) != len(b)-headerSize {
		t.Fatalf("bad header % x", b[:headerSize])
	}
	var out []int16
	for i := headerSize; i < len(b); i += 2 {
		out = append(out, int16(binary.LittleEndian.Uint16(b[i:])))
	}
	return out
}

func TestMixesAndKeepsSilence(t *testing.T) {
	w, now, path := newTestWriter(t)
	step := func(n int, a, b int16) {
		for range n {
			*now = now.Add(20 * time.Millisecond)
			if a != 0 {
				w.Add(0, constant(a))
			}
			if b != 0 {
				w.Add(1, constant(b))
			}
		}
	}
	step(100, 1000, 200)   // 0-2 s: both
	step(150, 0, 0)        // 2-5 s: hold, nothing arrives
	step(50, 0, 300)       // 5-6 s: one party
	step(50, 30000, 30000) // 6-7 s: too loud together
	d, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if d < 6900*time.Millisecond || d > 7100*time.Millisecond {
		t.Errorf("length %v, want 7 s", d)
	}
	pcm := samples(t, path)
	for _, tc := range []struct {
		at   float64
		want int16
	}{{1, 1200}, {3.5, 0}, {5.5, 300}, {6.5, 32767}} {
		if got := pcm[int(tc.at*rate)]; got != tc.want {
			t.Errorf("at %v s: %d, want %d", tc.at, got, tc.want)
		}
	}
	w.Add(0, constant(1)) // after Close: ignored
	if _, err := w.Close(); err == nil {
		t.Error("closed twice")
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

func TestBacklogIsDropped(t *testing.T) {
	w, now, _ := newTestWriter(t)
	*now = now.Add(20 * time.Millisecond)
	for range 500 { // 10 s of audio at once
		w.Add(0, constant(100))
	}
	if d, _ := w.Close(); d > time.Second {
		t.Errorf("%v recorded in 20 ms", d)
	}
}

func TestDiscard(t *testing.T) {
	w, _, path := newTestWriter(t)
	w.Add(0, constant(1))
	w.Discard()
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
