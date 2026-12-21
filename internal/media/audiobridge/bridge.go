package audiobridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
)

// SessionLeg is implemented by inbound and outbound dialog sessions.
type SessionLeg interface {
	Context() context.Context
	// Media is the audio of the call, nil until it was negotiated.
	Media() *diago.DialogMedia
}

// LegMediaSession is the leg's current media session, or nil.
func LegMediaSession(leg SessionLeg) *diagomedia.MediaSession {
	if leg == nil {
		return nil
	}
	if m := leg.Media(); m != nil {
		return m.MediaSession()
	}
	return nil
}

// NegotiatedCodec returns the active audio codec for a leg.
func NegotiatedCodec(ms *diagomedia.MediaSession) (diagomedia.Codec, bool) {
	if ms == nil {
		return diagomedia.Codec{}, false
	}
	if c, ok := diagomedia.CodecAudioFromList(ms.CommonCodecs()); ok {
		return c, true
	}
	return diagomedia.CodecAudioFromList(ms.Codecs)
}

// CanTranscode reports whether we can decode/encode this codec through PCM.
func CanTranscode(c diagomedia.Codec) bool {
	return pcmcodec.Supported(c)
}

// NeedsTranscoding is true when two legs negotiated different audio codecs. Two
// payload types of G.723.1 carry the same self-describing frames.
func NeedsTranscoding(a, b diagomedia.Codec) bool {
	if strings.EqualFold(a.Name, "G723") && strings.EqualFold(b.Name, "G723") {
		return false
	}
	return a.PayloadType != b.PayloadType || !strings.EqualFold(a.Name, b.Name)
}

// CanBridge reports whether audio can be relayed between the two codecs, either
// unchanged or through PCM.
func CanBridge(a, b diagomedia.Codec) bool {
	return !NeedsTranscoding(a, b) || (CanTranscode(a) && CanTranscode(b))
}

// StartTranscodingBridge relays audio between two legs through PCM transcoding.
// This is the only supported two-party media path.
func StartTranscodingBridge(log *slog.Logger, legA, legB SessionLeg) (stop func() error, stats *RelayStats, err error) {
	return startPCMBridge(log, legA, legB, Hooks{})
}

// DigitFunc receives each DTMF digit (RFC 4733) a leg sends while bridged, once
// per key press. fromA is true for digits from leg A. It runs on the relay's
// goroutine and must not block or stop the bridge itself.
type DigitFunc func(fromA bool, digit rune)

// AudioFunc receives every audio packet a leg sends while bridged. It runs on the
// relay's goroutine, one for each direction, and must not keep payload.
type AudioFunc func(fromA bool, codec diagomedia.Codec, payload []byte)

// Hooks observe a bridge. Both are optional.
type Hooks struct {
	OnDigit DigitFunc
	OnAudio AudioFunc
}

// StartTranscodingBridgeHooks is StartTranscodingBridge that also reports the DTMF
// digits and the audio each leg sends. Both are still passed on to the other leg.
func StartTranscodingBridgeHooks(log *slog.Logger, legA, legB SessionLeg, hooks Hooks) (stop func() error, stats *RelayStats, err error) {
	return startPCMBridge(log, legA, legB, hooks)
}

// StartPCMBridge relays audio between legs with minimal buffering. Transcoding is
// used only when negotiated codecs differ. Relay writers use WriteSamples so RTP
// is forwarded immediately (not playback-paced).
func StartPCMBridge(log *slog.Logger, legA, legB SessionLeg) (stop func() error, stats *RelayStats, err error) {
	return startPCMBridge(log, legA, legB, Hooks{})
}

func startPCMBridge(log *slog.Logger, legA, legB SessionLeg, hooks Hooks) (func() error, *RelayStats, error) {
	codecA, ok := NegotiatedCodec(LegMediaSession(legA))
	if !ok {
		return nil, nil, fmt.Errorf("leg A codec unknown")
	}
	codecB, ok := NegotiatedCodec(LegMediaSession(legB))
	if !ok {
		return nil, nil, fmt.Errorf("leg B codec unknown")
	}
	if !CanBridge(codecA, codecB) {
		return nil, nil, fmt.Errorf("transcoding unsupported codecA=%s codecB=%s", codecA.Name, codecB.Name)
	}

	stats := &RelayStats{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-ctx.Done():
		case <-legDone(legA):
		case <-legDone(legB):
		}
		cancel()
	}()

	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)

	startRelay := func(from, to SessionLeg, aToB bool) {
		defer wg.Done()
		errCh <- (&relay{log: log, stats: stats, aToB: aToB, from: from, to: to, onDigit: hooks.OnDigit, onAudio: hooks.OnAudio}).run(ctx)
	}

	go startRelay(legA, legB, true)
	go startRelay(legB, legA, false)

	stop := func() error {
		cancel()
		if legA != nil {
			stopLegMedia(legA)
		}
		if legB != nil {
			stopLegMedia(legB)
		}
		wg.Wait()
		var err error
		for range 2 {
			err = errors.Join(err, <-errCh)
		}
		return err
	}
	return stop, stats, nil
}

func legDone(leg SessionLeg) <-chan struct{} {
	if leg == nil {
		return make(chan struct{})
	}
	ctx := leg.Context()
	if ctx == nil {
		return make(chan struct{})
	}
	return ctx.Done()
}

func clearSessionLegMedia(leg SessionLeg) {
	if m := leg.Media(); m != nil {
		m.SetAudioReader(nil)
		m.SetAudioWriter(nil)
	}
}

func stopLegMedia(leg SessionLeg) {
	clearSessionLegMedia(leg)
	if m := leg.Media(); m != nil && m.MediaSession() != nil {
		// Stop read (1) so bridge relay goroutines exit; write (2) stops playback.
		_ = m.StopRTP(3, 0)
	}
}
