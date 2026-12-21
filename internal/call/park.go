package call

import (
	"fmt"
	"sort"
	"sync"
)

// ParkedCall is a party waiting with hold music in a park slot (the number of the
// extension that parked it).
type ParkedCall struct {
	Slot      string
	Held      Leg
	HeldExt   string
	SessionID string
	Trunk     string // trunk of the parked party's leg, if any

	onEnd func() // runs once, when the parked party or the retrieved call is gone
	once  sync.Once

	mu  sync.Mutex
	moh *MOHSession
}

// ParkLot stores parked calls keyed by slot (extension number).
type ParkLot struct {
	mu    sync.Mutex
	slots map[string]*ParkedCall
}

func NewParkLot() *ParkLot {
	return &ParkLot{slots: make(map[string]*ParkedCall)}
}

// Park stores pc in its slot. An occupied slot is refused: replacing it would cut
// off the caller who is already waiting there.
func (p *ParkLot) Park(pc *ParkedCall) error {
	p.mu.Lock()
	if p.slots[pc.Slot] != nil {
		p.mu.Unlock()
		return fmt.Errorf("park slot %s is in use", pc.Slot)
	}
	p.slots[pc.Slot] = pc
	p.mu.Unlock()

	if pc.Held != nil {
		go func() {
			<-legDone(pc.Held)
			if p.remove(pc) { // still waiting: nobody retrieved it
				pc.Release()
			}
		}()
	}
	return nil
}

func (p *ParkLot) remove(pc *ParkedCall) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.slots[pc.Slot] != pc {
		return false
	}
	delete(p.slots, pc.Slot)
	return true
}

// Retrieve empties the slot and returns its call, or nil.
func (p *ParkLot) Retrieve(slot string) *ParkedCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	pc := p.slots[slot]
	delete(p.slots, slot)
	return pc
}

func (p *ParkLot) Has(slot string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.slots[slot] != nil
}

// Slots returns parked slot ids in alphanumeric order.
func (p *ParkLot) Slots() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.slots))
	for slot := range p.slots {
		out = append(out, slot)
	}
	sort.Strings(out)
	return out
}

// ReleaseAll hangs up every parked party (shutdown).
func (p *ParkLot) ReleaseAll() {
	p.mu.Lock()
	slots := p.slots
	p.slots = make(map[string]*ParkedCall)
	p.mu.Unlock()
	for _, pc := range slots {
		pc.Release()
	}
}

// Release hangs up the parked party.
func (pc *ParkedCall) Release() {
	pc.stopMOH()
	endLeg(pc.Held, nil)
	pc.finish()
}

func (pc *ParkedCall) finish() {
	pc.once.Do(func() {
		if pc.onEnd != nil {
			pc.onEnd()
		}
	})
}

func (pc *ParkedCall) stopMOH() {
	pc.mu.Lock()
	m := pc.moh
	pc.moh = nil
	pc.mu.Unlock()
	m.Stop()
}
