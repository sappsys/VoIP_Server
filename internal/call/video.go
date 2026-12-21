package call

import (
	"log/slog"
	"net"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/media"
)

// offerVideo prepares passing the caller's video on to the callee: the outgoing
// INVITE offers it, and the caller is answered with what the callee accepts. It
// returns nil for a call without video.
func (b *BridgePair) offerVideo(in *diago.DialogServerSession, opts ConnectOpts, invite *diago.InviteOptions) *media.VideoRelay {
	if !opts.VideoEnabled || in == nil || in.InviteRequest == nil || !media.HasVideo(in.InviteRequest.Body()) {
		return nil
	}
	v, err := media.NewVideoRelay(in.InviteRequest.Body(), hostIP(in.InviteRequest.Source()))
	if err != nil {
		if b.Log != nil {
			b.Log.Warn("call continues without video", "caller", opts.CallerExt, "error", err)
		}
		return nil
	}
	in.SetMediaSections(v.CallerSection)
	invite.MediaSections = v.CalleeSection
	return v
}

// connectVideo takes the callee's answer. The relay ends with the first leg that
// hangs up, also when the other one is transferred to a new call.
func connectVideo(v *media.VideoRelay, in *diago.DialogServerSession, out *diago.DialogClientSession, log *slog.Logger) {
	if !v.Answered(out.InviteResponse.Body(), hostIP(out.InviteResponse.Source())) {
		v.Close()
		return
	}
	if log != nil {
		log.Debug("video relay", "caller", in.ID, "callee", out.ID)
	}
	go func() {
		select {
		case <-legDone(in):
		case <-legDone(out):
		}
		v.Close()
	}()
}

func hostIP(addr string) net.IP {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	return net.ParseIP(host)
}
