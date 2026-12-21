package call

import (
	"sync"
	"time"

	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
)

// inCallDigitGap is how long a side may pause between key presses before its
// earlier digits are forgotten.
const inCallDigitGap = 4 * time.Second

// maxInCallDigits bounds the digits kept per side; feature codes are short.
const maxInCallDigits = 16

// callDigits holds the recent DTMF digits each side of a bridged call has sent,
// so a feature code keyed during the call (such as *85 to park) can be found.
type callDigits struct {
	mu   sync.Mutex
	side [2]struct {
		digits string
		last   time.Time
	}
}

// add appends a digit for one side and returns that side's recent digits.
func (c *callDigits) add(byCaller bool, d rune, now time.Time) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.side[sideIndex(byCaller)]
	if now.Sub(s.last) > inCallDigitGap {
		s.digits = ""
	}
	s.last = now
	s.digits += string(d)
	if len(s.digits) > maxInCallDigits {
		s.digits = s.digits[len(s.digits)-maxInCallDigits:]
	}
	return s.digits
}

func (c *callDigits) clear(byCaller bool) {
	c.mu.Lock()
	c.side[sideIndex(byCaller)].digits = ""
	c.mu.Unlock()
}

func sideIndex(byCaller bool) int {
	if byCaller {
		return 0
	}
	return 1
}

// digitHandler returns the bridge's DTMF callback for ac, or nil when nobody
// listens. Leg A of the bridge is the caller's side.
func (b *BridgePair) digitHandler(ac *ActiveCall) audiobridge.DigitFunc {
	if b == nil || b.InCallDigits == nil || ac == nil {
		return nil
	}
	return func(fromA bool, d rune) {
		digits := ac.digits.add(fromA, d, time.Now())
		if b.InCallDigits(ac, fromA, digits) {
			ac.digits.clear(fromA)
		}
	}
}
