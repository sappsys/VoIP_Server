//go:build integration

package integration_test

import (
	"context"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/pion/rtp"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/store"
)

func inviteStatus(err error) int {
	var p *sipgo.ErrDialogResponse
	var v sipgo.ErrDialogResponse
	switch {
	case err == nil:
		return 200
	case errors.As(err, &p):
		return p.Res.StatusCode
	case errors.As(err, &v):
		return v.Res.StatusCode
	}
	return 0
}

// REQ-CALL-2: nobody answers within the ring timeout.
func TestREQ_CALL_NoAnswerGivesBusyAndCancelsPhone(t *testing.T) {
	pbx := startPBX(t, pbxOptions{RingSecs: 2, BusySeconds: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	_, cancelled := p[1].ringingOnly()
	out, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatalf("caller must be answered to hear busy tone: %v", err)
	}
	pa := startProbe(ctx, t, "111", out, toneA)
	pa.mustHear(t, 400, "UK busy tone")
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("phone keeps ringing")
	}
	mustEnd(t, out, 4*time.Second, "REQ-CALL-2 hangup after busy tone")
	noCallsLeft(t, pbx)
}

// A phone that vanished without unregistering must not hold the caller up.
func TestREQ_CALL_DeadPhoneGivesBusy(t *testing.T) {
	pbx := startPBX(t, pbxOptions{DialSecs: 2, RingSecs: 20, BusySeconds: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111")
	dead, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}) // never answers
	if err != nil {
		t.Fatal(err)
	}
	defer dead.Close()
	registerRaw(t, pbx, "110", dead)
	start := time.Now()
	out, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatalf("busy tone expected: %v", err)
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("busy after %s, dial timeout is 2s", d)
	}
	mustEnd(t, out, 4*time.Second, "REQ-CALL-2")
	noCallsLeft(t, pbx)
}

// registerRaw registers ext with a contact on conn, which stays silent afterwards.
func registerRaw(t *testing.T, pbx *testPBX, ext string, conn *net.UDPConn) {
	t.Helper()
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	client, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"),
		sipgo.WithClientConnectionAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := sip.NewRequest(sip.REGISTER, sip.Uri{User: ext, Host: "127.0.0.1", Port: pbx.Port})
	req.AppendHeader(&sip.ContactHeader{Address: sip.Uri{User: ext, Host: "127.0.0.1", Port: conn.LocalAddr().(*net.UDPAddr).Port}})
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{User: ext, Host: "127.0.0.1"}, Params: sip.HeaderParams{{K: "tag", V: "x"}}})
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{User: ext, Host: "127.0.0.1"}})
	res, err := client.Do(ctx, req)
	if err == nil && res.StatusCode == 401 {
		res, err = client.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: ext, Password: "testpass"})
	}
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("raw register: %v %v", res, err)
	}
}

// REQ-PBX-4: unicast paging reaches all members at once, not the caller.
func TestREQ_PBX_UnicastPaging(t *testing.T) {
	pbx := startPBX(t, pbxOptions{
		Extensions: threeExts(),
		Paging:     []pagingSpec{{Code: "80", Mode: "unicast", Members: []string{"110", "111", "112"}}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	bCh, cCh := p[1].answering(), p[2].answering()
	out, err := p[0].invite(ctx, "*80", nil)
	if err != nil {
		t.Fatalf("page: %v", err)
	}
	_ = startProbe(ctx, t, "111", out, toneA)
	bLeg, cLeg := awaitLeg(t, bCh, "110"), awaitLeg(t, cCh, "112")
	if h := bLeg.InviteRequest.GetHeader("Alert-Info"); h == nil {
		t.Fatal("page INVITE has no auto-answer header")
	}
	pb, pc := startProbe(ctx, t, "110", bLeg, toneB), startProbe(ctx, t, "112", cLeg, toneC)
	pb.mustHear(t, toneA, "page")
	pc.mustHear(t, toneA, "page")
	_ = bLeg.Hangup(ctx)
	pc.mustHear(t, toneA, "page after one phone left")
	_ = out.Hangup(ctx)
	mustEnd(t, cLeg, 3*time.Second, "paged phone released")
	noCallsLeft(t, pbx)
}

func TestREQ_PBX_PagingNobodyThere(t *testing.T) {
	pbx := startPBX(t, pbxOptions{
		Extensions: threeExts(), BusySeconds: 1,
		Paging: []pagingSpec{{Code: "81", Mode: "unicast", Members: []string{"110"}}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111")
	out, err := p[0].invite(ctx, "*81", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustEnd(t, out, 5*time.Second, "page without reachable phones")
	noCallsLeft(t, pbx)
}

// REQ-PBX-4: multicast paging sends G.711 RTP to the group address.
func TestREQ_PBX_MulticastPaging(t *testing.T) {
	lo, err := net.InterfaceByIndex(1)
	if err != nil {
		t.Skip("no loopback interface")
	}
	group := &net.UDPAddr{IP: net.IPv4(239, 255, 71, 71), Port: freeUDPPort(t)}
	conn, err := net.ListenMulticastUDP("udp4", lo, group)
	if err != nil {
		t.Skipf("multicast unavailable: %v", err)
	}
	defer conn.Close()
	pbx := startPBX(t, pbxOptions{
		Paging: []pagingSpec{{Code: "82", Mode: "multicast", Addr: group.String()}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111")
	out, err := p[0].invite(ctx, "*82", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = startProbe(ctx, t, "111", out, toneA)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	var last rtp.Packet
	for i := 0; i < 20; i++ {
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("no multicast RTP after %d packets: %v", i, err)
		}
		var pkt rtp.Packet
		if err := pkt.Unmarshal(append([]byte(nil), buf[:n]...)); err != nil {
			t.Fatal(err)
		}
		if pkt.PayloadType != 0 || len(pkt.Payload) != 160 {
			t.Fatalf("packet %d: pt=%d len=%d", i, pkt.PayloadType, len(pkt.Payload))
		}
		if i > 0 && (pkt.SequenceNumber != last.SequenceNumber+1 || pkt.Timestamp != last.Timestamp+160) {
			t.Fatalf("packet %d: seq %d->%d ts %d->%d", i, last.SequenceNumber, pkt.SequenceNumber, last.Timestamp, pkt.Timestamp)
		}
		last = pkt
	}
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

const trunkHost = "127.0.0.2"

// mustShowTrunkCall checks that the status report lists one call over the trunk.
func mustShowTrunkCall(t *testing.T, pbx *testPBX, trunkName string) {
	t.Helper()
	calls := pbx.Srv.Status().BridgedCalls
	if len(calls) != 1 || calls[0].Trunk != trunkName || calls[0].Since.IsZero() {
		t.Fatalf("status calls = %+v, want one over trunk %s", calls, trunkName)
	}
}

func trunkPBX(t *testing.T, route *store.TrunkRoute) (*testPBX, *handset) {
	t.Helper()
	port := freeUDPPort(t)
	pbx := startPBX(t, pbxOptions{
		Extensions: threeExts(), BusySeconds: 1,
		Configure: func(c *config.Config) {
			c.Trunks = []config.TrunkConfig{{
				ID: 1, Name: "Carrier", Prefix: "90", Server: net.JoinHostPort(trunkHost, strconv.Itoa(port)),
				Username: "acct", Password: "pw", Transport: "udp", Keepalive: "off", Enabled: true,
			}}
		},
		Setup: func(st *store.Store, _ string) {
			if route != nil {
				if err := st.SaveTrunkRoute(*route); err != nil {
					t.Fatal(err)
				}
			}
		},
	})
	return pbx, newHandsetAt(t, trunkHost, port, pbx.Port, "07700900123", "")
}

// REQ-PBX-4, REQ-BRIDGE-6: outbound trunk call with audio, then call return.
func TestREQ_PBX_OutboundTrunkCall(t *testing.T) {
	pbx, carrier := trunkPBX(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := phones(t, pbx, "111")[0]
	ch := carrier.answering()
	out, err := a.invite(ctx, "905551234", nil)
	if err != nil {
		t.Fatalf("trunk call: %v", err)
	}
	leg := awaitLeg(t, ch, "carrier")
	if leg.ToUser() != "5551234" {
		t.Fatalf("carrier was asked for %q", leg.ToUser())
	}
	if from := leg.InviteRequest.From().Address; from.User != "acct" {
		t.Fatalf("From user %q, want the trunk account", from.User)
	}
	pa, pt := startProbe(ctx, t, "111", out, toneA), startProbe(ctx, t, "carrier", leg, toneB)
	mustTalk(t, "trunk call", pa, toneA, pt, toneB)
	mustShowTrunkCall(t, pbx, "Carrier")
	_ = leg.Hangup(ctx)
	mustEnd(t, out, 3*time.Second, "REQ-CALL-4 trunk")
	if last, _ := pbx.Store.GetLastDialed("111"); last != "905551234" {
		t.Fatalf("redial number = %q", last)
	}
	log, _ := pbx.Store.ListCallLog(10)
	if len(log) != 1 || log[0].Direction != "outbound-trunk" {
		t.Fatalf("call log = %+v", log)
	}
	noCallsLeft(t, pbx)
}

// REQ-PBX-4: inbound trunk call to the routed extension, counted and returnable.
func TestREQ_PBX_InboundTrunkCall(t *testing.T) {
	pbx, carrier := trunkPBX(t, &store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := phones(t, pbx, "110")[0]
	ch := b.answering()
	out, err := carrier.invite(ctx, "0201234567", nil)
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	leg := awaitLeg(t, ch, "110")
	if from := leg.InviteRequest.From().Address.User; from != "07700900123" {
		t.Fatalf("phone shows caller %q", from)
	}
	pt, pb := startProbe(ctx, t, "carrier", out, toneA), startProbe(ctx, t, "110", leg, toneB)
	mustTalk(t, "inbound trunk call", pt, toneA, pb, toneB)
	mustShowTrunkCall(t, pbx, "Carrier")
	if n := pbx.Srv.Status().ActiveCallCount; n != 1 {
		t.Fatalf("active calls = %d", n)
	}
	if last, _ := pbx.Store.GetLastCaller("110"); last != "9007700900123" {
		t.Fatalf("call return number = %q, want it dialable through the trunk", last)
	}
	_ = out.Hangup(ctx)
	mustEnd(t, leg, 3*time.Second, "REQ-CALL-4 trunk")
	noCallsLeft(t, pbx)
}

// A forged From must not buy calls through the trunk.
func TestTrunkDialRequiresAuthentication(t *testing.T) {
	pbx, carrier := trunkPBX(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = phones(t, pbx, "111") // registered from 127.0.0.1
	ch := carrier.answering()

	forger := newHandsetAt(t, "127.0.0.3", 0, pbx.Port, "111", "wrong")
	if _, err := forger.invite(ctx, "905551234", nil); inviteStatus(err) != 401 {
		t.Fatalf("forged trunk call: %v, want 401", err)
	}
	if _, err := forger.inviteServer(ctx, "905551234"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, err := forger.invite(ctx, "*78", nil); inviteStatus(err) != 401 {
		t.Fatalf("forged star code: %v, want 401", err)
	}
	stranger := newHandsetAt(t, "127.0.0.3", 0, pbx.Port, "999", "")
	if _, err := stranger.invite(ctx, "905551234", nil); inviteStatus(err) != 403 {
		t.Fatalf("stranger trunk call: %v, want 403", err)
	}
	if _, err := stranger.invite(ctx, "111", nil); inviteStatus(err) != 403 {
		t.Fatalf("stranger call to a phone: %v, want 403", err)
	}
	if len(ch) != 0 {
		t.Fatal("carrier was called")
	}

	moved := newHandsetAt(t, "127.0.0.3", 0, pbx.Port, "111", "testpass")
	out, err := moved.inviteServer(ctx, "905551234")
	if err != nil {
		t.Fatalf("correct password refused: %v", err)
	}
	awaitLeg(t, ch, "carrier")
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// DTMF keyed during a call has to reach the other phone.
func TestREQ_CALL_DTMFIsRelayed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		codecs []media.Codec
	}{
		{"same codec", []media.Codec{media.CodecAudioUlaw, media.CodecTelephoneEvent8000}},
		{"transcoded", []media.Codec{media.CodecAudioAlaw, media.CodecTelephoneEvent8000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pbx := startPBX(t, pbxOptions{})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			a := newHandset(t, pbx.Port, "111", "testpass", media.CodecAudioUlaw, media.CodecTelephoneEvent8000)
			b := newHandset(t, pbx.Port, "110", "testpass", tc.codecs...)
			a.register()
			b.register()
			ch := b.answering()
			out, err := a.invite(ctx, "110", nil)
			if err != nil {
				t.Fatal(err)
			}
			leg := awaitLeg(t, ch, "110")
			got := make(chan rune, 8)
			go func() {
				dr := diago.DTMFReader{}
				if _, err := leg.Media().AudioReader(diago.WithAudioReaderDTMF(&dr)); err != nil {
					return
				}
				dr.OnDTMF(func(d rune) error { got <- d; return nil })
				buf := make([]byte, media.RTPBufSize)
				for ctx.Err() == nil {
					if _, err := dr.Read(buf); err != nil {
						return
					}
				}
			}()
			time.Sleep(300 * time.Millisecond)
			if err := sendDTMF(out, "15#"); err != nil {
				t.Fatal(err)
			}
			digits := ""
			deadline := time.After(4 * time.Second)
			for len(digits) < 3 {
				select {
				case d := <-got:
					digits += string(d)
				case <-deadline:
					t.Fatalf("received %q, want 15#", digits)
				}
			}
			if digits != "15#" {
				t.Fatalf("received %q, want 15#", digits)
			}
		})
	}
}

// REQ-CONF-3: everyone hears the others and not themselves.
func TestREQ_CONF_ThreePartiesHearEachOther(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), Conferences: []confSpec{{Number: "600"}}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	freqs := []float64{toneA, toneB, toneC}
	var probes []*audioProbe
	var legs []*diago.DialogClientSession
	for i, h := range phones(t, pbx, "111", "110", "112") {
		out, err := h.invite(ctx, "600", nil)
		if err != nil {
			t.Fatal(err)
		}
		legs = append(legs, out)
		probes = append(probes, startProbe(ctx, t, h.ext, out, freqs[i]))
	}
	time.Sleep(500 * time.Millisecond)
	for i, p := range probes {
		for j, f := range freqs {
			if i != j {
				p.mustHear(t, f, "conference")
			}
		}
		if l := p.level(freqs[i]); l > 800 {
			t.Errorf("%s hears itself (level %.0f)", p.name, l)
		}
	}
	// A participant who stops sending must fall silent, not be repeated.
	probes[0].mute(true)
	time.Sleep(700 * time.Millisecond)
	if l := probes[1].level(toneA); l > 300 {
		t.Errorf("muted participant still heard (level %.0f)", l)
	}
	for _, l := range legs {
		_ = l.Hangup(ctx)
	}
	noCallsLeft(t, pbx)
}

// REQ-PBX-3: a missed call can be returned with *69.
func TestREQ_PBX_CallReturnAfterMissedCall(t *testing.T) {
	pbx := startPBX(t, pbxOptions{BusySeconds: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	a, b := p[0], p[1]
	b.rejecting(sip.StatusBusyHere, "Busy Here")
	if out, err := a.invite(ctx, "110", nil); err == nil {
		mustEnd(t, out, 4*time.Second, "busy")
	}
	ch := a.answering()
	out, err := b.invite(ctx, "*69", nil)
	if err != nil {
		t.Fatalf("*69: %v", err)
	}
	awaitLeg(t, ch, "111")
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// A malformed datagram must not take the PBX down for everyone.
func TestMalformedSIPDoesNotStopPBX(t *testing.T) {
	// The malformed requests are from 113 to 112, so that one handled late cannot
	// ring the phones of the call made afterwards (all are on 127.0.0.1).
	pbx := startPBX(t, pbxOptions{Extensions: map[string]string{"110": "testpass", "111": "testpass", "112": "testpass", "113": "testpass"}})
	conn, err := net.Dial("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(pbx.Port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	via := "Via: SIP/2.0/UDP " + conn.LocalAddr().String() + ";branch=z9hG4bK"
	const ids = "Call-ID: bad@x\r\nMax-Forwards: 70\r\n"
	for i, m := range []string{"INVITE", "REGISTER", "SUBSCRIBE", "NOTIFY", "MESSAGE", "INFO", "REFER", "OPTIONS", "BYE", "ACK", "CANCEL", "UPDATE"} {
		start := m + " sip:112@127.0.0.1 SIP/2.0\r\n" + via + m + strconv.Itoa(i+1) + "\r\n"
		cseq := "CSeq: 1 " + m + "\r\n"
		for _, rest := range []string{
			"\r\n",
			ids + cseq + "\r\n",
			ids + cseq + "From: <sip:113@x>\r\nTo: <sip:112@x>\r\n\r\n",
			ids + cseq + "From: <sip:113@x>;tag=1\r\nTo: <sip:112@x>;tag=2\r\nContent-Length: 0\r\n\r\n",
			ids + cseq + "From: <sip:113@x>;tag=1\r\nTo: <sip:112@x>\r\nContact: *\r\nExpires: -5\r\nContent-Length: 4\r\n\r\nv=0\n",
			ids + cseq + "From: \"x\r\nTo: <sip:\r\nContact: <>\r\n\r\n",
		} {
			_, _ = conn.Write([]byte(start + rest))
		}
	}
	_, _ = conn.Write([]byte{0, 1, 2, 3, 0xff})
	time.Sleep(500 * time.Millisecond)

	// The malformed INVITEs from "113" may start a call that nobody answers for.
	// It must end on its own, before the real call is checked.
	start := time.Now()
	if !waitFor(45*time.Second, func() bool { return pbx.Srv.Status().ActiveCallCount == 0 }) {
		t.Fatalf("malformed INVITE left a call: %+v", pbx.Srv.Status())
	}
	t.Logf("malformed calls ended after %v", time.Since(start).Round(100*time.Millisecond))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	out, _, _, _ := callUp(t, ctx, p[0], toneA, p[1], toneB)
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}
