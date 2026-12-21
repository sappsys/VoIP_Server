package audiobridge

import (
	"sync"
)

const (
	// minPCMSamples is 20 ms of audio at 8 kHz (one frame).
	minPCMSamples = 160
	// jitterPrefill is collected before playout starts. Two frames absorb packets
	// that arrive up to 20 ms late.
	jitterPrefill = 2 * minPCMSamples
	// jitterMax bounds the delay when the phone's clock runs faster than ours or a
	// burst arrives; older audio is dropped.
	jitterMax = 6 * minPCMSamples
)

// pcmJitterBuffer holds decoded PCM between the phone's packet rate and the
// conference clock.
type pcmJitterBuffer struct {
	mu    sync.Mutex
	buf   []int16
	ready bool
}

func newPCMJitterBuffer() *pcmJitterBuffer {
	return &pcmJitterBuffer{buf: make([]int16, 0, jitterMax)}
}

func (j *pcmJitterBuffer) push(samples []int16) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.buf = append(j.buf, samples...)
	if len(j.buf) > jitterMax {
		j.buf = append(j.buf[:0], j.buf[len(j.buf)-jitterPrefill:]...)
	}
	if len(j.buf) >= jitterPrefill {
		j.ready = true
	}
}

// popFrame returns the next frame, or nil while the buffer is (re)filling.
func (j *pcmJitterBuffer) popFrame(frameSamples int) []int16 {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.ready {
		return nil
	}
	if len(j.buf) < frameSamples {
		j.ready = false
		return nil
	}
	out := append([]int16(nil), j.buf[:frameSamples]...)
	j.buf = append(j.buf[:0], j.buf[frameSamples:]...)
	return out
}
