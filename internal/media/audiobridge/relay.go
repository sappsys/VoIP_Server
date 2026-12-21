package audiobridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	diagomedia "github.com/emiago/diago/media"
	"github.com/pion/rtp"
	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
)

// errNoMedia is returned for a leg whose audio was not negotiated yet.
var errNoMedia = errors.New("call has no audio yet")

const (
	rtpClock = 8000
	// maxTimelineGap is the largest jump in the source's RTP timestamps that is
	// taken as silence. Anything larger is a new stream.
	maxTimelineGap = 30 * rtpClock
	readRetryDelay = 20 * time.Millisecond
	// maxReadErrors ends a relay whose leg stays up but never delivers again
	// (about 5 s); re-INVITEs interrupt reading only for a moment.
	maxReadErrors = 250
)

// relay carries audio one way between two legs. Equal codecs are passed through
// (REQ-BRIDGE-1), others go through 8 kHz PCM (REQ-BRIDGE-5).
//
// Phones change codecs and sessions with re-INVITEs while the relay runs, so the
// codecs are looked up again whenever a leg's media session is replaced.
type relay struct {
	log      *slog.Logger
	stats    *RelayStats
	aToB     bool
	from, to SessionLeg

	fromMS, toMS       *diagomedia.MediaSession
	fromCodec, toCodec diagomedia.Codec
	fromEvent, toEvent uint8 // telephone-event payload types, 0 = not negotiated
	dec                *pcmcodec.Handler
	enc                *pcmcodec.PCMWriter
	out                io.Writer
	clock              timeline

	onAudio    AudioFunc
	onDigit    DigitFunc
	digitTS    uint32 // RTP timestamp and event of the last digit reported
	digitCode  byte
	digitArmed bool // a key press is in progress and not yet reported
	digitSeen  bool
}

// negotiate refreshes codec state if either leg has a new media session.
func (r *relay) negotiate() error {
	fromMS, toMS := LegMediaSession(r.from), LegMediaSession(r.to)
	if fromMS == r.fromMS && toMS == r.toMS && r.out != nil {
		return nil
	}
	fromCodec, ok := NegotiatedCodec(fromMS)
	if !ok {
		return fmt.Errorf("source codec unknown")
	}
	toCodec, ok := NegotiatedCodec(toMS)
	if !ok {
		return fmt.Errorf("destination codec unknown")
	}
	r.fromEvent, r.toEvent = eventPayloadType(fromMS), eventPayloadType(toMS)
	r.fromMS, r.toMS = fromMS, toMS
	if r.out != nil && sameCodec(fromCodec, r.fromCodec) && sameCodec(toCodec, r.toCodec) {
		return nil
	}
	r.fromCodec, r.toCodec = fromCodec, toCodec
	r.dec, r.enc = nil, nil

	out, err := audioRelayWriter(r.to, toCodec)
	if err != nil {
		return err
	}
	r.out = out
	if NeedsTranscoding(fromCodec, toCodec) {
		if r.dec, err = pcmcodec.New(fromCodec); err != nil {
			return err
		}
		if r.enc, err = pcmcodec.NewPCMWriter(toCodec, out); err != nil {
			return err
		}
	}
	return nil
}

func eventPayloadType(ms *diagomedia.MediaSession) uint8 {
	if ms == nil {
		return 0
	}
	for _, list := range [][]diagomedia.Codec{ms.CommonCodecs(), ms.Codecs} {
		for _, c := range list {
			if strings.HasPrefix(strings.ToLower(c.Name), "telephone-event") {
				return c.PayloadType
			}
		}
	}
	return 0
}

func (r *relay) run(ctx context.Context) error {
	if err := r.negotiate(); err != nil {
		return err
	}
	return readLeg(ctx, r.from, func(payload []byte, hdr *rtp.Header) error {
		if err := r.negotiate(); err != nil {
			return nil // mid-renegotiation; the next packet tries again
		}
		r.forward(payload, hdr)
		return nil
	})
}

// forward relays one packet. Write errors are dropped: the peer may be on hold or
// renegotiating, and the call's supervisor ends the relay when the leg is gone.
func (r *relay) forward(payload []byte, hdr *rtp.Header) {
	if hdr != nil && hdr.PayloadType != r.fromCodec.PayloadType {
		if r.fromEvent != 0 && hdr.PayloadType == r.fromEvent {
			r.noteDigit(payload, hdr)
			r.forwardEvent(payload, hdr)
		}
		return // comfort noise and unknown payloads are not audio in this codec
	}
	ticks := pcmcodec.TimestampTicks(r.fromCodec, len(payload))
	if hdr != nil {
		skip, gap := r.clock.advance(hdr, ticks, time.Now())
		if skip {
			return
		}
		if gap != 0 {
			r.shift(gap)
			if r.enc != nil {
				r.enc.Reset()
			}
		}
	}
	r.stats.add(r.aToB, len(payload))
	if r.onAudio != nil {
		r.onAudio(r.aToB, r.fromCodec, payload)
	}
	if r.enc == nil {
		_, _ = r.out.Write(payload)
		return
	}
	pcm, err := r.dec.Decode(payload)
	if err != nil {
		return
	}
	_ = r.enc.WriteSamples(pcm)
}

// forwardEvent passes an RFC 4733 DTMF packet on. All packets of one digit share a
// timestamp, so it does not advance the clock.
func (r *relay) forwardEvent(payload []byte, hdr *rtp.Header) {
	if r.toEvent == 0 {
		return
	}
	pw := rtpPacketWriterForLeg(r.to)
	if pw == nil {
		return
	}
	if _, gap := r.clock.advance(hdr, 0, time.Now()); gap != 0 {
		r.shift(gap)
	}
	_, _ = pw.WriteSamples(payload, 0, hdr.Marker, r.toEvent)
}

// noteDigit reports a finished key press. An RFC 4733 event is repeated in
// several packets and its end packet is sent up to three times, so a digit is
// reported at its first end packet only. Some senders give consecutive presses
// the same timestamp, so a press is told apart by its packets without the end
// bit, and only an end packet repeating the last one (same timestamp and key,
// nothing in between) is a duplicate.
func (r *relay) noteDigit(payload []byte, hdr *rtp.Header) {
	if r.onDigit == nil || len(payload) < 4 {
		return
	}
	code := payload[0]
	if payload[1]&0x80 == 0 {
		r.digitArmed = true
		return
	}
	if !r.digitArmed && r.digitSeen && hdr.Timestamp == r.digitTS && code == r.digitCode {
		return
	}
	r.digitArmed, r.digitSeen = false, true
	r.digitTS, r.digitCode = hdr.Timestamp, code
	if d, ok := eventDigit(code); ok {
		r.onDigit(r.aToB, d)
	}
}

// eventDigit maps an RFC 4733 DTMF event code to its key.
func eventDigit(code byte) (rune, bool) {
	switch {
	case code <= 9:
		return rune('0' + code), true
	case code == 10:
		return '*', true
	case code == 11:
		return '#', true
	case code <= 15:
		return rune('A' + code - 12), true
	}
	return 0, false
}

func (r *relay) shift(gap uint32) {
	if pw := rtpPacketWriterForLeg(r.to); pw != nil {
		pw.DelayTimestamp(gap) // modulo 2^32, so it also moves back
	}
}

// timeline maps the timestamps of a source onto a continuous outgoing stream.
// Silence suppression and hold leave gaps that the receiver has to see; without
// them its jitter buffer takes everything after the gap for late audio.
type timeline struct {
	started bool
	ssrc    uint32
	next    uint32 // expected timestamp of the next packet
	last    uint32
	lastAt  time.Time
}

// advance accounts for a packet that lasts ticks. It returns how far the outgoing
// clock has to be moved first, and whether the packet is a duplicate.
func (t *timeline) advance(hdr *rtp.Header, ticks uint32, now time.Time) (skip bool, gap uint32) {
	if t.started && hdr.SSRC == t.ssrc {
		diff := int32(hdr.Timestamp - t.next)
		switch {
		case ticks > 0 && hdr.Timestamp == t.last && diff < 0 && !t.lastAt.IsZero():
			return true, 0
		case diff > -maxTimelineGap && diff < maxTimelineGap:
			gap = uint32(diff)
		default:
			gap = elapsedTicks(t.lastAt, now)
		}
	} else if t.started {
		gap = elapsedTicks(t.lastAt, now)
	}
	if ticks > 0 {
		t.last = hdr.Timestamp
	}
	t.started, t.ssrc, t.lastAt = true, hdr.SSRC, now
	t.next = hdr.Timestamp + ticks
	return false, gap
}

func elapsedTicks(since, now time.Time) uint32 {
	d := now.Sub(since)
	if since.IsZero() || d < 100*time.Millisecond {
		return 0
	}
	return uint32(d.Seconds() * rtpClock)
}

// readLeg calls f for every RTP payload received on a leg until ctx is done, the
// leg ends, or f fails. hdr is nil for legs that are not RTP sessions (tests).
func readLeg(ctx context.Context, leg SessionLeg, f func(payload []byte, hdr *rtp.Header) error) error {
	m := leg.Media()
	if m == nil {
		return errNoMedia
	}
	r, err := m.AudioReader()
	if err != nil {
		return err
	}
	if r == nil {
		return fmt.Errorf("no audio reader")
	}
	pr := rtpPacketReaderForLeg(leg)
	buf := make([]byte, diagomedia.RTPBufSize)
	failed := 0
	for ctx.Err() == nil {
		n, err := r.Read(buf)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			failed++
			if pr == nil || failed > maxReadErrors || legEnded(leg) {
				if errors.Is(err, io.EOF) || legEnded(leg) {
					return nil
				}
				return err
			}
			select {
			case <-ctx.Done():
			case <-time.After(readRetryDelay):
			}
			continue
		}
		failed = 0
		if n == 0 {
			continue
		}
		var hdr *rtp.Header
		if pr != nil && r == io.Reader(pr) {
			hdr = &pr.PacketHeader
		}
		if err := f(buf[:n], hdr); err != nil {
			return err
		}
	}
	return nil
}

// ReadLegPCM decodes the audio received on a leg to 8 kHz PCM until ctx is done or
// the leg ends. DTMF, comfort noise and undecodable packets are left out.
func ReadLegPCM(ctx context.Context, leg SessionLeg, f func(pcm []int16)) error {
	return ReadLegPCMDigits(ctx, leg, f, nil)
}

// ReadLegPCMDigits is ReadLegPCM that also reports DTMF digits (RFC 4733), once per
// key press.
func ReadLegPCMDigits(ctx context.Context, leg SessionLeg, f func(pcm []int16), digit func(rune)) error {
	var keys relay
	if digit != nil {
		keys.onDigit = func(_ bool, d rune) { digit(d) }
	}
	var event uint8
	var ms *diagomedia.MediaSession
	var codec diagomedia.Codec
	var dec *pcmcodec.Handler
	return readLeg(ctx, leg, func(payload []byte, hdr *rtp.Header) error {
		if cur := LegMediaSession(leg); cur != ms || dec == nil {
			c, ok := NegotiatedCodec(cur)
			if !ok {
				return nil
			}
			if dec == nil || !sameCodec(c, codec) {
				d, err := pcmcodec.New(c)
				if err != nil {
					return err
				}
				dec, codec = d, c
			}
			ms, event = cur, eventPayloadType(cur)
		}
		if hdr != nil && hdr.PayloadType != codec.PayloadType {
			if event != 0 && hdr.PayloadType == event {
				keys.noteDigit(payload, hdr)
			}
			return nil
		}
		if pcm, err := dec.Decode(payload); err == nil && len(pcm) > 0 {
			f(pcm)
		}
		return nil
	})
}

func legEnded(leg SessionLeg) bool {
	ctx := leg.Context()
	return ctx != nil && ctx.Err() != nil
}

func rtpPacketReaderForLeg(leg SessionLeg) *diagomedia.RTPPacketReader {
	if m := leg.Media(); m != nil {
		return m.RTPPacketReader
	}
	return nil
}

// sameCodec reports whether a and b encode audio the same way. diago's Codec also
// carries negotiation details, which change with every SDP and must not reset a
// codec's state.
func sameCodec(a, b diagomedia.Codec) bool {
	return a.PayloadType == b.PayloadType && strings.EqualFold(a.Name, b.Name) &&
		a.SampleRate == b.SampleRate && a.SampleDur == b.SampleDur &&
		max(a.NumChannels, 1) == max(b.NumChannels, 1) && a.FMTP == b.FMTP
}
