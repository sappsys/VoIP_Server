//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/config"
)

// camera is the video side of a handset: it remembers the SDP it was sent and
// exchanges packets with whatever port that names.
type camera struct {
	conn *net.UDPConn

	mu   sync.Mutex
	seen []string
}

func newCamera(t *testing.T) *camera {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &camera{conn: conn}
}

func (c *camera) section(remote string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen = append(c.seen, remote)
	return fmt.Sprintf("m=video %d RTP/AVP 99\r\na=rtpmap:99 H264/90000\r\na=fmtp:99 profile-level-id=42e01f\r\n",
		c.conn.LocalAddr().(*net.UDPAddr).Port)
}

func videoSection(body []byte) string {
	_, s, ok := strings.Cut(string(body), "m=video ")
	if !ok {
		return ""
	}
	return "m=video " + s
}

func videoPort(t *testing.T, section string) int {
	t.Helper()
	var port int
	if _, err := fmt.Sscanf(section, "m=video %d ", &port); err != nil {
		t.Fatalf("no video port in %q", section)
	}
	return port
}

func (c *camera) mustReach(t *testing.T, port int, other *camera, what string) {
	t.Helper()
	ok := waitFor(3*time.Second, func() bool {
		_, _ = c.conn.WriteToUDP([]byte(what), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		buf := make([]byte, 64)
		_ = other.conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, _, err := other.conn.ReadFromUDP(buf)
		return err == nil && string(buf[:n]) == what
	})
	if !ok {
		t.Errorf("video does not arrive: %s", what)
	}
}

func startVideoPBX(t *testing.T, enabled ...string) *testPBX {
	return startPBX(t, pbxOptions{
		Extensions: map[string]string{"110": "testpass", "111": "testpass"},
		ExtSetup: func(ext string, e *config.Extension) {
			for _, x := range enabled {
				e.VideoEnabled = e.VideoEnabled || x == ext
			}
		},
	})
}

func videoCall(t *testing.T, ctx context.Context, a, b *handset, ca, cb *camera) (*diago.DialogClientSession, *diago.DialogServerSession) {
	t.Helper()
	ch := make(chan *diago.DialogServerSession, 1)
	b.setInbound(func(in *diago.DialogServerSession) {
		if cb != nil {
			in.SetMediaSections(cb.section)
		}
		if _, err := in.Answer(diago.AnswerOptions{}); err != nil {
			return
		}
		ch <- in
		<-in.Context().Done()
	})
	out, _, err := a.clientDg.Invite(ctx, a.uri(b.ext), diago.InviteOptions{MediaSections: ca.section})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if err := out.Ack(ctx); err != nil {
		t.Fatal(err)
	}
	return out, awaitLeg(t, ch, b.ext)
}

func TestVideoPassthrough(t *testing.T) {
	pbx := startVideoPBX(t, "110", "111")
	p := phones(t, pbx, "110", "111")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	ca, cb := newCamera(t), newCamera(t)
	out, in := videoCall(t, ctx, p[0], p[1], ca, cb)

	toCallee, toCaller := videoSection(in.InviteRequest.Body()), videoSection(out.InviteResponse.Body())
	if !strings.Contains(toCallee, "H264") || !strings.Contains(toCaller, "H264") {
		t.Fatalf("H.264 not negotiated; callee got\n%s\ncaller got\n%s", toCallee, toCaller)
	}
	portA, portB := videoPort(t, toCaller), videoPort(t, toCallee)
	ca.mustReach(t, portA, cb, "caller to callee")
	cb.mustReach(t, portB, ca, "callee to caller")

	pa, pb := startProbe(ctx, t, "caller", out, 600), startProbe(ctx, t, "callee", in, 900)
	defer pa.stop()
	defer pb.stop()
	mustTalk(t, "audio next to video", pa, 600, pb, 900)

	// Hold and resume must not lose the video.
	if err := out.Hold(ctx); err != nil {
		t.Fatalf("hold: %v", err)
	}
	time.Sleep(time.Second)
	if err := out.Unhold(ctx); err != nil {
		t.Fatalf("unhold: %v", err)
	}
	ca.mu.Lock()
	last := ca.seen[len(ca.seen)-1]
	ca.mu.Unlock()
	if got := videoPort(t, last); got != portA {
		t.Errorf("video port after resume %d, want %d", got, portA)
	}
	ca.mustReach(t, portA, cb, "after resume")
	mustTalk(t, "audio after resume", pa, 600, pb, 900)

	_ = out.Hangup(ctx)
	mustEnd(t, in, 5*time.Second, "callee after hangup")
}

// A phone that offers video still gets an ordinary call from one without.
func TestVideoDeclined(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled []string
		camera  bool
		offered bool
	}{
		{"callee has no camera", []string{"110", "111"}, false, true},
		{"video disabled for callee", []string{"110"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pbx := startVideoPBX(t, tc.enabled...)
			p := phones(t, pbx, "110", "111")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var cb *camera
			if tc.camera {
				cb = newCamera(t)
			}
			out, in := videoCall(t, ctx, p[0], p[1], newCamera(t), cb)
			if got := videoSection(in.InviteRequest.Body()) != ""; got != tc.offered {
				t.Errorf("callee offered video = %v, want %v", got, tc.offered)
			}
			if s := videoSection(out.InviteResponse.Body()); s == "" || videoPort(t, s) != 0 {
				t.Errorf("answer must decline the video section (RFC 3264), got %q", s)
			}
			pa, pb := startProbe(ctx, t, "caller", out, 600), startProbe(ctx, t, "callee", in, 900)
			defer pa.stop()
			defer pb.stop()
			mustTalk(t, "audio", pa, 600, pb, 900)
			_ = out.Hangup(ctx)
		})
	}
}
