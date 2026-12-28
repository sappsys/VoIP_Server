package trunk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

const trunkPingTimeout = 5 * time.Second

// running is a keepalive loop and the settings it was started with.
type running struct {
	cancel context.CancelFunc
	trunk  config.TrunkConfig
}

// RunBackground starts per-trunk OPTIONS and REGISTER keepalive loops.
// OPTIONS use the same bound SIP socket as outbound calls so NAT mappings stay open.
func (h *Handler) RunBackground(ctx context.Context, dg *diago.Diago, ua *sipgo.UserAgent) {
	if h == nil {
		return
	}
	go h.runOptionsSupervisor(ctx, ua)
	go h.runRegisterSupervisor(ctx, dg)
}

func (h *Handler) UpdateConfig(cfg *config.Config) {
	h.cfgMu.Lock()
	h.Cfg = cfg
	h.cfgMu.Unlock()
}

func (h *Handler) cfgSnapshot() *config.Config {
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	return h.Cfg
}

func (h *Handler) trunkByID(id int) *config.TrunkConfig {
	cfg := h.cfgSnapshot()
	if cfg == nil {
		return nil
	}
	return cfg.TrunkByID(id)
}

// newSignalClient creates a SIP client bound to the PBX signaling socket (same as diago outbound).
// Outbound keepalives must use this client so NAT/firewall pinholes match real call traffic.
func newSignalClient(ua *sipgo.UserAgent, cfg *config.Config, log *slog.Logger) (*sipgo.Client, error) {
	if ua == nil || cfg == nil {
		return nil, fmt.Errorf("signal client: missing ua or config")
	}
	bindHost := cfg.SIPBindHost()
	bindPort := cfg.Server.BindPort
	if bindPort <= 0 {
		bindPort = 5060
	}
	extHost := cfg.ExternalHost()
	opts := []sipgo.ClientOption{
		sipgo.WithClientNAT(),
	}
	if log != nil {
		opts = append(opts, sipgo.WithClientLogger(log))
	}
	if bindHost != "" {
		opts = append(opts, sipgo.WithClientConnectionAddr(net.JoinHostPort(bindHost, strconv.Itoa(bindPort))))
	}
	if extHost != "" && extHost != bindHost {
		opts = append(opts, sipgo.WithClientHostname(extHost))
		opts = append(opts, sipgo.WithClientPort(bindPort))
	}
	return sipgo.NewClient(ua, opts...)
}

func (h *Handler) runOptionsSupervisor(ctx context.Context, ua *sipgo.UserAgent) {
	if ua == nil {
		return
	}
	active := make(map[int]running)
	var mu sync.Mutex

	reconcile := func() {
		cfg := h.cfgSnapshot()
		if cfg == nil {
			return
		}
		client, err := newSignalClient(ua, cfg, h.Log)
		if err != nil {
			if h.Log != nil {
				h.Log.Warn("trunk signal client unavailable", "error", err)
			}
			return
		}

		// Registered trunks should be pinged too: a REGISTER refresh comes only
		// every 45 minutes or so, and a NAT router forgets the mapping that lets
		// the provider's calls in long before that.
		want := map[int]config.TrunkConfig{}
		for _, t := range cfg.EnabledTrunks() {
			if !t.Pings() {
				continue
			}
			want[t.ID] = t
		}

		mu.Lock()
		defer mu.Unlock()
		for id, r := range active {
			if t, ok := want[id]; !ok || !reflect.DeepEqual(t, r.trunk) {
				r.cancel()
				delete(active, id)
			}
		}
		for id, t := range want {
			if _, ok := active[id]; ok {
				continue
			}
			trunkCtx, cancel := context.WithCancel(ctx)
			active[id] = running{cancel, t}
			go h.maintainTrunkOptions(trunkCtx, client, t)
		}
	}

	reconcile()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			mu.Lock()
			for _, r := range active {
				r.cancel()
			}
			mu.Unlock()
			return
		case <-ticker.C:
			reconcile()
		}
	}
}

func (h *Handler) maintainTrunkOptions(ctx context.Context, client *sipgo.Client, t config.TrunkConfig) {
	if !t.Registers() {
		h.resetState(t.ID) // a registered trunk's state belongs to the REGISTER loop
	}
	for {
		if ctx.Err() != nil {
			return
		}
		current := h.trunkByID(t.ID)
		if current == nil || !current.Enabled || h.isLeaving() {
			return
		}
		if !current.Pings() {
			return
		}
		h.pingTrunkOptions(ctx, client, *current)
		interval := current.KeepaliveInterval()
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// pingTrunkOptions pings every address of the trunk's server: the provider may call
// from any of them, and a NAT router may let in only addresses we send to.
func (h *Handler) pingTrunkOptions(ctx context.Context, client *sipgo.Client, t config.TrunkConfig) {
	inUse := h.serverAddr(ctx, t.Server)
	addrs := h.serverAddrs(ctx, t.Server)
	results := make([]pingResult, len(addrs))
	var wg sync.WaitGroup
	for i, addr := range addrs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = h.pingServer(ctx, client, t, addr)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}

	best := 0
	for i, r := range results {
		if addrs[i] == inUse && (r.ok || !results[best].ok) {
			best = i
		} else if r.ok && !results[best].ok {
			best = i
		}
	}
	res := results[best]
	if res.ok {
		h.useServer(t.Server, addrs[best])
		h.learnAddress(t, res.via)
	}
	// For a registered trunk the ping only keeps the NAT mapping open; its state
	// is what the provider said to the REGISTER.
	if t.Registers() {
		return
	}
	state := StateUnreachable
	if res.ok {
		state = StateReachable
	}
	h.setState(t.ID, state, res.detail)
}

type pingResult struct {
	ok     bool
	detail string
	via    *sip.ViaHeader // of the response: how the provider sees us
}

func (h *Handler) pingServer(ctx context.Context, client *sipgo.Client, t config.TrunkConfig, dest string) (r pingResult) {
	defer func() {
		if h.Log != nil {
			h.Log.Debug("trunk options keepalive", "trunk", t.Name, "server", dest, "ok", r.ok, "result", r.detail)
		}
	}()
	uri := parseTrunkURI(t.Server, t.Username)
	req := sip.NewRequest(sip.OPTIONS, uri)
	req.SetDestination(dest)
	if cfg := h.cfgSnapshot(); cfg != nil {
		appendNATContact(req, cfg, t.Transport)
	}

	pingCtx, cancel := context.WithTimeout(ctx, trunkPingTimeout)
	defer cancel()
	start := time.Now()
	res, err := diago.ClientDo(pingCtx, client, req)
	if err != nil {
		return pingResult{detail: "no answer: " + err.Error()}
	}
	challenged := res.StatusCode == sip.StatusUnauthorized || res.StatusCode == sip.StatusProxyAuthRequired
	if challenged && t.Password != "" {
		res, err = diago.ClientDoDigestAuth(pingCtx, client, req, res, sipgo.DigestAuth{
			Username: t.Username,
			Password: t.Password,
		})
		if err != nil {
			return pingResult{detail: "authentication failed: " + err.Error()}
		}
		challenged = false
	}
	r = pingResult{via: res.Via(), detail: fmt.Sprintf("%d %s", res.StatusCode, res.Reason)}
	// Without a password a challenge is an answer too: the provider is there.
	if challenged || res.IsSuccess() {
		r.ok = true
		r.detail += ", " + roundTrip(time.Since(start))
	}
	return r
}

// appendNATContact sets Contact to the public signaling address so keepalives
// traverse the same NAT path as outbound INVITE/REGISTER traffic.
func appendNATContact(req *sip.Request, cfg *config.Config, transport string) {
	if transport == "" {
		transport = cfg.Server.DefaultSIPTransport()
	}
	if transport == "" {
		transport = "udp"
	}
	port := cfg.Server.BindPort
	if port <= 0 {
		port = 5060
	}
	contact := sip.ContactHeader{
		Address: sip.Uri{
			Host:      cfg.ExternalHost(),
			Port:      port,
			UriParams: sip.NewParams(),
		},
	}
	contact.Address.UriParams.Add("transport", transport)
	req.AppendHeader(&contact)
}

func (h *Handler) runRegisterSupervisor(ctx context.Context, dg *diago.Diago) {
	if dg == nil {
		return
	}
	active := make(map[int]running)
	var mu sync.Mutex

	reconcile := func() {
		cfg := h.cfgSnapshot()
		if cfg == nil {
			return
		}
		want := map[int]config.TrunkConfig{}
		for _, t := range cfg.EnabledTrunks() {
			if !t.Registers() {
				continue
			}
			want[t.ID] = t
		}

		mu.Lock()
		defer mu.Unlock()
		for id, r := range active {
			if t, ok := want[id]; !ok || !reflect.DeepEqual(t, r.trunk) {
				r.cancel()
				delete(active, id)
			}
		}
		for id, t := range want {
			if _, ok := active[id]; ok {
				continue
			}
			trunkCtx, cancel := context.WithCancel(ctx)
			active[id] = running{cancel, t}
			go h.maintainTrunkRegister(trunkCtx, dg, t)
		}
	}

	reconcile()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			mu.Lock()
			for _, r := range active {
				r.cancel()
			}
			mu.Unlock()
			return
		case <-ticker.C:
			reconcile()
		}
	}
}

func (h *Handler) maintainTrunkRegister(ctx context.Context, dg *diago.Diago, t config.TrunkConfig) {
	h.resetState(t.ID)
	for {
		if ctx.Err() != nil {
			return
		}
		current := h.trunkByID(t.ID)
		if current == nil || !current.Enabled {
			return
		}
		if !current.Registers() {
			return
		}
		err := h.registerSession(ctx, dg, *current)
		if err == nil || ctx.Err() != nil {
			return
		}
		h.setState(t.ID, StateRegisterFailed, err.Error())
		if h.Log != nil {
			h.Log.Warn("trunk register failed", "trunk", current.Name, "server", current.Server, "error", err)
		}
		retry := max(current.KeepaliveInterval(), 10*time.Second)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

func (h *Handler) registerSession(ctx context.Context, dg *diago.Diago, t config.TrunkConfig) error {
	recipient := parseTrunkURI(t.Server, t.Username)
	if t.Transport != "" {
		recipient.UriParams = sip.NewParams()
		recipient.UriParams.Add("transport", t.Transport)
	}
	expiry := t.RegisterExpiry()
	server := h.serverAddr(ctx, t.Server)
	opts := diago.RegisterOptions{
		Username:  t.Username,
		Password:  t.Password,
		ProxyHost: server,
		Expiry:    expiry,
	}
	rtx, err := dg.RegisterTransaction(ctx, recipient, opts)
	if err != nil {
		return err
	}
	// Names this PBX in the provider's list of registered devices.
	rtx.Origin.AppendHeader(sip.NewHeader("User-Agent", RegisterUserAgent))
	if err := rtx.Register(ctx); err != nil {
		var refused *diago.RegisterResponseError
		if !errors.As(err, &refused) && ctx.Err() == nil {
			h.skipServer(ctx, t.Server, server) // no answer: try its next address
		}
		return err
	}
	if c := rtx.Origin.Contact(); c != nil { // as the provider saw us
		h.setAdvertised(t, c.Address.Host, c.Address.Port)
	}
	h.setState(t.ID, StateRegistered, fmt.Sprintf("expiry %ds, refreshed automatically", int(expiry.Seconds())))
	if h.Log != nil {
		h.Log.Info("trunk register ok", "trunk", t.Name, "server", t.Server, "expires_sec", int(expiry.Seconds()))
	}
	loopCtx, stop := context.WithCancel(ctx)
	defer stop()
	ar := &activeRegister{stop: stop, done: make(chan struct{})}
	if !h.trackRegister(t.ID, ar) {
		stop()
	}
	err = rtx.QualifyLoop(loopCtx)
	if loopCtx.Err() == nil {
		h.untrackRegister(t.ID, ar)
		return err // the refresh failed: the caller registers afresh
	}
	// Stopped on purpose: a binding left behind would ring this PBX a second time
	// on every call until it expires, after a restart from a new Call-ID.
	h.unregister(rtx, t)
	h.untrackRegister(t.ID, ar)
	return nil
}

// RegisterUserAgent is the User-Agent of trunk registrations.
const RegisterUserAgent = "Voip-Server"

const unregisterTimeout = 2 * time.Second

func (h *Handler) unregister(rtx *diago.RegisterTransaction, t config.TrunkConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), unregisterTimeout)
	defer cancel()
	if err := rtx.UnregisterContact(ctx); err != nil {
		if h.Log != nil {
			h.Log.Warn("trunk unregister failed", "trunk", t.Name, "server", t.Server, "error", err)
		}
		return
	}
	if h.Log != nil {
		h.Log.Info("trunk unregistered", "trunk", t.Name, "server", t.Server)
	}
}

// trackRegister records a registration being kept up. It returns false once the
// PBX is stopping.
func (h *Handler) trackRegister(id int, ar *activeRegister) bool {
	h.regMu.Lock()
	defer h.regMu.Unlock()
	if h.regs == nil {
		h.regs = map[int]*activeRegister{}
	}
	h.regs[id] = ar
	return !h.leaving
}

func (h *Handler) untrackRegister(id int, ar *activeRegister) {
	h.regMu.Lock()
	if h.regs[id] == ar {
		delete(h.regs, id)
	}
	h.regMu.Unlock()
	close(ar.done)
}

// Unregister removes every trunk registration from its provider and registers no
// more. Call it while SIP is still running, before stopping.
func (h *Handler) Unregister(timeout time.Duration) {
	if h == nil {
		return
	}
	h.regMu.Lock()
	h.leaving = true
	var waiting []*activeRegister
	for _, ar := range h.regs {
		ar.stop()
		waiting = append(waiting, ar)
	}
	h.regMu.Unlock()
	deadline := time.After(timeout)
	for _, ar := range waiting {
		select {
		case <-ar.done:
		case <-deadline:
			return
		}
	}
}

func (h *Handler) isLeaving() bool {
	h.regMu.Lock()
	defer h.regMu.Unlock()
	return h.leaving
}
