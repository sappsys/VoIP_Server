package pbx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/dialrules"
	"github.com/sappsys/VoIP_Server/internal/router"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// delivery is a caller on the way to whoever takes the call. Forwarding, menus,
// opening hours and unanswered calls pass it from one number to the next.
type delivery struct {
	opts     call.ConnectOpts // who is calling
	callback string           // what the called extension dials to return the call
	next     string           // number that is tried before the mailbox
	mailbox  string           // takes a message if nobody answers
	fallback string           // number that gets the call if nobody answers
	via      []string         // numbers tried so far
}

// reason is why a number did not take a call.
type reason int

const (
	noAnswer reason = iota
	busy
	offline
)

func (r reason) String() string {
	return [...]string{"no answer", "busy", "offline"}[r]
}

// maxHops ends a call that is passed around in circles.
const maxHops = 10

// deliver connects the caller to any number of the dial plan. Where the number comes
// from the administrator or a forwarding extension, permissions were checked before.
func (s *Server) deliver(ctx context.Context, in *diago.DialogServerSession, number string, d delivery) error {
	if ctx.Err() != nil {
		return call.ErrCallerGone
	}
	if slices.Contains(d.via, number) || len(d.via) >= maxHops {
		s.log.Warn("call goes round in circles", "from", d.opts.CallerExt, "via", d.via, "to", number)
		d.next, d.fallback = "", ""
		return s.giveUp(ctx, in, d, busy)
	}
	d.via = append(slices.Clone(d.via), number)
	route := router.RouteDial(number, s.codes())
	switch route.Kind {
	case router.KindExtension:
		return s.ringExtension(ctx, in, number, d)
	case router.KindHunt:
		return s.ringHunt(ctx, in, number, d)
	case router.KindConference:
		return s.handleConference(ctx, in, number)
	case router.KindTrunk:
		return s.callOut(ctx, in, route, d)
	case router.KindAttendant:
		a, err := s.store.GetAttendantByNumber(number)
		if err == nil && a != nil && a.Enabled {
			return s.runAttendant(ctx, in, *a, d)
		}
	case router.KindVoicemailLeave:
		if s.hasMailbox(route.Target) {
			return s.takeMessage(ctx, in, route.Target, d, offline)
		}
	}
	s.log.Warn("call cannot be delivered", "from", d.opts.CallerExt, "to", number)
	return s.giveUp(ctx, in, d, offline)
}

// giveUp is what happens to a caller nobody has answered.
func (s *Server) giveUp(ctx context.Context, in *diago.DialogServerSession, d delivery, why reason) error {
	switch {
	case ctx.Err() != nil:
		return call.ErrCallerGone
	case d.next != "":
		number := d.next
		d.next = ""
		return s.deliver(ctx, in, number, d)
	case d.mailbox != "":
		return s.takeMessage(ctx, in, d.mailbox, d, why)
	case d.fallback != "":
		number := d.fallback
		d.fallback = ""
		return s.deliver(ctx, in, number, d)
	case why == offline:
		s.unavailable(ctx, in)
	default:
		_ = in.Trying()
		call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
	}
	return nil
}

// ringExtension rings the phone of an extension, or follows its forwarding.
func (s *Server) ringExtension(ctx context.Context, in *diago.DialogServerSession, ext string, d delivery) error {
	exts := s.extensions()
	e := exts[ext]
	if e == nil || !e.Enabled {
		s.log.Warn("call to unavailable extension", "from", d.opts.CallerExt, "to", ext, "exists", e != nil)
		return s.giveUp(ctx, in, d, offline)
	}
	if err := s.store.SetLastCaller(ext, d.callback); err != nil {
		s.log.Warn("record last caller", "error", err)
	}
	if ext == d.opts.CallerExt { // forwarded back to the caller
		return s.giveUp(ctx, in, d, busy)
	}
	if e.Voicemail && d.mailbox == "" {
		d.mailbox = ext
	}
	if e.ForwardAlways != "" {
		return s.forward(ctx, in, e, e.ForwardAlways, d, "always")
	}
	if e.DND {
		switch {
		case e.ForwardBusy != "":
			return s.forward(ctx, in, e, e.ForwardBusy, d, "do not disturb")
		case d.mailbox != "" || d.fallback != "":
			return s.giveUp(ctx, in, d, busy)
		}
		return s.ringUnanswered(ctx, in)
	}
	if err := s.calls.SetCallee(in.ID, ext, exts); err != nil {
		return s.notReached(ctx, in, e, d, busy)
	}
	uri, dest, transport, registered := s.reg.DialTarget(ext)
	if !registered {
		s.log.Warn("call to unavailable extension", "from", d.opts.CallerExt, "to", ext, "exists", true, "registered", false)
		return s.notReached(ctx, in, e, d, offline)
	}
	s.log.Debug("bridge to extension", "from", d.opts.CallerExt, "to", ext, "contact", uri.String(), "dest", dest)
	opts := d.opts
	opts.CalleeExt, opts.DialDestination, opts.DialTransport = ext, dest, transport
	if from := exts[opts.CallerExt]; from == nil || !from.VideoEnabled || !e.VideoEnabled {
		opts.VideoEnabled = false
	} else {
		opts.VideoEnabled = true
	}
	if e.RingSeconds > 0 {
		opts.RingTimeoutSeconds = e.RingSeconds
	}
	opts.KeepCaller = true
	err := s.bridge.Connect(ctx, s.inviteDialer(), in, uri, opts, s.mohDir())
	var missed *call.NotAnsweredError
	if errors.As(err, &missed) {
		return s.notReached(ctx, in, e, d, reasonOf(missed.Err))
	}
	return err
}

// reasonOf tells a refused call from one that rang without an answer.
func reasonOf(err error) reason {
	var res sipgo.ErrDialogResponse // sipgo returns both forms
	var resPtr *sipgo.ErrDialogResponse
	if errors.As(err, &resPtr) {
		res = *resPtr
	} else if !errors.As(err, &res) {
		return noAnswer
	}
	if res.Res == nil {
		return noAnswer
	}
	switch res.Res.StatusCode {
	case sip.StatusBusyHere, sip.StatusGlobalBusyEverywhere, sip.StatusGlobalDecline:
		return busy
	}
	return noAnswer
}

// notReached forwards a call the extension did not take, if it wants that.
func (s *Server) notReached(ctx context.Context, in *diago.DialogServerSession, e *config.Extension, d delivery, why reason) error {
	number := map[reason]string{noAnswer: e.ForwardNoAnswer, busy: e.ForwardBusy, offline: e.ForwardOffline}[why]
	if number != "" && ctx.Err() == nil {
		return s.forward(ctx, in, e, number, d, why.String())
	}
	return s.giveUp(ctx, in, d, why)
}

// forward passes a call for an extension on to the number the extension has chosen.
func (s *Server) forward(ctx context.Context, in *diago.DialogServerSession, e *config.Extension, number string, d delivery, why string) error {
	if err := s.CheckDestination(number, e); err != nil {
		s.log.Warn("call not forwarded", "extension", e.Extension, "to", number, "error", err)
		return s.giveUp(ctx, in, d, offline)
	}
	s.log.Info("call forwarded", "from", d.opts.CallerExt, "extension", e.Extension, "to", number, "because", why)
	direction, trunkName, prefix := "internal", "", ""
	if route := router.RouteDial(number, s.codes()); route.Kind == router.KindTrunk {
		if t := s.config().TrunkByPrefix(route.Prefix); t != nil {
			direction, trunkName, prefix = "outbound-trunk", t.Name, t.Prefix
		}
	}
	s.logCall(d.opts.CallerExt, number, "forwarded by "+e.Extension, direction, trunkName, prefix)
	return s.deliver(ctx, in, number, d)
}

// callOut sends a caller over a trunk because of a forwarding or a menu.
func (s *Server) callOut(ctx context.Context, in *diago.DialogServerSession, route router.Route, d delivery) error {
	if s.config().TrunkByPrefix(route.Prefix) == nil {
		return s.giveUp(ctx, in, d, offline)
	}
	_ = s.calls.SetCallee(in.ID, route.Target, nil)
	opts := d.opts
	opts.KeepCaller, opts.VideoEnabled = true, false
	err := s.trunk.Outbound(ctx, s.inviteDialer(), in, route.Prefix, route.Rest, opts, s.mohDir(), s.bridge)
	var missed *call.NotAnsweredError
	if errors.As(err, &missed) {
		return s.giveUp(ctx, in, d, reasonOf(missed.Err))
	}
	return err
}

// ringHunt rings a hunt group.
func (s *Server) ringHunt(ctx context.Context, in *diago.DialogServerSession, number string, d delivery) error {
	g, set, err := s.loadGroup(number)
	if err != nil {
		if !errors.Is(err, errNoGroup) {
			s.log.Error("load hunt group", "number", number, "error", err)
		}
		return s.giveUp(ctx, in, d, offline)
	}
	switch {
	case set.Voicemail && d.mailbox == "":
		d.next, d.mailbox = set.NoAnswer, number
	case set.NoAnswer != "":
		d.fallback = set.NoAnswer
	}
	_ = s.calls.SetCallee(in.ID, number, nil)
	return s.connectGroup(ctx, in, g, d)
}

// CheckDestination reports why calls cannot be sent to a number. e is the extension
// that wants it, or nil for the administrator.
func (s *Server) CheckDestination(number string, e *config.Extension) error {
	if strings.TrimSpace(number) != number || number == "" {
		return errors.New("enter a number")
	}
	route := router.RouteDial(number, s.codes())
	switch route.Kind {
	case router.KindExtension:
		if s.extensions()[number] == nil {
			return fmt.Errorf("there is no extension %s", number)
		}
		if e != nil && e.Extension == number {
			return errors.New("an extension cannot forward to itself")
		}
	case router.KindHunt:
		if g, err := s.store.GetHuntGroupByNumber(number); err != nil || g == nil {
			return fmt.Errorf("there is no hunt group %s", number)
		}
	case router.KindConference:
		if c, err := s.store.GetConferenceByNumber(number); err != nil || c == nil {
			return fmt.Errorf("there is no conference %s", number)
		}
	case router.KindAttendant:
		if a, err := s.store.GetAttendantByNumber(number); err != nil || a == nil {
			return fmt.Errorf("there is no menu %s", number)
		}
	case router.KindVoicemailLeave:
		if !s.hasMailbox(route.Target) {
			return fmt.Errorf("%s has no voicemail", route.Target)
		}
	case router.KindTrunk:
		if s.config().TrunkByPrefix(route.Prefix) == nil {
			return fmt.Errorf("there is no trunk with the prefix %s", route.Prefix)
		}
		if strings.Trim(route.Rest, "+0123456789") != "" {
			return fmt.Errorf("%s is not a telephone number", route.Rest)
		}
		if !dialrules.Allowed(e, route.Rest, s.config().Security) {
			return fmt.Errorf("extension %s may not call %s", e.Extension, route.Rest)
		}
	default:
		return fmt.Errorf("%s is not a number the PBX can call; numbers outside need the trunk's prefix", number)
	}
	return nil
}

// mayDial checks the limits of an extension on outside calls.
func (s *Server) mayDial(ext string, route router.Route) bool {
	return route.Kind != router.KindTrunk || dialrules.Allowed(s.extensions()[ext], route.Rest, s.config().Security)
}

// refuseCaller ends calls from numbers that are blocked. It reports whether it did.
func (s *Server) refuseCaller(ctx context.Context, in *diago.DialogServerSession, c caller, dial string) bool {
	cc := s.config().Security.CountryCode
	withheld := dialrules.Withheld(c.number) || privacyRequested(in.InviteRequest)
	why := ""
	if o, err := s.store.Options(); err == nil && o.BlockWithheld && withheld {
		why = "number withheld"
	}
	if list, err := s.store.ListBlockedCallers(); why == "" && err == nil && !dialrules.Withheld(c.number) {
		if slices.ContainsFunc(list, func(b store.BlockedCaller) bool { return dialrules.Matches(b.Number, c.number, cc) }) {
			why = "number blocked"
		}
	}
	if why == "" {
		return false
	}
	s.log.Info("caller refused", "from", c.number, "trunk", c.trunk.Name, "because", why)
	if _, err := s.store.LogCall(store.CallLogEntry{Caller: c.number, Callee: dial, CallerName: c.name,
		Direction: "inbound-trunk", TrunkName: c.trunk.Name, TrunkPrefix: c.trunk.Prefix, Result: store.ResultBlocked}); err != nil {
		s.log.Warn("call log", "error", err)
	}
	if withheld {
		s.announce(ctx, in, s.soundPath("privacy-unident.wav")) // so that they can call again with it
	} else {
		_ = in.Respond(sip.StatusGlobalDecline, "Decline", nil)
	}
	return true
}

func privacyRequested(req *sip.Request) bool {
	h := req.GetHeader("Privacy")
	if h == nil {
		return false
	}
	for _, v := range strings.FieldsFunc(h.Value(), func(r rune) bool { return r == ';' || r == ',' || r == ' ' }) {
		if strings.EqualFold(v, "id") || strings.EqualFold(v, "user") {
			return true
		}
	}
	return false
}
