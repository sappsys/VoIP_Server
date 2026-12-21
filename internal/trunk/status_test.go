package trunk

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

func TestStatusStates(t *testing.T) {
	cfg := &config.Config{Trunks: []config.TrunkConfig{
		{ID: 1, Name: "Reg", Prefix: "9", Server: "a", Keepalive: "register", Username: "u", Enabled: true},
		{ID: 2, Name: "Ping", Prefix: "8", Server: "b", Keepalive: "options", KeepaliveSeconds: 30, Enabled: true},
		{ID: 3, Name: "Off", Prefix: "7", Server: "c", Keepalive: "off", Enabled: true},
		{ID: 4, Name: "Disabled", Prefix: "6", Server: "d", Enabled: false},
		{ID: 5, Name: "Fresh", Prefix: "5", Server: "e", KeepaliveSeconds: 30, Enabled: true, File: "/x/trunk-5.toml"},
	}}
	h := NewHandler(nil, nil, cfg, nil)
	h.setState(1, StateRegistered, "expiry 600s")
	h.setState(2, StateUnreachable, "no answer")
	got := map[int]Status{}
	for _, s := range h.Status() {
		got[s.ID] = s
	}
	want := map[int]string{1: StateRegistered, 2: StateUnreachable, 3: StateNotMonitored, 4: StateDisabled, 5: StateChecking}
	for id, state := range want {
		if got[id].State != state {
			t.Errorf("trunk %d state = %q, want %q", id, got[id].State, state)
		}
	}
	if !got[1].Connected() || got[2].Connected() || got[5].Connected() {
		t.Error("only registered/reachable trunks are connected")
	}
	if got[1].Source != config.TrunkSourceConfig || got[5].Source != config.TrunkSourceWeb {
		t.Errorf("sources = %q, %q", got[1].Source, got[5].Source)
	}
	since := got[1].Since
	time.Sleep(5 * time.Millisecond)
	h.setState(1, StateRegistered, "again")
	if s := h.Status()[0]; !s.Since.Equal(since) || !s.LastCheck.After(since) {
		t.Error("the same state again must keep Since and move LastCheck")
	}
	h.resetState(1)
	if s := h.Status()[0]; s.State != StateChecking {
		t.Errorf("after reset = %q", s.State)
	}
}

// pingTrunkOptions records reachable for a provider that answers and
// unreachable for one that does not.
func TestOptionsPingSetsState(t *testing.T) {
	srvUA, _ := sipgo.NewUA()
	defer srvUA.Close()
	srv, err := sipgo.NewServer(srvUA)
	if err != nil {
		t.Fatal(err)
	}
	srv.OnOptions(func(req *sip.Request, tx sip.ServerTransaction) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	})
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServeUDP(pc) }()

	ua, _ := sipgo.NewUA()
	defer ua.Close()
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	up := config.TrunkConfig{ID: 1, Name: "Up", Server: "127.0.0.1:" + strconv.Itoa(port), Transport: "udp"}
	h := NewHandler(nil, nil, &config.Config{Trunks: []config.TrunkConfig{up}}, nil)
	h.Cfg.Trunks[0].Enabled, h.Cfg.Trunks[0].KeepaliveSeconds, h.Cfg.Trunks[0].Keepalive = true, 30, "options"
	h.pingTrunkOptions(ctx, client, up)
	if s := h.Status()[0]; s.State != StateReachable || s.Detail == "" {
		t.Fatalf("answering provider: %+v", s)
	}

	_ = pc.Close() // nobody answers now
	h.pingTrunkOptions(ctx, client, up)
	if s := h.Status()[0]; s.State != StateUnreachable {
		t.Fatalf("silent provider: %+v", s)
	}
}

// A registered trunk is pinged only to keep the NAT mapping open: an
// unanswered ping does not overwrite what the provider said to the REGISTER.
func TestOptionsPingLeavesRegisteredStateAlone(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close() // nobody answers
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	reg := config.TrunkConfig{ID: 1, Name: "Reg", Server: "127.0.0.1:" + strconv.Itoa(port), Transport: "udp",
		Keepalive: "register", Username: "u", KeepaliveSeconds: 30, Enabled: true}
	h := NewHandler(nil, nil, &config.Config{Trunks: []config.TrunkConfig{reg}}, nil)
	h.setState(1, StateRegistered, "expiry 3600s")
	h.pingTrunkOptions(context.Background(), client, reg)
	if s := h.Status()[0]; s.State != StateRegistered || s.Detail != "expiry 3600s" {
		t.Fatalf("after ping: %+v", s)
	}
}
