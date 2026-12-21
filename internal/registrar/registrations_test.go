package registrar

import (
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

func TestRegistrationsKeepSinceAcrossRefresh(t *testing.T) {
	r := New("lab.local", config.ServerConfig{}, map[string]*config.Extension{"110": {Extension: "110", Enabled: true}}, nil)
	contact := sip.ContactHeader{Address: sip.Uri{User: "110", Host: "192.168.1.20", Port: 5062}, Params: sip.NewParams()}
	contact.Params.Add("transport", "tcp")
	b := Binding{Contact: contact, Expires: time.Now().Add(time.Minute), granted: time.Minute, source: "192.168.1.20:5062", userAgent: "Desk phone 1.0"}
	r.addBinding("110", b.source, b)
	first := r.Registrations()
	if len(first) != 1 {
		t.Fatalf("registrations = %+v", first)
	}
	reg := first[0]
	if reg.Extension != "110" || reg.Contact != "192.168.1.20:5062" || reg.Transport != "TCP" ||
		reg.Source != "192.168.1.20:5062" || reg.UserAgent != "Desk phone 1.0" || reg.Since.IsZero() {
		t.Fatalf("registration = %+v", reg)
	}
	time.Sleep(5 * time.Millisecond)
	b.Expires = time.Now().Add(2 * time.Minute)
	r.addBinding("110", b.source, b) // the phone refreshes
	again := r.Registrations()
	if len(again) != 1 || !again[0].Since.Equal(reg.Since) || !again[0].Expires.After(reg.Expires) {
		t.Fatalf("after refresh = %+v (first %+v)", again, reg)
	}

	// Expired bindings are not listed.
	r.mu.Lock()
	r.bindings["110"][0].Expires = time.Now().Add(-time.Second)
	r.mu.Unlock()
	if left := r.Registrations(); len(left) != 0 {
		t.Fatalf("expired binding listed: %+v", left)
	}
}
