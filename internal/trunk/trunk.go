package trunk

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/registrar"
	"github.com/sappsys/VoIP_Server/internal/store"
)

type Handler struct {
	Store *store.Store
	Reg   *registrar.Registrar
	Cfg   *config.Config
	Log   *slog.Logger
	cfgMu sync.RWMutex

	addrMu sync.Mutex
	addrs  map[string]resolved // trunk host -> addresses

	reachMu    sync.Mutex
	preferred  map[string]string // trunk server -> the address of it in use
	advertised map[int]diago.AdvertisedAddress

	statusMu sync.Mutex
	states   map[int]*trunkState // trunk ID -> last keepalive result

	regMu   sync.Mutex
	regs    map[int]*activeRegister // trunk ID -> registration being kept up
	leaving bool                    // the PBX is stopping: register no more
}

// activeRegister is a trunk registration being refreshed. stop ends it; done is
// closed once the provider has been told to forget it.
type activeRegister struct {
	stop func()
	done chan struct{}
}

type resolved struct {
	ips []string
	at  time.Time
}

const (
	resolveTTL     = 5 * time.Minute
	resolveTimeout = 2 * time.Second
)

func NewHandler(st *store.Store, reg *registrar.Registrar, cfg *config.Config, log *slog.Logger) *Handler {
	return &Handler{Store: st, Reg: reg, Cfg: cfg, Log: log}
}

func parseTrunkURI(host, user string) sip.Uri {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		h = host
		p = "5060"
	}
	port, _ := strconv.Atoi(p)
	return sip.Uri{User: user, Host: h, Port: port}
}

// target finds the trunk for a prefix and completes opts for calling through it.
func (h *Handler) target(ctx context.Context, prefix, rest string, opts call.ConnectOpts) (sip.Uri, call.ConnectOpts, error) {
	t := h.cfgSnapshot().TrunkByPrefix(prefix)
	if t == nil {
		return sip.Uri{}, opts, fmt.Errorf("no enabled trunk with prefix %s", prefix)
	}
	uri := parseTrunkURI(t.Server, rest)
	opts.Username, opts.Password = t.Username, t.Password
	if t.Username != "" {
		// Providers reject calls whose From is not the account. The extension is
		// still named in P-Asserted-Identity.
		opts.FromUser, opts.FromHost = t.Username, uri.Host
	}
	opts.DialDestination = h.serverAddr(ctx, t.Server)
	opts.Advertise = h.Advertised(t.ID)
	opts.DialTransport = t.Transport
	opts.CalleeExt = prefix + rest
	opts.Trunk = t.Name
	if h.Log != nil {
		h.Log.Debug("trunk outbound", "trunk", t.Name, "prefix", prefix, "dest", uri.String(), "from", opts.CallerExt)
	}
	return uri, opts, nil
}

// Outbound connects a caller to a number on the trunk with the given prefix.
func (h *Handler) Outbound(ctx context.Context, dg call.Dialer, in *diago.DialogServerSession, prefix, rest string, opts call.ConnectOpts, mohPath string, bp *call.BridgePair) error {
	uri, opts, err := h.target(ctx, prefix, rest, opts)
	if err != nil {
		_ = in.Respond(sip.StatusNotFound, "Trunk Not Found", nil)
		return err
	}
	return bp.Connect(ctx, dg, in, uri, opts, mohPath)
}

// Dial rings a number on a trunk without a caller (transfer target).
func (h *Handler) Dial(ctx context.Context, dg call.Dialer, prefix, rest string, opts call.ConnectOpts, onResponse func(*sip.Response) error) (*diago.DialogClientSession, error) {
	uri, opts, err := h.target(ctx, prefix, rest, opts)
	if err != nil {
		return nil, err
	}
	return call.InviteOutLeg(ctx, dg, uri, opts, diago.InviteOptions{
		Headers:    opts.Headers,
		Username:   opts.Username,
		Password:   opts.Password,
		OnResponse: onResponse,
	}, nil)
}

// ForSource returns the enabled trunk that sends calls from the given address.
func (h *Handler) ForSource(ctx context.Context, source string) *config.TrunkConfig {
	host, _, err := net.SplitHostPort(source)
	if err != nil {
		host = source
	}
	src := net.ParseIP(host)
	if src == nil {
		return nil
	}
	for _, t := range h.cfgSnapshot().EnabledTrunks() {
		for _, from := range append([]string{parseTrunkURI(t.Server, "").Host}, t.InboundHosts...) {
			if _, network, err := net.ParseCIDR(from); err == nil {
				if network.Contains(src) {
					return &t
				}
				continue
			}
			for _, ip := range h.resolve(ctx, from) {
				if src.Equal(net.ParseIP(ip)) {
					return &t
				}
			}
		}
	}
	return nil
}

func (h *Handler) resolve(ctx context.Context, host string) []string {
	if net.ParseIP(host) != nil {
		return []string{host}
	}
	h.addrMu.Lock()
	known, ok := h.addrs[host]
	h.addrMu.Unlock()
	if ok && time.Since(known.at) < resolveTTL {
		return known.ips
	}
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("trunk server lookup failed", "host", host, "error", err)
		}
		ips = known.ips // the old address is the best guess
	}
	h.addrMu.Lock()
	if h.addrs == nil {
		h.addrs = make(map[string]resolved)
	}
	// Failures are remembered too, or every call would wait for a broken DNS.
	h.addrs[host] = resolved{ips, time.Now()}
	h.addrMu.Unlock()
	return ips
}
