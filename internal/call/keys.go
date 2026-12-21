package call

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/emiago/diago"
)

// KeyOpts says how AskKeys waits.
type KeyOpts struct {
	First time.Duration // for the first key, after the prompt has ended
	Next  time.Duration // between keys
	// Done reports whether the keys pressed so far are complete.
	Done func(keys string) bool
	// Once plays files that are not worth keeping in memory (voicemail messages).
	Once bool
}

// AskKeys plays prompts, one after the other, and collects the keys pressed (0-9, *
// and #). The first key stops the prompts. It returns what was pressed before the
// caller paused; that is nothing if the caller only listened or has hung up. The call
// must be answered.
func AskKeys(ctx context.Context, in *diago.DialogServerSession, prompts []string, o KeyOpts, log *slog.Logger) string {
	if in == nil || in.MediaSession() == nil {
		return ""
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	startSessionMediaRTP(in)

	keys := make(chan rune, 32)
	reading := make(chan struct{})
	go func() {
		defer close(reading)
		readKeys(ctx, in, keys, log)
	}()
	playCtx, stopPlaying := context.WithCancel(ctx)
	played := make(chan struct{})
	go func() {
		defer close(played)
		defer recoverHoldPlayback("prompt", log)
		playPCM(playCtx, dialogContext(in), in, clipSource(loadPrompts(prompts, o.Once, log)), log, nil)
	}()
	defer func() {
		cancel()
		stopPlaying()
		<-played
		<-reading
		startSessionMediaRTP(in)
	}()

	var pressed []rune
	timer := time.NewTimer(time.Hour) // until the prompt has ended
	defer timer.Stop()
	ended := played
	for {
		select {
		case d := <-keys:
			stopPlaying()
			ended = nil
			pressed = append(pressed, d)
			if o.Done == nil || o.Done(string(pressed)) {
				return string(pressed)
			}
			timer.Reset(o.Next)
		case <-ended:
			ended = nil
			timer.Reset(o.First)
		case <-timer.C:
			return string(pressed)
		case <-ctx.Done():
			return ""
		case <-in.Context().Done():
			return ""
		}
	}
}

// PlayPrompts plays prompts one after the other on an answered call.
func PlayPrompts(ctx context.Context, l Leg, log *slog.Logger, prompts ...string) {
	defer recoverHoldPlayback("prompt", log)
	startSessionMediaRTP(l)
	playPCM(ctx, dialogContext(l), l, clipSource(loadPrompts(prompts, false, log)), log, nil)
}

func loadPrompts(paths []string, once bool, log *slog.Logger) []int16 {
	load := loadAudio8k
	if once {
		load = decodeAudio8k
	}
	var all []int16
	for _, p := range paths {
		if p == "" {
			continue
		}
		samples, err := load(p)
		if err != nil {
			if log != nil {
				log.Warn("prompt unavailable", "path", p, "error", err)
			}
			continue
		}
		all = append(all, samples...)
	}
	return all
}

// keyReaders has the last key reader of each call.
var keyReaders sync.Map // *diago.DialogServerSession -> *dualDTMFCollector

func readKeys(ctx context.Context, in *diago.DialogServerSession, keys chan<- rune, log *slog.Logger) {
	dtmf := EnsureSessionDTMFCodec(in)
	audio, ok := audioCodecFromSession(in.MediaSession())
	m := legMedia(in)
	if !ok || m == nil || m.RTPPacketReader == nil {
		if log != nil {
			log.Warn("cannot read keys: no audio")
		}
		return
	}
	c, err := newDualDTMFCollector(audio, dtmf, m.RTPPacketReader, m.RTPPacketReader, in.MediaSession(), sdpBodiesForDTMF(in))
	if err != nil {
		if log != nil {
			log.Warn("cannot read keys", "error", err)
		}
		return
	}
	// The end of the key press that finished the last prompt may still be arriving. The
	// reader has to know that it has reported it already.
	if v, ok := keyReaders.Load(in); ok {
		last := v.(*dualDTMFCollector)
		c.rfc = last.rfc
		if c.inband != nil && last.inband != nil {
			c.inband = last.inband
		}
	} else {
		context.AfterFunc(in.Context(), func() { keyReaders.Delete(in) })
	}
	keyReaders.Store(in, c)
	err = c.listen(ctx, func(d rune) error {
		select {
		case keys <- d:
		case <-ctx.Done():
		}
		return nil
	})
	if err != nil && ctx.Err() == nil && in.Context().Err() == nil && log != nil {
		log.Debug("key reader stopped", "error", err)
	}
}
