package paging

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
)

const (
	// A caller's phone that stops sending for this long in the first seconds of a call is
	// still starting its microphone (Zoiper on a phone takes over 2 s), so what was said
	// is lost and the caller gets a second beep.
	cueStall = 500 * time.Millisecond
	cueStart = 6 * time.Second
	// The beep does not wait longer than this for a phone that sends nothing in silence.
	// If it was only slow, there is a second beep when its voice arrives.
	cueWait = 3 * time.Second

	cueFrames = 10 // 200 ms
)

// cue decides when to tell the caller to speak: the phones must be ready for the page
// and the caller's voice must be arriving.
type cue struct {
	mu       sync.Mutex
	answered time.Time
	ready    time.Time // when the phones were ready; zero until then
	since    time.Time // the start of the voice that is arriving now
	last     time.Time // when voice last arrived
	given    bool
}

func (c *cue) voice(now time.Time) {
	c.mu.Lock()
	if c.last.IsZero() && now.Sub(c.answered) < cueStart {
		c.given = false
	}
	if c.last.IsZero() || now.Sub(c.last) > cueStall {
		c.since = now
	}
	c.last = now
	c.mu.Unlock()
}

func (c *cue) phonesReady(now time.Time) {
	c.mu.Lock()
	c.ready = now
	c.mu.Unlock()
}

// due reports, once, that the caller should hear the beep now.
func (c *cue) due(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.given && !c.last.IsZero() && now.Sub(c.last) > cueStall && c.last.Sub(c.answered) < cueStart {
		c.given = false
	}
	if c.given || c.ready.IsZero() {
		return false
	}
	if c.last.IsZero() {
		c.given = now.Sub(c.ready) >= cueWait
	} else {
		c.given = now.Sub(c.last) < 100*time.Millisecond && now.Sub(c.since) >= 100*time.Millisecond
	}
	return c.given
}

// play sends the caller silence, and the beep when it is due, until ctx is done. Some
// phones restart their audio when they receive none.
func (c *cue) play(ctx context.Context, caller audiobridge.SessionLeg) error {
	w, err := audiobridge.NewPCMLegWriter(caller)
	if err != nil {
		return err
	}
	silence := make([]int16, frameSamples)
	beep := make([]int16, cueFrames*frameSamples)
	for i := range beep {
		fade := min(1, float64(min(i, len(beep)-1-i))/80) // no clicks
		beep[i] = int16(5000 * fade * math.Sin(2*math.Pi*1000*float64(i)/8000))
	}
	var left []int16
	start := time.Now()
	for n := 1; ctx.Err() == nil; n++ {
		if c.due(time.Now()) {
			left = beep
		}
		frame := silence
		if len(left) > 0 {
			frame, left = left[:frameSamples], left[frameSamples:]
		}
		_ = w.WriteSamples(frame) // the page goes on without it
		select {
		case <-ctx.Done():
		case <-time.After(time.Until(start.Add(time.Duration(n) * frameTime))):
		}
	}
	return nil
}
