package call

import (
	"context"
	"log/slog"
	"sync"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/media/tones"
)

// Ringer tells a caller that the callee is ringing: 180 plus the regional ringback
// tone as early media (REQ-CALL-1). It may be fed by several callees at once.
type Ringer struct {
	ctx     context.Context
	in      *diago.DialogServerSession
	profile tones.Profile
	log     *slog.Logger

	mu      sync.Mutex
	stop    context.CancelFunc
	stopped bool
}

func NewRinger(ctx context.Context, in *diago.DialogServerSession, profile tones.Profile, log *slog.Logger) *Ringer {
	return &Ringer{ctx: ctx, in: in, profile: profile, log: log}
}

// OnResponse starts ringing on 180 or 183 from a callee.
func (r *Ringer) OnResponse(res *sip.Response) error {
	if responseStartsRingback(res.StatusCode) {
		r.Start()
	}
	return nil
}

func (r *Ringer) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil || r.stopped {
		return
	}
	if !answered(r.in) { // a menu or voicemail may have answered before
		_ = r.in.Ringing()
	}
	r.stop = StartRingback(r.ctx, r.in, r.profile, r.log)
}

// Stop ends ringback for good; late responses do not restart it.
func (r *Ringer) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	if r.stop != nil {
		r.stop()
		r.stop = nil
	}
}
