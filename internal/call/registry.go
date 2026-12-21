package call

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
)

// ActiveCall tracks a bridged pair for transfer and consult handling.
type ActiveCall struct {
	CallerExt string
	CalleeExt string
	// Trunk names the trunk one of the legs goes over; empty for internal calls.
	Trunk string
	// Since is when the legs were bridged.
	Since time.Time
	In    Leg // caller side
	Out   Leg // callee side
	// SessionID is the Manager slot this call occupies (the first caller's dialog).
	SessionID string
	// ConsultIn is the holder's latest call while this one is on hold.
	ConsultIn *diago.DialogServerSession

	owner callOwnership
	hc    *holdController
	// holderGone, if set, may take the call over when the party that holds it
	// hangs up (REQ-XFER-2: transfer by hanging up). Guarded by holdMu.
	holderGone func()

	TransferReady        bool
	HoldActive           bool
	HolderExt            string
	holderLegHeld        bool   // server re-INVITEd holder sendonly for dial tone
	holderPhoneHold      bool   // holder signalled hold with sendonly (our side recvonly)
	holderSawRecvonly    bool   // holder leg reached recvonly/inactive during this hold
	holderPrevDir        string // previous negotiated direction on holder leg (unhold transition)
	holderReasserting    bool   // true while re-applying sendonly after spurious sendrecv churn
	heldPartyMOHSendonly bool   // true when held party leg was re-INVITEd sendonly for MOH
	holdEnteredAt        time.Time
	dialTonePending      bool // true while our sendonly re-INVITE for dial tone is in flight
	holdEntering         bool // true while enter() is tearing down bridge / starting MOH
	holdEnterStartedAt   time.Time
	holdEnterAborted     bool // phone released during slow hold entry; enter() must not activate hold
	bridgeCodecA         diagomedia.Codec
	bridgeCodecB         diagomedia.Codec
	bridgeCodecsSaved    bool
	Parked               bool
	digits               callDigits              // DTMF keyed during the call, per side
	tap                  atomic.Pointer[callTap] // set while the call is recorded

	holdMu        sync.Mutex
	holdCancel    context.CancelFunc
	holdMediaRoot context.Context // parent for MOH restarts during hold
	mohCancel     context.CancelFunc
	heldPartyMS   *diagomedia.MediaSession // last seen held-party session (MOH restart trigger)
	holdPlayer    *holdPlayer
	bridgeStop    func() error
	relayStats    *audiobridge.RelayStats
	// bridgeReady is set once the initial bridge is established. Hold re-INVITEs
	// arriving before this are recorded in pendingHold and applied on ready.
	bridgeReady       bool
	pendingHold       bool
	pendingHoldCaller bool
}

// Registry holds the active bridged calls, oldest first.
type Registry struct {
	mu    sync.Mutex
	calls []*ActiveCall
	// OnRegister, if set, is called (outside the lock) each time a call is
	// registered: when the callee answers and the legs are bridged, and again
	// when a call is re-registered after a transfer or park fails.
	OnRegister func(ac *ActiveCall)
}

func NewRegistry() *Registry { return &Registry{} }

func (r *Registry) Register(ac *ActiveCall) {
	if ac == nil || ac.In == nil {
		return
	}
	r.mu.Lock()
	for _, c := range r.calls {
		if c == ac {
			r.mu.Unlock()
			return
		}
	}
	r.calls = append(r.calls, ac)
	notify := r.OnRegister
	r.mu.Unlock()
	if notify != nil {
		notify(ac)
	}
}

// Remove drops exactly this call. A transferred call may reuse the dialog of the
// call it replaced, so removal goes by identity, not by dialog ID.
func (r *Registry) Remove(ac *ActiveCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, c := range r.calls {
		if c == ac {
			r.calls = append(r.calls[:i:i], r.calls[i+1:]...)
			return
		}
	}
}

// Unregister drops the call whose caller leg has the given dialog ID.
func (r *Registry) Unregister(inID string) {
	if ac := r.ByDialog(inID); ac != nil {
		r.Remove(ac)
	}
}

func (r *Registry) list() []*ActiveCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*ActiveCall(nil), r.calls...)
}

// last returns the most recent call that matches.
func (r *Registry) last(match func(*ActiveCall) bool) *ActiveCall {
	calls := r.list()
	for i := len(calls) - 1; i >= 0; i-- {
		if match(calls[i]) {
			return calls[i]
		}
	}
	return nil
}

// HangupAll ends every call (shutdown).
func (r *Registry) HangupAll() {
	var wg sync.WaitGroup
	for _, ac := range r.list() {
		for _, l := range []Leg{ac.In, ac.Out} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				endLeg(l, nil)
			}()
		}
	}
	wg.Wait()
}

// CallSnapshot is a bridged call without dialog handles (safe for status/UI).
type CallSnapshot struct {
	CallerExt     string
	CalleeExt     string
	Trunk         string
	Since         time.Time
	TransferReady bool
	HoldActive    bool
	Parked        bool
}

// HoldSnapshot returns hold-related fields under holdMu (safe for status/UI).
func (ac *ActiveCall) HoldSnapshot() (holdActive bool, holderExt string) {
	if ac == nil {
		return false, ""
	}
	ac.holdMu.Lock()
	holdActive = ac.HoldActive
	holderExt = ac.HolderExt
	ac.holdMu.Unlock()
	return holdActive, holderExt
}

// RelayBytesSnapshot returns PCM bridge relay byte counts (caller→callee, callee→caller).
// Leg A is the caller server leg; leg B is the callee client leg.
func (ac *ActiveCall) RelayBytesSnapshot() (callerToCallee, calleeToCaller int64) {
	if ac == nil {
		return 0, 0
	}
	ac.holdMu.Lock()
	stats := ac.relayStats
	ac.holdMu.Unlock()
	if stats == nil {
		return 0, 0
	}
	return stats.Snapshot()
}

// HoldMOHBytesSent returns server-side MOH bytes sent on an active held call.
func (ac *ActiveCall) HoldMOHBytesSent() int64 {
	if ac == nil {
		return 0
	}
	ac.holdMu.Lock()
	player := ac.holdPlayer
	ac.holdMu.Unlock()
	if player == nil {
		return 0
	}
	return player.MOHBytesSent()
}

// Snapshots returns all active bridged calls.
func (r *Registry) Snapshots() []CallSnapshot {
	var out []CallSnapshot
	for _, ac := range r.list() {
		ac.holdMu.Lock()
		out = append(out, CallSnapshot{
			CallerExt:     ac.CallerExt,
			CalleeExt:     ac.CalleeExt,
			Trunk:         ac.Trunk,
			Since:         ac.Since,
			TransferReady: ac.TransferReady,
			HoldActive:    ac.HoldActive,
			Parked:        ac.Parked,
		})
		ac.holdMu.Unlock()
	}
	return out
}

// Has reports whether ext is one of the two parties.
func (ac *ActiveCall) Has(ext string) bool {
	return ext != "" && (ac.CallerExt == ext || ac.CalleeExt == ext)
}

// ByExtension returns the latest call placed by ext.
func (r *Registry) ByExtension(ext string) *ActiveCall {
	return r.last(func(ac *ActiveCall) bool { return ext != "" && ac.CallerExt == ext })
}

// FindByExtension returns the latest call where ext is caller or callee.
func (r *Registry) FindByExtension(ext string) *ActiveCall {
	return r.last(func(ac *ActiveCall) bool { return ac.Has(ext) })
}

// FindForFeature returns the call a star code dialled by ext applies to. Phones
// put the current call on hold before dialling, so a call held by ext wins.
func (r *Registry) FindForFeature(ext string) *ActiveCall {
	if ac := r.HeldBy(ext); ac != nil {
		return ac
	}
	return r.FindByExtension(ext)
}

// HeldBy returns the latest call that ext has put on hold.
func (r *Registry) HeldBy(ext string) *ActiveCall {
	return r.last(func(ac *ActiveCall) bool {
		active, holder := ac.HoldSnapshot()
		return active && ext != "" && holder == ext
	})
}

// ArmedBy returns the call for which ext has dialled the transfer code.
func (r *Registry) ArmedBy(ext string) *ActiveCall {
	return r.last(func(ac *ActiveCall) bool { return ac.Has(ext) && ac.transferReady() })
}

// ByDialog returns the call whose caller leg has the given dialog ID.
func (r *Registry) ByDialog(inID string) *ActiveCall {
	return r.last(func(ac *ActiveCall) bool { return ac.In != nil && ac.In.Id() == inID })
}

// ByLeg returns the call d belongs to and whether d is its caller side.
func (r *Registry) ByLeg(d diago.DialogSession) (ac *ActiveCall, caller bool) {
	ac = r.last(func(ac *ActiveCall) bool {
		return diago.DialogSession(ac.In) == d || diago.DialogSession(ac.Out) == d
	})
	return ac, ac != nil && diago.DialogSession(ac.In) == d
}

// ByCallID returns the call that has a leg with the given SIP Call-ID and whether
// that leg is its caller side.
func (r *Registry) ByCallID(callID string) (ac *ActiveCall, caller bool) {
	has := func(l Leg) bool {
		if l == nil || l.DialogSIP() == nil || l.DialogSIP().InviteRequest == nil {
			return false
		}
		h := l.DialogSIP().InviteRequest.CallID()
		return h != nil && h.Value() == callID
	}
	ac = r.last(func(ac *ActiveCall) bool { return has(ac.In) || has(ac.Out) })
	return ac, ac != nil && has(ac.In)
}

// SetConsult records that ext, who has a call on hold, is calling someone else.
func (r *Registry) SetConsult(ext string, consultIn *diago.DialogServerSession) {
	ac := r.HeldBy(ext)
	if ac == nil {
		ac = r.FindByExtension(ext)
	}
	if ac == nil {
		return
	}
	ac.holdMu.Lock()
	ac.ConsultIn = consultIn
	ac.holdMu.Unlock()
}

func (r *Registry) SetTransferReady(ext string) bool {
	ac := r.FindForFeature(ext)
	if ac == nil {
		return false
	}
	ac.setTransferReady(true)
	return true
}

func (ac *ActiveCall) setTransferReady(on bool) {
	ac.holdMu.Lock()
	ac.TransferReady = on
	ac.holdMu.Unlock()
}

func (ac *ActiveCall) transferReady() bool {
	ac.holdMu.Lock()
	defer ac.holdMu.Unlock()
	return ac.TransferReady
}

func (ac *ActiveCall) setParked(on bool) {
	ac.holdMu.Lock()
	ac.Parked = on
	ac.holdMu.Unlock()
}

// OnHolderGone registers f to run when the party holding this call hangs up, before
// the call is torn down. f keeps the held party by taking the call over.
func (ac *ActiveCall) OnHolderGone(f func()) {
	ac.holdMu.Lock()
	ac.holderGone = f
	ac.holdMu.Unlock()
}

// holderHangupHook returns the OnHolderGone callback if the call is on hold and
// the leg that ended belongs to the holder.
func (ac *ActiveCall) holderHangupHook() func() {
	ac.holdMu.Lock()
	defer ac.holdMu.Unlock()
	if ac.holderGone == nil || !ac.HoldActive {
		return nil
	}
	holder, held := ac.In, ac.Out
	if ac.HolderExt != ac.CallerExt {
		holder, held = ac.Out, ac.In
	}
	if !legGone(holder) || legGone(held) {
		return nil
	}
	return ac.holderGone
}

func (ac *ActiveCall) cancelHold() {
	ac.holdMu.Lock()
	defer ac.holdMu.Unlock()
	if ac.holdCancel != nil {
		ac.holdCancel()
		ac.holdCancel = nil
	}
	if ac.holdPlayer != nil {
		ac.holdPlayer.stopAndWait()
		ac.holdPlayer = nil
	}
	ac.HoldActive = false
	ac.HolderExt = ""
	ac.holderLegHeld = false
	ac.holderPhoneHold = false
	ac.holderSawRecvonly = false
	ac.holderPrevDir = ""
	ac.holderReasserting = false
	ac.heldPartyMS = nil
	ac.TransferReady = false
	if ac.mohCancel != nil {
		ac.mohCancel()
		ac.mohCancel = nil
	}
	ac.holdMediaRoot = nil
	ac.holdEntering = false
	ac.holdEnterStartedAt = time.Time{}
	ac.holdEnterAborted = false
}
