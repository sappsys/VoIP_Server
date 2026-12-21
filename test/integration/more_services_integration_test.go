//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

// A group nobody answers: the phones stop ringing and the caller gets busy tone.
func TestREQ_PBX_HuntGroupNoAnswer(t *testing.T) {
	for strategy, rounds := range map[string]int{"simultaneous": 1, "sequential": 2} {
		t.Run(strategy, func(t *testing.T) {
			pbx := startPBX(t, pbxOptions{
				Extensions:  threeExts(),
				BusySeconds: 1,
				Hunts:       []huntSpec{{Number: "500", Strategy: strategy, RingSecs: 2, Members: []string{"110", "112"}}},
			})
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			p := phones(t, pbx, "111", "110", "112")
			rang1, stop1 := p[1].ringingOnly()
			rang2, stop2 := p[2].ringingOnly()
			start := time.Now()
			out, err := p[0].invite(ctx, "500", nil)
			if err == nil {
				_ = out.Ack(ctx)
				mustEnd(t, out, 15*time.Second, "caller after busy tone")
			}
			for i, ch := range []<-chan struct{}{rang1, rang2, stop1, stop2} {
				select {
				case <-ch:
				case <-time.After(3 * time.Second):
					t.Fatalf("phone event %d missing (0,1 = rang, 2,3 = stopped)", i)
				}
			}
			if d := time.Since(start); d < time.Duration(rounds)*2*time.Second {
				t.Errorf("gave up after %v", d)
			}
			noCallsLeft(t, pbx)
		})
	}
}

// subscribe watches ext and returns the bodies of the NOTIFYs.
func subscribe(t *testing.T, ctx context.Context, port int, ep *sipEndpoint, ext, callID string) {
	t.Helper()
	req := sip.NewRequest(sip.SUBSCRIBE, sip.Uri{User: ext, Host: "127.0.0.1", Port: port})
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{User: "101", Host: "127.0.0.1"}, Params: sip.NewParams()})
	req.From().Params.Add("tag", "watch")
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{User: ext, Host: "127.0.0.1", Port: port}})
	req.AppendHeader(sip.NewHeader("Call-ID", callID))
	req.AppendHeader(sip.NewHeader("Event", "presence"))
	req.AppendHeader(sip.NewHeader("Expires", "600"))
	req.AppendHeader(&sip.ContactHeader{Address: sip.Uri{User: "101", Host: "127.0.0.1"}})
	req.SetDestination(fmt.Sprintf("127.0.0.1:%d", port))
	res, err := ep.client.Do(ctx, req)
	if err != nil || res.StatusCode != sip.StatusOK {
		t.Fatalf("subscribe: %v %v", res, err)
	}
}

// REQ-PBX-3: watchers see a phone go busy and free again.
func TestREQ_PBX_PresenceFollowsCall(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: map[string]string{"101": "testpass", "110": "testpass", "111": "testpass"}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var mu sync.Mutex
	var last string
	ep := newSIPEndpoint(t, pbx.Port, "101", "testpass", func(req *sip.Request, tx sip.ServerTransaction) {
		if req.Method == sip.NOTIFY {
			mu.Lock()
			last = string(req.Body())
			mu.Unlock()
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
		}
	})
	ep.h.register()
	p := phones(t, pbx, "110", "111")
	subscribe(t, ctx, pbx.Port, ep, "111", "presence-busy")
	state := func() string { mu.Lock(); defer mu.Unlock(); return last }
	if !waitFor(3*time.Second, func() bool { return strings.Contains(state(), "open") }) {
		t.Fatalf("idle state: %q", state())
	}
	idle := state()

	ch := p[1].answering()
	out, err := p[0].invite(ctx, "111", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = out.Ack(ctx)
	awaitLeg(t, ch, "111")
	if !waitFor(3*time.Second, func() bool { return state() != idle }) {
		t.Fatal("watcher is not told about the call")
	}
	_ = out.Hangup(ctx)
	if !waitFor(5*time.Second, func() bool { return state() == idle }) {
		t.Fatalf("state after the call: %q, want %q", state(), idle)
	}
}

// Settings changed by a reload work without a restart.
func TestReloadConfig(t *testing.T) {
	var cfg *config.Config
	pbx := startPBX(t, pbxOptions{
		Extensions: map[string]string{"110": "testpass", "111": "testpass"},
		Configure:  func(c *config.Config) { cfg = c },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := phones(t, pbx, "110", "111")

	next := *cfg
	next.Features.DNDActivate = "*55"
	pbx.Srv.ReloadConfig(&next)
	out, err := p[1].inviteServer(ctx, "*55")
	if err != nil {
		t.Fatalf("new star code: %v", err)
	}
	_ = out.Hangup(ctx)
	if !waitFor(3*time.Second, func() bool {
		for _, e := range pbx.Srv.Status().Extensions {
			if e.Extension == "111" {
				return e.DND
			}
		}
		return false
	}) {
		t.Fatal("new star code had no effect")
	}

	// An extension added while running can register and be called.
	exts := map[string]*config.Extension{
		"110": {Extension: "110", Password: "testpass", Enabled: true},
		"112": {Extension: "112", Password: "testpass", Enabled: true},
	}
	pbx.Srv.ReloadExtensions(exts)
	c := phones(t, pbx, "112")[0]
	ch := c.answering()
	out, err = p[0].invite(ctx, "112", nil)
	if err != nil {
		t.Fatalf("call to the new extension: %v", err)
	}
	_ = out.Ack(ctx)
	awaitLeg(t, ch, "112")
	_ = out.Hangup(ctx)
}

// REQ-PBX-4: a slot that is in use is not overwritten; the second call goes on.
func TestREQ_PBX_ParkSlotOccupied(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]

	_, first, pa, _ := callUp(t, ctx, a, toneA, b, toneB)
	if _, err := a.inviteServer(ctx, "*85"); err != nil {
		t.Fatalf("park: %v", err)
	}
	pa.stop()
	if !waitFor(3*time.Second, func() bool { return len(pbx.Srv.Status().ParkedSlots) == 1 }) {
		t.Fatal("not parked")
	}

	out2, second, pa2, pc := callUp(t, ctx, a, toneA, c, toneC)
	if out, err := a.inviteServer(ctx, "*85"); err == nil {
		defer out.Close()
	}
	mustStayUp(t, first, time.Second, "first parked call")
	mustStayUp(t, second, time.Second, "second call")
	mustTalk(t, "second call", pa2, toneA, pc, toneC)
	_ = out2.Hangup(ctx)
	_ = first.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// G.723 has no encoder here, but two phones that share it can talk.
func TestG723PassThrough(t *testing.T) {
	g723 := media.Codec{PayloadType: 4, SampleRate: 8000, SampleDur: 30 * time.Millisecond, NumChannels: 1, Name: "G723"}
	pbx := startPBX(t, pbxOptions{Extensions: map[string]string{"110": "testpass", "111": "testpass"}})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a, b := newHandset(t, pbx.Port, "110", "testpass", g723), newHandset(t, pbx.Port, "111", "testpass", g723)
	a.register()
	b.register()
	ch := b.answering()
	out, _, err := a.clientDg.Invite(ctx, a.uri("111"), diago.InviteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Ack(ctx); err != nil {
		t.Fatal(err)
	}
	in := awaitLeg(t, ch, "111")
	mustStayUp(t, out, time.Second, "G.723 call")

	w, err := out.Media().AudioWriter()
	if err != nil {
		t.Fatal(err)
	}
	r, err := in.Media().AudioReader()
	if err != nil {
		t.Fatal(err)
	}
	frame := []byte("G.723 frame of 24 bytes!")
	go func() {
		for ctx.Err() == nil && out.Context().Err() == nil {
			_, _ = w.Write(frame)
		}
	}()
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 1500)
		n, _ := r.Read(buf)
		got <- string(buf[:n])
	}()
	select {
	case s := <-got:
		if s != string(frame) {
			t.Errorf("got %q", s)
		}
	case <-time.After(3 * time.Second):
		t.Error("no audio")
	}
	_ = out.Hangup(ctx)
}
