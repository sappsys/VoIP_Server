package trunk

import (
	"context"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
)

// The PBX names itself to the provider, and on stopping removes its own
// registration, and only its own: a binding left behind rings it a second time.
func TestRegistrationIsNamedAndRemovedOnStop(t *testing.T) {
	h, tr, p, _ := twoServers(t)
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	dg := diago.NewDiago(ua, diago.WithTransport(diago.Transport{Transport: "udp", BindHost: "127.0.0.1", BindPort: 0}))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.registerSession(ctx, dg, tr) }()
	for h.Status()[0].State != StateRegistered && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if h.Status()[0].State != StateRegistered {
		t.Fatalf("not registered: %+v", h.Status()[0])
	}
	before := len(p[0].registers())

	h.Unregister(3 * time.Second)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("registration ended with %v, want nil so it is not renewed", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("registration still running after Unregister")
	}
	regs := p[0].registers()
	if len(regs) <= before {
		t.Fatal("no REGISTER sent on stopping")
	}
	for i, r := range regs {
		if ua := r.GetHeader("User-Agent"); ua == nil || ua.Value() != RegisterUserAgent {
			t.Errorf("REGISTER %d: User-Agent %v, want %q", i, ua, RegisterUserAgent)
		}
	}
	last := regs[len(regs)-1]
	if e := last.GetHeader("Expires"); e == nil || e.Value() != "0" {
		t.Errorf("last REGISTER Expires = %v, want 0", e)
	}
	if c := last.Contact(); c == nil || c.Address.Wildcard || c.Address.Host == "" {
		t.Errorf("last REGISTER Contact = %v, want our own contact, not *", c)
	}
	if n := len(last.GetHeaders("Expires")); n != 1 {
		t.Errorf("last REGISTER has %d Expires headers", n)
	}
	if last.CallID().Value() != regs[0].CallID().Value() {
		t.Error("unregister used another Call-ID than the registration")
	}
	if !h.isLeaving() {
		t.Error("handler would register again")
	}
}
