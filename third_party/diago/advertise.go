// SPDX-License-Identifier: MPL-2.0

package diago

import (
	"context"
	"net"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// AdvertisedAddress is where the far end of one call reaches us, if that is not the
// transport's external address: a PBX on a private network has phones next to it
// and a provider that only sees the router's public address.
//
// VoIP_Server patch.
type AdvertisedAddress struct {
	Host string // IP address, for the Contact and the SDP
	Port int    // SIP port for the Contact; 0 keeps the transport's
}

func (a AdvertisedAddress) apply(ua *sipgo.DialogUA, conf *MediaConfig) {
	if a.Host == "" || ua == nil {
		return
	}
	ua.ContactHDR.Address.Host = a.Host
	if a.Port > 0 {
		ua.ContactHDR.Address.Port = a.Port
	}
	if ip := net.ParseIP(a.Host); ip != nil {
		conf.externalIP = ip
	}
}

// SetAdvertisedAddress must be called before the first response.
func (d *DialogServerSession) SetAdvertisedAddress(a AdvertisedAddress) {
	a.apply(d.ua, &d.mediaConf)
}

// SetAdvertisedAddress must be called before Invite.
func (d *DialogClientSession) SetAdvertisedAddress(a AdvertisedAddress) {
	a.apply(d.UA, &d.mediaConfig)
}

// ackGrace is how long a hangup waits for the ACK of our 200 OK.
const ackGrace = 2 * time.Second

// hangupUnacked ends a call that was answered but whose ACK has not arrived. It is
// too late for an error response, and sipgo sends no BYE before the ACK, so the
// caller would never learn that the call is over. A late ACK gets a moment; after
// that the dialog counts as confirmed and is ended with BYE, as RFC 3261 13.3.1.4
// has it for a missing ACK.
//
// VoIP_Server patch.
func (d *DialogServerSession) hangupUnacked(ctx context.Context) error {
	deadline := time.Now().Add(ackGrace)
	for d.LoadState() == sip.DialogStateEstablished && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if d.LoadState() == sip.DialogStateEstablished {
		if err := d.DialogServerSession.ReadAck(d.InviteRequest, nil); err != nil {
			return err
		}
	}
	return d.Bye(ctx)
}
