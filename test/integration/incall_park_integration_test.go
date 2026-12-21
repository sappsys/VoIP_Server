//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago"
)

// REQ-PBX-3: *85 keyed during a call (RFC 4733 DTMF on the call itself, not a
// second call) parks it in the keying extension's slot; another phone retrieves it.
func TestREQ_PBX_ParkKeyedDuringCall(t *testing.T) {
	for _, parker := range []string{"caller", "callee"} {
		t.Run(parker, func(t *testing.T) {
			pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			p := phones(t, pbx, "111", "110", "112")
			a, b, c := p[0], p[1], p[2]

			out, in, pa, pb := callUp(t, ctx, a, toneA, b, toneB)
			slot := "111"
			var parkerLeg, heldLeg diago.DialogSession = out, in
			parkerProbe, heldProbe, heldTone := pa, pb, toneB
			if parker == "callee" {
				slot = "110"
				parkerLeg, heldLeg = in, out
				parkerProbe, heldProbe, heldTone = pb, pa, toneA
			}

			// A phone sends DTMF events instead of audio while a key is down.
			parkerProbe.stop()
			// The PBX may hang up the parker before the last end packet of "5"
			// is sent; a write error then only means it was quick.
			if err := sendDTMF(parkerLeg, "*85"); err != nil && !waitFor(time.Second, func() bool { return parkerLeg.Context().Err() != nil }) {
				t.Fatalf("send *85: %v", err)
			}
			mustEnd(t, parkerLeg, 4*time.Second, "parker released after keying *85")
			mustStayUp(t, heldLeg, 1500*time.Millisecond, "parked party")
			heldProbe.reset()
			if !waitFor(3*time.Second, func() bool { return heldProbe.packetCount() > 25 }) {
				t.Fatalf("parked party hears no MOH (packets %d)", heldProbe.packetCount())
			}
			if s := pbx.Srv.Status().ParkedSlots; len(s) != 1 || s[0] != slot {
				t.Fatalf("parked slots = %v, want [%s]", s, slot)
			}

			ret, err := c.invite(ctx, "*86"+slot, nil)
			if err != nil {
				t.Fatalf("retrieve: %v", err)
			}
			pc := startProbe(ctx, t, "112", ret, toneC)
			mustTalk(t, "retrieved call", heldProbe, heldTone, pc, toneC)
			_ = ret.Hangup(ctx)
			mustEnd(t, heldLeg, 3*time.Second, "REQ-CALL-4 after retrieve")
			if !waitFor(3*time.Second, func() bool { return pbx.Srv.Status().ActiveCallCount == 0 }) {
				t.Fatalf("call slots leaked: %d", pbx.Srv.Status().ActiveCallCount)
			}
		})
	}
}

// Other digits keyed during a call (an IVR menu at the far end, say) are passed
// on and leave the call alone.
func TestInCallDigitsOtherThanParkKeepCall(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	out, in, pa, pb := callUp(t, ctx, p[0], toneA, p[1], toneB)
	pa.pauseWriting()
	if err := sendDTMF(out, "*8#1234*86"); err != nil {
		t.Fatalf("send digits: %v", err)
	}
	pa.mute(false)
	mustStayUp(t, out, 1500*time.Millisecond, "caller after keying digits")
	mustStayUp(t, in, 100*time.Millisecond, "callee after keying digits")
	if s := pbx.Srv.Status().ParkedSlots; len(s) != 0 {
		t.Fatalf("parked slots = %v, want none", s)
	}
	mustTalk(t, "call after digits", pa, toneA, pb, toneB)
}
