package pbx

import (
	"context"
	"testing"

	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/router"
)

// REQ-XFER-1: attended transfer (*code) arms TransferReady and MOH for the other party.
// REQ-XFER-2: blind transfer (REFER / hangup after dial) bridges held party to target.

func TestREQ_XFER_AttendedTransferArmsReady(t *testing.T) {
	srv, _, _ := newTestServerLight(t)
	ac := &call.ActiveCall{
		CallerExt: "101", CalleeExt: "102",
		In: testInviteDialog("active-1", "101", "102"),
	}
	srv.registry.Register(ac)
	if !srv.registry.SetTransferReady("101") {
		t.Fatal("REQ-XFER-1: transfer must arm TransferReady")
	}
	if !ac.TransferReady {
		t.Fatal("REQ-XFER-1: active call must be transfer-ready")
	}
}

func TestREQ_XFER_ConsultLegLinkedWhileOnHold(t *testing.T) {
	srv, _, _ := newTestServerLight(t)
	ac := &call.ActiveCall{
		CallerExt:  "101",
		CalleeExt:  "102",
		HoldActive: true,
		In:         testInviteDialog("main", "101", "102"),
	}
	srv.registry.Register(ac)
	consult := testInviteDialog("consult", "101", "103")
	srv.registry.SetConsult("101", consult)
	if ac.ConsultIn != consult {
		t.Fatal("REQ-XFER-1: consult leg must link while holder dials third extension")
	}
}

// REQ-XFER-2/3: a transfer target must be vetted before it is rung. What happens to
// the audio is covered by the integration tests.
func TestREQ_XFER_TargetChecks(t *testing.T) {
	srv, st, md := newTestServerLight(t)
	_ = st.CreateHuntGroup("G", "501", "simultaneous", 5)
	g, _ := st.GetHuntGroupByNumber("501")
	_ = st.SetHuntMembers(g.ID, []string{"103"})
	for _, c := range []struct {
		number string
		code   int
	}{
		{"199", sip.StatusNotFound},               // no such extension
		{"103", sip.StatusTemporarilyUnavailable}, // do not disturb
		{"101", sip.StatusBusyHere},               // the held party itself
		{"501", sip.StatusTemporarilyUnavailable}, // nobody in the group can answer
		{"502", sip.StatusNotFound},
		{"600", sip.StatusNotFound}, // not a two-party target
	} {
		route := router.RouteDial(c.number, srv.codes())
		_, _, err := srv.dialNumber(context.Background(), route, c.number, "101", nil)
		if err == nil {
			t.Fatalf("%s: dialled", c.number)
		}
		if code, _ := statusOf(err); code != c.code {
			t.Errorf("%s: status %d, want %d", c.number, code, c.code)
		}
	}
	if md.total() != 0 {
		t.Fatalf("refused targets were rung: %v", md.invites)
	}
}

func TestREQ_XFER_ReplacesCallID(t *testing.T) {
	for in, want := range map[string]string{
		"<sip:112@pbx?Replaces=abc%40host%3Bto-tag%3D1%3Bfrom-tag%3D2>": "abc@host",
		"<sip:112@pbx>": "",
	} {
		var uri sip.Uri
		params := sip.NewParams()
		if _, err := sip.ParseAddressValue(in, &uri, &params); err != nil {
			t.Fatal(err)
		}
		if got := replacesCallID(uri); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
