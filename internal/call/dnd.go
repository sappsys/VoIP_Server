package call

import (
	"context"
	"log/slog"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/media/tones"
)

// RingCaller lets the caller hear ringing, without any phone being called, until
// ctx is done or the caller hangs up (do not disturb).
func RingCaller(ctx context.Context, in *diago.DialogServerSession, profile tones.Profile, log *slog.Logger) error {
	if err := in.Trying(); err != nil {
		return err
	}
	ring := NewRinger(ctx, in, profile, log)
	ring.Start()
	defer ring.Stop()
	select {
	case <-ctx.Done():
	case <-in.Context().Done():
	}
	return nil
}
