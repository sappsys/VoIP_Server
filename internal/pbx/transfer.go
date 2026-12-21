package pbx

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/router"
)

// dialError is a transfer target that cannot be called, as a SIP status.
type dialError struct {
	code   int
	reason string
}

func (e *dialError) Error() string { return e.reason }

// statusOf maps a failed dial to the status reported to the transferor.
func statusOf(err error) (int, string) {
	var de *dialError
	var res sipgo.ErrDialogResponse // sipgo returns both forms
	var resPtr *sipgo.ErrDialogResponse
	if errors.As(err, &resPtr) {
		res = *resPtr
	}
	switch {
	case errors.As(err, &de):
		return de.code, de.reason
	case res.Res != nil || errors.As(err, &res) && res.Res != nil:
		return res.Res.StatusCode, res.Res.Reason
	case errors.Is(err, call.ErrCallGone):
		return sip.StatusCallTransactionDoesNotExists, "Call Ended"
	}
	return sip.StatusTemporarilyUnavailable, "Temporarily Unavailable"
}

// dialNumber calls a transfer target on behalf of the held party and returns the
// answered leg and its number.
func (s *Server) dialNumber(ctx context.Context, route router.Route, number, from string, onResponse func(*sip.Response) error) (call.Leg, string, error) {
	opts := s.connectOpts(from, number)
	if e, ok := s.extensions()[from]; ok {
		opts.CallerName = e.DisplayName
	}
	opts.Headers = call.OutboundHeaders(opts.CallerName, from, opts.ExternalIP)
	ctx, cancel := context.WithTimeout(ctx, call.RingTimeout(opts.RingTimeoutSeconds))
	defer cancel()

	var leg *diago.DialogClientSession
	var err error
	if e := s.extensions()[number]; route.Kind == router.KindExtension && e != nil && e.Enabled && e.ForwardAlways != "" {
		if err := s.CheckDestination(e.ForwardAlways, e); err == nil {
			number = e.ForwardAlways
			route = router.RouteDial(number, s.codes())
		}
	}
	switch route.Kind {
	case router.KindExtension:
		e, ok := s.extensions()[number]
		switch {
		case !ok:
			return nil, "", &dialError{sip.StatusNotFound, "Not Found"}
		case number == from, s.calls.ExtensionBusy(number, s.extensions()):
			return nil, "", &dialError{sip.StatusBusyHere, "Busy Here"}
		case !e.Enabled, e.DND, !s.reg.IsRegistered(number):
			return nil, "", &dialError{sip.StatusTemporarilyUnavailable, "Temporarily Unavailable"}
		}
		if err := s.store.SetLastCaller(number, from); err != nil {
			s.log.Warn("record last caller", "error", err)
		}
		leg, err = call.InviteExtension(ctx, s.inviteDialer(), s.reg, number, opts,
			diago.InviteOptions{Headers: opts.Headers, OnResponse: onResponse}, nil)
	case router.KindHunt:
		g, _, gerr := s.loadGroup(number)
		if gerr != nil {
			return nil, "", &dialError{sip.StatusNotFound, "Not Found"}
		}
		if g.Members = s.ringable(g.Members, from); len(g.Members) == 0 {
			return nil, "", &dialError{sip.StatusTemporarilyUnavailable, "Temporarily Unavailable"}
		}
		leg, number, err = s.hunt.Dial(ctx, s.inviteDialer(), g, opts, onResponse)
	case router.KindTrunk:
		leg, err = s.trunk.Dial(ctx, s.inviteDialer(), route.Prefix, route.Rest, opts, onResponse)
	default:
		return nil, "", &dialError{sip.StatusNotFound, "Not Found"}
	}
	if err != nil {
		return nil, "", err
	}
	return leg, number, nil
}

// transferRequest describes moving the party that ext talks to in ac to a number.
func (s *Server) transferRequest(ac *call.ActiveCall, ext string, byCaller bool, route router.Route, number string, onResponse func(*sip.Response) error) call.TransferRequest {
	heldExt := ac.CallerExt
	if byCaller {
		heldExt = ac.CalleeExt
	}
	return call.TransferRequest{
		Call:     ac,
		ByCaller: byCaller,
		MOHDir:   s.mohDir(),
		Dial: func(ctx context.Context) (call.Leg, string, error) {
			if number == ext {
				return nil, "", &dialError{sip.StatusBusyHere, "Busy Here"}
			}
			if !s.mayDial(ext, route) {
				s.log.Warn("transfer refused: number not allowed", "from", ext, "to", number)
				return nil, "", &dialError{sip.StatusForbidden, "Forbidden"}
			}
			s.logCall(heldExt, number, "", "transfer", "", "")
			return s.dialNumber(ctx, route, number, heldExt, onResponse)
		},
	}
}

func (s *Server) logTransfer(from, target string, err error) {
	if err != nil {
		s.log.Info("transfer not completed", "from", from, "target", target, "error", err)
		return
	}
	s.log.Info("transferred call ended", "from", from, "target", target)
}

// handleRefer is the transfer key of a phone (REQ-XFER-2), blind or, with a
// Replaces parameter, joining two calls the phone has with the PBX.
func (s *Server) handleRefer(r *diago.ReferRequest) {
	notify := func(code int, reason string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.Notify(ctx, code, reason); err != nil {
			s.log.Debug("transfer notify", "status", code, "error", err)
		}
	}
	ac, byCaller := s.registry.ByLeg(r.Dialog)
	if ac == nil {
		notify(sip.StatusCallTransactionDoesNotExists, "No Such Call")
		return
	}
	from := ac.CalleeExt
	if byCaller {
		from = ac.CallerExt
	}
	target := r.ReferTo.User
	route := router.RouteDial(target, s.codes())
	s.log.Info("transfer requested", "from", from, "target", target)

	// Only extensions may transfer; a trunk could otherwise call out at our expense.
	_, known := s.extensions()[from]
	if !known || (route.Kind == router.KindTrunk && !s.reg.Trusted(from, r.Request.Source())) {
		s.log.Warn("transfer refused", "from", from, "target", target, "source", r.Request.Source())
		notify(sip.StatusForbidden, "Forbidden")
		return
	}

	if callID := replacesCallID(r.ReferTo); callID != "" {
		if second, secondByCaller := s.registry.ByCallID(callID); second != nil && second != ac && second.Has(from) {
			err := s.bridge.Merge(ac, byCaller, second, secondByCaller, s.mohDir(), func() { go notify(sip.StatusOK, "OK") })
			if err != nil {
				notify(statusOf(err))
			}
			s.logTransfer(from, target, err)
			return
		}
		// The other call is still ringing: ring the target for the held party instead.
	}

	notify(sip.StatusTrying, "Trying")
	answered := false
	req := s.transferRequest(ac, from, byCaller, route, target, nil)
	req.OnAnswered = func() {
		answered = true
		go notify(sip.StatusOK, "OK")
	}
	err := s.bridge.Transfer(req)
	if err != nil && !answered {
		notify(statusOf(err))
	}
	s.logTransfer(from, target, err)
}

// replacesCallID extracts the Call-ID from the Replaces header embedded in a
// Refer-To URI (RFC 3891).
func replacesCallID(uri sip.Uri) string {
	for _, h := range uri.Headers {
		if !strings.EqualFold(h.K, "Replaces") {
			continue
		}
		v := h.V
		if dec, err := url.PathUnescape(v); err == nil {
			v = dec
		}
		id, _, _ := strings.Cut(v, ";")
		return strings.TrimSpace(id)
	}
	return ""
}

// completeTransfer handles the number dialled after the transfer code. The
// transferor hears the target ring and may hang up without waiting.
func (s *Server) completeTransfer(ctx context.Context, in *diago.DialogServerSession, c caller, ac *call.ActiveCall, route router.Route) {
	target := in.ToUser()
	_ = in.Trying()
	ring := call.NewRinger(ctx, in, s.toneProfile(), s.log)
	defer ring.Stop()
	answered := false
	req := s.transferRequest(ac, c.number, ac.CallerExt == c.number, route, target, ring.OnResponse)
	req.OnAnswered = func() {
		answered = true
		ring.Stop()
		go s.confirm(in)
	}
	err := s.bridge.Transfer(req)
	s.logTransfer(c.number, target, err)
	if err != nil && !answered {
		ring.Stop()
		if ctx.Err() == nil {
			call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
		}
	}
}

// consultCall places a call while the caller has another one on hold, and turns it
// into a transfer if the caller hangs up (REQ-XFER-2). Phones differ in what that
// means: some end only the new call while it rings, others end both.
func (s *Server) consultCall(ctx context.Context, in *diago.DialogServerSession, c caller, held *call.ActiveCall, dial string, route router.Route) {
	byCaller := held.CallerExt == c.number
	req := s.transferRequest(held, c.number, byCaller, route, dial, nil)

	held.OnHolderGone(func() {
		hand, ok := held.TakeOver()
		if !ok {
			return
		}
		go s.holderHungUp(in, c.number, held, hand, req, dial)
	})
	err := s.placeCall(ctx, in, c, dial, route)
	held.OnHolderGone(nil)

	if !errors.Is(err, call.ErrCallerGone) || s.registry.HeldBy(c.number) != held {
		return
	}
	// Hung up while the target was ringing. Taking the held call back cancels.
	abort := make(chan struct{})
	over := make(chan struct{})
	req.Abort = abort
	go func() {
		defer close(over)
		s.log.Info("transfer by hangup", "from", c.number, "target", dial)
		s.logTransfer(c.number, dial, s.bridge.Transfer(req))
	}()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-over:
			return
		case <-ticker.C:
		}
		if active, holder := held.HoldSnapshot(); !active || holder != c.number {
			close(abort)
			<-over
			return
		}
	}
}

// holderHungUp decides what becomes of a held party whose holder hung up during a
// consultation call: it is joined with the consulted party, or, if that one had not
// answered yet, rings it.
func (s *Server) holderHungUp(consult *diago.DialogServerSession, from string, held *call.ActiveCall, hand *call.Handoff, req call.TransferRequest, dial string) {
	s.log.Info("transfer by hangup", "from", from, "target", dial)
	heldLeg := held.Out
	if !req.ByCaller {
		heldLeg = held.In
	}
	for {
		if second, _ := s.registry.ByLeg(consult); second != nil {
			s.logTransfer(from, dial, s.bridge.MergeHeld(held, req.ByCaller, hand, second, true, s.mohDir(), nil))
			return
		}
		select {
		case <-heldLeg.Context().Done():
			hand.Return() // everyone is gone; the supervisor cleans up
			return
		case <-consult.Context().Done():
			s.calls.Release(consult.ID)
			s.logTransfer(from, dial, s.bridge.TransferHeld(req, hand))
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}
