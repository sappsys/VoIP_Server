package pbx

import (
	"context"
	"errors"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/conference"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/hunt"
	"github.com/sappsys/VoIP_Server/internal/router"
)

// caller is who sent an INVITE.
type caller struct {
	number string
	name   string
	ext    bool // number is an extension of this PBX
	// trusted is true if the request came from where the extension is registered, or
	// carried its password. From alone proves nothing.
	trusted bool
	trunk   *config.TrunkConfig // set for calls arriving on a trunk
}

// handleInvite is the SIP entry point for calls from extensions and trunks. The
// caller's leg is closed when it returns.
func (s *Server) handleInvite(in *diago.DialogServerSession) {
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("recovered from panic in call handler", "from", in.FromUser(), "to", in.ToUser(),
				"panic", p, "stack", string(debug.Stack()))
			call.EndLeg(in, s.log)
		}
	}()
	ctx := in.Context()
	dial := in.ToUser()
	c := s.identify(ctx, in)
	s.log.Debug("invite received", "from", c.number, "to", dial, "extension", c.ext, "trusted", c.trusted, "trunk", c.trunk != nil)
	var cl *callLog
	if c.ext || c.trunk != nil { // strangers are refused and logged by authorize
		cl = s.startCallLog(in, c.number, dial)
		defer cl.end()
	}

	if e := s.extensions()[c.number]; c.trunk == nil && e != nil && !e.Enabled {
		_ = in.Respond(sip.StatusForbidden, "Extension Disabled", nil)
		return
	}
	if c.trunk != nil && s.inboundTrunk(ctx, in, c, dial) {
		cl.setRoute("inbound-trunk", true)
		return
	}

	route := router.RouteDial(dial, s.codes())
	cl.setRoute(route.Kind.String(), ringsPhone(route.Kind))
	if !s.authorize(in, &c, route) {
		return
	}
	if isFeature(route.Kind) {
		s.handleFeature(ctx, in, c, route)
		return
	}
	if c.trusted && transferable(route.Kind) {
		// The transfer code was dialled before: this number is the target (REQ-XFER-3).
		if ac := s.registry.ArmedBy(c.number); ac != nil {
			s.completeTransfer(ctx, in, c, ac, route)
			return
		}
		// Dialled with a call on hold: hanging up now transfers it (REQ-XFER-2).
		if held := s.registry.HeldBy(c.number); held != nil {
			s.registry.SetConsult(c.number, in)
			if s.config().Features.HangupTransfer() {
				s.consultCall(ctx, in, c, held, dial, route)
				return
			}
		}
	}
	_ = s.placeCall(ctx, in, c, dial, route)
}

func (s *Server) identify(ctx context.Context, in *diago.DialogServerSession) caller {
	c := caller{number: in.FromUser(), name: displayName(in.InviteRequest)}
	source := in.InviteRequest.Source()
	_, c.ext = s.extensions()[c.number]
	if c.ext && s.reg.Trusted(c.number, source) {
		c.trusted = true
		return c
	}
	if t := s.trunk.ForSource(ctx, source); t != nil {
		c.ext, c.trunk = false, t
		// Without this the provider's ACK, BYE and audio go to a private address.
		in.SetAdvertisedAddress(s.trunk.Advertised(t.ID))
	}
	if c.trunk != nil && c.number == "" {
		c.number = "anonymous"
	}
	return c
}

// authorize keeps strangers away from everything that costs money or acts on an
// extension's behalf. A known extension calling from an unknown address is asked
// for its password; it may call other extensions without.
func (s *Server) authorize(in *diago.DialogServerSession, c *caller, route router.Route) bool {
	if !c.ext && c.trunk == nil {
		// Scanners try numbers all day; they must not ring anybody's phone.
		s.log.Warn("call refused: unknown caller", "from", c.number, "to", in.ToUser(), "source", in.InviteRequest.Source())
		_ = in.Respond(sip.StatusForbidden, "Forbidden", nil)
		return false
	}
	if c.trusted || !(isFeature(route.Kind) || route.Kind == router.KindTrunk || route.Kind == router.KindPaging) {
		return true
	}
	if !c.ext {
		s.log.Warn("call refused: not available to trunk callers", "from", c.number, "to", in.ToUser(), "trunk", c.trunk.Name)
		_ = in.Respond(sip.StatusForbidden, "Forbidden", nil)
		return false
	}
	ok, res := s.reg.Authenticate(in.InviteRequest, c.number)
	if ok {
		c.trusted = true
		return true
	}
	if res == nil {
		_ = in.Respond(sip.StatusForbidden, "Forbidden", nil)
		return false
	}
	var headers []sip.Header
	if h := res.GetHeader("WWW-Authenticate"); h != nil {
		headers = append(headers, h)
	}
	_ = in.Respond(res.StatusCode, res.Reason, nil, headers...)
	return false
}

func isFeature(k router.Kind) bool {
	switch k {
	case router.KindRedial, router.KindCallReturn, router.KindTransfer, router.KindPark,
		router.KindParkRetrieve, router.KindDNDActivate, router.KindDNDDeactivate:
		return true
	}
	return false
}

// transferable reports whether a held party can be connected to such a number.
func transferable(k router.Kind) bool {
	return k == router.KindExtension || k == router.KindHunt || k == router.KindTrunk
}

// placeCall connects an authorized caller to a number and returns when the call is
// over. It returns call.ErrCallerGone if the caller hung up while it was ringing.
func (s *Server) placeCall(ctx context.Context, in *diago.DialogServerSession, c caller, dial string, route router.Route) error {
	if route.Kind == router.KindUnknown {
		s.log.Debug("wrong number dialed", "from", c.number, "to", dial)
		if p := s.soundPath(s.config().Sounds.WrongNumber); p != "" {
			s.announce(ctx, in, p)
		} else {
			_ = in.Respond(sip.StatusNotFound, "Not Found", nil)
		}
		return nil
	}
	if dial == c.number { // own number: both legs would be the same party
		call.AnswerAndPlayBusy(ctx, in, s.toneProfile(), s.log)
		return nil
	}
	if _, err := s.calls.TryAcquire(in.ID, c.number, dial, c.name, s.extensions()); err != nil {
		s.log.Debug("call rejected busy", "from", c.number, "to", dial, "error", err)
		call.AnswerAndPlayBusy(ctx, in, s.toneProfile(), s.log)
		return nil
	}
	defer s.calls.Release(in.ID)

	opts := s.connectOpts(c.number, dial)
	opts.CallerName = c.name
	opts.Headers = call.OutboundHeaders(c.name, c.number, opts.ExternalIP)
	if c.trunk != nil {
		opts.Trunk = c.trunk.Name
	}

	if c.ext {
		if err := s.store.SetLastDialed(c.number, dial); err != nil {
			s.log.Warn("record last dialed", "error", err)
		}
	}
	switch route.Kind {
	case router.KindExtension:
		s.recordCall(c.number, dial)
		return s.bridgeToExtension(ctx, in, dial, opts)
	case router.KindHunt:
		s.logCall(c.number, dial, c.name, "internal", "", "")
		return s.handleHunt(ctx, in, dial, opts)
	case router.KindConference:
		s.logCall(c.number, dial, c.name, "internal", "", "")
		return s.handleConference(ctx, in, dial)
	case router.KindPaging:
		s.logCall(c.number, dial, c.name, "internal", "", "")
		return s.handlePaging(ctx, in, route.Target, opts)
	case router.KindTrunk:
		if t := s.config().TrunkByPrefix(route.Prefix); t != nil {
			s.logCall(c.number, dial, c.name, "outbound-trunk", t.Name, t.Prefix)
		}
		return s.trunk.Outbound(ctx, s.inviteDialer(), in, route.Prefix, route.Rest, opts, s.mohDir(), s.bridge)
	}
	return nil
}

func (s *Server) connectOpts(from, to string) call.ConnectOpts {
	exts, cfg := s.extensions(), s.config()
	// Both must allow it: an extension without video_enabled is never offered video.
	a, b := exts[from], exts[to]
	video := a != nil && a.VideoEnabled && b != nil && b.VideoEnabled
	return call.ConnectOpts{
		VideoEnabled:       video,
		ExternalIP:         cfg.ExternalHost(),
		CallerExt:          from,
		CalleeExt:          to,
		DialTimeoutSeconds: cfg.Limits.DialTimeoutSeconds,
		RingTimeoutSeconds: cfg.Limits.RingTimeoutSeconds,
	}
}

// inboundTrunk delivers a trunk call to the configured route. It returns false if
// the trunk has none; the call then follows the dial plan.
func (s *Server) inboundTrunk(ctx context.Context, in *diago.DialogServerSession, c caller, dial string) bool {
	route, err := s.store.GetTrunkRoute(c.trunk.ID)
	if err != nil || route == nil {
		return false
	}
	target := route.RouteTarget
	switch route.RouteType {
	case "extension", "group":
		if target == "" {
			return false
		}
	case "all":
		target = "all-extensions"
	default:
		return false
	}
	s.logCall(c.number, target, c.name, "inbound-trunk", c.trunk.Name, c.trunk.Prefix)
	if _, err := s.calls.TryAcquire(in.ID, "", target, c.name, s.extensions()); err != nil {
		call.AnswerAndPlayBusy(ctx, in, s.toneProfile(), s.log)
		return true
	}
	defer s.calls.Release(in.ID)

	opts := s.connectOpts(c.number, target)
	opts.CallerName = c.name
	opts.Headers = call.OutboundHeaders(c.name, c.number, opts.ExternalIP)
	opts.Trunk = c.trunk.Name
	// What an extension has to dial to call back.
	callback := c.trunk.Prefix + c.number

	switch route.RouteType {
	case "extension":
		if err := s.store.SetLastCaller(target, callback); err != nil {
			s.log.Warn("record last caller", "error", err)
		}
		_ = s.bridgeToExtension(ctx, in, target, opts)
	case "group":
		g, ok := s.huntGroup(in, target)
		if ok {
			_ = s.connectGroup(ctx, in, g, opts, callback)
		}
	case "all":
		members := s.reg.RegisteredExtensions()
		_ = s.connectGroup(ctx, in, hunt.Group{Members: members, RingTimeout: call.RingTimeout(opts.RingTimeoutSeconds)}, opts, callback)
	}
	return true
}

func displayName(req *sip.Request) string {
	if req == nil || req.From() == nil {
		return ""
	}
	return strings.Trim(req.From().DisplayName, `"`)
}

func (s *Server) ringCaller(ctx context.Context, in *diago.DialogServerSession) error {
	if s.testRingCaller != nil {
		return s.testRingCaller(ctx, in)
	}
	return call.RingCaller(ctx, in, s.toneProfile(), s.log)
}

// ringUnanswered is what callers of a do-not-disturb extension get: ringing for the
// usual time, then busy tone.
func (s *Server) ringUnanswered(ctx context.Context, in *diago.DialogServerSession) error {
	ringCtx, cancel := context.WithTimeout(ctx, call.RingTimeout(s.config().Limits.RingTimeoutSeconds))
	defer cancel()
	if err := s.ringCaller(ringCtx, in); ctx.Err() != nil || err != nil {
		return call.ErrCallerGone
	}
	call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
	return nil
}

// announce plays a prompt, or busy tone if it cannot be played, and hangs up.
func (s *Server) announce(ctx context.Context, in *diago.DialogServerSession, prompt string) {
	_ = in.Trying()
	if err := call.PlayPromptToServer(ctx, in, prompt, s.log); err != nil {
		call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
		return
	}
	call.EndLeg(in, s.log)
}

// unavailable tells the caller that the number cannot be reached: announcement if
// configured, then busy tone and hangup (REQ-CALL-2).
func (s *Server) unavailable(ctx context.Context, in *diago.DialogServerSession) {
	_ = in.Trying()
	if p := s.soundPath(s.config().Sounds.Unavailable); p != "" {
		_ = call.PlayPromptToServer(ctx, in, p, s.log)
	}
	if ctx.Err() == nil {
		call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
	}
}

func (s *Server) bridgeToExtension(ctx context.Context, in *diago.DialogServerSession, ext string, opts call.ConnectOpts) error {
	e, ok := s.extensions()[ext]
	if ok && e.Enabled && e.DND {
		return s.ringUnanswered(ctx, in)
	}
	uri, dest, transport, registered := s.reg.DialTarget(ext)
	if !ok || !e.Enabled || !registered {
		s.log.Warn("call to unavailable extension", "from", opts.CallerExt, "to", ext, "exists", ok, "registered", registered)
		s.unavailable(ctx, in)
		return nil
	}
	s.log.Debug("bridge to extension", "from", opts.CallerExt, "to", ext, "contact", uri.String(), "dest", dest)
	opts.CalleeExt = ext
	opts.DialDestination = dest
	opts.DialTransport = transport
	return s.bridge.Connect(ctx, s.inviteDialer(), in, uri, opts, s.mohDir())
}

var errNoGroup = errors.New("no such hunt group")

func (s *Server) loadGroup(number string) (hunt.Group, error) {
	g, err := s.store.GetHuntGroupByNumber(number)
	if err != nil {
		return hunt.Group{}, err
	}
	if g == nil || !g.Enabled {
		return hunt.Group{}, errNoGroup
	}
	members, err := s.store.HuntMembers(g.ID)
	if err != nil {
		return hunt.Group{}, err
	}
	return hunt.Group{
		Members:     members,
		Strategy:    g.Strategy,
		RingTimeout: time.Duration(g.RingTimeoutSeconds) * time.Second,
	}, nil
}

func (s *Server) huntGroup(in *diago.DialogServerSession, number string) (hunt.Group, bool) {
	g, err := s.loadGroup(number)
	switch {
	case errors.Is(err, errNoGroup):
		_ = in.Respond(sip.StatusNotFound, "Not Found", nil)
	case err != nil:
		s.log.Error("load hunt group", "number", number, "error", err)
		_ = in.Respond(sip.StatusInternalServerError, "Error", nil)
	}
	return g, err == nil
}

// ringable drops the members that cannot take a call now.
func (s *Server) ringable(members []string, caller string) []string {
	exts := s.extensions()
	var out []string
	for _, m := range s.filterDND(members) {
		e, ok := exts[m]
		if !ok || !e.Enabled || m == caller || !s.reg.IsRegistered(m) || s.calls.ExtensionBusy(m, exts) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func (s *Server) handleHunt(ctx context.Context, in *diago.DialogServerSession, number string, opts call.ConnectOpts) error {
	g, ok := s.huntGroup(in, number)
	if !ok {
		return nil
	}
	return s.connectGroup(ctx, in, g, opts, opts.CallerExt)
}

// connectGroup rings a group and bridges the caller with whoever answers. callback
// is remembered as the member's last caller.
func (s *Server) connectGroup(ctx context.Context, in *diago.DialogServerSession, g hunt.Group, opts call.ConnectOpts, callback string) error {
	if len(g.Members) > 0 && len(s.filterDND(g.Members)) == 0 {
		return s.ringUnanswered(ctx, in)
	}
	g.Members = s.ringable(g.Members, opts.CallerExt)
	if len(g.Members) == 0 {
		s.unavailable(ctx, in)
		return nil
	}
	_ = in.Trying()
	ring := call.NewRinger(ctx, in, s.toneProfile(), s.log)
	ring.Start()
	leg, ext, err := s.hunt.Dial(ctx, s.inviteDialer(), g, opts, nil)
	ring.Stop()
	if err != nil {
		if ctx.Err() != nil {
			return call.ErrCallerGone
		}
		call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
		return err
	}
	if err := s.store.SetLastCaller(ext, callback); err != nil {
		s.log.Warn("record last caller", "error", err)
	}
	opts.CalleeExt = ext
	return s.bridge.Join(ctx, in, leg, opts, s.mohDir())
}

func (s *Server) handleConference(ctx context.Context, in *diago.DialogServerSession, number string) error {
	c, err := s.store.GetConferenceByNumber(number)
	if err != nil || c == nil || !c.Enabled {
		s.log.Info("conference not found", "number", number, "from", in.FromUser())
		_ = in.Respond(sip.StatusNotFound, "Not Found", nil)
		return err
	}
	sounds := s.config().Sounds
	joinOpts := conference.JoinOptions{
		MOHDir:       s.mohDir(),
		PINPrompt:    s.soundPath(sounds.ConfPIN),
		PINBadPrompt: s.soundPath(sounds.ConfPINBad),
	}
	if err := s.conf.HandleJoin(ctx, in, c, joinOpts); err != nil {
		s.log.Warn("conference join failed", "number", number, "from", in.FromUser(), "error", err)
		return err
	}
	return nil
}

func (s *Server) handlePaging(ctx context.Context, in *diago.DialogServerSession, code string, opts call.ConnectOpts) error {
	g, err := s.store.GetPagingByCode(code)
	if err != nil || g == nil || !g.Enabled {
		_ = in.Respond(sip.StatusNotFound, "Not Found", nil)
		return err
	}
	members, err := s.store.PagingMembers(g.ID)
	if err != nil {
		_ = in.Respond(sip.StatusInternalServerError, "Error", nil)
		return err
	}
	if err := s.paging.Page(ctx, s.inviteDialer(), in, g, s.ringable(members, opts.CallerExt), opts); err != nil && ctx.Err() == nil {
		s.log.Warn("page failed", "code", code, "from", opts.CallerExt, "error", err)
		call.PlayBusyThenHangup(ctx, in, s.toneProfile(), s.log)
		return err
	}
	call.EndLeg(in, s.log)
	return nil
}

// recordCall logs a call to an extension and remembers it for call return. It runs
// when the call is placed, so missed calls can be returned too.
func (s *Server) recordCall(callerExt, calleeExt string) {
	if callerExt == "" || calleeExt == "" {
		return
	}
	if err := s.store.SetLastDialed(callerExt, calleeExt); err != nil {
		s.log.Warn("record last dialed", "error", err)
	}
	if err := s.store.SetLastCaller(calleeExt, callerExt); err != nil {
		s.log.Warn("record last caller", "error", err)
	}
	name := ""
	if e, ok := s.extensions()[callerExt]; ok {
		name = e.DisplayName
	}
	s.logCall(callerExt, calleeExt, name, "internal", "", "")
}

// callLog times one call from its INVITE and logs a summary when it is over.
// Its methods do nothing on a nil *callLog.
type callLog struct {
	s       *Server
	in      *diago.DialogServerSession
	from    string
	to      string
	start   time.Time
	route   string
	ringing bool // the route rings a phone, so "answered" means somebody picked up

	answeredAt atomic.Int64 // unix nanos when the callee answered; 0 if never
}

// ringsPhone reports whether a route connects the caller to a phone that can be
// answered, rather than to the PBX itself (conference, feature code).
func ringsPhone(k router.Kind) bool {
	switch k {
	case router.KindExtension, router.KindHunt, router.KindTrunk, router.KindRedial, router.KindCallReturn:
		return true
	}
	return false
}

func (s *Server) startCallLog(in *diago.DialogServerSession, from, to string) *callLog {
	cl := &callLog{s: s, in: in, from: from, to: to, start: time.Now()}
	s.callLogs.Store(in.ID, cl)
	return cl
}

func (cl *callLog) setRoute(route string, ringing bool) {
	if cl != nil {
		cl.route, cl.ringing = route, ringing
	}
}

// bridged records the moment a callee answered and was connected to this caller.
// Only the first answer counts: a transfer re-registers the same caller leg.
func (s *Server) callBridged(ac *call.ActiveCall) {
	if ac == nil || ac.In == nil {
		return
	}
	if v, ok := s.callLogs.Load(ac.In.Id()); ok {
		v.(*callLog).answeredAt.CompareAndSwap(0, time.Now().UnixNano())
	}
}

func (cl *callLog) end() {
	if cl == nil {
		return
	}
	cl.s.callLogs.Delete(cl.in.ID)
	now := time.Now()
	attrs := []any{"from", cl.from, "to", cl.to, "route", cl.route,
		"duration", now.Sub(cl.start).Round(time.Second).String()}
	if at := cl.answeredAt.Load(); at != 0 {
		answered := time.Unix(0, at)
		attrs = append(attrs, "answered", true,
			"ring", answered.Sub(cl.start).Round(100*time.Millisecond).String(),
			"talk", now.Sub(answered).Round(time.Second).String())
	} else if cl.ringing {
		attrs = append(attrs, "answered", false)
	}
	if res := cl.in.Dialog.InviteResponse; res != nil && res.StatusCode >= 300 {
		attrs = append(attrs, "status", res.StatusCode)
	}
	attrs = append(attrs, "call_id", cl.in.ID)
	cl.s.log.Info("call ended", attrs...)
}
