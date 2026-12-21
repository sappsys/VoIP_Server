package guard

import (
	"fmt"
	"testing"
	"time"
)

func newTestGuard(never ...string) (*Guard, *time.Time) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	g := New(Limits{Failures: 3, Window: 10 * time.Minute, Block: time.Hour, Never: never})
	g.now = func() time.Time { return now }
	return g, &now
}

func TestBlocksAfterRepeatedFailures(t *testing.T) {
	g, now := newTestGuard()
	notified := 0
	g.OnBlock = func(b Block) { notified++ }
	for range 2 {
		g.Fail(Phone, "203.0.113.9:5060", "101")
	}
	if _, ok := g.Blocked(Phone, "203.0.113.9:7777"); ok {
		t.Fatal("blocked too early")
	}
	g.Fail(Phone, "203.0.113.9:6000", "102")
	if _, ok := g.Blocked(Phone, "203.0.113.9"); !ok {
		t.Fatal("not blocked")
	}
	if _, ok := g.Blocked(Web, "203.0.113.9"); ok {
		t.Error("a failing phone must not block the web UI")
	}
	if _, ok := g.Blocked(Phone, "203.0.113.10"); ok {
		t.Error("another address is blocked")
	}
	g.Fail(Phone, "203.0.113.9:6000", "103")
	if l := g.List(); len(l) != 1 || l[0].Tries != 4 || l[0].Last != "103" || notified != 1 {
		t.Errorf("list %+v, notified %d", l, notified)
	}
	*now = now.Add(time.Hour)
	if _, ok := g.Blocked(Phone, "203.0.113.9"); ok || len(g.List()) != 0 {
		t.Error("still blocked after the time is up")
	}
}

func TestOldFailuresDoNotCount(t *testing.T) {
	g, now := newTestGuard()
	for range 6 {
		g.Fail(Web, "203.0.113.9:1", "admin")
		*now = now.Add(6 * time.Minute)
	}
	if _, ok := g.Blocked(Web, "203.0.113.9"); ok {
		t.Error("blocked for failures that are too far apart")
	}
}

func TestExemptForgetAndOff(t *testing.T) {
	g, _ := newTestGuard("192.168.0.0/16", "203.0.113.1")
	for range 5 {
		g.Fail(Web, "192.168.1.5:1", "admin")
		g.Fail(Web, "203.0.113.1:1", "admin")
		g.Fail(Web, "[2001:db8::1]:1", "admin")
	}
	if l := g.List(); len(l) != 1 || l[0].Addr != "2001:db8::1" {
		t.Errorf("list %+v", l)
	}
	g.Forget(Web, "[2001:db8::1]:99")
	if _, ok := g.Blocked(Web, "2001:db8::1"); ok {
		t.Error("still blocked after being released")
	}
	g.SetLimits(Limits{})
	for range 50 {
		g.Fail(Web, "203.0.113.50", "admin")
	}
	if _, ok := g.Blocked(Web, "203.0.113.50"); ok {
		t.Error("blocked although switched off")
	}
	var none *Guard
	none.Fail(Web, "x", "y")
	if _, ok := none.Blocked(Web, "x"); ok {
		t.Error("nil guard blocks")
	}
}

func TestMemoryIsBounded(t *testing.T) {
	g, _ := newTestGuard()
	for i := range maxAddrs + 500 {
		g.Fail(Phone, fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255), "x")
	}
	if len(g.byKey) > maxAddrs {
		t.Errorf("%d addresses kept", len(g.byKey))
	}
}
