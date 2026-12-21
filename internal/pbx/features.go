package pbx

import (
	"context"
	"strings"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/router"
)

// handleFeature runs the star codes from [features] in config.toml (REQ-PBX-3).
func (s *Server) handleFeature(ctx context.Context, in *diago.DialogServerSession, c caller, route router.Route) {
	switch route.Kind {
	case router.KindRedial:
		last, err := s.store.GetLastDialed(c.number)
		s.redial(ctx, in, c, last, err, "No Redial Number")
	case router.KindCallReturn:
		last, err := s.store.GetLastCaller(c.number)
		s.redial(ctx, in, c, last, err, "No Caller To Return")
	case router.KindTransfer:
		s.handleTransfer(in, c.number)
	case router.KindPark:
		s.handlePark(in, c.number)
	case router.KindParkRetrieve:
		s.handleParkRetrieve(ctx, in, c, route.Target)
	case router.KindDNDActivate:
		s.handleDND(in, c.number, true)
	case router.KindDNDDeactivate:
		s.handleDND(in, c.number, false)
	case router.KindForwardAlways, router.KindForwardBusy, router.KindForwardNoAnswer, router.KindForwardOffline, router.KindForwardCancel:
		s.handleForward(ctx, in, c.number, route)
	case router.KindVoicemail:
		if s.answer(ctx, in) == nil {
			mailbox := route.Target
			if mailbox == "" {
				mailbox = c.number
			}
			_ = s.openMailbox(ctx, in, mailbox, s.opensWithoutPIN(c.number, mailbox))
		}
	case router.KindVoicemailLeave:
		_ = s.placeCall(ctx, in, c, in.ToUser(), route)
	}
}

func (s *Server) redial(ctx context.Context, in *diago.DialogServerSession, c caller, number string, err error, none string) {
	if err != nil || number == "" {
		_ = in.Respond(sip.StatusNotFound, none, nil)
		return
	}
	route, _ := s.routeCall(number)
	_ = s.placeCall(ctx, in, c, number, route)
}

// confirm answers and ends a star-code call that has done its job.
func (s *Server) confirm(in *diago.DialogServerSession) {
	_ = in.Trying()
	if err := call.AnswerSession(in); err != nil {
		s.log.Debug("feature code answer failed", "from", in.FromUser(), "error", err)
		return
	}
	call.EndLeg(in, s.log)
}

// transferDialWindow is how long after the transfer code the target may be dialled.
// Then the held party is given back, instead of hearing music forever.
const transferDialWindow = 60 * time.Second

// handleTransfer arms a transfer: the other party hears music and the next number
// dialled by the same extension is the target (REQ-XFER-3).
func (s *Server) handleTransfer(in *diago.DialogServerSession, from string) {
	ac := s.registry.FindForFeature(from)
	if ac == nil {
		_ = in.Respond(sip.StatusTemporarilyUnavailable, "No Active Call", nil)
		return
	}
	ac.HoldRemoteWithMOH(context.Background(), from, s.mohDir(), s.log)
	s.registry.SetTransferReady(from)
	time.AfterFunc(transferDialWindow, ac.DisarmTransfer)
	s.confirm(in)
}

// handlePark moves the other party into the park slot named after the parking
// extension and releases the parker.
func (s *Server) handlePark(in *diago.DialogServerSession, from string) {
	ac := s.registry.FindForFeature(from)
	if ac == nil {
		_ = in.Respond(sip.StatusTemporarilyUnavailable, "No Active Call", nil)
		return
	}
	if err := s.bridge.Park(s.park, from, ac, ac.CallerExt == from, s.mohDir()); err != nil {
		s.log.Info("park refused", "by", from, "error", err)
		_ = in.Respond(sip.StatusBusyHere, "Park Slot In Use", nil)
		return
	}
	s.log.Info("call parked", "slot", from, "by", from)
	s.confirm(in)
}

// inCallDigits acts on a feature code keyed by an extension during a bridged call:
// *85 (the configured code) parks the call in that extension's slot, as dialling *85 on
// a second line would, and *68 starts or stops recording it.
func (s *Server) inCallDigits(ac *call.ActiveCall, byCaller bool, digits string) bool {
	codes := s.codes()
	park := codes.Park != "" && strings.HasSuffix(digits, codes.Park)
	record := codes.Record != "" && strings.HasSuffix(digits, codes.Record)
	if !park && !record {
		return false
	}
	ext := ac.CalleeExt
	if byCaller {
		ext = ac.CallerExt
	}
	if _, ok := s.extensions()[ext]; !ok {
		return false // a trunk caller cannot park
	}
	if record {
		go s.toggleRecording(ac, ext)
		return true
	}
	// Parking stops the bridge that reported the digits: not on its goroutine.
	go func() {
		if err := s.bridge.Park(s.park, ext, ac, byCaller, s.mohDir()); err != nil {
			s.log.Info("park refused", "by", ext, "keyed", "in-call", "error", err)
			return
		}
		s.log.Info("call parked", "slot", ext, "by", ext, "keyed", "in-call")
	}()
	return true
}

func (s *Server) handleParkRetrieve(ctx context.Context, in *diago.DialogServerSession, c caller, slot string) {
	_ = in.Trying()
	if slot == "" {
		if err := call.AnswerSession(in); err != nil {
			s.log.Debug("park retrieve answer failed", "from", c.number, "error", err)
			return
		}
		slot, _ = call.PromptAndReadDigits(ctx, in, s.soundPath(s.config().Sounds.Extension), 20*time.Second, s.log)
	}
	// The parked party keeps its call slot, so only the retriever's own limit counts.
	if !s.park.Has(slot) || s.calls.ExtensionBusy(c.number, s.extensions()) {
		call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
		return
	}
	if err := call.AnswerSession(in); err != nil {
		s.log.Debug("park retrieve answer failed", "from", c.number, "error", err)
		return
	}
	pc := s.park.Retrieve(slot)
	if pc == nil { // someone else was faster
		call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
		return
	}
	s.log.Info("call retrieved", "slot", slot, "by", c.number)
	if err := s.bridge.BridgeParked(in, c.number, pc, s.mohDir()); err != nil {
		s.log.Warn("park retrieve failed", "slot", slot, "by", c.number, "error", err)
	}
}
