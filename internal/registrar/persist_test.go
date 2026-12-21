package registrar

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// REQ-PBX-1: a phone that registers once an hour can be called right after a restart.
func TestRegistrationsSurviveRestart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "pbx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	before := testRegistrar(testBinding("10.0.0.1", "10.0.0.1:5060", 0), testBinding("10.0.0.2", "10.0.0.2:5062", 0))
	var uri sip.Uri
	if err := sip.ParseUri("sip:101@10.0.0.2:5062;rinstance=18ab;transport=UDP", &uri); err != nil {
		t.Fatal(err)
	}
	before.bindings["101"][1].Contact.Address = uri
	expired := testBinding("10.0.0.3", "", 0)
	expired.Expires = time.Now().Add(-time.Second)
	before.bindings["103"] = []Binding{expired}
	before.bindings["102"] = []Binding{testBinding("10.0.0.4", "", 0)} // disabled
	before.store = st
	before.save()

	after := testRegistrar()
	after.SetStore(st)
	got, dest, _, ok := after.DialTarget("101")
	if !ok || got.String() != uri.String() || dest != "10.0.0.2:5062" {
		t.Fatalf("dial target %s %s %v, want %s", got.String(), dest, ok, uri.String())
	}
	if len(after.bindings["101"]) != 2 || !after.Trusted("101", "10.0.0.2:40000") {
		t.Error("bindings or source not restored")
	}
	if after.IsRegistered("102") || after.IsRegistered("103") {
		t.Error("disabled or expired registration restored")
	}

	after.bindings = map[string][]Binding{}
	after.save()
	if list, err := st.LoadRegistrations(); err != nil || len(list) != 0 {
		t.Errorf("removed registrations still stored: %v %v", list, err)
	}
}

// Shutdown closes the store right after the server. Work a REGISTER started
// (delivering stored messages, saving bindings) must be finished by then.
func TestCloseWaitsForRegisterWork(t *testing.T) {
	r := testRegistrar(testBinding("10.0.0.1", "10.0.0.1:5060", 0))
	var done atomic.Bool
	if !r.beginBackground() {
		t.Fatal("registrar refused work before Close")
	}
	go func() {
		defer r.bg.Done()
		time.Sleep(100 * time.Millisecond)
		done.Store(true)
	}()
	r.Close()
	if !done.Load() {
		t.Fatal("Close returned while REGISTER work was running")
	}
	if r.beginBackground() {
		t.Error("registrar took work after Close")
	}
}
