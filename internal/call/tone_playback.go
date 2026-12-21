package call

import (
	"context"
	"log/slog"
	"time"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/media/tones"
)

func busyDuration(profile tones.Profile) time.Duration {
	sec := profile.BusySeconds
	if sec <= 0 {
		sec = 5
	}
	return time.Duration(sec) * time.Second
}

// playToneOnSession plays a tone for the given time, or until the call or ctx
// ends. Any codec the PBX can encode is supported.
func playToneOnSession(ctx context.Context, sess diago.DialogSession, tone tones.Tone, duration time.Duration) {
	playCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	runPCMCodecToneLoop(playCtx, dialogContext(sess), sess, tone, nil, nil)
}

// ensureEarlyMedia opens an early-media session so ringback can be sent before 200 OK.
func ensureEarlyMedia(in *diago.DialogServerSession, log *slog.Logger) {
	if in == nil || in.MediaSession() != nil {
		return
	}
	if _, err := in.ProgressMedia(diago.ProgressMediaOptions{Codecs: prepareServerAnswer(in, diago.AnswerOptions{}).Codecs}); err != nil && log != nil {
		log.Debug("early media for ringback", "error", err)
	}
	EnsureSessionDTMFCodec(in)
}

// StartRingback plays the regional ring tone to the caller until cancel is invoked.
// Use only while an outbound call is ringing and unanswered.
func StartRingback(ctx context.Context, in *diago.DialogServerSession, profile tones.Profile, log *slog.Logger) context.CancelFunc {
	if in == nil {
		return func() {}
	}
	ensureEarlyMedia(in, log)
	ringCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runPCMCodecToneLoop(ringCtx, in.Context(), in, profile.Ring, log, nil)
	}()
	return func() {
		cancel()
		<-done
	}
}

// PlayBusyThenHangup answers if needed, plays the regional busy tone, then hangs up.
// Use when an outbound call fails or is not answered within the ring timeout.
func PlayBusyThenHangup(ctx context.Context, in *diago.DialogServerSession, profile tones.Profile, log *slog.Logger) {
	if in == nil {
		return
	}
	if err := AnswerSession(in); err != nil {
		if log != nil {
			log.Debug("busy tone answer failed", "error", err)
		}
		endLeg(in, log)
		return
	}
	playToneOnSession(ctx, in, profile.Busy, busyDuration(profile))
	endLeg(in, log)
}

// AnswerAndPlayBusy answers, plays the regional busy tone, then hangs up.
// Use when rejecting an inbound call (capacity, DND, etc.).
func AnswerAndPlayBusy(ctx context.Context, in *diago.DialogServerSession, profile tones.Profile, log *slog.Logger) {
	if in == nil {
		return
	}
	in.Trying()
	PlayBusyThenHangup(ctx, in, profile, log)
}
