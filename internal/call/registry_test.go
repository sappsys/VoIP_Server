package call

import "testing"

func TestRegistryRegisterFind(t *testing.T) {
	r := NewRegistry()
	in := testServerDialog("dlg-1")
	ac := &ActiveCall{CallerExt: "101", CalleeExt: "102", In: in}
	r.Register(ac)

	if got := r.ByExtension("101"); got != ac {
		t.Fatal("expected caller lookup")
	}
	if got := r.FindByExtension("102"); got != ac {
		t.Fatal("expected callee lookup")
	}
	if got := r.ByDialog("dlg-1"); got != ac {
		t.Fatal("expected dialog lookup")
	}

	r.Unregister("dlg-1")
	if r.ByExtension("101") != nil || r.FindByExtension("102") != nil {
		t.Fatal("expected unregister to clear indexes")
	}
}

func TestRegistrySetTransferReady(t *testing.T) {
	r := NewRegistry()
	ac := &ActiveCall{CallerExt: "101", CalleeExt: "102", In: testServerDialog("d1")}
	r.Register(ac)

	if !r.SetTransferReady("102") {
		t.Fatal("callee should find active call")
	}
	if !ac.TransferReady {
		t.Fatal("transfer flag not set")
	}
	if r.SetTransferReady("999") {
		t.Fatal("unknown ext should fail")
	}
}

func TestRegistryFindForFeaturePrefersHeldCall(t *testing.T) {
	r := NewRegistry()
	held := &ActiveCall{CallerExt: "101", CalleeExt: "102", In: testServerDialog("d1"), HoldActive: true, HolderExt: "101"}
	consult := &ActiveCall{CallerExt: "101", CalleeExt: "103", In: testServerDialog("d2")}
	r.Register(held)
	r.Register(consult)
	if r.FindForFeature("101") != held {
		t.Fatal("star code must apply to the call the phone has put on hold")
	}
	if r.FindByExtension("101") != consult {
		t.Fatal("latest call expected")
	}
	r.Remove(held)
	if r.FindForFeature("101") != consult {
		t.Fatal("without a held call the current one is meant")
	}
}

func TestHandoffExclusive(t *testing.T) {
	ac := &ActiveCall{CallerExt: "101", CalleeExt: "102"}
	h, ok := ac.TakeOver()
	if !ok {
		t.Fatal("first take-over refused")
	}
	if _, ok := ac.TakeOver(); ok {
		t.Fatal("two owners at once")
	}
	h.Return()
	h, ok = ac.TakeOver()
	if !ok {
		t.Fatal("returned call cannot be taken over again")
	}
	h.Finish()
	if _, ok := ac.TakeOver(); ok {
		t.Fatal("finished call taken over")
	}
}
