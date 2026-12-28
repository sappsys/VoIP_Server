package trunk

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/config"
)

// provider is one server of a carrier: it accepts only its own nonce, and reports
// the public address it "sees", as behind a NAT router.
type provider struct {
	nonce string
	mu    sync.Mutex
	seen  map[sip.RequestMethod]int
	regs  []*sip.Request // REGISTERs received, challenged ones included
}

func (p *provider) registers() []*sip.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*sip.Request(nil), p.regs...)
}

func (p *provider) count(m sip.RequestMethod) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen[m]
}

func startProvider(t *testing.T, addr, nonce string) (*provider, net.PacketConn) {
	t.Helper()
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	ua, _ := sipgo.NewUA()
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close(); _ = ua.Close() })
	p := &provider{nonce: nonce, seen: map[sip.RequestMethod]int{}}
	answer := func(req *sip.Request, tx sip.ServerTransaction) {
		p.mu.Lock()
		p.seen[req.Method]++
		if req.Method == sip.REGISTER {
			p.regs = append(p.regs, req.Clone())
		}
		p.mu.Unlock()
		code, reason := 200, "OK"
		auth := req.GetHeader("Authorization")
		if req.Method == sip.REGISTER && (auth == nil || !strings.Contains(auth.Value(), `nonce="`+nonce+`"`)) {
			code, reason = 401, "Unauthorised"
		}
		res := sip.NewResponseFromRequest(req, code, reason, nil)
		res.Via().Params.Add("received", "203.0.113.9")
		res.Via().Params.Add("rport", "5525")
		if code == 401 {
			res.AppendHeader(sip.NewHeader("WWW-Authenticate", `Digest realm="x",qop="auth",nonce="`+nonce+`",algorithm=MD5`))
		}
		_ = tx.Respond(res)
	}
	srv.OnOptions(answer)
	srv.OnRegister(answer)
	go func() { _ = srv.ServeUDP(pc) }()
	return p, pc
}

// twoServers is a carrier whose name stands for two servers.
func twoServers(t *testing.T) (*Handler, config.TrunkConfig, [2]*provider, [2]net.PacketConn) {
	t.Helper()
	a, pa := startProvider(t, "127.0.0.2:0", "nonce-a")
	port := strconv.Itoa(pa.LocalAddr().(*net.UDPAddr).Port)
	b, pb := startProvider(t, "127.0.0.3:"+port, "nonce-b")
	tr := config.TrunkConfig{ID: 1, Name: "Two", Server: "carrier.test:" + port, Username: "acct", Password: "pw",
		Transport: "udp", Register: true, Keepalive: "options", KeepaliveSeconds: 30, RegisterExpirySeconds: 3600, Enabled: true}
	h := NewHandler(nil, nil, &config.Config{Trunks: []config.TrunkConfig{tr}}, nil)
	rotate(h, "127.0.0.2", "127.0.0.3")
	return h, tr, [2]*provider{a, b}, [2]net.PacketConn{pa, pb}
}

func rotate(h *Handler, ips ...string) {
	h.addrMu.Lock()
	h.addrs = map[string]resolved{"carrier.test": {ips: ips, at: time.Now()}}
	h.addrMu.Unlock()
}

// Challenge and answer have to go to the same server although DNS names two, and
// the provider's view of our address is kept for its calls.
func TestRegisterStaysOnOneServer(t *testing.T) {
	h, tr, p, _ := twoServers(t)
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	dg := diago.NewDiago(ua, diago.WithTransport(diago.Transport{Transport: "udp", BindHost: "127.0.0.1", BindPort: 0}))
	for i := 0; i < 4; i++ {
		if i%2 == 1 {
			rotate(h, "127.0.0.3", "127.0.0.2")
		} else {
			rotate(h, "127.0.0.2", "127.0.0.3")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		done := make(chan error, 1)
		go func() { done <- h.registerSession(ctx, dg, tr) }()
		for h.Status()[0].State != StateRegistered && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		state := h.Status()[0]
		cancel()
		if err := <-done; state.State != StateRegistered {
			t.Fatalf("attempt %d: %+v (%v)", i, state, err)
		}
		h.resetState(1)
	}
	if n := p[1].count(sip.REGISTER); n != 0 {
		t.Errorf("second server got %d REGISTERs, want all on the first", n)
	}
	if a := h.Advertised(1); a.Host != "203.0.113.9" || a.Port != 5525 {
		t.Errorf("advertised = %+v", a)
	}
	h.Cfg.Trunks[0].Prefix = "9"
	_, opts, err := h.target(context.Background(), "9", "123", call.ConnectOpts{})
	if err != nil || !strings.HasPrefix(opts.DialDestination, "127.0.0.2:") || opts.Advertise != h.Advertised(1) {
		t.Errorf("outbound call: %+v, %v", opts, err)
	}
}

// Every server is pinged, so that a NAT router lets each of them in, and the
// trunk moves to the other server when the one in use falls silent.
func TestPingReachesAllServersAndFailsOver(t *testing.T) {
	h, tr, p, conns := twoServers(t)
	tr.Register = false
	h.Cfg.Trunks[0].Register = false
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientNAT())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	h.pingTrunkOptions(ctx, client, tr)
	if p[0].count(sip.OPTIONS) == 0 || p[1].count(sip.OPTIONS) == 0 {
		t.Errorf("pings: %d and %d, want both servers pinged", p[0].count(sip.OPTIONS), p[1].count(sip.OPTIONS))
	}
	if a := h.Advertised(1); a.Host != "203.0.113.9" || a.Port != 5525 {
		t.Errorf("advertised = %+v", a)
	}
	first := h.serverAddr(ctx, tr.Server)
	if !strings.HasPrefix(first, "127.0.0.2:") {
		t.Fatalf("server in use = %s", first)
	}
	_ = conns[0].Close()
	h.pingTrunkOptions(ctx, client, tr)
	if got := h.serverAddr(ctx, tr.Server); !strings.HasPrefix(got, "127.0.0.3:") {
		t.Errorf("after the first server died: %s", got)
	}
	if s := h.Status()[0]; s.State != StateReachable {
		t.Errorf("state = %+v", s)
	}
}
