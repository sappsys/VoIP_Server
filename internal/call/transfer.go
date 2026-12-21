package call

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sappsys/VoIP_Server/internal/media/tones"
)

var (
	// ErrCallGone means the call ended before it could be transferred or parked.
	ErrCallGone = errors.New("call already ended")
	// ErrTransferAborted means the transferor took the held party back.
	ErrTransferAborted = errors.New("transfer aborted")
	// ErrCallerGone means the caller hung up before the callee answered.
	ErrCallerGone = errors.New("caller hung up before answer")
)

// transferorByeDelay lets the transferor's phone end its own leg after it was
// told the transfer succeeded, before the PBX does it.
const transferorByeDelay = time.Second

// TransferDial rings a transfer target and returns its answered leg and number.
type TransferDial func(ctx context.Context) (Leg, string, error)

// TransferRequest describes a blind or star-code transfer.
type TransferRequest struct {
	Call *ActiveCall
	// ByCaller is true when the caller side of Call is the transferor.
	ByCaller bool
	Dial     TransferDial
	MOHDir   string
	// Abort, if it fires while the target rings, leaves the call as it is.
	Abort <-chan struct{}
	// OnAnswered runs when the target has answered, before the transferor is released.
	OnAnswered func()
}

// side returns the leg and number of the party that is (caller=true) or is not
// the caller of the call.
func (ac *ActiveCall) side(caller bool) (Leg, string) {
	if caller {
		return ac.In, ac.CallerExt
	}
	return ac.Out, ac.CalleeExt
}

// Transfer connects the party the transferor was talking to with a new target
// (REQ-XFER-2, REQ-XFER-3). It blocks until the transferred call is over.
//
// The transferor keeps its leg until the target answers, so a refused transfer
// gives the original call back. If the transferor has already hung up, the held
// party hears busy tone instead.
func (b *BridgePair) Transfer(req TransferRequest) error {
	ac := req.Call
	hand, ok := ac.TakeOver()
	if !ok {
		return ErrCallGone
	}
	return b.TransferHeld(req, hand)
}

// TransferHeld is Transfer for a call that was already taken over.
func (b *BridgePair) TransferHeld(req TransferRequest, hand *Handoff) error {
	ac := req.Call
	own, ownExt := ac.side(req.ByCaller)
	held, heldExt := ac.side(!req.ByCaller)

	ac.HoldRemoteWithMOH(context.Background(), ownExt, req.MOHDir, b.Log)

	dialCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	aborted := make(chan struct{})
	go func() {
		select {
		case <-req.Abort:
			close(aborted)
			cancel()
		case <-legDone(held):
			cancel()
		case <-dialCtx.Done():
		}
	}()

	target, targetExt, err := req.Dial(dialCtx)
	if err == nil && legGone(held) {
		endLeg(target, b.Log)
		_ = target.Close()
		err = ErrCallGone
	}
	if err != nil {
		select {
		case <-aborted:
			hand.Return()
			return ErrTransferAborted
		default:
		}
		b.transferFailed(ac, own, held, hand)
		return err
	}
	cancel()

	ac.cancelHold()
	ac.StopBridge()
	if b.Registry != nil {
		b.Registry.Remove(ac)
	}
	if req.OnAnswered != nil {
		req.OnAnswered()
	}
	go b.releaseTransferor(own)

	defer hand.Finish()
	defer target.Close()
	return b.joinLegs(ac.SessionID, held, heldExt, target, targetExt, ac.Trunk, req.MOHDir)
}

// transferFailed undoes a transfer whose target did not answer.
func (b *BridgePair) transferFailed(ac *ActiveCall, own, held Leg, hand *Handoff) {
	switch {
	case legGone(held):
		ac.cancelHold()
		endLeg(own, b.Log)
		hand.Finish()
	case legGone(own):
		// Nobody is left to give the caller back to.
		ac.cancelHold()
		ac.StopBridge()
		playBusyOnLeg(held, b.TonesProfile())
		endLeg(held, b.Log)
		hand.Finish()
	default:
		ac.restoreAfterTransfer()
		hand.Return()
	}
}

// Merge joins the remote parties of two calls of the same transferor, releasing
// the transferor from both (attended transfer). It blocks until the joined call
// is over.
func (b *BridgePair) Merge(first *ActiveCall, firstByCaller bool, second *ActiveCall, secondByCaller bool, mohDir string, onJoined func()) error {
	h1, ok := first.TakeOver()
	if !ok {
		return ErrCallGone
	}
	return b.MergeHeld(first, firstByCaller, h1, second, secondByCaller, mohDir, onJoined)
}

// MergeHeld is Merge for a first call that was already taken over.
func (b *BridgePair) MergeHeld(first *ActiveCall, firstByCaller bool, h1 *Handoff, second *ActiveCall, secondByCaller bool, mohDir string, onJoined func()) error {
	h2, ok := second.TakeOver()
	if !ok {
		h1.Return()
		return ErrCallGone
	}
	defer h1.Finish()
	defer h2.Finish()

	own1, _ := first.side(firstByCaller)
	own2, _ := second.side(secondByCaller)
	held, heldExt := first.side(!firstByCaller)
	target, targetExt := second.side(!secondByCaller)

	for _, ac := range []*ActiveCall{first, second} {
		ac.waitHoldSettled(3 * time.Second)
		ac.cancelHold()
		ac.StopBridge()
		if b.Registry != nil {
			b.Registry.Remove(ac)
		}
	}
	if b.Calls != nil {
		b.Calls.Release(second.SessionID) // the joined call needs only one slot
	}
	if onJoined != nil {
		onJoined()
	}
	go b.releaseTransferor(own1)
	go b.releaseTransferor(own2)
	trunk := first.Trunk
	if trunk == "" {
		trunk = second.Trunk
	}
	return b.joinLegs(first.SessionID, held, heldExt, target, targetExt, trunk, mohDir)
}

func (b *BridgePair) releaseTransferor(own Leg) {
	if own == nil {
		return
	}
	select {
	case <-legDone(own):
	case <-time.After(transferorByeDelay):
		endLeg(own, b.Log)
	}
}

// joinLegs bridges two answered legs as a call of its own and supervises it.
func (b *BridgePair) joinLegs(sessionID string, a Leg, extA string, c Leg, extC, trunk, mohDir string) error {
	if legGone(a) || legGone(c) {
		endLeg(a, b.Log)
		endLeg(c, b.Log)
		return ErrCallGone
	}
	ac := &ActiveCall{SessionID: sessionID, CallerExt: extA, CalleeExt: extC, Trunk: trunk, Since: time.Now(), In: a, Out: c}
	hc := newHoldController(b, context.Background(), ac, mohDir, a, c)
	setOnMediaUpdate(a, hc.onInboundMediaUpdate)
	setOnMediaUpdate(c, hc.onOutboundMediaUpdate)

	// A leg that was put on hold for the transfer has to be opened again.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	hc.unholdLegIfNeeded(ctx, a, "first")
	hc.unholdLegIfNeeded(ctx, c, "second")
	cancel()
	return b.runCall(context.Background(), ac, hc)
}

// Park takes the other party out of the call and leaves it waiting with music.
// The call slot is kept until the parked party is retrieved or hangs up.
func (b *BridgePair) Park(lot *ParkLot, slot string, ac *ActiveCall, byCaller bool, mohDir string) error {
	if lot.Has(slot) {
		return fmt.Errorf("park slot %s is in use", slot)
	}
	hand, ok := ac.TakeOver()
	if !ok {
		return ErrCallGone
	}
	own, ownExt := ac.side(byCaller)
	held, heldExt := ac.side(!byCaller)

	ac.HoldRemoteWithMOH(context.Background(), ownExt, mohDir, b.Log)
	pc := &ParkedCall{Slot: slot, Held: held, HeldExt: heldExt, SessionID: ac.SessionID, Trunk: ac.Trunk, onEnd: hand.Finish}
	pc.moh = &MOHSession{cancel: ac.cancelHold}
	setOnMediaUpdate(held, nil)
	ac.setParked(true)
	if b.Registry != nil {
		b.Registry.Remove(ac)
	}
	if err := lot.Park(pc); err != nil {
		ac.setParked(false)
		if b.Registry != nil {
			b.Registry.Register(ac)
		}
		ac.restoreAfterTransfer()
		hand.Return()
		return err
	}
	if b.Calls != nil {
		b.Calls.Reassign(ac.SessionID, heldExt, "")
	}
	go endLeg(own, b.Log)
	return nil
}

// BridgeParked connects an answered retriever with a parked party and blocks
// until that call is over.
func (b *BridgePair) BridgeParked(retriever Leg, retrieverExt string, pc *ParkedCall, mohDir string) error {
	if pc == nil {
		return errors.New("no parked call")
	}
	pc.stopMOH()
	defer pc.finish()
	return b.joinLegs(pc.SessionID, retriever, retrieverExt, pc.Held, pc.HeldExt, pc.Trunk, mohDir)
}

// playBusyOnLeg plays busy tone on an answered leg for the configured time.
func playBusyOnLeg(l Leg, profile tones.Profile) {
	if legGone(l) {
		return
	}
	startSessionMediaRTP(l)
	playToneOnSession(dialogContext(l), l, profile.Busy, busyDuration(profile))
}
