//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
)

// These tests assert transfer, park and hunt by what each phone hears after the
// party that set the call up has gone, not only by whether an INVITE arrived.

func threeExts() map[string]string {
	return map[string]string{"110": "testpass", "111": "testpass", "112": "testpass"}
}

// callUp has caller dial ext on callee and returns both legs with audio verified.
func callUp(t *testing.T, ctx context.Context, caller *handset, fa float64, callee *handset, fb float64) (out *diago.DialogClientSession, in *diago.DialogServerSession, pa, pb *audioProbe) {
	t.Helper()
	ch := callee.answering()
	out, err := caller.invite(ctx, callee.ext, nil)
	if err != nil {
		t.Fatalf("%s -> %s: %v", caller.ext, callee.ext, err)
	}
	in = awaitLeg(t, ch, callee.ext)
	pa = startProbe(ctx, t, caller.ext, out, fa)
	pb = startProbe(ctx, t, callee.ext, in, fb)
	mustTalk(t, "initial call", pa, fa, pb, fb)
	return out, in, pa, pb
}

// REQ-XFER-2: the caller blind-transfers the callee with REFER, then drops off.
func TestREQ_XFER_BlindReferByCallerSurvivesTransferorHangup(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]

	out, in, pa, pb := callUp(t, ctx, a, toneA, b, toneB)
	cCh := c.answering()
	notify := referNotify(t, ctx, out, a.uri("112"))
	cLeg := awaitLeg(t, cCh, "112")
	pc := startProbe(ctx, t, "112", cLeg, toneC)
	if code := finalNotify(t, notify, 5*time.Second); code != 200 {
		t.Fatalf("transfer NOTIFY = %d, want 200", code)
	}
	pa.stop()
	_ = out.Hangup(ctx)

	mustTalk(t, "REQ-XFER-2 after transferor hangup", pb, toneB, pc, toneC)
	mustStayUp(t, in, 500*time.Millisecond, "held party")

	_ = cLeg.Hangup(ctx)
	mustEnd(t, in, 3*time.Second, "REQ-CALL-4 after transfer")
}

// REQ-XFER-2: the callee can transfer the caller too.
func TestREQ_XFER_BlindReferByCallee(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]

	out, in, pa, pb := callUp(t, ctx, a, toneA, b, toneB)
	cCh := c.answering()
	notify := referNotify(t, ctx, in, sip.Uri{User: "112", Host: "127.0.0.1", Port: pbx.Port})
	cLeg := awaitLeg(t, cCh, "112")
	pc := startProbe(ctx, t, "112", cLeg, toneC)
	if code := finalNotify(t, notify, 5*time.Second); code != 200 {
		t.Fatalf("transfer NOTIFY = %d, want 200", code)
	}
	pb.stop()
	_ = in.Hangup(ctx)

	mustTalk(t, "REQ-XFER-2 callee transfer", pa, toneA, pc, toneC)
	_ = out.Hangup(ctx)
	mustEnd(t, cLeg, 3*time.Second, "REQ-CALL-4 after transfer")
}

// A refused transfer must give the original two parties their call back.
func TestREQ_XFER_BlindReferToBusyTargetRestoresCall(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]

	out, _, pa, pb := callUp(t, ctx, a, toneA, b, toneB)
	c.rejecting(sip.StatusBusyHere, "Busy Here")
	notify := referNotify(t, ctx, out, a.uri("112"))
	if code := finalNotify(t, notify, 6*time.Second); code < 400 {
		t.Fatalf("transfer NOTIFY = %d, want a failure", code)
	}
	mustTalk(t, "after refused transfer", pa, toneA, pb, toneB)
}

// REQ-XFER-3: *77 then the target bridges the held party to the target and
// releases the transferor.
func TestREQ_XFER_StarCodeTransferSurvivesTransferorHangup(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]

	out, in, pa, pb := callUp(t, ctx, a, toneA, b, toneB)
	star, err := a.inviteServer(ctx, "*77")
	if err != nil {
		t.Fatalf("*77: %v", err)
	}
	mustEnd(t, star, 3*time.Second, "*77 confirmation call")

	cCh := c.answering()
	dial, err := a.inviteServer(ctx, "112")
	if err != nil {
		t.Fatalf("dial target: %v", err)
	}
	cLeg := awaitLeg(t, cCh, "112")
	pc := startProbe(ctx, t, "112", cLeg, toneC)
	pa.stop()
	mustEnd(t, dial, 4*time.Second, "REQ-XFER-3 transferor feature leg")
	mustEnd(t, out, 4*time.Second, "REQ-XFER-3 transferor call leg")

	mustTalk(t, "REQ-XFER-3 after transferor released", pb, toneB, pc, toneC)
	_ = cLeg.Hangup(ctx)
	mustEnd(t, in, 3*time.Second, "REQ-CALL-4 after transfer")
}

// If the *77 target refuses, the transferor must get the held party back.
func TestREQ_XFER_StarCodeTransferToBusyTargetRestoresCall(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), BusySeconds: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]

	_, _, pa, pb := callUp(t, ctx, a, toneA, b, toneB)
	if _, err := a.inviteServer(ctx, "*77"); err != nil {
		t.Fatalf("*77: %v", err)
	}
	c.rejecting(sip.StatusBusyHere, "Busy Here")
	dial, err := a.inviteServer(ctx, "112")
	if err != nil {
		t.Fatalf("dial target: %v", err)
	}
	mustEnd(t, dial, 8*time.Second, "failed transfer feature leg")
	mustTalk(t, "after refused *77 transfer", pa, toneA, pb, toneB)
}

// REQ-PBX-4: park moves the other party to a slot; anyone may retrieve it after
// the parker has gone.
func TestREQ_PBX_ParkAndRetrieveByThirdParty(t *testing.T) {
	for _, parker := range []string{"caller", "callee"} {
		t.Run(parker, func(t *testing.T) {
			pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			p := phones(t, pbx, "111", "110", "112")
			a, b, c := p[0], p[1], p[2]

			out, in, pa, pb := callUp(t, ctx, a, toneA, b, toneB)
			parkerHS, slot := a, "111"
			var parkerLeg, heldLeg diago.DialogSession = out, in
			parkerProbe, heldProbe, heldTone := pa, pb, toneB
			if parker == "callee" {
				parkerHS, slot = b, "110"
				parkerLeg, heldLeg = in, out
				parkerProbe, heldProbe, heldTone = pb, pa, toneA
			}

			if _, err := parkerHS.inviteServer(ctx, "*85"); err != nil {
				t.Fatalf("park: %v", err)
			}
			parkerProbe.stop()
			mustEnd(t, parkerLeg, 4*time.Second, "parker released")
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

// A parked caller who hangs up must free the slot.
func TestREQ_PBX_ParkedPartyHangupFreesSlot(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	_, in, pa, _ := callUp(t, ctx, p[0], toneA, p[1], toneB)
	if _, err := p[0].inviteServer(ctx, "*85"); err != nil {
		t.Fatalf("park: %v", err)
	}
	pa.stop()
	if !waitFor(3*time.Second, func() bool { return len(pbx.Srv.Status().ParkedSlots) == 1 }) {
		t.Fatal("call was not parked")
	}
	time.Sleep(500 * time.Millisecond)
	_ = in.Hangup(ctx)
	if !waitFor(4*time.Second, func() bool {
		st := pbx.Srv.Status()
		return len(st.ParkedSlots) == 0 && st.ActiveCallCount == 0
	}) {
		st := pbx.Srv.Status()
		t.Fatalf("slots=%v active=%d after parked party hung up", st.ParkedSlots, st.ActiveCallCount)
	}
}

// REQ-PBX-4: both hunt strategies must deliver a call that stays up with audio.
func TestREQ_PBX_HuntGroupCallHasLastingAudio(t *testing.T) {
	for _, strategy := range []string{"simultaneous", "sequential"} {
		t.Run(strategy, func(t *testing.T) {
			pbx := startPBX(t, pbxOptions{
				Extensions: threeExts(),
				Hunts:      []huntSpec{{Number: "500", Strategy: strategy, RingSecs: 15, Members: []string{"110", "112"}}},
			})
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			p := phones(t, pbx, "111", "110", "112")
			a, b, c := p[0], p[1], p[2]

			b.rejecting(sip.StatusBusyHere, "Busy Here")
			cCh := c.answering()
			out, err := a.invite(ctx, "500", nil)
			if err != nil {
				t.Fatalf("dial hunt: %v", err)
			}
			cLeg := awaitLeg(t, cCh, "112")
			pa := startProbe(ctx, t, "111", out, toneA)
			pc := startProbe(ctx, t, "112", cLeg, toneC)
			mustTalk(t, "hunt call", pa, toneA, pc, toneC)
			mustStayUp(t, out, time.Second, "hunt call")
			if last, _ := pbx.Store.GetLastCaller("112"); last != "111" {
				t.Fatalf("last caller for answering member = %q, want 111", last)
			}
			_ = out.Hangup(ctx)
			mustEnd(t, cLeg, 3*time.Second, "REQ-CALL-4 hunt")
		})
	}
}
