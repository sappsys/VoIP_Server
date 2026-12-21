//go:build integration

package integration_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
)

// heldCall sets up a call from a to b and puts it on hold at a.
func heldCall(t *testing.T, ctx context.Context, pbx *testPBX, a, b *handset) (out *diago.DialogClientSession, in *diago.DialogServerSession, pa, pb *audioProbe) {
	t.Helper()
	out, in, pa, pb = callUp(t, ctx, a, toneA, b, toneB)
	pa.mute(true)
	if err := out.Hold(ctx); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if !waitFor(4*time.Second, func() bool { return holdActive(pbx, a.ext, b.ext) }) {
		t.Fatal("call did not go on hold")
	}
	return out, in, pa, pb
}

func noCallsLeft(t *testing.T, pbx *testPBX) {
	t.Helper()
	if !waitFor(5*time.Second, func() bool {
		st := pbx.Srv.Status()
		return st.ActiveCallCount == 0 && len(st.BridgedCalls) == 0 && len(st.ParkedSlots) == 0
	}) {
		t.Fatalf("calls left over: %+v", pbx.Srv.Status())
	}
}

// REQ-XFER-2: hold, dial the target, hang up while it rings.
func TestREQ_XFER_HangupWhileTargetRings(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]
	out, in, pa, pb := heldCall(t, ctx, pbx, a, b)

	rang, cancelled := c.ringingOnly()
	dialCtx, hangup := context.WithCancel(ctx)
	go func() { _, _ = a.inviteServer(dialCtx, "112") }()
	select {
	case <-rang:
	case <-time.After(5 * time.Second):
		t.Fatal("target did not ring")
	}
	time.Sleep(300 * time.Millisecond)
	cCh := c.answering()
	hangup()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("consultation call was not cancelled")
	}
	cLeg := awaitLeg(t, cCh, "112")
	pc := startProbe(ctx, t, "112", cLeg, toneC)
	pa.stop()
	mustEnd(t, out, 4*time.Second, "transferor released")
	mustTalk(t, "REQ-XFER-2 transfer by hangup", pb, toneB, pc, toneC)
	_ = cLeg.Hangup(ctx)
	mustEnd(t, in, 3*time.Second, "REQ-CALL-4 after transfer")
	noCallsLeft(t, pbx)
}

// Phones that go on-hook end the held call as well. The held party must still
// reach the target.
func TestREQ_XFER_OnHookWhileTargetRings(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]
	out, in, pa, pb := heldCall(t, ctx, pbx, a, b)

	rang, _ := c.ringingOnly()
	dialCtx, hangup := context.WithCancel(ctx)
	go func() { _, _ = a.inviteServer(dialCtx, "112") }()
	<-rang
	cCh := c.answering()
	pa.stop()
	_ = out.Hangup(ctx)
	hangup()

	cLeg := awaitLeg(t, cCh, "112")
	pc := startProbe(ctx, t, "112", cLeg, toneC)
	mustTalk(t, "REQ-XFER-2 on-hook transfer", pb, toneB, pc, toneC)
	_ = in.Hangup(ctx)
	mustEnd(t, cLeg, 3*time.Second, "REQ-CALL-4 after transfer")
	noCallsLeft(t, pbx)
}

// Cancelling a consultation and resuming the held call is not a transfer.
func TestREQ_XFER_ResumeAfterCancelledConsultation(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]
	out, _, pa, pb := heldCall(t, ctx, pbx, a, b)

	rang, cancelled := c.ringingOnly()
	dialCtx, hangup := context.WithCancel(ctx)
	go func() { _, _ = a.inviteServer(dialCtx, "112") }()
	<-rang
	time.Sleep(200 * time.Millisecond)
	hangup()
	<-cancelled
	time.Sleep(300 * time.Millisecond)
	if err := out.Unhold(ctx); err != nil {
		t.Fatalf("unhold: %v", err)
	}
	pa.mute(false)
	mustTalk(t, "resumed call", pa, toneA, pb, toneB)
	select {
	case <-rang: // the transfer attempt, which must be given up again
		select {
		case <-cancelled:
		case <-time.After(4 * time.Second):
			t.Fatal("target keeps ringing after the call was resumed")
		}
	case <-time.After(time.Second):
	}
	mustTalk(t, "resumed call stays", pa, toneA, pb, toneB)
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// Going on-hook while talking to the consulted party joins the other two.
func TestREQ_XFER_OnHookDuringConsultation(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]
	out, in, pa, pb := heldCall(t, ctx, pbx, a, b)

	cCh := c.answering()
	consult, err := a.inviteServer(ctx, "112")
	if err != nil {
		t.Fatalf("consult: %v", err)
	}
	cLeg := awaitLeg(t, cCh, "112")
	pc := startProbe(ctx, t, "112", cLeg, toneC)
	pa.stop()
	_ = out.Hangup(ctx)
	mustEnd(t, consult, 4*time.Second, "consultation leg")
	mustTalk(t, "on-hook during consultation", pb, toneB, pc, toneC)
	_ = in.Hangup(ctx)
	mustEnd(t, cLeg, 3*time.Second, "REQ-CALL-4 after transfer")
	noCallsLeft(t, pbx)
}

// The transfer key of a phone with two calls sends REFER with Replaces.
func TestREQ_XFER_AttendedReferWithReplaces(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]
	out, in, pa, pb := heldCall(t, ctx, pbx, a, b)

	cCh := c.answering()
	consult, err := a.inviteServer(ctx, "112")
	if err != nil {
		t.Fatalf("consult: %v", err)
	}
	cLeg := awaitLeg(t, cCh, "112")
	pc := startProbe(ctx, t, "112", cLeg, toneC)

	toTag, _ := consult.InviteResponse.To().Params.Get("tag")
	fromTag, _ := consult.InviteRequest.From().Params.Get("tag")
	referTo := a.uri("112")
	referTo.Headers = sip.NewParams()
	referTo.Headers.Add("Replaces", url.QueryEscape(consult.InviteRequest.CallID().Value()+";to-tag="+toTag+";from-tag="+fromTag))
	notify := referNotify(t, ctx, out, referTo)
	if code := finalNotify(t, notify, 6*time.Second); code != 200 {
		t.Fatalf("attended transfer NOTIFY = %d", code)
	}
	pa.stop()
	mustEnd(t, consult, 4*time.Second, "consultation leg")
	mustEnd(t, out, 4*time.Second, "transferor leg")
	mustTalk(t, "attended transfer", pb, toneB, pc, toneC)
	mustStayUp(t, cLeg, 500*time.Millisecond, "target rung only once")
	if n := len(cCh); n != 0 {
		t.Fatalf("target was called %d more times", n)
	}
	_ = in.Hangup(ctx)
	mustEnd(t, cLeg, 3*time.Second, "REQ-CALL-4 after transfer")
	noCallsLeft(t, pbx)
}
