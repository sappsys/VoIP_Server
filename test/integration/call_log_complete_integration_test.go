//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago"

	"github.com/sappsys/VoIP_Server/internal/store"
)

// A provider that rings several destinations of one number can deliver the same
// call twice, from two servers with two Call-IDs. The phone must ring once and
// the call log must show one call.
func TestTrunkCallDeliveredTwiceRingsOnce(t *testing.T) {
	pbx, carrier := trunkPBX(t, &store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rang, _ := phones(t, pbx, "110")[0].ringingOnly()

	type result struct {
		d   *diago.DialogClientSession
		err error
	}
	first, second := make(chan result, 1), make(chan result, 1)
	callCtx, hangUp := context.WithCancel(ctx)
	defer hangUp()
	go func() {
		d, err := carrier.invite(callCtx, "0201234567", nil)
		first <- result{d, err}
	}()
	go func() {
		d, _, err := carrier.serverDg.Invite(callCtx, carrier.uri("0201234567"), diago.InviteOptions{})
		second <- result{d, err}
	}()

	var refused result
	select {
	case refused = <-first:
	case refused = <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("neither copy of the call was refused")
	}
	if code := inviteStatus(refused.err); code != 482 {
		t.Fatalf("second copy got %d (%v), want 482", code, refused.err)
	}
	select {
	case <-rang:
	case <-time.After(5 * time.Second):
		t.Fatal("110 did not ring")
	}
	select {
	case <-rang:
		t.Fatal("110 rang twice for one call")
	case <-time.After(time.Second):
	}
	hangUp()
	noCallsLeft(t, pbx)
	log, _ := pbx.Store.ListCallLog(10)
	if len(log) != 1 || log[0].Direction != "inbound-trunk" {
		t.Fatalf("call log = %+v, want one inbound call", log)
	}

	// A later call from the same number is a new call.
	time.Sleep(1100 * time.Millisecond)
	rang, _ = phones(t, pbx, "110")[0].ringingOnly()
	again, stop := context.WithCancel(ctx)
	go func() { _, _ = carrier.invite(again, "0201234567", nil) }()
	select {
	case <-rang:
	case <-time.After(5 * time.Second):
		t.Fatal("a call a second later was refused as a copy")
	}
	stop()
	noCallsLeft(t, pbx)
}

// Every call the PBX receives is in the call log, also those that reach nobody.
func TestCallLogHasCallsThatReachNobody(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), BusySeconds: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := phones(t, pbx, "111")[0]
	for _, dial := range []string{"4567", "111"} {
		if d, err := p.invite(ctx, dial, nil); err == nil {
			select {
			case <-d.Context().Done():
			case <-time.After(15 * time.Second):
				t.Fatalf("call to %s did not end", dial)
			}
		}
	}
	noCallsLeft(t, pbx)
	want := map[string]string{"4567": store.ResultWrongNumber, "111": store.ResultBusy}
	if !waitFor(5*time.Second, func() bool {
		log, _ := pbx.Store.ListCallLog(10)
		got := 0
		for _, e := range log {
			if e.Caller == "111" && e.Direction == "internal" && want[e.Callee] == e.Result {
				got++
			}
		}
		return got == len(want) && len(log) == len(want)
	}) {
		log, _ := pbx.Store.ListCallLog(10)
		t.Fatalf("call log = %+v, want %v", log, want)
	}
}
