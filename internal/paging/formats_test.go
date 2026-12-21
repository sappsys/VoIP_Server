package paging

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/sappsys/VoIP_Server/internal/store"
)

type sent struct {
	pkt  []byte
	port int
	at   time.Duration
}

// page sends a second of voice in a format; frame n of the "encoded" audio is all n.
func page(t *testing.T, phones string, channel int, codec uint8) []sent {
	t.Helper()
	if err := CheckChannel(phones, channel); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var out []sent
	add := func(pkt []byte, port int) {
		out = append(out, sent{append([]byte(nil), pkt...), port, time.Since(start)})
	}
	f := FormatOf(&store.PagingGroup{Phones: phones, Channel: channel})
	if f.Key != phones {
		t.Fatalf("%q became %q", phones, f.Key)
	}
	s := f.sender(target{
		send: func(p []byte) { add(p, 0) }, control: add, channel: channel, codec: codec, caller: "Reception José",
		addr: &net.UDPAddr{IP: net.IPv4(224, 168, 168, 168), Port: 34567},
	})
	voice := &pcmQueue{}
	voice.write(make([]int16, 50*frameSamples))
	gone := make(chan struct{})
	close(gone)
	n := byte(0)
	if err := broadcast(s, voice, gone, func() {}, func([]int16) ([]byte, error) {
		n++
		return bytes.Repeat([]byte{n}, 160), nil
	}); err != nil || n != 50 {
		t.Fatalf("%d frames, %v", n, err)
	}
	return out
}

func TestChannelFormats(t *testing.T) {
	for _, tc := range []struct {
		phones        string
		channel, wire int
		codec         uint8
		yealink       bool
	}{
		{Yealink, 1, 26, 9, true}, {Yealink, 25, 50, 0, true},
		{Polycom, 1, 26, 9, false}, {Polycom, 25, 50, 0, false},
		{PolycomPTT, 1, 1, 0, false}, {Grandstream, 1, 1, 9, false}, {Grandstream, 50, 50, 0, false},
	} {
		t.Run(tc.phones, func(t *testing.T) {
			t.Parallel()
			out := page(t, tc.phones, tc.channel, tc.codec)
			if len(out) != 31+50+12 {
				t.Fatalf("%d packets", len(out))
			}
			// 13 bytes, without half a letter at the end.
			caller := []byte("Reception Jos")
			for i, s := range out {
				op := byte(0x10)
				if i < 31 {
					op = 0x0f
				} else if i >= 81 {
					op = 0xff
				}
				if p := s.pkt; p[0] != op || int(p[1]) != tc.wire || !bytes.Equal(p[2:6], out[0].pkt[2:6]) || p[6] != 13 || !bytes.Equal(p[7:20], caller) {
					t.Fatalf("packet %d: % x", i, p[:20])
				}
				if op != 0x10 {
					if len(s.pkt) != 20 {
						t.Fatalf("packet %d: %d bytes", i, len(s.pkt))
					}
					continue
				}
				n := byte(i - 30)
				frame := bytes.Repeat([]byte{n}, 160)
				want := append(bytes.Repeat([]byte{n - 1}, 160), frame...)
				if tc.yealink {
					want = append(append([]byte{}, frame...), frame...)
				} else if n == 1 {
					want = frame
				}
				if s.pkt[20] != tc.codec || s.pkt[21] != 0 || binary.BigEndian.Uint32(s.pkt[22:26]) != uint32(n)*160 || !bytes.Equal(s.pkt[26:], want) {
					t.Fatalf("audio %d: % x, %d bytes", n, s.pkt[20:30], len(s.pkt))
				}
			}
			alerts, wait := out[30].at-out[0].at, out[31].at-out[0].at
			if tc.yealink && (alerts > 200*time.Millisecond || wait < 500*time.Millisecond || wait > 900*time.Millisecond) ||
				!tc.yealink && (alerts < 850*time.Millisecond || wait < 900*time.Millisecond || wait > 1300*time.Millisecond) {
				t.Errorf("alerts took %v, audio after %v", alerts, wait)
			}
		})
	}
}

func TestLinksysFormat(t *testing.T) {
	out := page(t, Linksys, 0, 0)
	if len(out) != 2+50+2 {
		t.Fatalf("%d packets", len(out))
	}
	for i, s := range out {
		if i >= 2 && i < 52 {
			var p rtp.Packet
			if err := p.Unmarshal(s.pkt); err != nil || s.port != 0 || p.PayloadType != 0 || len(p.Payload) != 160 {
				t.Fatalf("audio %d: %v", i, err)
			}
			continue
		}
		cmd := byte(6)
		if i >= 52 {
			cmd = 7
		}
		if s.port != 6061 || !bytes.Equal(s.pkt[4:], []byte{0, 0, 0, cmd, 224, 168, 168, 168, 0, 0, 0x87, 0x07}) {
			t.Errorf("control %d to port %d: % x", i, s.port, s.pkt)
		}
	}
}

func TestGroupWithoutPhones(t *testing.T) {
	for channel, want := range map[int]string{0: AllPhones, 1: Yealink} {
		if f := FormatOf(&store.PagingGroup{Channel: channel}); f.Key != want {
			t.Errorf("channel %d: %q", channel, f.Key)
		}
	}
}
