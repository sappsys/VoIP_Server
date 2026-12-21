package call

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
)

// Leg is one answered party of a call: a server dialog (the phone called the PBX)
// or a client dialog (the PBX called the phone). Transfer and park move legs
// between calls, so nothing past call setup may assume which of the two it has.
type Leg interface {
	diago.DialogSession

	// Media is the audio of the call, nil until it was negotiated.
	Media() *diago.DialogMedia
	MediaSession() *diagomedia.MediaSession // Media().MediaSession(), or nil
	Hold(ctx context.Context) error
	Unhold(ctx context.Context) error
}

var (
	_ Leg = (*diago.DialogServerSession)(nil)
	_ Leg = (*diago.DialogClientSession)(nil)
)

// errNoMedia is returned for audio on a leg whose media was not negotiated.
var errNoMedia = errors.New("call has no media")

// hangupTimeout bounds a BYE to a phone that no longer answers. Without it a
// dead peer holds the other party's teardown and its call slot for 32 s.
const hangupTimeout = 5 * time.Second

// legGone reports whether the dialog has ended (or has no SIP state, in tests).
func legGone(l diago.DialogSession) bool {
	if l == nil {
		return true
	}
	ctx := dialogContext(l)
	return ctx.Err() != nil
}

// legDone is closed when the leg ends; it never fires for a missing leg.
func legDone(l diago.DialogSession) <-chan struct{} {
	if l == nil {
		return nil
	}
	return dialogContext(l).Done()
}

// endLeg sends BYE (or a final response) unless the leg is already gone.
func endLeg(l diago.DialogSession, log *slog.Logger) {
	if legGone(l) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hangupTimeout)
	defer cancel()
	if err := l.Hangup(ctx); err != nil && log != nil {
		log.Debug("hangup", "dialog", l.Id(), "error", err)
	}
}

// EndLeg hangs up a leg, giving up after a few seconds if the phone is dead.
func EndLeg(l diago.DialogSession, log *slog.Logger) { endLeg(l, log) }

// legMedia is the audio of a leg, or nil: a leg may still be ringing, or be a
// test double without audio.
func legMedia(l diago.DialogSession) *diago.DialogMedia {
	switch s := l.(type) {
	case nil:
		return nil
	case *diago.DialogServerSession:
		if s == nil {
			return nil
		}
		return s.Media()
	case *diago.DialogClientSession:
		if s == nil {
			return nil
		}
		return s.Media()
	case interface{ Media() *diago.DialogMedia }:
		return s.Media()
	}
	return nil
}
