package trunk

import (
	"fmt"
	"sort"
	"time"
)

// Trunk states shown on status pages.
const (
	StateChecking       = "checking"   // keepalive started, no answer yet
	StateRegistered     = "registered" // REGISTER accepted by the provider
	StateRegisterFailed = "register failed"
	StateReachable      = "reachable"   // answers OPTIONS
	StateUnreachable    = "unreachable" // OPTIONS unanswered or refused
	StateNotMonitored   = "not monitored"
	StateDisabled       = "disabled"
)

// Status is the live state of one trunk.
type Status struct {
	ID        int
	Name      string
	Prefix    string
	Server    string
	Transport string
	Register  bool   // registers with the provider
	Keepalive string // OPTIONS ping: options or off
	Source    string // where the trunk is defined: config.toml or the web UI
	State     string
	Since     time.Time // when State last changed; zero if never checked
	LastCheck time.Time
	Detail    string // last result: status, round trip, error
}

// Connected reports whether the provider has accepted a registration or
// answers keepalives.
func (s Status) Connected() bool {
	return s.State == StateRegistered || s.State == StateReachable
}

type trunkState struct {
	state     string
	since     time.Time
	lastCheck time.Time
	detail    string
}

func (h *Handler) setState(id int, state, detail string) {
	now := time.Now()
	h.statusMu.Lock()
	defer h.statusMu.Unlock()
	if h.states == nil {
		h.states = map[int]*trunkState{}
	}
	st := h.states[id]
	if st == nil || st.state != state {
		st = &trunkState{state: state, since: now}
		h.states[id] = st
	}
	st.lastCheck, st.detail = now, detail
}

// resetState forgets a trunk's last result, e.g. when its settings change.
func (h *Handler) resetState(id int) {
	h.statusMu.Lock()
	delete(h.states, id)
	h.statusMu.Unlock()
}

// Status returns every configured trunk, enabled or not, with its live state.
func (h *Handler) Status() []Status {
	if h == nil {
		return nil
	}
	cfg := h.cfgSnapshot()
	if cfg == nil {
		return nil
	}
	h.statusMu.Lock()
	defer h.statusMu.Unlock()
	out := make([]Status, 0, len(cfg.Trunks))
	for _, t := range cfg.Trunks {
		s := Status{ID: t.ID, Name: t.Name, Prefix: t.Prefix, Server: t.Server,
			Transport: t.Transport, Register: t.Registers(), Keepalive: "off", Source: t.SourceLabel()}
		if t.Pings() {
			s.Keepalive = "options"
		}
		switch {
		case !t.Enabled:
			s.State = StateDisabled
		case !t.Registers() && !t.Pings():
			s.State = StateNotMonitored
		default:
			s.State = StateChecking
			if st := h.states[t.ID]; st != nil {
				s.State, s.Since, s.LastCheck, s.Detail = st.state, st.since, st.lastCheck, st.detail
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func roundTrip(d time.Duration) string {
	return fmt.Sprintf("%d ms", d.Milliseconds())
}
