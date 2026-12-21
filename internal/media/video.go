package media

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	diagomedia "github.com/emiago/diago/media"
	"github.com/emiago/diago/media/sdp"
)

// videoStream is what one phone said about its video in an SDP section.
type videoStream struct {
	proto      string
	formats    []string
	attrs      []string // b= and a= lines that describe the codecs
	send, recv bool
	rtp, rtcp  *net.UDPAddr // nil if the section has no usable port
}

// parseVideo reads an m=video section. fallbackIP is the session-level address, for
// sections without a c= line.
func parseVideo(section string, fallbackIP net.IP) (videoStream, bool) {
	v := videoStream{send: true, recv: true}
	lines := strings.Split(strings.TrimRight(section, "\r\n"), "\r\n")
	f := strings.Fields(strings.TrimPrefix(lines[0], "m="))
	if len(f) < 4 || f[0] != "video" {
		return v, false
	}
	portText, _, _ := strings.Cut(f[1], "/")
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return v, false
	}
	switch f[2] {
	case "RTP/AVP", "RTP/AVPF", "RTP/SAVP", "RTP/SAVPF":
	default:
		return v, false // DTLS and ICE need an endpoint, not a relay
	}
	v.proto, v.formats = f[2], f[3:]
	ip, rtcpPort := fallbackIP, port+1
	for _, line := range lines[1:] {
		value := strings.TrimPrefix(line, "a=")
		name, rest, _ := strings.Cut(value, ":")
		switch {
		case strings.HasPrefix(line, "c="):
			ip = connectionIP(line)
		case strings.HasPrefix(line, "b="):
			v.attrs = append(v.attrs, line)
		case value == "sendonly":
			v.recv = false
		case value == "recvonly":
			v.send = false
		case value == "inactive":
			v.send, v.recv = false, false
		case name == "rtcp":
			if fields := strings.Fields(rest); len(fields) > 0 {
				if p, err := strconv.Atoi(fields[0]); err == nil && p > 0 && p < 65536 {
					rtcpPort = p
				}
			}
		case slices.Contains([]string{"rtpmap", "fmtp", "rtcp-fb", "crypto", "framerate", "framesize", "imageattr"}, name):
			v.attrs = append(v.attrs, line)
		}
	}
	if ip == nil {
		return v, false
	}
	if !ip.IsUnspecified() { // 0.0.0.0 is the old way to say "on hold"
		v.rtp = &net.UDPAddr{IP: ip, Port: port}
		v.rtcp = &net.UDPAddr{IP: ip, Port: rtcpPort}
	}
	return v, true
}

func connectionIP(line string) net.IP {
	f := strings.Fields(strings.TrimPrefix(line, "c="))
	if len(f) < 3 {
		return nil
	}
	addr, _, _ := strings.Cut(f[2], "/")
	return net.ParseIP(addr)
}

// only keeps the formats that are also in other, with their attributes.
func (v videoStream) only(other []string) videoStream {
	var keep []string
	for _, f := range v.formats {
		if slices.Contains(other, f) {
			keep = append(keep, f)
		}
	}
	var attrs []string
	for _, line := range v.attrs {
		name, rest, _ := strings.Cut(strings.TrimPrefix(line, "a="), ":")
		switch name {
		case "rtpmap", "fmtp", "rtcp-fb", "framesize", "imageattr":
			if pt, _, _ := strings.Cut(rest, " "); pt != "*" && !slices.Contains(keep, pt) {
				continue
			}
		}
		attrs = append(attrs, line)
	}
	v.formats, v.attrs = keep, attrs
	return v
}

// section describes the stream as seen by a phone that has to send it to port.
func (v videoStream) section(port int, send, recv bool) string {
	if len(v.formats) == 0 {
		return ""
	}
	direction := "inactive"
	switch {
	case send && recv:
		direction = "sendrecv"
	case send:
		direction = "sendonly"
	case recv:
		direction = "recvonly"
	}
	lines := []string{fmt.Sprintf("m=video %d %s %s", port, v.proto, strings.Join(v.formats, " "))}
	for _, prefix := range []string{"b=", "a="} { // bandwidth precedes attributes (RFC 4566 5)
		for _, l := range v.attrs {
			if strings.HasPrefix(l, prefix) {
				lines = append(lines, l)
			}
		}
	}
	lines = append(lines, "a="+direction)
	return strings.Join(lines, "\r\n") + "\r\n"
}

// sessionIP is the session-level address of an SDP body.
func sessionIP(body []byte) net.IP {
	session, _ := sdp.Split(body)
	for _, line := range strings.Split(session, "\r\n") {
		if strings.HasPrefix(line, "c=") {
			return connectionIP(line)
		}
	}
	return nil
}

func findVideo(body []byte) (videoStream, bool) {
	_, sections := sdp.Split(body)
	for _, s := range sections {
		if v, ok := parseVideo(s, sessionIP(body)); ok {
			return v, true
		}
	}
	return videoStream{}, false
}

// HasVideo reports whether an SDP body offers or accepts video that can be relayed.
func HasVideo(body []byte) bool {
	_, ok := findVideo(body)
	return ok
}

// videoLeg is the relay's side towards one phone.
type videoLeg struct {
	rtp, rtcp *net.UDPConn
	signalIP  net.IP // where the phone's SIP comes from, for phones behind NAT
	remote    videoStream
	known     bool // remote is set

	sendRTP, sendRTCP atomic.Pointer[net.UDPAddr] // nil = send nothing
}

func (l *videoLeg) port() int { return l.rtp.LocalAddr().(*net.UDPAddr).Port }

func (l *videoLeg) update(v videoStream) {
	moved := !l.known || l.remote.rtp.String() != v.rtp.String()
	l.remote, l.known = v, true
	if v.rtp == nil || !v.recv {
		l.sendRTP.Store(nil)
	} else if moved || l.sendRTP.Load() == nil {
		l.sendRTP.Store(v.rtp)
	}
	if moved {
		l.sendRTCP.Store(v.rtcp)
	}
}

// VideoRelay passes the video of a call between two phones without touching it. The
// phones negotiate codecs with each other through the SDP sections it produces.
type VideoRelay struct {
	mu       sync.Mutex
	closed   bool
	answered bool // the callee's answer is known
	caller   videoLeg
	callee   videoLeg

	packets atomic.Int64
}

// NewVideoRelay prepares a relay for the video in a caller's offer. callerIP is
// where the caller's SIP packets come from.
func NewVideoRelay(offer []byte, callerIP net.IP) (*VideoRelay, error) {
	v, ok := findVideo(offer)
	if !ok {
		return nil, errors.New("no video in offer")
	}
	r := &VideoRelay{}
	for _, l := range []*videoLeg{&r.caller, &r.callee} {
		var err error
		if l.rtp, l.rtcp, err = diagomedia.ListenPair(nil); err != nil {
			r.Close()
			return nil, err
		}
	}
	r.caller.signalIP = callerIP
	r.caller.update(v)
	go r.pump(&r.caller, &r.callee, false)
	go r.pump(&r.caller, &r.callee, true)
	go r.pump(&r.callee, &r.caller, false)
	go r.pump(&r.callee, &r.caller, true)
	return r, nil
}

// Answered takes the callee's answer. It reports whether the callee accepted video.
func (r *VideoRelay) Answered(answer []byte, calleeIP net.IP) bool {
	v, ok := findVideo(answer)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !ok || r.closed {
		return false
	}
	r.callee.signalIP = calleeIP
	r.callee.update(v)
	r.answered = true
	return true
}

// CallerSection answers the caller's video section.
func (r *VideoRelay) CallerSection(remote string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ""
	}
	if !r.answered {
		// Early media: the caller may take this for the answer, so accept for now.
		v := r.caller.remote
		return v.section(r.caller.port(), v.recv, v.send)
	}
	return r.reply(&r.caller, &r.callee, remote)
}

// CalleeSection offers the caller's video to the callee and answers its later offers.
func (r *VideoRelay) CalleeSection(remote string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ""
	}
	if remote == "" {
		v := r.caller.remote
		return v.section(r.callee.port(), v.send, v.recv)
	}
	return r.reply(&r.callee, &r.caller, remote)
}

func (r *VideoRelay) reply(to, peer *videoLeg, remote string) string {
	if !r.answered {
		return ""
	}
	var ip net.IP
	if to.remote.rtp != nil {
		ip = to.remote.rtp.IP
	}
	v, ok := parseVideo(remote, ip)
	if !ok {
		return ""
	}
	to.update(v)
	// The direction follows this phone only: the other one may be on hold just now,
	// and nobody would tell this phone when it is back.
	return peer.remote.only(v.formats).section(to.port(), v.recv, v.send)
}

// Packets is the number of packets relayed so far.
func (r *VideoRelay) Packets() int64 { return r.packets.Load() }

// Close stops the relay. Video is declined in later SDP.
func (r *VideoRelay) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	for _, c := range []*net.UDPConn{r.caller.rtp, r.caller.rtcp, r.callee.rtp, r.callee.rtcp} {
		if c != nil {
			_ = c.Close()
		}
	}
}

// pump relays from one phone to the other until the relay is closed.
func (r *VideoRelay) pump(from, to *videoLeg, rtcp bool) {
	in, out := from.rtp, to.rtp
	source, dest := &from.sendRTP, &to.sendRTP
	if rtcp {
		in, out = from.rtcp, to.rtcp
		source, dest = &from.sendRTCP, &to.sendRTCP
	}
	buf := make([]byte, 65535)
	for {
		n, addr, err := in.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue // e.g. ICMP port unreachable from an earlier write
		}
		if !r.fromPhone(from, addr, source) {
			continue
		}
		if d := dest.Load(); d != nil {
			if _, err := out.WriteToUDP(buf[:n], d); err == nil {
				r.packets.Add(1)
			}
		}
	}
}

// fromPhone drops packets of strangers, and sends to where the phone really is if
// NAT changed its address.
func (r *VideoRelay) fromPhone(l *videoLeg, addr *net.UDPAddr, send *atomic.Pointer[net.UDPAddr]) bool {
	cur := send.Load()
	if cur != nil && cur.Port == addr.Port && cur.IP.Equal(addr.IP) {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !l.known || !(l.remote.rtp != nil && addr.IP.Equal(l.remote.rtp.IP)) && !addr.IP.Equal(l.signalIP) {
		return false
	}
	if cur != nil {
		send.Store(addr)
	}
	return true
}
