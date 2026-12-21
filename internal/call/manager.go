package call

import (
	"context"
	"fmt"
	"sync"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

// Manager counts calls against the system-wide and per-extension limits.
type Manager struct {
	mu       sync.Mutex
	maxCalls int
	byID     map[string]*Session
	extCalls map[string]int
	onChange func(exts ...string)
}

type Session struct {
	ID         string
	Caller     string
	Callee     string
	CallerName string
}

type Dialer interface {
	Invite(ctx context.Context, recipient sip.Uri, opts diago.InviteOptions) (*diago.DialogClientSession, error)
}

func NewManager(max int) *Manager {
	m := &Manager{
		byID:     make(map[string]*Session),
		extCalls: make(map[string]int),
	}
	m.SetMaxCalls(max)
	return m
}

// SetMaxCalls changes the system-wide limit; calls in progress are not affected.
func (m *Manager) SetMaxCalls(max int) {
	if max <= 0 {
		max = 200
	}
	m.mu.Lock()
	m.maxCalls = max
	m.mu.Unlock()
}

// SetOnChange registers f to be told, without locks held, which extensions got
// busier or freer.
func (m *Manager) SetOnChange(f func(exts ...string)) {
	m.mu.Lock()
	m.onChange = f
	m.mu.Unlock()
}

// TryAcquire reserves a call slot. Limits are checked and the slot is taken under
// one lock, so simultaneous calls cannot exceed them.
func (m *Manager) TryAcquire(id, caller, callee, callerName string, exts map[string]*config.Extension) (*Session, error) {
	m.mu.Lock()
	err := m.checkExtensionLimitLocked(caller, exts)
	if err == nil {
		err = m.checkExtensionLimitLocked(callee, exts)
	}
	if err == nil && len(m.byID) >= m.maxCalls {
		err = fmt.Errorf("call limit reached")
	}
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	s := &Session{ID: id, Caller: caller, Callee: callee, CallerName: callerName}
	m.byID[id] = s
	m.addLocked(caller, 1)
	m.addLocked(callee, 1)
	notify := m.onChange
	m.mu.Unlock()
	if notify != nil {
		notify(caller, callee)
	}
	return s, nil
}

// SetCallee gives a call whose callee is not reached yet another one to ring. The
// limit of the new callee is checked and its slot taken under one lock.
func (m *Manager) SetCallee(id, callee string, exts map[string]*config.Extension) error {
	m.mu.Lock()
	s, ok := m.byID[id]
	if !ok || s.Callee == callee {
		m.mu.Unlock()
		return nil
	}
	if err := m.checkExtensionLimitLocked(callee, exts); err != nil {
		m.mu.Unlock()
		return err
	}
	old := s.Callee
	m.addLocked(old, -1)
	m.addLocked(callee, 1)
	m.byID[id] = &Session{ID: id, Caller: s.Caller, Callee: callee, CallerName: s.CallerName}
	notify := m.onChange
	m.mu.Unlock()
	if notify != nil {
		notify(old, callee)
	}
	return nil
}

func (m *Manager) checkExtensionLimitLocked(ext string, exts map[string]*config.Extension) error {
	e, ok := exts[ext]
	if !ok {
		return nil
	}
	max := e.MaxSimultaneousCalls
	if max <= 0 {
		max = config.DefaultMaxCallsPerExtension
	}
	if e.CallWaiting {
		max++
	}
	if m.extCalls[ext] >= max {
		return fmt.Errorf("extension %s busy", ext)
	}
	return nil
}

// ExtensionBusy reports whether ext has reached its call limit.
func (m *Manager) ExtensionBusy(ext string, exts map[string]*config.Extension) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkExtensionLimitLocked(ext, exts) != nil
}

func (m *Manager) addLocked(ext string, n int) {
	if ext == "" {
		return
	}
	m.extCalls[ext] += n
	if m.extCalls[ext] <= 0 {
		delete(m.extCalls, ext)
	}
}

// Reassign changes the parties of a call in progress (transfer, park, hunt answer).
func (m *Manager) Reassign(id, caller, callee string) {
	m.mu.Lock()
	s, ok := m.byID[id]
	if !ok || (s.Caller == caller && s.Callee == callee) {
		m.mu.Unlock()
		return
	}
	oldCaller, oldCallee := s.Caller, s.Callee
	m.addLocked(oldCaller, -1)
	m.addLocked(oldCallee, -1)
	m.addLocked(caller, 1)
	m.addLocked(callee, 1)
	m.byID[id] = &Session{ID: id, Caller: caller, Callee: callee, CallerName: s.CallerName}
	notify := m.onChange
	m.mu.Unlock()
	if notify != nil {
		notify(oldCaller, oldCallee, caller, callee)
	}
}

func (m *Manager) Release(id string) {
	m.mu.Lock()
	s, ok := m.byID[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	delete(m.byID, id)
	m.addLocked(s.Caller, -1)
	m.addLocked(s.Callee, -1)
	notify := m.onChange
	m.mu.Unlock()
	if notify != nil {
		notify(s.Caller, s.Callee)
	}
}

func (m *Manager) Active() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.byID))
}

// ActiveSessions returns a snapshot of in-progress call sessions.
func (m *Manager) ActiveSessions() []Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Session, 0, len(m.byID))
	for _, sess := range m.byID {
		out = append(out, *sess)
	}
	return out
}

func (m *Manager) ExtensionActive(ext string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.extCalls[ext]
}

func CallerNameHeader(name string) sip.Header {
	if name == "" {
		return nil
	}
	return sip.NewHeader("X-Caller-Name", name)
}

func PAssertedIdentity(display, user, host string) sip.Header {
	if display != "" {
		return sip.NewHeader("P-Asserted-Identity", fmt.Sprintf(`"%s" <sip:%s@%s>`, display, user, host))
	}
	return sip.NewHeader("P-Asserted-Identity", fmt.Sprintf("<sip:%s@%s>", user, host))
}

func IntercomHeaders() []sip.Header {
	return []sip.Header{
		sip.NewHeader("Alert-Info", "<http://127.0.0.1>;info=alert-autoanswer"),
		sip.NewHeader("Call-Info", "<sip:127.0.0.1>;answer-after=0"),
	}
}

func OutboundHeaders(callerName, fromUser, host string) []sip.Header {
	var h []sip.Header
	if hdr := CallerNameHeader(callerName); hdr != nil {
		h = append(h, hdr)
	}
	if hdr := PAssertedIdentity(callerName, fromUser, host); hdr != nil {
		h = append(h, hdr)
	}
	return h
}
