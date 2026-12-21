package paging

import (
	"sync"
	"time"
)

const (
	frameTime    = 20 * time.Millisecond
	frameSamples = 160 // of the caller's voice at 8 kHz

	// Voice is played this far behind the caller, to even out the network's jitter.
	startFrames = 3
	// More than this behind (the caller's clock is faster), the oldest is dropped.
	slackFrames = 10
)

// pcmQueue holds the caller's voice until it is sent.
type pcmQueue struct {
	mu      sync.Mutex
	pcm     []int16
	playing bool
}

func (q *pcmQueue) write(pcm []int16) {
	q.mu.Lock()
	q.pcm = append(q.pcm, pcm...)
	q.mu.Unlock()
}

// next fills frame, with silence if the caller has sent nothing. While last is false
// it waits for some voice to gather before it plays any. It reports whether there was
// voice.
func (q *pcmQueue) next(frame []int16, maxBehind int, last bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	clear(frame)
	if extra := len(q.pcm) - maxBehind*len(frame); extra > 0 && !last {
		q.pcm = q.pcm[extra:]
	}
	if len(q.pcm) == 0 || !q.playing && !last && len(q.pcm) < startFrames*len(frame) {
		q.playing = false
		return false
	}
	q.playing = true
	q.pcm = q.pcm[copy(frame, q.pcm):]
	return true
}

// pageSender puts a page on the network. Every packet of audio holds 20 ms of G.711 or
// G.722: both are 64 kbit/s with an 8 kHz clock, so a byte is also a tick of the clock.
type pageSender interface {
	// announce prepares the phones and returns when the audio may start.
	announce()
	audio(payload []byte) error
	// finish tells the phones that the page is over.
	finish()
}

// broadcast sends a page at an even pace until the caller has gone and what they said
// has been sent. It calls ready when the phones can hear the caller. Silence is sent too: phones take a stream that stops for the end of
// the page, and some callers' phones send nothing while nobody speaks.
func broadcast(out pageSender, voice *pcmQueue, callerGone <-chan struct{}, ready func(), encode func([]int16) ([]byte, error)) error {
	start := time.Now()
	out.announce()
	ready()
	maxBehind := int(time.Since(start)/frameTime) + startFrames + slackFrames
	frame := make([]int16, frameSamples)
	start = time.Now()
	for n := 1; ; n++ {
		last := false
		select {
		case <-callerGone:
			last = true
		default:
		}
		if !voice.next(frame, maxBehind, last) && last {
			break
		}
		payload, err := encode(frame)
		if err != nil {
			return err
		}
		if err := out.audio(payload); err != nil {
			return err
		}
		time.Sleep(time.Until(start.Add(time.Duration(n) * frameTime)))
	}
	out.finish()
	return nil
}
