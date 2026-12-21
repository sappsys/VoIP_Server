package media

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	diagomedia "github.com/emiago/diago/media"
)

func sdpWithVideo(ip string, port int, formats, extra string) []byte {
	return []byte(fmt.Sprintf("v=0\r\no=- 1 1 IN IP4 %[1]s\r\ns=-\r\nc=IN IP4 %[1]s\r\nt=0 0\r\n"+
		"m=audio 5004 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendonly\r\n"+
		"m=video %[2]d RTP/AVP %[3]s\r\n%[4]s", ip, port, formats, extra))
}

const h264 = "b=AS:512\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42e01f\r\n"

func TestHasVideo(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{string(sdpWithVideo("10.0.0.9", 5006, "96", h264)), true},
		{string(sdpWithVideo("10.0.0.9", 0, "96", h264)), false},
		{"v=0\r\nc=IN IP4 10.0.0.9\r\nm=audio 5004 RTP/AVP 0\r\n", false},
		{"v=0\r\nc=IN IP4 10.0.0.9\r\nm=video 5006 UDP/TLS/RTP/SAVPF 96\r\n", false},
		{"", false},
	} {
		if got := HasVideo([]byte(tc.body)); got != tc.want {
			t.Errorf("HasVideo = %v, want %v for\n%s", got, tc.want, tc.body)
		}
	}
}

func TestParseVideoReadsOnlyItsSection(t *testing.T) {
	v, ok := findVideo(sdpWithVideo("10.0.0.9", 5006, "96", h264+"c=IN IP4 10.0.0.8\r\na=rtcp:6001\r\na=rtcp-mux\r\na=ssrc:1 x\r\n"))
	if !ok || !v.send || !v.recv {
		t.Fatalf("audio direction applied to video: %+v", v)
	}
	if v.rtp.String() != "10.0.0.8:5006" || v.rtcp.String() != "10.0.0.8:6001" {
		t.Errorf("addresses %v %v", v.rtp, v.rtcp)
	}
	if s := v.section(4000, true, true); strings.Contains(s, "mux") || strings.Contains(s, "ssrc") || strings.Contains(s, "rtcp:") {
		t.Errorf("transport attributes of the phone must not be forwarded:\n%s", s)
	}
}

type videoPhone struct{ rtp, rtcp *net.UDPConn }

func newVideoPhone(t *testing.T) videoPhone {
	t.Helper()
	rtp, rtcp, err := diagomedia.ListenPair(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rtp.Close(); rtcp.Close() })
	return videoPhone{rtp, rtcp}
}

func (p videoPhone) port() int { return p.rtp.LocalAddr().(*net.UDPAddr).Port }

func passes(t *testing.T, from *net.UDPConn, port int, to *net.UDPConn) bool {
	t.Helper()
	if _, err := from.WriteToUDP([]byte("frame"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	_ = to.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	n, _, err := to.ReadFromUDP(buf)
	return err == nil && string(buf[:n]) == "frame"
}

func sectionPort(t *testing.T, section string) int {
	t.Helper()
	var port int
	if _, err := fmt.Sscanf(section, "m=video %d ", &port); err != nil {
		t.Fatalf("no port in %q", section)
	}
	return port
}

func TestVideoRelay(t *testing.T) {
	a, b, stranger := newVideoPhone(t), newVideoPhone(t), newVideoPhone(t)
	lo := net.IPv4(127, 0, 0, 1)
	offer := sdpWithVideo("127.0.0.1", a.port(), "96 97", h264+"a=rtpmap:97 VP8/90000\r\n")
	r, err := NewVideoRelay(offer, lo)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	toCallee := r.CalleeSection("")
	if !strings.Contains(toCallee, "H264") || !strings.Contains(toCallee, "VP8") || !strings.Contains(toCallee, "a=sendrecv") {
		t.Errorf("callee is offered\n%s", toCallee)
	}
	if early := r.CallerSection("m=video"); sectionPort(t, early) == 0 {
		t.Error("early media must not decline the video")
	}

	if !r.Answered(sdpWithVideo("127.0.0.1", b.port(), "96", h264), lo) {
		t.Fatal("answer with video not accepted")
	}
	section := fmt.Sprintf("m=video %d RTP/AVP 96 97\r\n", a.port())
	toCaller := r.CallerSection(section)
	if strings.Contains(toCaller, "VP8") || !strings.Contains(toCaller, "RTP/AVP 96\r\n") {
		t.Errorf("caller must get only what the callee accepted:\n%s", toCaller)
	}

	pa, pb := sectionPort(t, toCaller), sectionPort(t, toCallee)
	if !passes(t, a.rtp, pa, b.rtp) || !passes(t, b.rtp, pb, a.rtp) {
		t.Error("RTP is not relayed both ways")
	}
	if !passes(t, a.rtcp, pa+1, b.rtcp) || !passes(t, b.rtcp, pb+1, a.rtcp) {
		t.Error("RTCP is not relayed both ways")
	}

	// The caller holds: it gets no more video until it resumes.
	if s := r.CallerSection(section + "a=sendonly\r\n"); !strings.Contains(s, "a=recvonly") {
		t.Errorf("hold answered with\n%s", s)
	}
	if passes(t, b.rtp, pb, a.rtp) {
		t.Error("video sent to a phone that holds the call")
	}
	if s := r.CallerSection(section); !strings.Contains(s, "a=sendrecv") {
		t.Errorf("resume answered with\n%s", s)
	}
	if !passes(t, b.rtp, pb, a.rtp) {
		t.Error("no video after resume")
	}

	// NAT: the phone sends from another port than it announced.
	if !passes(t, stranger.rtp, pa, b.rtp) || !passes(t, b.rtp, pb, stranger.rtp) {
		t.Error("relay does not follow a phone behind NAT")
	}

	r.Close()
	if r.CallerSection(section) != "" {
		t.Error("a closed relay must decline video")
	}
}

func TestVideoRelayIgnoresStrangers(t *testing.T) {
	a, b := newVideoPhone(t), newVideoPhone(t)
	// The caller announces, and signals from, an address that is not the sender's.
	r, err := NewVideoRelay(sdpWithVideo("192.0.2.1", 5006, "96", h264), net.ParseIP("192.0.2.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.Answered(sdpWithVideo("127.0.0.1", b.port(), "96", h264), net.IPv4(127, 0, 0, 1))
	if passes(t, a.rtp, r.caller.port(), b.rtp) {
		t.Error("packets of a stranger were relayed")
	}
}
