// SPDX-License-Identifier: MPL-2.0

package diago

import (
	"context"
	"fmt"
	"runtime/debug"

	"github.com/emiago/sipgo/sip"
)

// VoIP_Server patch.
//
// The upstream OnRefer callback hands over a ready dialog addressed at the
// Refer-To URI. A PBX cannot use that: Refer-To normally names an extension on
// the PBX itself, so the dialog would call the PBX back instead of the phone, and
// a Replaces parameter (attended transfer) names a call the PBX already owns.
// WithReferHandler exposes the request and leaves the dialling to the application.

// ReferRequest is an accepted in-dialog REFER.
type ReferRequest struct {
	Dialog  DialogSession // leg of the party asking for the transfer
	ReferTo sip.Uri
	Request *sip.Request

	target sip.Uri
}

// ReferRequestFunc runs in its own goroutine after 202 Accepted was sent.
type ReferRequestFunc func(r *ReferRequest)

// WithReferHandler routes every in-dialog REFER to f, replacing OnRefer.
func WithReferHandler(f ReferRequestFunc) DiagoOption {
	return func(dg *Diago) {
		dg.referHandler = f
	}
}

func (dg *Diago) handleReferRequest(d DialogSession, req *sip.Request, tx sip.ServerTransaction) error {
	badRequest := func(reason string) error {
		dg.log.Info("Rejected REFER", "reason", reason)
		return tx.Respond(sip.NewResponseFromRequest(req, sip.StatusBadRequest, reason, nil))
	}
	referTo := req.GetHeader("Refer-To")
	if referTo == nil {
		return badRequest("Missing Refer-To")
	}
	r := &ReferRequest{Dialog: d, Request: req}
	params := sip.NewParams()
	if _, err := sip.ParseAddressValue(referTo.Value(), &r.ReferTo, &params); err != nil {
		return badRequest("Bad Refer-To")
	}
	if contact := req.Contact(); contact != nil {
		r.target = contact.Address
	} else if rc, ok := d.(interface{ RemoteContact() *sip.ContactHeader }); ok && rc.RemoteContact() != nil {
		r.target = rc.RemoteContact().Address
	} else {
		return badRequest("No Contact Header")
	}
	if err := tx.Respond(sip.NewResponseFromRequest(req, sip.StatusAccepted, "Accepted", nil)); err != nil {
		return fmt.Errorf("failed to send 202 Accepted: %w", err)
	}
	go func() {
		defer func() {
			if p := recover(); p != nil {
				dg.log.Error("Recovered from panic in REFER handler", "panic", p, "stack", string(debug.Stack()))
			}
		}()
		dg.referHandler(r)
	}()
	return nil
}

// Notify reports transfer progress to the referring party (RFC 3515 2.4.5).
// Any code of 200 or above ends the implicit subscription.
func (r *ReferRequest) Notify(ctx context.Context, code int, reason string) error {
	req := sip.NewRequest(sip.NOTIFY, r.target)
	state := "active;expires=60"
	if code >= 200 {
		state = "terminated;reason=noresource"
	}
	req.AppendHeader(sip.NewHeader("Event", "refer"))
	req.AppendHeader(sip.NewHeader("Subscription-State", state))
	req.AppendHeader(sip.NewHeader("Content-Type", "message/sipfrag;version=2.0"))
	req.SetBody([]byte(fmt.Sprintf("SIP/2.0 %d %s\r\n", code, reason)))
	res, err := r.Dialog.Do(ctx, req)
	if err != nil {
		return err
	}
	if !res.IsSuccess() {
		return fmt.Errorf("refer notify: status %d", res.StatusCode)
	}
	return nil
}
