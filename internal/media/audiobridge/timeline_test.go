package audiobridge

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

func TestTimelineFollowsSource(t *testing.T) {
	const frame = 160
	var tl timeline
	now := time.Unix(1000, 0)
	step := func(name string, ssrc, ts uint32, after time.Duration, wantSkip bool, wantGap uint32) {
		t.Helper()
		now = now.Add(after)
		skip, gap := tl.advance(&rtp.Header{SSRC: ssrc, Timestamp: ts}, frame, now)
		if skip != wantSkip || gap != wantGap {
			t.Errorf("%s: skip=%v gap=%d, want %v %d", name, skip, int32(gap), wantSkip, int32(wantGap))
		}
	}
	const ms20 = 20 * time.Millisecond
	step("first packet", 1, 5000, 0, false, 0)
	step("next packet", 1, 5160, ms20, false, 0)
	step("duplicate", 1, 5160, 0, true, 0)
	step("one lost", 1, 5480, 2*ms20, false, 160)
	step("silence of one second", 1, 5640+8000, time.Second, false, 8000)
	step("new stream without pause", 2, 99, ms20, false, 0)
	step("new stream after two seconds", 3, 7, 2*time.Second, false, 16000)
	step("wild jump counts as elapsed time", 3, 7+1<<30, 500*time.Millisecond, false, 4000)
}

func TestTimelineWraps(t *testing.T) {
	var tl timeline
	start := ^uint32(0) - 159 // the next timestamp is 0
	now := time.Unix(1000, 0)
	tl.advance(&rtp.Header{Timestamp: start}, 160, now)
	if skip, gap := tl.advance(&rtp.Header{Timestamp: 0}, 160, now.Add(20*time.Millisecond)); skip || gap != 0 {
		t.Errorf("skip=%v gap=%d at wrap-around", skip, gap)
	}
}

func TestJitterBufferUnderrunAndOverflow(t *testing.T) {
	j := newPCMJitterBuffer()
	frame := func(v int16) []int16 {
		f := make([]int16, minPCMSamples)
		for i := range f {
			f[i] = v
		}
		return f
	}
	j.push(frame(1))
	if j.popFrame(minPCMSamples) != nil {
		t.Error("played before the buffer was filled")
	}
	j.push(frame(2))
	for want := int16(1); want <= 2; want++ {
		if f := j.popFrame(minPCMSamples); f == nil || f[0] != want {
			t.Fatalf("frame %d missing or out of order", want)
		}
	}
	if j.popFrame(minPCMSamples) != nil {
		t.Error("an empty buffer must give silence, not old audio")
	}
	j.push(frame(3))
	if j.popFrame(minPCMSamples) != nil {
		t.Error("must refill after an underrun")
	}
	for v := int16(4); v < 40; v++ {
		j.push(frame(v))
	}
	if len(j.buf) > jitterMax {
		t.Errorf("delay grows to %d samples", len(j.buf))
	}
}
