package paging

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net"
	"time"
	"unicode/utf8"

	"github.com/pion/rtp"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// Keys of the formats, as stored in PagingGroup.Phones.
const (
	AllPhones   = ""
	Yealink     = "yealink"
	Grandstream = "grandstream"
	Polycom     = "polycom"
	PolycomPTT  = "polycom-ptt"
	Linksys     = "linksys"
)

// Format is how a make of phone wants a multicast page.
type Format struct {
	Key, Name   string
	Note        string // for the person who sets up a group
	First, Last int    // channels as the phones number them; 0 and 0 if there is no choice
	sender      func(target) pageSender
}

// Formats are offered in this order; the first is the default.
var Formats = []Format{
	{Key: AllPhones, Name: "All phones (basic paging)",
		Note:   "Plain RTP on channel 0: Yealink and Grandstream channel 0, Snom (G.711 µ-law only), Fanvil, Algo, Barix, Home Assistant. The phones must be set to the same codec.",
		sender: func(t target) pageSender { return newRTPSender(t) }},
	{Key: Yealink, Name: "Yealink", First: 1, Last: 30,
		Note:   "The channel set on the phone. 1–25 also reach the same Polycom paging groups.",
		sender: func(t target) pageSender { return newChannelSender(t, pagingOffset, true) }},
	{Key: Grandstream, Name: "Grandstream", First: 1, Last: 50,
		Note:   "The Multicast Channel Number set on the phone.",
		sender: func(t target) pageSender { return newChannelSender(t, 0, false) }},
	{Key: Polycom, Name: "Polycom / Poly group paging", First: 1, Last: 25,
		Note:   "The paging group. Polycom phones treat 24 as priority and 25 as emergency.",
		sender: func(t target) pageSender { return newChannelSender(t, pagingOffset, false) }},
	{Key: PolycomPTT, Name: "Polycom / Poly push-to-talk", First: 1, Last: 25,
		Note:   "The push-to-talk channel. Polycom phones treat 24 as priority and 25 as emergency.",
		sender: func(t target) pageSender { return newChannelSender(t, 0, false) }},
	{Key: Linksys, Name: "Linksys / Cisco SPA",
		Note:   "Has no channels. The phones are told to listen on UDP port 6061 of the multicast address; the usual address is 224.168.168.168:34567.",
		sender: func(t target) pageSender { return &linksysSender{rtpSender: newRTPSender(t), t: t} }},
}

// FormatOf is the format of a multicast group. Groups from before there was a choice
// may have a channel only; they are for Yealink phones.
func FormatOf(g *store.PagingGroup) Format {
	key := g.Phones
	if key == AllPhones && g.Channel > 0 {
		key = Yealink
	}
	for _, f := range Formats {
		if f.Key == key {
			return f
		}
	}
	return Formats[0]
}

// CheckChannel tells whether a group may use this channel of these phones.
func CheckChannel(phones string, channel int) error {
	for _, f := range Formats {
		if f.Key != phones {
			continue
		}
		if channel >= f.First && channel <= f.Last {
			return nil
		}
		if f.Last == 0 {
			return fmt.Errorf("%s: the channel must be 0", f.Name)
		}
		return fmt.Errorf("%s: the channel must be %d to %d", f.Name, f.First, f.Last)
	}
	return fmt.Errorf("unknown phones %q", phones)
}

// target is where and how one page goes.
type target struct {
	send    func(pkt []byte)           // to the group's address and port
	control func(pkt []byte, port int) // to another port of that address
	addr    *net.UDPAddr
	channel int
	codec   uint8 // RTP payload type: 0 G.711 µ-law, 9 G.722
	caller  string
}

type rtpSender struct {
	t       target
	ssrc    uint32
	seq     uint16
	ts      uint32
	started bool
}

func newRTPSender(t target) *rtpSender {
	return &rtpSender{t: t, ssrc: rand.Uint32(), seq: uint16(rand.Uint32())}
}

func (s *rtpSender) announce() {}
func (s *rtpSender) finish()   {}

func (s *rtpSender) audio(payload []byte) error {
	pkt := rtp.Packet{
		Header: rtp.Header{
			Version: 2, Marker: !s.started, PayloadType: s.t.codec,
			SequenceNumber: s.seq, Timestamp: s.ts, SSRC: s.ssrc,
		},
		Payload: payload,
	}
	s.started = true
	s.seq++
	s.ts += uint32(len(payload))
	raw, err := pkt.Marshal()
	if err != nil {
		return err
	}
	s.t.send(raw)
	return nil
}

// linksysSender tells the phones on a control port where to listen, and when to stop.
// The audio is plain RTP. As in Asterisk (res_rtp_multicast) and FreeSWITCH (mod_esf).
type linksysSender struct {
	*rtpSender
	t target
}

const (
	linksysControlPort = 6061
	linksysStart       = 6
	linksysStop        = 7
)

func (s *linksysSender) command(cmd uint32) {
	p := binary.BigEndian.AppendUint32(nil, uint32(time.Now().Unix()))
	p = binary.BigEndian.AppendUint32(p, cmd)
	p = append(p, s.t.addr.IP.To4()...)
	p = binary.BigEndian.AppendUint32(p, uint32(s.t.addr.Port))
	for range 2 { // it may get lost
		s.t.control(p, linksysControlPort)
	}
}

func (s *linksysSender) announce() { s.command(linksysStart) }
func (s *linksysSender) finish()   { s.command(linksysStop) }

// The group paging format of Polycom phones (Polycom Engineering Advisory 70568), which
// other makes have taken over for their channels.
const (
	// On the network channels 1 to 25 are push-to-talk and 26 to 50 are paging groups 1
	// to 25.
	pagingOffset = 25

	opAlert    = 0x0f
	opTransmit = 0x10
	opEnd      = 0xff

	alertPackets  = 31
	endPackets    = 12
	controlTime   = 30 * time.Millisecond  // between alert and end packets
	yealinkSilent = 570 * time.Millisecond // from a Yealink phone's alert to its audio

	callerIDBytes = 13
)

// channelSender sends a page on a channel. Each packet has a 20-byte header; audio
// packets add the codec, a clock, the previous frame for listeners that lost it, and the
// new one. A Yealink phone, as recorded on the network, sends its alert at once and the
// new frame twice instead.
type channelSender struct {
	t       target
	yealink bool
	header  []byte // byte 0 is the kind of packet
	clock   uint32
	prev    []byte
}

func newChannelSender(t target, offset int, yealink bool) *channelSender {
	h := make([]byte, 7+callerIDBytes)
	h[1] = byte(offset + t.channel)
	// If two page at once the lower number wins; it only has to be unique.
	binary.BigEndian.PutUint32(h[2:], rand.Uint32())
	h[6] = callerIDBytes
	name := t.caller
	for len(name) > callerIDBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	copy(h[7:], name)
	return &channelSender{t: t, yealink: yealink, header: h}
}

func (s *channelSender) packet(op byte) []byte {
	p := append(make([]byte, 0, 512), s.header...)
	p[0] = op
	return p
}

func (s *channelSender) announce() {
	start := time.Now()
	for n := range alertPackets {
		s.t.send(s.packet(opAlert))
		if !s.yealink {
			time.Sleep(time.Until(start.Add(time.Duration(n+1) * controlTime)))
		}
	}
	if s.yealink {
		time.Sleep(yealinkSilent)
	}
}

func (s *channelSender) audio(payload []byte) error {
	if s.yealink {
		s.prev = append(s.prev[:0], payload...)
	}
	s.clock += uint32(len(payload))
	p := append(s.packet(opTransmit), s.t.codec, 0)
	p = binary.BigEndian.AppendUint32(p, s.clock)
	p = append(append(p, s.prev...), payload...)
	s.prev = append(s.prev[:0], payload...)
	s.t.send(p)
	return nil
}

func (s *channelSender) finish() {
	for range endPackets {
		time.Sleep(controlTime)
		s.t.send(s.packet(opEnd))
	}
}
