//go:build integration

package integration_test

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// unreachableHost is a private address the carrier cannot reach, as the PBX's own is
// for a provider on the internet.
const unreachableHost = "10.255.255.1"

func natTrunkPBX(t *testing.T, keepalive string) (*testPBX, *handset) {
	t.Helper()
	port := freeUDPPort(t)
	pbx := startPBX(t, pbxOptions{
		Extensions: threeExts(),
		Configure: func(c *config.Config) {
			c.Server.ExternalHost = unreachableHost
			c.Trunks = []config.TrunkConfig{{
				ID: 1, Name: "Carrier", Prefix: "90", Server: net.JoinHostPort(trunkHost, strconv.Itoa(port)),
				Transport: "udp", Keepalive: keepalive, KeepaliveSeconds: 1, Enabled: true,
			}}
		},
		Setup: func(st *store.Store, _ string) {
			if err := st.SaveTrunkRoute(store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110"}); err != nil {
				t.Fatal(err)
			}
		},
	})
	return pbx, newHandsetAt(t, trunkHost, port, pbx.Port, "07700900123", "")
}

// The provider is told the address it can reach us at, for signalling and audio,
// and hears the extension hang up.
func TestTrunkCallsUseTheAddressTheProviderSees(t *testing.T) {
	pbx, carrier := natTrunkPBX(t, "options")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	b := phones(t, pbx, "110")[0]
	if !waitFor(10*time.Second, func() bool { return pbx.Srv.Status().TrunksConnected() == 1 }) {
		t.Fatal("trunk not reachable")
	}

	ch := b.answering()
	out, err := carrier.invite(ctx, "0201234567", nil)
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	leg := awaitLeg(t, ch, "110")
	if h := out.InviteResponse.Contact().Address; h.Host != "127.0.0.1" || h.Port != pbx.Port {
		t.Errorf("inbound call: Contact %s:%d", h.Host, h.Port)
	}
	if sdp := string(out.InviteResponse.Body()); !strings.Contains(sdp, "c=IN IP4 127.0.0.1") {
		t.Errorf("inbound call: SDP\n%s", sdp)
	}
	if !waitFor(5*time.Second, func() bool { return len(pbx.Srv.Status().BridgedCalls) == 1 }) {
		t.Fatal("call not bridged: the ACK did not arrive")
	}
	_ = leg.Hangup(ctx)
	mustEnd(t, out, 3*time.Second, "extension hung up")
	noCallsLeft(t, pbx)

	cch := carrier.answering()
	pout, err := b.invite(ctx, "905551234", nil)
	if err != nil {
		t.Fatalf("outbound: %v", err)
	}
	cleg := awaitLeg(t, cch, "carrier")
	if h := cleg.InviteRequest.Contact().Address; h.Host != "127.0.0.1" || h.Port != pbx.Port {
		t.Errorf("outbound call: Contact %s:%d", h.Host, h.Port)
	}
	if sdp := string(cleg.InviteRequest.Body()); !strings.Contains(sdp, "c=IN IP4 127.0.0.1") {
		t.Errorf("outbound call: SDP\n%s", sdp)
	}
	// The carrier hangs up: the phone of this test cannot reach the PBX's Contact.
	_ = cleg.Hangup(ctx)
	mustEnd(t, pout, 5*time.Second, "carrier hung up")
	noCallsLeft(t, pbx)
}

// The extension hangs up a call whose ACK was lost: the caller still gets a BYE.
func TestExtensionHangupEndsTrunkCallWithoutACK(t *testing.T) {
	pbx, carrier := natTrunkPBX(t, "off") // the PBX's address is never learned
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := phones(t, pbx, "110")[0]
	ch := b.answering()
	out, err := carrier.invite(ctx, "0201234567", nil)
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	leg := awaitLeg(t, ch, "110")
	time.Sleep(500 * time.Millisecond)
	if n := len(pbx.Srv.Status().BridgedCalls); n != 0 {
		t.Fatalf("%d calls bridged: the ACK arrived, so this tests nothing", n)
	}
	_ = leg.Hangup(ctx)
	mustEnd(t, out, 5*time.Second, "extension hung up before the ACK")
	noCallsLeft(t, pbx)
}
