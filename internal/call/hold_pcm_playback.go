package call

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
	"github.com/sappsys/VoIP_Server/internal/media/tones"
)

// holdMediaViaPCMCodec reports whether hold MOH/dial tone should use pcmcodec +
// WriteSamples instead of diago AudioPlayback (survives RTP session replacement).
func holdMediaViaPCMCodec(sess diago.DialogSession) bool {
	if sess == nil {
		return false
	}
	m := legMedia(sess)
	if m == nil || m.MediaSession() == nil {
		return false
	}
	codec, ok := audiobridge.NegotiatedCodec(m.MediaSession())
	if !ok {
		return false
	}
	return pcmcodec.Supported(codec)
}

// toneViaPCMCodec is an alias kept for tests; prefer holdMediaViaPCMCodec.
func toneViaPCMCodec(sess diago.DialogSession) bool {
	return holdMediaViaPCMCodec(sess)
}

func rtpPacketWriterForSession(sess diago.DialogSession) *diagomedia.RTPPacketWriter {
	if m := legMedia(sess); m != nil {
		return m.RTPPacketWriter
	}
	return nil
}

// pcmSource returns the next n samples of 8 kHz PCM, or nil when it has ended.
type pcmSource func(n int) []int16

func toneSource(tone tones.Tone) pcmSource {
	gen := tones.NewGenerator(tone)
	return func(n int) []int16 {
		buf := make([]byte, n*2)
		if _, err := io.ReadFull(gen, buf); err != nil {
			return nil
		}
		samples := make([]int16, n)
		for i := range samples {
			samples[i] = int16(binary.LittleEndian.Uint16(buf[i*2:]))
		}
		return samples
	}
}

// clipSource plays samples once; the last frame is padded with silence.
func clipSource(samples []int16) pcmSource {
	return func(n int) []int16 {
		if len(samples) == 0 {
			return nil
		}
		frame := make([]int16, n)
		samples = samples[copy(frame, samples):]
		return frame
	}
}

// promptLeadIn is silence before the first announcement of a call. Phones are still
// opening their audio path then, and would clip or distort the first words.
const promptLeadIn = 500 * time.Millisecond

func withLeadIn(samples []int16) []int16 {
	silence := int(promptLeadIn.Seconds() * 8000)
	return append(make([]int16, silence, silence+len(samples)), samples...)
}

// playlistSource plays the tracks in order, or in random order, and starts over after
// the last one (REQ-HOLD-2). It ends only when none of the tracks can be read.
func playlistSource(tracks []string, random bool, log *slog.Logger) pcmSource {
	next := trackOrder(tracks, random)
	cur := clipSource(nil)
	return func(n int) []int16 {
		for tried := 0; ; tried++ {
			if frame := cur(n); frame != nil {
				return frame
			}
			// Two rounds: a new random round may start with the unreadable ones again.
			if tried >= 2*len(tracks) {
				return nil
			}
			path := next()
			samples, err := loadAudio8k(path)
			if err != nil {
				if log != nil {
					log.Warn("moh track skipped", "path", path, "error", err)
				}
				continue
			}
			cur = clipSource(samples)
		}
	}
}

// playPCM sends src to a leg in real time until src ends (true) or ctx or the call
// does (false). Codec and RTP writer are looked up for every frame, so playback
// survives re-INVITEs; while the leg may not send, src is paused.
func playPCM(
	ctx context.Context,
	callDone context.Context,
	sess diago.DialogSession,
	src pcmSource,
	log *slog.Logger,
	bytesSent *atomic.Int64,
) bool {
	var (
		codec   diagomedia.Codec
		handler *pcmcodec.Handler
		ticker  = time.NewTicker(20 * time.Millisecond)
		marker  = true // first packet of a talkspurt (RFC 3551 4.1)
	)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
		if ctxDone(callDone, ctx) {
			return false
		}
		if !pcmToneCanSend(sess) {
			marker = true
			continue
		}
		cur, ok := audiobridge.NegotiatedCodec(legMedia(sess).MediaSession())
		if !ok {
			continue
		}
		if handler == nil || cur != codec {
			h, err := pcmcodec.New(cur)
			if err != nil {
				continue
			}
			codec, handler = cur, h
			ticker.Reset(time.Duration(h.HubFrameSamples()) * time.Second / 8000)
		}
		pw := rtpPacketWriterForSession(sess)
		if pw == nil {
			continue
		}
		frame := src(handler.HubFrameSamples())
		if frame == nil {
			return true
		}
		payload, err := handler.Encode(frame)
		if err != nil || len(payload) == 0 {
			continue
		}
		if _, err := pw.WriteSamples(payload, uint32(len(frame)), marker, codec.PayloadType); err != nil {
			if log != nil {
				log.Debug("playback rtp write", "codec", codec.Name, "error", err)
			}
			continue
		}
		marker = false
		if bytesSent != nil {
			bytesSent.Add(int64(len(payload)))
		}
	}
}

func runPCMCodecToneLoop(
	ctx context.Context,
	callDone context.Context,
	sess diago.DialogSession,
	tone tones.Tone,
	log *slog.Logger,
	bytesSent *atomic.Int64,
) {
	defer recoverHoldPlayback("pcm_tone", log)
	playPCM(ctx, callDone, sess, toneSource(tone), log, bytesSent)
}

// runPCMCodecMOHLoop streams the MOH tracks, or a generated tone if none is usable.
func runPCMCodecMOHLoop(
	ctx context.Context,
	callDone context.Context,
	sess diago.DialogSession,
	tracks []string,
	random bool,
	fallback tones.Tone,
	log *slog.Logger,
	bytesSent *atomic.Int64,
) {
	defer recoverHoldPlayback("pcm_moh", log)
	if !playPCM(ctx, callDone, sess, playlistSource(tracks, random, log), log, bytesSent) {
		return
	}
	if len(fallback.Frequencies) == 0 {
		fallback = fallbackMOHTone(tones.DefaultProfile())
	}
	playPCM(ctx, callDone, sess, toneSource(fallback), log, bytesSent)
}

func ctxDone(callDone, ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
	}
	if callDone != nil {
		select {
		case <-callDone.Done():
			return true
		default:
		}
	}
	return false
}

func pcmToneCanSend(sess diago.DialogSession) bool {
	if sess == nil {
		return false
	}
	m := legMedia(sess)
	if m == nil || m.MediaSession() == nil {
		return false
	}
	return legCanSendMedia(m.MediaSession())
}
