package call

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/registrar"
)

// InviteContact places an outbound INVITE using the registered contact destination.
// noResponse limits how long a phone may stay completely silent (0 = DialTimeout).
// advertise is where the called side reaches the PBX, if not the usual address.
func InviteContact(ctx context.Context, dg *diago.Diago, recipient sip.Uri, destination, transport string, noResponse time.Duration, advertise diago.AdvertisedAddress, opts diago.InviteOptions, onMediaUpdate func(*diago.DialogMedia)) (*diago.DialogClientSession, error) {
	if transport == "" {
		transport = opts.Transport
	}
	if transport == "" && recipient.UriParams != nil {
		if t, ok := recipient.UriParams.Get("transport"); ok {
			transport = t
		}
	}
	d, err := dg.NewDialog(recipient, diago.NewDialogOptions{Transport: transport})
	if err != nil {
		return nil, err
	}
	if destination == "" {
		destination = recipient.HostPort()
	}
	d.InviteRequest.SetDestination(destination)
	d.SetMediaSections(opts.MediaSections)
	d.SetAdvertisedAddress(advertise)

	// A phone that has sent nothing cannot be cancelled (RFC 3261 9.1) and sipgo
	// would wait 32 s for it. Abandon the INVITE instead; it was never delivered
	// as far as we can tell, and retransmission stops with it.
	inviteCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancel(nil)
	var responded atomic.Bool
	go func() {
		silent := time.NewTimer(noResponseLimit(noResponse))
		defer silent.Stop()
		select {
		case <-ctx.Done():
		case <-silent.C:
			if responded.Load() {
				select {
				case <-ctx.Done():
				case <-inviteCtx.Done():
					return
				}
			}
		case <-inviteCtx.Done():
			return
		}
		if responded.Load() {
			cancel(context.Canceled) // sends CANCEL
		} else {
			cancel(sipgo.WaitAnswerForceCancelErr)
		}
	}()
	onResponse := func(res *sip.Response) error {
		responded.Store(true)
		if opts.OnResponse != nil {
			return opts.OnResponse(res)
		}
		return nil
	}

	// NOTE: We deliberately do NOT pass Originator here. diago's Originator path
	// collapses the outbound SDP offer to the caller's single negotiated codec to
	// avoid transcoding in its native proxy. This PBX bridges every call through an
	// always-on PCM transcoding hub, so the outbound leg must offer our full codec
	// set — otherwise a caller on PCMA could never reach a callee that only speaks
	// PCMU (no common codec -> 480). Mixed codecs are handled by the hub (REQ-BRIDGE-5).
	// A phone that repeats 180 Ringing past sipgo's ten-response limit is waited
	// for inside diago (VoIP_Server patch in waitAnswer).
	_, err = d.Invite(inviteCtx, diago.InviteClientOptions{
		OnResponse:    onResponse,
		Headers:       opts.Headers,
		Username:      opts.Username,
		Password:      opts.Password,
		OnMediaUpdate: onMediaUpdate,
	})
	if err != nil {
		hangupLateAnswer(d)
		_ = d.Close()
		return nil, err
	}
	if res := d.InviteResponse; res != nil && diago.ContactBehindNAT(res.Contact(), res.Source()) {
		d.UA.RewriteContact = true
	}
	if err := d.Ack(context.WithoutCancel(ctx)); err != nil {
		_ = d.Close()
		return nil, err
	}
	EnsureClientDTMFCodec(d)
	return d, nil
}

func noResponseLimit(d time.Duration) time.Duration {
	if d <= 0 {
		return DialTimeout(0)
	}
	return d
}

// hangupLateAnswer ends a call whose 200 OK crossed our CANCEL. Without the ACK
// and BYE the phone would show an answered call with nobody on it.
func hangupLateAnswer(d *diago.DialogClientSession) {
	res := d.InviteResponse
	if res == nil || !res.IsSuccess() || d.LoadState() >= sip.DialogStateConfirmed {
		return
	}
	if d.ID == "" {
		id, err := sip.DialogIDFromResponse(res)
		if err != nil {
			return
		}
		d.ID = id
	}
	ctx, cancel := context.WithTimeout(context.Background(), hangupTimeout)
	defer cancel()
	if err := d.DialogClientSession.Ack(ctx); err == nil {
		_ = d.Bye(ctx)
	}
}

// DiagoDialer wraps diago for the Dialer interface with correct contact routing.
type DiagoDialer struct {
	DG *diago.Diago
}

func (d *DiagoDialer) Invite(ctx context.Context, recipient sip.Uri, opts diago.InviteOptions) (*diago.DialogClientSession, error) {
	return InviteContact(ctx, d.DG, recipient, recipient.HostPort(), opts.Transport, 0, diago.AdvertisedAddress{}, opts, nil)
}

// ContactDialer carries explicit registration routing for outbound INVITEs.
type ContactDialer struct {
	DG *diago.Diago
}

func (d *ContactDialer) Invite(ctx context.Context, recipient sip.Uri, opts diago.InviteOptions) (*diago.DialogClientSession, error) {
	dest := recipient.HostPort()
	transport := opts.Transport
	return InviteContact(ctx, d.DG, recipient, dest, transport, 0, diago.AdvertisedAddress{}, opts, nil)
}

func (d *ContactDialer) InviteRegistered(ctx context.Context, recipient sip.Uri, destination, transport string, noResponse time.Duration, advertise diago.AdvertisedAddress, opts diago.InviteOptions, onMediaUpdate func(*diago.DialogMedia)) (*diago.DialogClientSession, error) {
	return InviteContact(ctx, d.DG, recipient, destination, transport, noResponse, advertise, opts, onMediaUpdate)
}

// InviteExtension dials a registered extension using stored contact routing.
func InviteExtension(ctx context.Context, dg Dialer, reg *registrar.Registrar, ext string, opts ConnectOpts, inviteOpts diago.InviteOptions, onMediaUpdate func(*diago.DialogMedia)) (*diago.DialogClientSession, error) {
	uri, dest, transport, ok := reg.DialTarget(ext)
	if !ok {
		return nil, fmt.Errorf("extension %s unregistered", ext)
	}
	opts.DialDestination, opts.DialTransport = dest, transport
	return InviteOutLeg(ctx, dg, uri, opts, inviteOpts, onMediaUpdate)
}

// InviteOutLeg sends an outbound INVITE, to opts.DialDestination if it is set.
func InviteOutLeg(ctx context.Context, dg Dialer, outURI sip.Uri, opts ConnectOpts, inviteOpts diago.InviteOptions, onMediaUpdate func(*diago.DialogMedia)) (*diago.DialogClientSession, error) {
	noResponse := DialTimeout(opts.DialTimeoutSeconds)
	if from := opts.fromHeader(); from != nil {
		inviteOpts.Headers = append([]sip.Header{from}, inviteOpts.Headers...)
	}
	switch d := dg.(type) {
	case *ContactDialer:
		return d.InviteRegistered(ctx, outURI, opts.DialDestination, opts.DialTransport, noResponse, opts.Advertise, inviteOpts, onMediaUpdate)
	}
	return dg.Invite(ctx, outURI, inviteOpts)
}

// fromHeader identifies the caller to the called party. Without it diago sends the
// PBX realm as caller number, so a phone's call list could not be dialled back.
func (o ConnectOpts) fromHeader() sip.Header {
	user := o.FromUser
	if user == "" {
		user = o.CallerExt
	}
	host := o.FromHost
	if host == "" {
		host = o.ExternalIP
	}
	if user == "" || host == "" {
		return nil
	}
	return &sip.FromHeader{
		DisplayName: o.CallerName,
		Address:     sip.Uri{Scheme: "sip", User: user, Host: host},
		Params:      sip.NewParams(),
	}
}
