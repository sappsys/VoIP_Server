package media

import (
	"net"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// A remote may number a dynamic codec differently from us, and a packet of an
// unknown type must not block the session.
func TestRTPSessionPayloadTypes(t *testing.T) {
	mk := func(pt uint8) Codec {
		return Codec{Name: "G726-16", PayloadType: pt, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1}
	}
	newSess := func() *MediaSession {
		m := &MediaSession{Codecs: []Codec{mk(111)}, filterCodecs: []Codec{mk(98)}, Laddr: net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, Mode: "sendrecv"}
		if err := m.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		return m
	}
	ma, mb := newSess(), newSess()
	ma.SetRemoteAddr(&mb.Laddr)
	mb.SetRemoteAddr(&ma.Laddr)
	a, b := NewRTPSession(ma), NewRTPSession(mb)

	done := make(chan struct{})
	go func() {
		defer close(done)
		send := func(pt uint8, ssrc uint32) error {
			return a.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SSRC: ssrc, SequenceNumber: 1}, Payload: make([]byte, 40)})
		}
		if err := send(77, 1); err == nil {
			t.Error("unknown payload type was accepted")
		}
		if err := send(98, 2); err != nil {
			t.Errorf("negotiated payload type refused: %v", err)
		}
		buf := make([]byte, RTPBufSize)
		var pkt rtp.Packet // the unknown packet reached the wire, but is skipped
		if n, err := b.ReadRTP(buf, &pkt); err != nil || n == 0 || pkt.PayloadType != 98 {
			t.Errorf("read %d bytes of payload type %d: %v", n, pkt.PayloadType, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("session blocked after an unknown payload type")
	}
}
