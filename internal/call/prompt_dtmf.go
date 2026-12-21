package call

import (
	"context"
	"log/slog"
	"time"

	"github.com/emiago/diago"
)

// DTMFCollectOpts configures digit collection behaviour.
type DTMFCollectOpts struct {
	// OnDigit is invoked for every detected digit (including '#').
	OnDigit func(rune)
	// AcceptPartialOnTimeout returns entered digits when the timeout fires even
	// without a trailing '#'. Used for conference PIN entry.
	AcceptPartialOnTimeout bool
}

// PlayPromptWhileReadDigits plays promptPath while collecting DTMF in parallel.
// Playback stops as soon as any digit is detected. The inbound leg must already
// be answered. Empty promptPath skips playback.
func PlayPromptWhileReadDigits(ctx context.Context, in *diago.DialogServerSession, promptPath string, timeout time.Duration, log *slog.Logger, opts DTMFCollectOpts) (string, bool) {
	if in == nil {
		return "", false
	}

	promptCtx, stopPrompt := context.WithCancel(ctx)
	defer stopPrompt()
	if promptPath != "" {
		samples, err := loadAudio8k(promptPath)
		switch {
		case err != nil:
			if log != nil {
				log.Warn("prompt unavailable", "path", promptPath, "error", err)
			}
		case in.MediaSession() != nil:
			done := make(chan struct{})
			defer func() { stopPrompt(); <-done }()
			go func() {
				defer close(done)
				defer recoverHoldPlayback("prompt", log)
				playPCM(promptCtx, dialogContext(in), in, clipSource(withLeadIn(samples)), log, nil)
			}()
		}
	}

	if opts.OnDigit == nil {
		opts.OnDigit = func(rune) {}
	}
	orig := opts.OnDigit
	opts.OnDigit = func(d rune) {
		stopPrompt()
		orig(d)
	}

	return readDTMFDigitsForPrompt(ctx, in, timeout, log, opts)
}

// readDTMFDigitsForPrompt is the DTMF collector used during prompts; tests may replace it.
var readDTMFDigitsForPrompt = ReadDTMFDigits
