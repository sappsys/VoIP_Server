package paging

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"strconv"

	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
)

// DefaultMulticastPort is used when the group's address has no port.
const DefaultMulticastPort = 10000

// ParseMulticastAddress accepts "224.0.1.100:10000" or an address without port.
func ParseMulticastAddress(s string) (*net.UDPAddr, error) {
	host, portStr, err := net.SplitHostPort(s)
	port := DefaultMulticastPort
	if err != nil {
		host = s
	} else if port, err = strconv.Atoi(portStr); err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("multicast address %q: bad port", s)
	}
	ip := net.ParseIP(host).To4()
	if ip == nil || !ip.IsMulticast() {
		return nil, fmt.Errorf("multicast address %q: must be 224.0.0.0 to 239.255.255.255", s)
	}
	return &net.UDPAddr{IP: ip, Port: port}, nil
}

// multicast sends the caller's voice as G.711 µ-law RTP to a multicast group, the
// format the paging listeners of desk phones expect.
func (h *Handler) multicast(ctx context.Context, in *diago.DialogServerSession, address, localIP string) error {
	dst, err := ParseMulticastAddress(address)
	if err != nil {
		return err
	}
	// Binding to the PBX address makes the kernel use that interface.
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(localIP)})
	if err != nil {
		conn, err = net.ListenUDP("udp4", nil)
	}
	if err != nil {
		return err
	}
	defer conn.Close()

	out := &rtpSender{conn: conn, dst: dst, marker: true, ssrc: rand.Uint32(), seq: uint16(rand.Uint32()), ts: rand.Uint32()}
	enc, err := pcmcodec.NewPCMWriter(diagomedia.CodecAudioUlaw, out)
	if err != nil {
		return err
	}
	if h.Log != nil {
		h.Log.Info("multicast page", "address", dst.String(), "from", in.FromUser())
	}
	return audiobridge.ReadLegPCM(ctx, in, func(pcm []int16) { _ = enc.WriteSamples(pcm) })
}

type rtpSender struct {
	conn   *net.UDPConn
	dst    *net.UDPAddr
	marker bool
	ssrc   uint32
	seq    uint16
	ts     uint32
}

func (s *rtpSender) Write(payload []byte) (int, error) {
	pkt := rtp.Packet{
		Header: rtp.Header{
			Version: 2, Marker: s.marker, PayloadType: diagomedia.CodecAudioUlaw.PayloadType,
			SequenceNumber: s.seq, Timestamp: s.ts, SSRC: s.ssrc,
		},
		Payload: payload,
	}
	s.marker = false
	s.seq++
	s.ts += uint32(len(payload))
	raw, err := pkt.Marshal()
	if err != nil {
		return 0, err
	}
	if _, err := s.conn.WriteToUDP(raw, s.dst); err != nil {
		return 0, err
	}
	return len(payload), nil
}
