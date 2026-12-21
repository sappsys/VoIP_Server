//go:build integration

package integration_test

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/trunk"
)

// The status report has one line per registered phone with where it registered from.
func TestStatusListsRegisteredLines(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	phones(t, pbx, "111", "110")
	regs := pbx.Srv.Status().Registrations
	got := map[string]bool{}
	for _, r := range regs {
		got[r.Extension] = true
		if !strings.HasPrefix(r.Source, "127.0.0.1:") || r.Contact == "" || r.Transport != "UDP" ||
			r.Since.IsZero() || !r.Expires.After(time.Now()) {
			t.Errorf("registration = %+v", r)
		}
	}
	if !got["110"] || !got["111"] || got["112"] {
		t.Fatalf("registered lines = %+v", regs)
	}
}

// A trunk monitored by OPTIONS shows reachable while its provider answers, and
// unreachable for a server nobody listens on.
func TestTrunkStatusFromOptionsKeepalive(t *testing.T) {
	port := freeUDPPort(t)
	dead := freeUDPPort(t)
	pbx := startPBX(t, pbxOptions{
		Extensions: threeExts(),
		Configure: func(c *config.Config) {
			c.Trunks = []config.TrunkConfig{
				{ID: 1, Name: "Carrier", Prefix: "90", Server: net.JoinHostPort(trunkHost, strconv.Itoa(port)),
					Transport: "udp", Keepalive: "options", KeepaliveSeconds: 2, Enabled: true},
				{ID: 2, Name: "Gone", Prefix: "80", Server: net.JoinHostPort("127.0.0.1", strconv.Itoa(dead)),
					Transport: "udp", Keepalive: "options", KeepaliveSeconds: 2, Enabled: true},
			}
		},
	})
	_ = newHandsetAt(t, trunkHost, port, pbx.Port, "07700900123", "") // the carrier, answering OPTIONS
	state := func(id int) trunk.Status {
		for _, s := range pbx.Srv.Status().Trunks {
			if s.ID == id {
				return s
			}
		}
		return trunk.Status{}
	}
	if !waitFor(10*time.Second, func() bool { return state(1).State == trunk.StateReachable }) {
		t.Fatalf("answering carrier: %+v", state(1))
	}
	if !waitFor(12*time.Second, func() bool { return state(2).State == trunk.StateUnreachable }) {
		t.Fatalf("silent server: %+v", state(2))
	}
	if n := pbx.Srv.Status().TrunksConnected(); n != 1 {
		t.Fatalf("connected trunks = %d, want 1", n)
	}
}
