package call

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/media/tones"
)

// responseStartsRingback reports SIP responses that should play regional ringback to the caller.
func responseStartsRingback(statusCode int) bool {
	return statusCode == sip.StatusRinging || statusCode == sip.StatusSessionInProgress
}

// BridgePair connects caller (in) to callee (out) with correct ring-then-answer order.
type BridgePair struct {
	Tones    tones.Profile
	Log      *slog.Logger
	Registry *Registry
	Calls    *Manager // when set, its sessions follow hunt answers and transfers
	// InCallDigits, when set, is offered the recent DTMF digits of one side of a
	// bridged call after each key press (byCaller: the caller's side). It returns
	// true if it acted on them, which clears that side's digits. It runs on the
	// bridge's media goroutine: anything that stops the bridge (park, transfer)
	// must be started on another goroutine.
	InCallDigits func(ac *ActiveCall, byCaller bool, digits string) bool
	// OnAnswered, when set, runs when both parties are there but cannot hear each
	// other yet: the place for an announcement. OnEnded runs when the call is over.
	OnAnswered, OnEnded func(ac *ActiveCall)

	tonesMu sync.RWMutex
}

// SetTones changes the tone plan for tones that start from now on.
func (b *BridgePair) SetTones(p tones.Profile) {
	b.tonesMu.Lock()
	b.Tones = p
	b.tonesMu.Unlock()
}

func (b *BridgePair) TonesProfile() tones.Profile {
	if b == nil {
		return tones.DefaultProfile()
	}
	b.tonesMu.RLock()
	defer b.tonesMu.RUnlock()
	if b.Tones.Region != "" {
		return b.Tones
	}
	return tones.DefaultProfile()
}

// ConnectOpts configures a bridged call.
type ConnectOpts struct {
	Headers            []sip.Header
	Username           string
	Password           string
	VideoEnabled       bool
	ExternalIP         string
	CallerExt          string
	CalleeExt          string
	CallerName         string                  // display name in the From header
	FromUser           string                  // From user if it is not CallerExt (trunk account)
	FromHost           string                  // From host if it is not ExternalIP (trunk server)
	Trunk              string                  // name of the trunk the call goes over, for status pages
	DialDestination    string                  // host:port for outbound INVITE (from registration)
	DialTransport      string                  // udp/tcp from registration contact
	Advertise          diago.AdvertisedAddress // where the called side reaches us, if not ExternalIP
	DialTimeoutSeconds int                     // how long a phone may not respond at all (0 = 15s)
	RingTimeoutSeconds int                     // ringback duration before busy (0 = 30s)
	// KeepCaller leaves the caller waiting if the callee does not answer, for the
	// PBX to try something else. Connect then returns a *NotAnsweredError.
	KeepCaller bool
}

// NotAnsweredError is why a callee was not reached.
type NotAnsweredError struct{ Err error }

func (e *NotAnsweredError) Error() string { return "not answered: " + e.Err.Error() }
func (e *NotAnsweredError) Unwrap() error { return e.Err }

// Connect dials the callee, answers the caller, optionally relays video, and
// bridges audio until either leg hangs up. Registers the call in Registry for
// transfer/park star codes.
func (b *BridgePair) Connect(ctx context.Context, dg Dialer, in *diago.DialogServerSession, outURI sip.Uri, opts ConnectOpts, mohDir string) error {
	if b.Log != nil {
		b.Log.Debug("bridge connect", "caller", opts.CallerExt, "callee", opts.CalleeExt, "uri", outURI.String())
	}
	in.Trying()

	hold := &HoldWatcher{Bridge: b, MOHDir: mohDir, In: in, Log: b.Log}
	ring := NewRinger(ctx, in, b.TonesProfile(), b.Log)
	defer ring.Stop()
	dialCtx, dialCancel := context.WithTimeout(ctx, RingTimeout(opts.RingTimeoutSeconds))
	defer dialCancel()

	inviteOpts := diago.InviteOptions{
		Originator: in,
		Headers:    opts.Headers,
		Username:   opts.Username,
		Password:   opts.Password,
		OnResponse: ring.OnResponse,
	}
	video := b.offerVideo(in, opts, &inviteOpts)
	if video != nil {
		defer video.Close()
	}

	out, err := InviteOutLeg(dialCtx, dg, outURI, opts, inviteOpts, hold.OutboundMediaUpdate())
	if err != nil {
		ring.Stop()
		if ctx.Err() != nil {
			return ErrCallerGone
		}
		if b.Log != nil {
			b.Log.Warn("outbound invite failed", "uri", outURI.String(), "dest", opts.DialDestination, "error", err)
		}
		if opts.KeepCaller {
			return &NotAnsweredError{err}
		}
		PlayBusyThenHangup(ctx, in, b.TonesProfile(), b.Log)
		return err
	}
	ring.Stop()
	if video != nil {
		connectVideo(video, in, out, b.Log)
	}
	hold.BindOut(out)
	return b.Join(ctx, in, out, opts, mohDir, hold.Controller())
}

// Join answers the caller and bridges it with an already-answered outbound leg. It
// owns both legs and returns when the call is over.
func (b *BridgePair) Join(ctx context.Context, in *diago.DialogServerSession, out *diago.DialogClientSession, opts ConnectOpts, mohDir string, preHold ...*holdController) error {
	defer out.Close()
	ac := &ActiveCall{
		SessionID: in.ID,
		CallerExt: opts.CallerExt,
		CalleeExt: opts.CalleeExt,
		Trunk:     opts.Trunk,
		Since:     time.Now(),
		In:        in,
		Out:       out,
	}
	var hc *holdController
	if len(preHold) > 0 && preHold[0] != nil {
		hc = preHold[0]
		hc.bind(ac, out)
	} else {
		hc = newHoldController(b, context.Background(), ac, mohDir, in, out)
		setOnMediaUpdate(out, hc.onOutboundMediaUpdate)
	}
	EnsureClientDTMFCodec(out)

	// Answering waits for the caller's ACK. If the callee hangs up meanwhile, the
	// caller has to be told; nothing supervises the call yet.
	answering, answerDone := context.WithCancel(context.Background())
	go func() {
		select {
		case <-legDone(out):
			endLeg(in, b.Log)
		case <-answering.Done():
		}
	}()
	err := AnswerSessionOptions(in, diago.AnswerOptions{
		OnMediaUpdate: hc.onInboundMediaUpdate,
	})
	answerDone()
	if err != nil {
		endLeg(out, b.Log)
		return err
	}

	return b.runCall(ctx, ac, hc)
}

// runCall registers an answered call, bridges its legs and supervises it until it
// is over. Every two-party call runs here: direct, hunt, trunk, transferred and
// retrieved from park. ctx ends the call early; hold media does not depend on it.
func (b *BridgePair) runCall(ctx context.Context, ac *ActiveCall, hc *holdController) error {
	callCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hc.setContext(callCtx)
	ac.holdMu.Lock()
	ac.hc = hc
	ac.holdMu.Unlock()

	if b.Registry != nil {
		b.Registry.Register(ac)
		defer b.Registry.Remove(ac)
	}
	if b.Calls != nil {
		b.Calls.Reassign(ac.SessionID, ac.CallerExt, ac.CalleeExt)
	}

	if b.OnEnded != nil {
		defer b.OnEnded(ac)
	}
	if b.OnAnswered != nil {
		b.OnAnswered(ac)
	}

	stopBridge, stats, err := b.startControllableBridge(ac, ac.In, ac.Out)
	if err != nil {
		if b.Log != nil {
			b.Log.Warn("bridge start failed", "caller", ac.CallerExt, "callee", ac.CalleeExt, "error", err)
		}
		endLeg(ac.In, b.Log)
		endLeg(ac.Out, b.Log)
		return err
	}
	ac.setBridgeStop(stopBridge, stats)
	hc.markBridgeReady()

	go b.watchLiveness(callCtx, ac)
	superviseCall(ctx, ac, b.Log)
	return nil
}

// superviseCall blocks until a leg hangs up, then releases the peer and the media
// (REQ-CALL-4). While the call is taken over (transfer, park) it only waits.
func superviseCall(ctx context.Context, ac *ActiveCall, log *slog.Logger) {
	for {
		select {
		case <-legDone(ac.In):
		case <-legDone(ac.Out):
		case <-ctx.Done():
		case <-ac.owner.takenOver():
		}
		if hook := ac.holderHangupHook(); hook != nil {
			hook()
		}
		h := ac.owner.end()
		if h == nil {
			break
		}
		<-h.done
		if !h.back {
			return
		}
	}
	// Both at once: a dead phone must not delay telling the live one.
	var wg sync.WaitGroup
	for _, l := range []Leg{ac.In, ac.Out} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			endLeg(l, log)
		}()
	}
	ac.cancelHold()
	ac.StopBridge()
	wg.Wait()
}

const (
	livenessInterval = 60 * time.Second
	livenessTimeout  = 10 * time.Second
	livenessFailures = 2
)

// watchLiveness ends a call whose phone has vanished without BYE (power or network
// loss). A leg is only probed while the bridge relays nothing, with in-dialog
// OPTIONS; any response except "no such call" proves the phone is there.
func (b *BridgePair) watchLiveness(ctx context.Context, ac *ActiveCall) {
	ticker := time.NewTicker(livenessInterval)
	defer ticker.Stop()
	var lastIn, lastOut int64
	failures := map[Leg]int{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		fromIn, fromOut := ac.RelayBytesSnapshot()
		for _, s := range []struct {
			leg  Leg
			idle bool
		}{{ac.In, fromIn == lastIn}, {ac.Out, fromOut == lastOut}} {
			if !s.idle || legGone(s.leg) {
				failures[s.leg] = 0
				continue
			}
			if legResponds(ctx, s.leg) {
				failures[s.leg] = 0
				continue
			}
			failures[s.leg]++
			if failures[s.leg] >= livenessFailures && ctx.Err() == nil {
				if b.Log != nil {
					b.Log.Warn("phone stopped responding, ending call", "caller", ac.CallerExt, "callee", ac.CalleeExt)
				}
				endLeg(ac.In, b.Log)
				endLeg(ac.Out, b.Log)
				return
			}
		}
		lastIn, lastOut = fromIn, fromOut
	}
}

func legResponds(ctx context.Context, l Leg) bool {
	rc, ok := l.(interface{ RemoteContact() *sip.ContactHeader })
	if !ok || rc.RemoteContact() == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, livenessTimeout)
	defer cancel()
	res, err := l.Do(ctx, sip.NewRequest(sip.OPTIONS, rc.RemoteContact().Address))
	return err == nil && res.StatusCode != sip.StatusCallTransactionDoesNotExists
}
