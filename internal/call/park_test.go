package call

import "testing"

func TestParkLotRetrieve(t *testing.T) {
	lot := NewParkLot()
	pc := &ParkedCall{Slot: "101", HeldExt: "102"}
	if err := lot.Park(pc); err != nil || !lot.Has("101") {
		t.Fatalf("park: %v", err)
	}
	if got := lot.Retrieve("101"); got != pc || lot.Has("101") {
		t.Fatal("retrieve should return the call and empty the slot")
	}
	if lot.Retrieve("101") != nil {
		t.Fatal("second retrieve should be nil")
	}
}

// Parking into a used slot must not cut off the caller who is waiting there.
func TestParkLotRefusesOccupiedSlot(t *testing.T) {
	lot := NewParkLot()
	first := &ParkedCall{Slot: "101"}
	if err := lot.Park(first); err != nil {
		t.Fatal(err)
	}
	if err := lot.Park(&ParkedCall{Slot: "101"}); err == nil {
		t.Fatal("occupied slot was overwritten")
	}
	if lot.Retrieve("101") != first {
		t.Fatal("first parked call lost")
	}
}

func TestParkLotReleaseRunsOnEndOnce(t *testing.T) {
	lot := NewParkLot()
	n := 0
	pc := &ParkedCall{Slot: "101", onEnd: func() { n++ }}
	_ = lot.Park(pc)
	lot.ReleaseAll()
	pc.Release()
	if n != 1 || len(lot.Slots()) != 0 {
		t.Fatalf("onEnd ran %d times, slots %v", n, lot.Slots())
	}
}
