package pbx

import (
	"context"
	"errors"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/conference"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/guard"
	"github.com/sappsys/VoIP_Server/internal/hunt"
	"github.com/sappsys/VoIP_Server/internal/router"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/trunk"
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
	s.calling.Add(1)
	defer s.calling.Done()
	ctx := in.Context()
	dial := in.ToUser()
	c := s.identify(ctx, in)
	if source := in.InviteRequest.Source(); c.trunk == nil && s.reg.Refused(c.number, source) {
		s.guard.Fail(guard.Phone, source, c.number)
		_ = in.Respond(sip.StatusForbidden, "Forbidden", nil)
		return
	}
	s.log.Debug("invite received", "from", c.number, "to", dial, "extension", c.ext, "trusted", c.trusted, "trunk", c.trunk != nil)
	if c.trunk != nil {
		dup, done := s.forks.duplicate(forkKey(c.trunk.ID, in), time.Now())
		if dup {
			// The provider delivered this call twice; the first copy is already ringing.
			s.log.Info("duplicate trunk call refused", "from", c.number, "to", dial, "trunk", c.trunk.Name, "call_id", in.ID)
			_ = in.Respond(sip.StatusLoopDetected, "Loop Detected", nil)
			return
		}
		defer done()
	}
	var cl *callLog
	if c.ext || c.trunk != nil { // strangers are refused and logged by authorize
		cl = s.startCallLog(in, c.number, dial)
		defer cl.end()
	}

	if e := s.extensions()[c.number]; c.trunk == nil && e != nil && !e.Enabled {
		s.logFailed(in, c, dial, store.ResultRefused)
		_ = in.Respond(sip.StatusForbidden, "Extension Disabled", nil)
		return
	}
	if c.trunk != nil && s.inboundTrunk(ctx, in, c, dial) {
		cl.setRoute("inbound-trunk", true)
		return
	}

	route, emergency := s.routeCall(dial)
	cl.setRoute(route.Kind.String(), ringsPhone(route.Kind))
	if !s.authorize(in, &c, route) {
		return
	}
	if isFeature(route.Kind) {
		s.handleFeature(ctx, in, c, route)
		return
	}
	if c.trusted && transferable(route.Kind) && !emergency {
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

// routeCall routes a number dialled on a phone. Emergency numbers need no trunk
// prefix; an extension that has the same number (112) keeps it.
func (s *Server) routeCall(dial string) (route router.Route, emergency bool) {
	route = router.RouteDial(dial, s.codes())
	if !slices.Contains(s.config().Security.EmergencyNumbers, dial) || s.extensions()[dial] != nil {
		return route, false
	}
	trunks := s.config().EnabledTrunks()
	if len(trunks) == 0 {
		return route, false
	}
	down := map[int]bool{}
	for _, t := range s.trunk.Status() {
		down[t.ID] = t.State == trunk.StateUnreachable || t.State == trunk.StateRegisterFailed
	}
	o, err := s.store.Options()
	if err != nil {
		s.log.Warn("emergency call: preferred trunk unknown", "error", err)
	}
	use := emergencyTrunk(trunks, o.EmergencyTrunk, down)
	s.log.Info("emergency call", "to", dial, "trunk", use.Name, "preferred", use.ID == o.EmergencyTrunk)
	return router.Route{Kind: router.KindTrunk, Prefix: use.Prefix, Rest: dial, Target: dial}, true
}

// emergencyTrunk picks from the enabled trunks: the preferred one, else the first,
// that is not down. If all are down the call is tried anyway, in the same order.
func emergencyTrunk(trunks []config.TrunkConfig, preferred int, down map[int]bool) config.TrunkConfig {
	order := slices.Clone(trunks)
	slices.SortStableFunc(order, func(a, b config.TrunkConfig) int {
		switch {
		case a.ID == preferred && b.ID != preferred:
			return -1
		case b.ID == preferred && a.ID != preferred:
			return 1
		}
		return 0
	})
	if i := slices.IndexFunc(order, func(t config.TrunkConfig) bool { return !down[t.ID] }); i >= 0 {
		return order[i]
	}
	return order[0]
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
		s.guard.Fail(guard.Phone, in.InviteRequest.Source(), c.number)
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
		router.KindParkRetrieve, router.KindDNDActivate, router.KindDNDDeactivate,
		router.KindVoicemail, router.KindVoicemailLeave, router.KindForwardAlways, router.KindForwardBusy,
		router.KindForwardNoAnswer, router.KindForwardOffline, router.KindForwardCancel:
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
	if route.Kind == router.KindAttendant {
		if a, err := s.store.GetAttendantByNumber(dial); err != nil || a == nil || !a.Enabled {
			route.Kind = router.KindUnknown
		}
	}
	if route.Kind == router.KindUnknown {
		s.log.Debug("wrong number dialed", "from", c.number, "to", dial)
		s.logFailed(in, c, dial, store.ResultWrongNumber)
		if p := s.soundPath(s.config().Sounds.WrongNumber); p != "" {
			s.announce(ctx, in, p)
		} else {
			_ = in.Respond(sip.StatusNotFound, "Not Found", nil)
		}
		return nil
	}
	if dial == c.number { // own number: both legs would be the same party
		s.logFailed(in, c, dial, store.ResultBusy)
		call.AnswerAndPlayBusy(ctx, in, s.toneProfile(), s.log)
		return nil
	}
	if c.ext && !s.mayDial(c.number, route) {
		s.log.Warn("call refused: number not allowed", "from", c.number, "to", dial)
		s.linkLog(in, s.logCall(c.number, dial, c.name, "outbound-trunk", "", route.Prefix))
		s.setResult(in, store.ResultRefused)
		s.announce(ctx, in, s.soundPath("cannot-complete-as-dialed.wav"))
		return nil
	}
	callee := dial
	if route.Kind == router.KindExtension {
		callee = "" // ringExtension takes the slot: a busy extension may forward the call
	}
	if _, err := s.calls.TryAcquire(in.ID, c.number, callee, c.name, s.extensions()); err != nil {
		s.log.Debug("call rejected busy", "from", c.number, "to", dial, "error", err)
		s.logFailed(in, c, dial, store.ResultBusy)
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
	d := delivery{opts: opts, callback: c.number}
	switch route.Kind {
	case router.KindExtension:
		s.linkLog(in, s.recordCall(c.number, dial))
		return s.deliver(ctx, in, dial, d)
	case router.KindHunt, router.KindConference, router.KindAttendant, router.KindVoicemailLeave:
		s.linkLog(in, s.logCall(c.number, dial, c.name, "internal", "", ""))
		return s.deliver(ctx, in, dial, d)
	case router.KindPaging:
		s.linkLog(in, s.logCall(c.number, dial, c.name, "internal", "", ""))
		return s.handlePaging(ctx, in, route.Target, opts)
	case router.KindTrunk:
		if t := s.config().TrunkByPrefix(route.Prefix); t != nil {
			s.linkLog(in, s.logCall(c.number, dial, c.name, "outbound-trunk", t.Name, t.Prefix))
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
	if s.refuseCaller(ctx, in, c, dial) {
		return true
	}
	route, err := s.store.GetTrunkRoute(c.trunk.ID)
	if err != nil || route == nil {
		return false
	}
	target := route.RouteTarget
	switch route.RouteType {
	case "extension", "group", "number":
		if target == "" {
			return false
		}
	case "all":
		target = "all-extensions"
	default:
		return false
	}
	all := route.RouteType == "all"
	fallback := route.NoAnswer
	if route.Closed != "" {
		if tt, err := s.store.Timetable(); err != nil {
			s.log.Warn("opening hours", "error", err)
		} else if open, why := tt.OpenAt(time.Now()); !open {
			if route.Closed == store.ClosedNoAnswer {
				s.log.Info("call outside opening hours", "from", c.number, "trunk", c.trunk.Name, "to", "no answer", "because", why)
				s.linkLog(in, s.logCall(c.number, target, c.name, "inbound-trunk", c.trunk.Name, c.trunk.Prefix))
				s.setResult(in, store.ResultUnanswered)
				_ = s.ringUnanswered(ctx, in)
				return true
			}
			s.log.Info("call outside opening hours", "from", c.number, "trunk", c.trunk.Name, "to", route.Closed, "because", why)
			target, all, fallback = route.Closed, false, ""
		}
	}
	s.linkLog(in, s.logCall(c.number, target, c.name, "inbound-trunk", c.trunk.Name, c.trunk.Prefix))
	callee := target
	if router.RouteDial(target, s.codes()).Kind == router.KindExtension {
		callee = ""
	}
	if _, err := s.calls.TryAcquire(in.ID, "", callee, c.name, s.extensions()); err != nil {
		s.setResult(in, store.ResultBusy)
		call.AnswerAndPlayBusy(ctx, in, s.toneProfile(), s.log)
		return true
	}
	defer s.calls.Release(in.ID)

	opts := s.connectOpts(c.number, target)
	opts.CallerName = c.name
	opts.Headers = call.OutboundHeaders(c.name, c.number, opts.ExternalIP)
	opts.Trunk = c.trunk.Name
	// What an extension has to dial to call back.
	d := delivery{opts: opts, callback: c.trunk.Prefix + c.number, fallback: fallback}

	if all {
		members := s.reg.RegisteredExtensions()
		_ = s.connectGroup(ctx, in, hunt.Group{Members: members, RingTimeout: call.RingTimeout(opts.RingTimeoutSeconds)}, d)
		return true
	}
	_ = s.deliver(ctx, in, target, d)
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

var errNoGroup = errors.New("no such hunt group")

// loadGroup returns a hunt group and its settings.
func (s *Server) loadGroup(number string) (hunt.Group, *store.HuntGroup, error) {
	g, err := s.store.GetHuntGroupByNumber(number)
	if err != nil {
		return hunt.Group{}, nil, err
	}
	if g == nil || !g.Enabled {
		return hunt.Group{}, nil, errNoGroup
	}
	members, err := s.store.HuntMembers(g.ID)
	if err != nil {
		return hunt.Group{}, nil, err
	}
	return hunt.Group{
		Members:     members,
		Strategy:    g.Strategy,
		RingTimeout: time.Duration(g.RingTimeoutSeconds) * time.Second,
	}, g, nil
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

// connectGroup rings a group and bridges the caller with whoever answers.
func (s *Server) connectGroup(ctx context.Context, in *diago.DialogServerSession, g hunt.Group, d delivery) error {
	opts := d.opts
	if len(g.Members) > 0 && len(s.filterDND(g.Members)) == 0 && d.fallback == "" && d.mailbox == "" && d.next == "" {
		return s.ringUnanswered(ctx, in)
	}
	g.Members = s.ringable(g.Members, opts.CallerExt)
	if len(g.Members) == 0 {
		return s.giveUp(ctx, in, d, offline)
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
		return errors.Join(s.giveUp(ctx, in, d, noAnswer), err)
	}
	if err := s.store.SetLastCaller(ext, d.callback); err != nil {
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
func (s *Server) recordCall(callerExt, calleeExt string) int64 {
	if callerExt == "" || calleeExt == "" {
		return 0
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
	return s.logCall(callerExt, calleeExt, name, "internal", "", "")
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
	id         atomic.Int64 // entry in the store's call log, 0 if none
	result     atomic.Value // string: set if the call ended otherwise than answered or not
}

// linkLog connects a call with its entry in the store's call log, which is completed
// when the call ends.
func (s *Server) linkLog(in *diago.DialogServerSession, id int64) {
	if v, ok := s.callLogs.Load(in.ID); ok && id != 0 {
		v.(*callLog).id.Store(id)
	}
}

// logFailed writes a call that ends before it is routed anywhere to the call log,
// so that every call the PBX receives appears there.
func (s *Server) logFailed(in *diago.DialogServerSession, c caller, dial, result string) {
	direction, trunkName, prefix := "internal", "", ""
	if c.trunk != nil {
		direction, trunkName, prefix = "inbound-trunk", c.trunk.Name, c.trunk.Prefix
	}
	s.linkLog(in, s.logCall(c.number, dial, c.name, direction, trunkName, prefix))
	s.setResult(in, result)
}

// setResult records how a call is ending, for the call log.
func (s *Server) setResult(in *diago.DialogServerSession, result string) {
	if v, ok := s.callLogs.Load(in.ID); ok {
		v.(*callLog).result.Store(result)
	}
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
	cl.finish(now)
	attrs = append(attrs, "call_id", cl.in.ID)
	cl.s.log.Info("call ended", attrs...)
}

// finish completes the entry in the store's call log.
func (cl *callLog) finish(now time.Time) {
	id := cl.id.Load()
	if id == 0 {
		return
	}
	result, _ := cl.result.Load().(string)
	since := cl.start
	if at := cl.answeredAt.Load(); at != 0 {
		since = time.Unix(0, at)
		if result == "" {
			result = store.ResultAnswered
		}
	} else if result == "" {
		result = store.ResultUnanswered
		if res := cl.in.Dialog.InviteResponse; !cl.ringing && (res == nil || res.StatusCode < 300) {
			result = store.ResultAnswered // by the PBX itself: conference, page, menu
		}
	}
	seconds := 0
	if result == store.ResultAnswered || result == store.ResultVoicemail {
		seconds = int(now.Sub(since).Round(time.Second) / time.Second)
	}
	if err := cl.s.store.FinishCall(id, result, seconds); err != nil {
		cl.s.log.Warn("call log", "error", err)
	}
}
