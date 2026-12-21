package call

import "sync"

// A bridged call is supervised by the goroutine that set it up, which tears both
// legs down as soon as either ends. Transfer and park have to keep one leg alive
// after the other is gone, so they first take the call over from its supervisor.
//
// The supervisor does not return while the call is taken over: a server leg is
// closed by diago when its INVITE handler returns.

// callOwnership is the hand-over state of an ActiveCall.
type callOwnership struct {
	mu      sync.Mutex
	ended   bool
	handoff *Handoff
	wake    chan struct{} // closed when the call is taken over
}

// Handoff is the exclusive right to decide what happens to a call's legs.
// The holder must call exactly one of Finish and Return.
type Handoff struct {
	own  *callOwnership
	done chan struct{}
	back bool
	once sync.Once
}

// TakeOver suspends the supervisor of the call. It fails if the call is already
// being torn down or has been taken over by someone else.
func (ac *ActiveCall) TakeOver() (*Handoff, bool) {
	o := &ac.owner
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ended || o.handoff != nil {
		return nil, false
	}
	h := &Handoff{own: o, done: make(chan struct{})}
	o.handoff = h
	if o.wake != nil {
		close(o.wake)
		o.wake = nil
	}
	return h, true
}

// Finish ends the original call; its supervisor returns without touching the legs.
func (h *Handoff) Finish() { h.release(false) }

// Return gives the call back to its supervisor.
func (h *Handoff) Return() { h.release(true) }

func (h *Handoff) release(back bool) {
	h.once.Do(func() {
		h.own.mu.Lock()
		h.back = back
		h.own.handoff = nil
		if !back {
			h.own.ended = true
		}
		h.own.mu.Unlock()
		close(h.done)
	})
}

// takenOver returns a channel that is closed once the call is taken over.
func (o *callOwnership) takenOver() <-chan struct{} {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.handoff != nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	if o.wake == nil {
		o.wake = make(chan struct{})
	}
	return o.wake
}

// end claims the teardown for the supervisor, or returns the active handoff.
func (o *callOwnership) end() *Handoff {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.handoff != nil {
		return o.handoff
	}
	o.ended = true
	return nil
}

// busy reports whether the call is taken over or over.
func (o *callOwnership) busy() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.ended || o.handoff != nil
}
