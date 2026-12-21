//go:build integration

package integration_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/emiago/diago/media"
)

// REQ-CALL-2: calling an extension that is not registered gives the announcement in
// real time, after a moment of silence in which the phone opens its audio.
func TestREQ_CALL_UnavailableAnnouncement(t *testing.T) {
	sounds, err := filepath.Abs("../../assets/sounds")
	if err != nil {
		t.Fatal(err)
	}
	pbx := startPBX(t, pbxOptions{Extensions: map[string]string{"110": "testpass", "111": "testpass"}, SoundsDir: sounds, BusySeconds: 1})
	a := newHandset(t, pbx.Port, "110", "testpass")
	a.register()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := a.invite(ctx, "111", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Ack(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := out.Media().AudioReader()
	if err != nil {
		t.Fatal(err)
	}
	header := &out.Media().RTPPacketReader.PacketHeader
	buf := make([]byte, media.RTPBufSize)
	var start time.Time
	var firstTS uint32
	speechAt := -1
	const packets = 150 // 3 s: lead-in and most of the 2.8 s announcement
	for i := range packets {
		n, err := r.Read(buf)
		if err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
		if i == 0 {
			start, firstTS = time.Now(), header.Timestamp
		}
		if ts := header.Timestamp - firstTS; n != 160 || ts != uint32(i*160) {
			t.Fatalf("packet %d: %d bytes, timestamp %d", i, n, ts)
		}
		for _, b := range buf[:n] {
			if speechAt < 0 && b&0x7f < 0x50 { // clearly louder than silence in µ-law
				speechAt = i
			}
		}
	}
	if took := time.Since(start); took < 2900*time.Millisecond || took > 3300*time.Millisecond {
		t.Errorf("3 s of audio took %v", took)
	}
	if speechAt < 25 || speechAt > 40 {
		t.Errorf("speech starts in packet %d, want just after 500 ms", speechAt)
	}
}
