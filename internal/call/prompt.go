package call

import (
	"context"
	"log/slog"

	"github.com/emiago/diago"
)

// PlayPromptToServer answers the inbound leg if needed and plays a single WAV
// prompt once. It blocks until playback finishes, the file ends, or the caller
// hangs up. Empty path is a no-op (prompt disabled).
func PlayPromptToServer(ctx context.Context, in *diago.DialogServerSession, path string, log *slog.Logger) error {
	if path == "" || in == nil {
		return nil
	}
	samples, err := loadAudio8k(path)
	if err != nil {
		if log != nil {
			log.Warn("prompt unavailable", "path", path, "error", err)
		}
		return err
	}
	if !answered(in) {
		samples = withLeadIn(samples)
	}
	if err := AnswerSession(in); err != nil {
		return err
	}
	defer recoverHoldPlayback("prompt", log)
	playPCM(ctx, dialogContext(in), in, clipSource(samples), log, nil)
	return nil
}

// AnswerAndPrompt sends Trying, answers, plays a prompt once, then hangs up.
// Useful for terminal announcements (busy, wrong number, unavailable).
func AnswerAndPrompt(ctx context.Context, in *diago.DialogServerSession, path string, log *slog.Logger) {
	if in == nil {
		return
	}
	in.Trying()
	if err := AnswerSession(in); err != nil {
		if log != nil {
			log.Debug("prompt answer failed", "path", path, "error", err)
		}
		return
	}
	_ = PlayPromptToServer(ctx, in, path, log)
	endLeg(in, log)
}
