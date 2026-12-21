package call

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	diagomedia "github.com/emiago/diago/media"
	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
	"github.com/sappsys/VoIP_Server/internal/recording"
)

// callTap copies the audio of a bridged call into a recording.
type callTap struct {
	w *recording.Writer
	// Each side is used by one relay goroutine only, but a hold replaces the
	// goroutines, so they lock.
	side [2]struct {
		mu    sync.Mutex
		codec diagomedia.Codec
		dec   *pcmcodec.Handler
	}
}

func (t *callTap) add(side int, codec diagomedia.Codec, payload []byte) {
	s := &t.side[side]
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dec == nil || s.codec.PayloadType != codec.PayloadType || !strings.EqualFold(s.codec.Name, codec.Name) {
		dec, err := pcmcodec.New(codec)
		if err != nil {
			return
		}
		s.codec, s.dec = codec, dec
	}
	if pcm, err := s.dec.Decode(payload); err == nil {
		t.w.Add(side, pcm)
	}
}

func (ac *ActiveCall) tapAudio(fromCaller bool, codec diagomedia.Codec, payload []byte) {
	if t := ac.tap.Load(); t != nil {
		t.add(sideIndex(fromCaller), codec, payload)
	}
}

// StartRecording copies what both parties say to w from now on. It returns false if
// the call is being recorded already.
func (ac *ActiveCall) StartRecording(w *recording.Writer) bool {
	return ac.tap.CompareAndSwap(nil, &callTap{w: w})
}

// StopRecording ends the recording and returns its writer, which the caller has to
// close, or nil if the call was not being recorded.
func (ac *ActiveCall) StopRecording() *recording.Writer {
	if t := ac.tap.Swap(nil); t != nil {
		return t.w
	}
	return nil
}

func (ac *ActiveCall) Recording() bool { return ac.tap.Load() != nil }

// ErrOnHold means that something needs both parties, but one has put the other on
// hold.
var ErrOnHold = errors.New("the call is on hold")

// AnnounceBoth plays a prompt to both parties of a call that is not bridged yet. It
// returns an error unless both have heard all of it.
func (b *BridgePair) AnnounceBoth(ac *ActiveCall, path string) error {
	samples, err := loadAudio8k(path)
	if err != nil {
		return err
	}
	samples = withLeadIn(samples)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := context.AfterFunc(dialogContext(ac.In), cancel)
	defer stop()
	stop2 := context.AfterFunc(dialogContext(ac.Out), cancel)
	defer stop2()
	legs := []Leg{ac.In, ac.Out}
	heard := make([]bool, len(legs))
	var wg sync.WaitGroup
	for i, l := range legs {
		startSessionMediaRTP(l)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverHoldPlayback("announcement", b.Log)
			heard[i] = playPCM(ctx, dialogContext(l), l, clipSource(samples), b.Log, nil)
		}()
	}
	wg.Wait()
	for _, l := range legs {
		dropReceivedAudio(l)
	}
	if !heard[0] || !heard[1] {
		return ErrCallGone
	}
	return nil
}

// InterruptWith is AnnounceBoth in the middle of a call. The parties cannot hear each
// other meanwhile. It must not run on the bridge's own goroutine.
func (b *BridgePair) InterruptWith(ac *ActiveCall, path string) error {
	if held, _ := ac.HoldSnapshot(); held {
		return ErrOnHold
	}
	hand, ok := ac.TakeOver()
	if !ok {
		return ErrCallGone
	}
	defer hand.Return()
	ac.StopBridge()
	err := b.AnnounceBoth(ac, path)
	ac.holdMu.Lock()
	defer ac.holdMu.Unlock()
	if ac.bridgeStop == nil && !ac.HoldActive && !ac.holdEntering && ac.hc != nil && !legGone(ac.In) && !legGone(ac.Out) {
		ac.hc.recoverBridgeLocked()
	}
	return err
}

// dropReceivedAudio empties the receive buffer of a leg nobody has been listening to.
// Otherwise the bridge would pass on the backlog, and the call would lag behind.
func dropReceivedAudio(l Leg) {
	ms := l.MediaSession()
	if ms == nil {
		return
	}
	buf := make([]byte, diagomedia.RTPBufSize)
	for range 5000 {
		if _, err := ms.ReadRTPRawDeadline(buf, time.Now().Add(time.Millisecond)); err != nil {
			break
		}
	}
	startSessionMediaRTP(l)
}

// RecordLeg plays a beep on an answered leg and records what is said after it, until
// the phone hangs up, presses # or max has passed. It returns the key pressed, or 0.
func RecordLeg(ctx context.Context, leg Leg, w *recording.Writer, beep string, max time.Duration, log *slog.Logger) rune {
	sl, ok := sessionAsLeg(leg)
	if !ok || leg.MediaSession() == nil {
		return 0
	}
	clearSessionMediaHooks(leg)
	startSessionMediaRTP(leg)

	readCtx, stopReading := context.WithCancel(ctx)
	defer stopReading()
	var on atomic.Bool
	key := make(chan rune, 1)
	done := make(chan struct{})
	go func() { // from before the beep, so that nothing older is left to record
		defer close(done)
		_ = audiobridge.ReadLegPCMDigits(readCtx, sl, func(pcm []int16) {
			if on.Load() {
				w.Add(0, pcm)
			}
		}, func(d rune) {
			if on.Load() && d == '#' {
				select {
				case key <- d:
				default:
				}
			}
		})
	}()

	if samples, err := loadAudio8k(beep); err == nil {
		playPCM(ctx, dialogContext(leg), leg, clipSource(samples), log, nil)
	} else if log != nil {
		log.Warn("beep unavailable", "path", beep, "error", err)
	}
	w.Restart()
	on.Store(true)

	timer := time.NewTimer(max)
	defer timer.Stop()
	var pressed rune
	select {
	case pressed = <-key:
	case <-timer.C:
	case <-ctx.Done():
	case <-legDone(leg):
	}
	on.Store(false)
	stopReading()
	if m := leg.Media(); m != nil {
		_ = m.StopRTP(1, 0) // wakes the reader
	}
	<-done
	startSessionMediaRTP(leg)
	return pressed
}
