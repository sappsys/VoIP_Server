package call

import (
	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
)

func prepareServerAnswer(in *diago.DialogServerSession, opts diago.AnswerOptions) diago.AnswerOptions {
	inviteSDP := in.InviteRequest.Body()

	if ms := in.MediaSession(); ms != nil {
		patchMediaSessionDTMFCodec(ms, inviteSDP, defaultDTMFFallback())
	}

	switch {
	case len(opts.Codecs) > 0:
		opts.Codecs = alignCodecsWithRemoteDTMF(opts.Codecs, inviteSDP)
	case len(defaultVoiceCodecs) > 0:
		opts.Codecs = alignCodecsWithRemoteDTMF(defaultVoiceCodecs, inviteSDP)
	}
	return opts
}

func defaultDTMFFallback() diagomedia.Codec {
	return diagomedia.CodecTelephoneEvent8000
}

// AnswerSession answers the inbound leg and aligns telephone-event with the
// remote SDP payload type (e.g. PT 95). Call this instead of in.Answer().
func AnswerSession(in *diago.DialogServerSession) error {
	return AnswerSessionOptions(in, diago.AnswerOptions{})
}

// answered reports whether the call was answered before, so that its audio is running.
func answered(in *diago.DialogServerSession) bool {
	if in.DialogServerSession == nil {
		return false
	}
	state := in.LoadState()
	return state == sip.DialogStateEstablished || state == sip.DialogStateConfirmed
}

// AnswerSessionOptions is like AnswerSession but passes diago.AnswerOptions.
func AnswerSessionOptions(in *diago.DialogServerSession, opts diago.AnswerOptions) error {
	if in.DialogServerSession != nil {
		switch in.LoadState() {
		case sip.DialogStateEstablished, sip.DialogStateConfirmed:
			// A prompt or tone was played before.
			if opts.OnMediaUpdate != nil {
				setOnMediaUpdate(in, opts.OnMediaUpdate)
			}
			return nil
		case sip.DialogStateEnded:
			return ErrCallGone
		}
		// Ringback was sent as early media: answer with the same media, so that
		// the phone keeps the port and codec it was given in the 183.
		if m := in.Media(); m != nil {
			return in.AnswerEarlyMedia(m, opts)
		}
	}
	opts = prepareServerAnswer(in, opts)
	_, err := in.Answer(opts)
	return err
}

// setOnMediaUpdate replaces the re-INVITE callback of an answered leg.
func setOnMediaUpdate(l diago.DialogSession, f func(*diago.DialogMedia)) {
	if m := legMedia(l); m != nil {
		m.SetOnMediaUpdate(f)
	}
}
