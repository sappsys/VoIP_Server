package pbx

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/conference"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/guard"
	"github.com/sappsys/VoIP_Server/internal/hunt"
	mediacodecs "github.com/sappsys/VoIP_Server/internal/media"
	"github.com/sappsys/VoIP_Server/internal/media/tones"
	"github.com/sappsys/VoIP_Server/internal/message"
	"github.com/sappsys/VoIP_Server/internal/nat"
	"github.com/sappsys/VoIP_Server/internal/paging"
	"github.com/sappsys/VoIP_Server/internal/presence"
	"github.com/sappsys/VoIP_Server/internal/registrar"
	"github.com/sappsys/VoIP_Server/internal/router"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/trunk"
)

type Server struct {
	cfgDir     string
	extDir     string
	store      *store.Store
	reg        *registrar.Registrar
	calls      *call.Manager
	registry   *call.Registry
	callLogs   sync.Map // caller dialog ID -> *callLog, while the call lasts
	forks      forkGuard
	recordings sync.Map // *recording.Writer -> *activeRecording
	guard      *guard.Guard
	pins       pinGuard
	trunksDown atomic.Pointer[[]string]
	calling    sync.WaitGroup // calls being handled
	park       *call.ParkLot
	hunt       *hunt.Handler
	conf       *conference.Manager
	trunk      *trunk.Handler
	paging     *paging.Handler
	msgs       *message.Handler
	presence   *presence.Handler
	bridge     *call.BridgePair
	dg         *diago.Diago
	ua         *sipgo.UserAgent
	log        *slog.Logger

	testDialer     call.Dialer // when set, used instead of dg for outbound INVITE (tests)
	testRingCaller func(ctx context.Context, in *diago.DialogServerSession) error

	// The web UI replaces these while calls are running. The map and the extensions
	// in it are never modified, only replaced.
	cfgMu    sync.RWMutex
	cfg      *config.Config
	exts     map[string]*config.Extension
	features router.FeatureCodes
}

func (s *Server) config() *config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

func (s *Server) extensions() map[string]*config.Extension {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.exts
}

func (s *Server) codes() router.FeatureCodes {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.features
}

func New(cfg *config.Config, cfgDir, extDir string, exts map[string]*config.Extension, st *store.Store, log *slog.Logger) (*Server, error) {
	if log == nil {
		log = slog.Default()
	}
	ua, err := sipgo.NewUA(sipgo.WithUserAgent(cfg.Server.Realm))
	if err != nil {
		return nil, err
	}
	srv, err := sipgo.NewServer(ua, sipgo.WithServerLogger(log))
	if err != nil {
		ua.Close()
		return nil, err
	}
	reg := registrar.New(cfg.Server.Realm, cfg.Server, exts, log)
	reg.SetStore(st)
	extHost := cfg.ExternalHost()
	msgs := message.New(reg, exts, cfg.Features.FeatureCodes(), extHost, log)
	msgs.Attach(srv)
	msgs.SetStore(st)
	bindHost := cfg.SIPBindHost()
	if bindHost != cfg.Server.BindHost {
		log.Info("sip bind host", "configured", cfg.Server.BindHost, "using", bindHost, "reason", "external_host set while bind_host is all-interfaces")
	}
	if cfg.Media.RTPPortStart > 0 {
		diagomedia.RTPPortStart, diagomedia.RTPPortEnd = cfg.Media.RTPPortStart, cfg.Media.RTPPortEnd
	}
	voiceCodecs, err := mediacodecs.VoiceCodecs(cfg.Media.Codecs)
	if err != nil {
		ua.Close()
		return nil, fmt.Errorf("media codecs: %w", err)
	}
	call.SetDefaultVoiceCodecs(voiceCodecs)
	toneProfile, err := cfg.Tones.Profile()
	if err != nil {
		ua.Close()
		return nil, fmt.Errorf("tones: %w", err)
	}
	tones.SetDefaultProfile(toneProfile)
	// Prefer our configured codec order in SDP answers.
	diagomedia.SDPCodecPreferLocalOrder = 1

	mediaIP := net.ParseIP(extHost)
	dgOpts := []diago.DiagoOption{
		diago.WithServer(srv),
		diago.WithLogger(log),
		diago.WithMediaConfig(diago.MediaConfig{
			Codecs: voiceCodecs,
			RTPNAT: diagomedia.RTPNATSymetric,
		}),
	}
	dgOpts = appendSIPTransports(dgOpts, cfg, bindHost, extHost, mediaIP, cfg.Server.BindPort)
	if cfg.NAT.SIPProxyEnabled {
		log.Info("sip nat proxy enabled", "port", cfg.NAT.SIPProxyPort, "transports", cfg.Server.SIPTransports())
		dgOpts = appendSIPTransports(dgOpts, cfg, bindHost, extHost, mediaIP, cfg.NAT.SIPProxyPort)
	}

	s := &Server{
		cfg:      cfg,
		cfgDir:   cfgDir,
		extDir:   extDir,
		exts:     exts,
		store:    st,
		reg:      reg,
		calls:    call.NewManager(cfg.Limits.MaxCalls),
		registry: call.NewRegistry(),
		park:     call.NewParkLot(),
		hunt:     hunt.NewHandler(reg, log),
		conf:     conference.NewManager(log),
		trunk:    trunk.NewHandler(st, reg, cfg, log),
		paging:   paging.NewHandler(reg, log),
		msgs:     msgs,
		presence: presence.New(reg, exts, cfg.Features.FeatureCodes(), extHost, log),
		features: cfg.Features.FeatureCodes(),
		ua:       ua,
		log:      log,
	}
	s.guard = guard.New(guard.Limits{})
	s.guard.OnBlock = func(b guard.Block) {
		log.Warn("address blocked after failed logins", "service", b.Service, "address", b.Addr, "failures", b.Tries, "user", b.Last, "until", b.Until.Format(time.DateTime))
	}
	if err := s.ApplyOptions(); err != nil {
		ua.Close()
		return nil, err
	}
	s.registry.OnRegister = s.callBridged
	s.bridge = &call.BridgePair{Log: log, Registry: s.registry, Calls: s.calls, Tones: toneProfile}
	s.bridge.InCallDigits = s.inCallDigits
	s.bridge.OnAnswered, s.bridge.OnEnded = s.callAnswered, s.callEnded
	reg.SetGuard(func(source, user string) { s.guard.Fail(guard.Phone, source, user) },
		func(source string) bool { _, blocked := s.guard.Blocked(guard.Phone, source); return blocked })
	s.dg = diago.NewDiago(ua, append(dgOpts, diago.WithReferHandler(s.handleRefer))...)
	// diago installs handlers of its own; these have to replace them.
	reg.Attach(srv)
	s.presence.SetContactPort(cfg.Server.BindPort)
	s.presence.SetStateResolver(s.presenceState)
	s.presence.Attach(srv)
	s.calls.SetOnChange(s.presence.NotifyExtensions)
	s.presence.SetMailbox(s.mailboxCount, s.features.Voicemail)
	reg.SetOnBindingChange(s.presence.NotifyExtension)
	reg.SetOnRefresh(func(ext string) {
		s.presence.OnRegistered(ext)
		msgs.OnRecipientOnline(ext)
	})
	s.dg.HandleFunc(s.handleInvite)
	return s, nil
}

func (s *Server) Diago() *diago.Diago { return s.dg }

func (s *Server) inviteDialer() call.Dialer {
	if s.testDialer != nil {
		return s.testDialer
	}
	return &call.ContactDialer{DG: s.dg}
}

func (s *Server) ReloadExtensions(exts map[string]*config.Extension) {
	s.cfgMu.Lock()
	s.exts = exts
	s.cfgMu.Unlock()
	s.reg.UpdateExtensions(exts)
	s.msgs.UpdateExtensions(exts)
	s.presence.UpdateExtensions(exts)
}

// ReloadConfig applies everything that does not need new sockets: feature codes,
// tones, limits, timeouts, prompts and trunks.
func (s *Server) ReloadConfig(cfg *config.Config) {
	s.cfgMu.Lock()
	s.cfg = cfg
	s.features = cfg.Features.FeatureCodes()
	s.cfgMu.Unlock()
	s.msgs.UpdateFeatures(cfg.Features.FeatureCodes())
	s.presence.UpdateFeatures(cfg.Features.FeatureCodes())
	s.presence.SetMailbox(s.mailboxCount, cfg.Features.FeatureCodes().Voicemail)
	s.trunk.UpdateConfig(cfg)
	s.calls.SetMaxCalls(cfg.Limits.MaxCalls)
	if p, err := cfg.Tones.Profile(); err == nil {
		tones.SetDefaultProfile(p)
		s.bridge.SetTones(p)
	}
}

func (s *Server) Run(ctx context.Context) error {
	client, err := s.signalClient()
	if err != nil {
		return err
	}
	s.msgs.SetClient(client)
	if err := s.presence.InitNotifySender(ctx); err != nil {
		return err
	}
	s.presence.SetClient(client)
	go s.presence.RunBackground(ctx)
	s.reg.RunBackground(ctx, client)
	s.trunk.RunBackground(ctx, s.dg, s.ua)
	s.removeUnfinished()
	go s.watchTrunks(ctx)
	go s.housekeeping(ctx)
	cfg := s.config()
	if cfg.NAT.STUNEnabled {
		go func() {
			stunSrv := &nat.STUNServer{Log: s.log}
			if err := stunSrv.Run(ctx, cfg.STUNBindHost(), cfg.NAT.STUNPort); err != nil && ctx.Err() == nil {
				s.log.Error("stun server", "error", err)
			}
		}()
	}
	return s.dg.Serve(ctx, s.handleInvite)
}

func appendSIPTransports(opts []diago.DiagoOption, cfg *config.Config, bindHost, extHost string, mediaIP net.IP, port int) []diago.DiagoOption {
	for _, tr := range cfg.Server.SIPTransports() {
		opts = append(opts, diago.WithTransport(diago.Transport{
			Transport:       tr,
			BindHost:        bindHost,
			BindPort:        port,
			ExternalHost:    extHost,
			MediaExternalIP: mediaIP,
		}))
	}
	return opts
}

func (s *Server) signalClient() (*sipgo.Client, error) {
	cfg := s.config()
	bindHost := cfg.SIPBindHost()
	bindPort := cfg.Server.BindPort
	if bindPort <= 0 {
		bindPort = 5060
	}
	extHost := cfg.ExternalHost()
	opts := []sipgo.ClientOption{sipgo.WithClientNAT()}
	if s.log != nil {
		opts = append(opts, sipgo.WithClientLogger(s.log))
	}
	if bindHost != "" {
		opts = append(opts, sipgo.WithClientConnectionAddr(net.JoinHostPort(bindHost, strconv.Itoa(bindPort))))
	}
	if extHost != "" && extHost != bindHost {
		opts = append(opts, sipgo.WithClientHostname(extHost))
		opts = append(opts, sipgo.WithClientPort(bindPort))
	}
	return sipgo.NewClient(s.ua, opts...)
}

// HangupAll ends all calls, so that no phone is left talking to a stopped PBX.
func (s *Server) HangupAll() {
	var wg sync.WaitGroup
	for _, f := range []func(){s.registry.HangupAll, s.park.ReleaseAll, s.conf.HangupAll} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}
	wg.Wait()
}

// LeaveTrunks removes this PBX's registrations from its providers, so that none is
// left to ring it twice after a restart. Call it before SIP stops.
func (s *Server) LeaveTrunks() {
	s.trunk.Unregister(3 * time.Second)
}

// Close stops SIP and waits for registration work still using the store, which
// the caller closes after this.
func (s *Server) Close() error {
	s.ua.Close()
	s.reg.Close()
	// Calls that have just been ended are still saving messages and recordings.
	done := make(chan struct{})
	go func() { s.calling.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		s.log.Warn("calls still ending at shutdown")
	}
	return nil
}

func (s *Server) mohDir() string {
	p := s.config().Server.MOHDir
	if p == "" || strings.HasPrefix(p, "/") {
		return p
	}
	return s.cfgDir + "/" + p
}

// soundPath resolves a configured prompt filename to a full path ("" = disabled).
func (s *Server) soundPath(filename string) string {
	return s.config().Sounds.SoundPath(s.cfgDir, filename)
}

func (s *Server) toneProfile() tones.Profile { return s.bridge.TonesProfile() }

func (s *Server) Stats() string {
	return fmt.Sprintf("active_calls=%d registered=%d", s.calls.Active(), len(s.reg.RegisteredExtensions()))
}

// ConferenceParticipants returns the number of admitted participants in the
// conference room with the given number (0 if the room is empty/absent).
func (s *Server) ConferenceParticipants(number string) int {
	return s.conf.Participants(number)
}

// BridgedRelayBytes returns PCM bridge relay counters for an active two-party call.
func (s *Server) BridgedRelayBytes(callerExt, calleeExt string) (callerToCallee, calleeToCaller int64, ok bool) {
	ac := s.registry.FindByExtension(callerExt)
	if ac == nil {
		return 0, 0, false
	}
	if (ac.CallerExt != callerExt || ac.CalleeExt != calleeExt) &&
		(ac.CallerExt != calleeExt || ac.CalleeExt != callerExt) {
		return 0, 0, false
	}
	toCallee, toCaller := ac.RelayBytesSnapshot()
	return toCallee, toCaller, true
}

// HoldMOHBytesSent returns MOH bytes the server has sent on a held call (REQ-HOLD-2).
func (s *Server) HoldMOHBytesSent(callerExt, calleeExt string) (bytes int64, ok bool) {
	ac := s.registry.FindByExtension(callerExt)
	if ac == nil {
		return 0, false
	}
	if (ac.CallerExt != callerExt || ac.CalleeExt != calleeExt) &&
		(ac.CallerExt != calleeExt || ac.CalleeExt != callerExt) {
		return 0, false
	}
	holdActive, _ := ac.HoldSnapshot()
	if !holdActive {
		return 0, false
	}
	return ac.HoldMOHBytesSent(), true
}

func (s *Server) RegisteredExtensions() []string {
	return s.reg.RegisteredExtensions()
}
