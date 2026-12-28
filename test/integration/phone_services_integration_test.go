//go:build integration

package integration_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/hours"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/trunk"
)

// writeSine writes a WAV file with a tone the probes can recognise.
func writeSine(t *testing.T, path string, freq, seconds float64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	n := int(8000 * seconds)
	b := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(36+2*n))...)
	b = append(b, "WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00"...)
	b = binary.LittleEndian.AppendUint32(b, 8000)
	b = binary.LittleEndian.AppendUint32(b, 16000)
	b = append(b, "\x02\x00\x10\x00data"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(2*n))
	for i := range n {
		b = binary.LittleEndian.AppendUint16(b, uint16(int16(9000*math.Sin(2*math.Pi*freq*float64(i)/8000))))
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// wavLevel returns how strong a tone is in a recorded WAV file, and its length.
func wavLevel(t *testing.T, path string, freq float64) (level float64, length time.Duration) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || len(b) < 44 {
		t.Fatalf("recording %s: %d bytes, %v", path, len(b), err)
	}
	if got := int(binary.LittleEndian.Uint32(b[40:])); got != len(b)-44 {
		t.Fatalf("WAV header says %d bytes, file has %d", got, len(b)-44)
	}
	pcm := b[44:]
	n := len(pcm) / 2
	best := 0.0
	const win = 1600
	for at := 0; at+win <= n; at += win {
		var re, im float64
		for i := range win {
			v := float64(int16(binary.LittleEndian.Uint16(pcm[2*(at+i):])))
			p := 2 * math.Pi * freq * float64(i) / 8000
			re, im = re+v*math.Cos(p), im+v*math.Sin(p)
		}
		best = max(best, 2*math.Hypot(re, im)/win)
	}
	return best, time.Duration(n) * time.Second / 8000
}

// soundsWith makes a sounds directory. Prompts that are not in it are skipped, which
// keeps the tests short.
func soundsWith(t *testing.T, tones map[string]float64) string {
	t.Helper()
	dir := t.TempDir()
	writeSine(t, filepath.Join(dir, "beep.wav"), 440, 0.5)
	for name, f := range tones {
		writeSine(t, filepath.Join(dir, name), f, 1.5)
	}
	return dir
}

func voicemailFor(exts ...string) func(string, *config.Extension) {
	return func(ext string, e *config.Extension) {
		for _, v := range exts {
			e.Voicemail = e.Voicemail || v == ext
		}
	}
}

func lastCall(t *testing.T, pbx *testPBX, want string) {
	t.Helper()
	var got []store.CallLogEntry
	if !waitFor(3*time.Second, func() bool {
		got, _ = pbx.Store.ListCallLog(10)
		for _, e := range got {
			if e.Result == want {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("call log has no call with result %q: %+v", want, got)
	}
}

// REQ-VM: an unanswered call leaves a message, the phone's light goes on, the owner
// listens to it and deletes it, and the light goes off.
func TestREQ_VM_LeaveListenDelete(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), RingSecs: 1, ExtSetup: voicemailFor("110"), SoundsDir: soundsWith(t, nil)})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	a, b := phones(t, pbx, "111")[0], newHandset(t, pbx.Port, "110", "testpass")
	lights := make(chan string, 8)
	b.sipServer.OnNotify(func(req *sip.Request, tx sip.ServerTransaction) {
		if h := req.GetHeader("Event"); h != nil && h.Value() == "message-summary" {
			lights <- string(req.Body())
		}
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	})
	light := func(want string) {
		t.Helper()
		for {
			select {
			case got := <-lights:
				if strings.Contains(got, want) {
					return
				}
			case <-time.After(4 * time.Second):
				t.Fatalf("no message light update with %q", want)
			}
		}
	}
	b.ringingOnly()
	b.register()

	out, err := a.invite(ctx, "110", nil)
	if err != nil {
		t.Fatalf("voicemail did not answer: %v", err)
	}
	pa := startProbe(ctx, t, "111", out, toneA)
	pa.mustHear(t, 440, "beep")
	time.Sleep(2500 * time.Millisecond)
	_ = out.Hangup(ctx)
	light("Voice-Message: 1/0")
	list, _ := pbx.Store.ListVoicemail("110")
	if len(list) != 1 || list[0].Caller != "111" || list[0].Heard || list[0].Seconds < 2 || list[0].Seconds > 4 {
		t.Fatalf("messages = %+v", list)
	}
	file := filepath.Join(pbx.Dir, "voicemail", "110", list[0].File)
	if level, length := wavLevel(t, file, toneA); level < audibleLevel || length < 2*time.Second {
		t.Fatalf("recorded message: tone level %.0f, length %s", level, length)
	}
	lastCall(t, pbx, store.ResultVoicemail)
	noCallsLeft(t, pbx)

	box, err := b.invite(ctx, "*70", nil)
	if err != nil {
		t.Fatalf("*70: %v", err)
	}
	pb := startProbe(ctx, t, "110", box, toneB)
	pb.mustHear(t, toneA, "message played back")
	light("Voice-Message: 0/1")
	pb.stop()
	if err := sendDTMF(box, "7"); err != nil {
		t.Fatal(err)
	}
	light("Voice-Message: 0/0")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("recording of a deleted message is still there: %v", err)
	}
	_ = box.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// REQ-VM: another phone needs the PIN, and gets nowhere without it.
func TestREQ_VM_PINFromAnotherPhone(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), SoundsDir: soundsWith(t, map[string]float64{"vm-youhave.wav": toneC, "vm-incorrect.wav": toneD, "access-denied.wav": toneB}),
		ExtSetup: func(ext string, e *config.Extension) {
			e.Voicemail = ext != "112"
			if ext == "110" {
				e.VoicemailPIN = "2468"
			}
		}})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	a := phones(t, pbx, "112")[0]
	out, err := a.invite(ctx, "*70110", nil)
	if err != nil {
		t.Fatal(err)
	}
	pa := startProbe(ctx, t, "112", out, toneA)
	pa.pauseWriting()
	time.Sleep(700 * time.Millisecond)
	_ = sendDTMF(out, "1111#")
	pa.mustHear(t, toneD, "wrong PIN")
	time.Sleep(1500 * time.Millisecond)
	_ = sendDTMF(out, "2468#")
	pa.mustHear(t, toneC, "mailbox opened")
	_ = out.Hangup(ctx)

	out2, err := a.invite(ctx, "*70111", nil) // 111 has no PIN: only its own phone may
	if err != nil {
		t.Fatal(err)
	}
	startProbe(ctx, t, "112", out2, toneA).mustHear(t, toneB, "access denied")
	_ = out2.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// watchLight collects the message light updates of a phone, before it registers.
func watchLight(t *testing.T, h *handset) func(want string) {
	t.Helper()
	lights := make(chan string, 16)
	h.sipServer.OnNotify(func(req *sip.Request, tx sip.ServerTransaction) {
		if hd := req.GetHeader("Event"); hd != nil && hd.Value() == "message-summary" {
			lights <- string(req.Body())
		}
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	})
	return func(want string) {
		t.Helper()
		for {
			select {
			case got := <-lights:
				if strings.Contains(got, want) {
					return
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no message light update with %q", want)
			}
		}
	}
}

// groupMailboxPBX has a trunk whose calls ring group 500 (110 and 112), which nobody
// answers. 110 has voicemail of its own, which must stay out of it.
func groupMailboxPBX(t *testing.T, pin, noAnswer string, sounds map[string]float64) (*testPBX, *handset) {
	t.Helper()
	port := freeUDPPort(t)
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), RingSecs: 2, BusySeconds: 1, ExtSetup: voicemailFor("110"), SoundsDir: soundsWith(t, sounds),
		Hunts: []huntSpec{{Number: "500", Strategy: "simultaneous", RingSecs: 1, Members: []string{"110", "112"}}},
		Configure: func(c *config.Config) {
			c.Trunks = []config.TrunkConfig{{ID: 1, Name: "Carrier", Prefix: "90", Server: net.JoinHostPort(trunkHost, strconv.Itoa(port)), Transport: "udp", Keepalive: "off", Enabled: true}}
		},
		Setup: func(st *store.Store, _ string) {
			g, err := st.GetHuntGroupByNumber("500")
			if err == nil {
				err = st.SetHuntVoicemail(g.ID, true, pin)
			}
			if err == nil {
				err = st.SetHuntNoAnswer(g.ID, noAnswer)
			}
			if err == nil {
				err = st.SaveTrunkRoute(store.TrunkRoute{TrunkID: 1, RouteType: "group", RouteTarget: "500"})
			}
			if err != nil {
				t.Fatal(err)
			}
		},
	})
	return pbx, newHandsetAt(t, trunkHost, port, pbx.Port, "07700900123", "")
}

// REQ-VM: a trunk call that nobody in a group answers leaves a message in the group's
// mailbox. All members see it, and any phone picks it up with *70 and the group.
func TestREQ_VM_HuntGroupMailbox(t *testing.T) {
	pbx, carrier := groupMailboxPBX(t, "", "", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	other := phones(t, pbx, "111")[0]
	b, c := newHandset(t, pbx.Port, "110", "testpass"), newHandset(t, pbx.Port, "112", "testpass")
	lightB, lightC := watchLight(t, b), watchLight(t, c)
	b.ringingOnly()
	c.ringingOnly()
	b.register()
	c.register()

	leave := func() {
		t.Helper()
		out, err := carrier.invite(ctx, "0123", nil)
		if err != nil {
			t.Fatalf("voicemail did not answer: %v", err)
		}
		startProbe(ctx, t, "caller", out, toneA).mustHear(t, 440, "beep")
		time.Sleep(2500 * time.Millisecond)
		_ = out.Hangup(ctx)
		lightB("Voice-Message: 1/0")
		lightC("Voice-Message: 1/0")
		noCallsLeft(t, pbx)
	}
	listen := func(h *handset, name, dial string) {
		t.Helper()
		box, err := h.invite(ctx, dial, nil)
		if err != nil {
			t.Fatalf("%s: %v", dial, err)
		}
		startProbe(ctx, t, name, box, toneB).mustHear(t, toneA, "message played to "+name)
		lightB("Voice-Message: 0/0")
		lightC("Voice-Message: 0/0")
		_ = box.Hangup(ctx)
		noCallsLeft(t, pbx)
	}
	leave()
	if own, _ := pbx.Store.ListVoicemail("110"); len(own) != 0 {
		t.Fatalf("message went to a member's own mailbox: %+v", own)
	}
	if list, _ := pbx.Store.ListVoicemail("500"); len(list) != 1 || list[0].Caller != "07700900123" {
		t.Fatalf("group messages = %+v", list)
	}
	listen(other, "111", "*70500") // not a member
	leave()
	listen(c, "112", "*70") // a member without a mailbox of its own: its message key works
}

// REQ-VM: with a PIN, a group's mailbox opens to its members and to those who know it.
// "If nobody answers" is tried first. Callers from outside always need a PIN.
func TestREQ_VM_HuntGroupPINAndOrder(t *testing.T) {
	sounds := map[string]float64{"vm-youhave.wav": toneC, "vm-password.wav": toneD, "vm-nobodyavail.wav": toneB, "access-denied.wav": toneD}
	pbx, _ := groupMailboxPBX(t, "2468", "111", sounds)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := phones(t, pbx, "110", "111")
	member, err := p[0].invite(ctx, "*70500", nil)
	if err != nil {
		t.Fatal(err)
	}
	startProbe(ctx, t, "110", member, toneA).mustHear(t, toneC, "member gets in")
	_ = member.Hangup(ctx)
	out, err := p[1].invite(ctx, "*70500", nil)
	if err != nil {
		t.Fatal(err)
	}
	pa := startProbe(ctx, t, "111", out, toneA)
	pa.pauseWriting()
	pa.mustHear(t, toneD, "asked for the PIN")
	_ = sendDTMF(out, "2468#")
	pa.mustHear(t, toneC, "opened with the PIN")
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)

	// 111 answers what the group did not.
	pbx2, carrier := groupMailboxPBX(t, "", "111", sounds)
	q := phones(t, pbx2, "110", "111")
	q[0].ringingOnly()
	ch := q[1].answering()
	in, err := carrier.invite(ctx, "0123", nil)
	if err != nil {
		t.Fatal(err)
	}
	awaitLeg(t, ch, "111 after the group")
	_ = in.Hangup(ctx)
	noCallsLeft(t, pbx2)

	// Nobody at all: the mailbox. It has no PIN, so * does not open it from outside.
	q[1].ringingOnly()
	in, err = carrier.invite(ctx, "0123", nil)
	if err != nil {
		t.Fatal(err)
	}
	pc := startProbe(ctx, t, "caller", in, toneA)
	pc.pauseWriting()
	pc.mustHear(t, toneB, "group greeting")
	_ = sendDTMF(in, "*")
	pc.mustHear(t, toneD, "access denied")
	_ = in.Hangup(ctx)
	noCallsLeft(t, pbx2)
}

// REQ-VM: a greeting recorded on the phone is what callers hear.
func TestREQ_VM_RecordGreeting(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), ExtSetup: voicemailFor("110"), SoundsDir: soundsWith(t, map[string]float64{"vm-rec-unv.wav": toneD})})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "110", "111")
	out, err := p[0].invite(ctx, "*70", nil)
	if err != nil {
		t.Fatal(err)
	}
	pa := startProbe(ctx, t, "110", out, toneC)
	pa.pauseWriting()
	time.Sleep(700 * time.Millisecond)
	_ = sendDTMF(out, "0")
	pa.mustHear(t, toneD, "asks for the greeting")
	pa.mustHear(t, 440, "beep")
	pa.mute(false)
	time.Sleep(3 * time.Second)
	_ = out.Hangup(ctx)
	greeting := filepath.Join(pbx.Dir, "voicemail", "110", "greeting.wav")
	if !waitFor(3*time.Second, func() bool { _, err := os.Stat(greeting); return err == nil }) {
		t.Fatal("greeting was not saved")
	}
	call, err := p[1].invite(ctx, "*71110", nil)
	if err != nil {
		t.Fatal(err)
	}
	startProbe(ctx, t, "111", call, toneA).mustHear(t, toneC, "own greeting")
	_ = call.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// REQ-FWD: forwarding set on the phone, for every condition.
func TestREQ_FWD_StarCodes(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), RingSecs: 1, SoundsDir: soundsWith(t, nil)})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b, c := p[0], p[1], p[2]
	dial := func(code string) {
		t.Helper()
		out, err := b.invite(ctx, code, nil)
		if err != nil {
			t.Fatalf("%s: %v", code, err)
		}
		mustEnd(t, out, 5*time.Second, code)
	}
	reaches112 := func(what string) {
		t.Helper()
		ch := c.answering()
		out, err := a.invite(ctx, "110", nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		leg := awaitLeg(t, ch, "112 ("+what+")")
		pa, pc := startProbe(ctx, t, "111", out, toneA), startProbe(ctx, t, "112", leg, toneC)
		mustTalk(t, what, pa, toneA, pc, toneC)
		_ = out.Hangup(ctx)
		mustEnd(t, leg, 3*time.Second, what)
		noCallsLeft(t, pbx)
	}

	b.answering() // would answer if it rang
	dial("*72112")
	reaches112("always")
	e, err := config.LoadExtensions(filepath.Join(pbx.Dir, "extensions"), 0)
	if err != nil || e["110"].ForwardAlways != "112" {
		t.Fatalf("forwarding not saved: %+v %v", e["110"], err)
	}
	dial("*73")
	dial("*74112")
	b.rejecting(sip.StatusBusyHere, "Busy Here")
	reaches112("busy")
	dial("*73")
	dial("*75112")
	b.ringingOnly()
	reaches112("no answer")

	dial("*72110") // itself: refused
	dial("*7290999")
	if e, _ = config.LoadExtensions(filepath.Join(pbx.Dir, "extensions"), 0); e["110"].ForwardAlways != "" {
		t.Fatalf("impossible forwarding accepted: %q", e["110"].ForwardAlways)
	}
	log, _ := pbx.Store.ListCallLog(50)
	found := false
	for _, l := range log {
		found = found || l.Callee == "112" && l.CallerName == "forwarded by 110"
	}
	if !found {
		t.Fatalf("forwarded call is not in the log: %+v", log)
	}
}

// REQ-FWD: offline forwarding, and two phones that forward to each other.
func TestREQ_FWD_OfflineAndCircles(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), BusySeconds: 1, ExtSetup: func(ext string, e *config.Extension) {
		switch ext {
		case "110":
			e.ForwardOffline = "112"
		case "112":
			e.ForwardBusy = "110"
		}
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "112")
	ch := p[1].answering()
	out, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatal(err)
	}
	leg := awaitLeg(t, ch, "112")
	_ = out.Hangup(ctx)
	mustEnd(t, leg, 3*time.Second, "forwarded call")
	noCallsLeft(t, pbx)

	p[1].rejecting(sip.StatusBusyHere, "Busy Here")
	if out, err := p[0].invite(ctx, "110", nil); err == nil {
		mustEnd(t, out, 8*time.Second, "call that goes in circles")
	}
	noCallsLeft(t, pbx)
}

// REQ-FWD: to a mobile over the trunk, showing the trunk's account.
func TestREQ_FWD_ToOutsideNumber(t *testing.T) {
	pbx, carrier := trunkPBX(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	set, err := p[1].invite(ctx, "*72905550000", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustEnd(t, set, 5*time.Second, "*72")
	ch := carrier.answering()
	out, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatal(err)
	}
	leg := awaitLeg(t, ch, "carrier")
	if leg.ToUser() != "5550000" {
		t.Fatalf("carrier was asked for %q", leg.ToUser())
	}
	pa, pc := startProbe(ctx, t, "111", out, toneA), startProbe(ctx, t, "carrier", leg, toneC)
	mustTalk(t, "forwarded over the trunk", pa, toneA, pc, toneC)
	_ = out.Hangup(ctx)
	mustEnd(t, leg, 3*time.Second, "trunk leg")
	noCallsLeft(t, pbx)
}

// REQ-SEC: an extension calls only the outside numbers it may, also by forwarding.
func TestREQ_SEC_OutsideCallLimits(t *testing.T) {
	pbx, carrier := trunkPBX(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	exts, err := config.LoadExtensions(filepath.Join(pbx.Dir, "extensions"), 0)
	if err != nil {
		t.Fatal(err)
	}
	exts["111"].OutsideCalls, exts["111"].OutsideNumbers = "except", []string{"09"}
	pbx.Srv.ReloadExtensions(exts)
	a := phones(t, pbx, "111")[0]
	ch := carrier.answering()
	if out, err := a.invite(ctx, "90090012345", nil); err == nil {
		mustEnd(t, out, 6*time.Second, "refused call")
	}
	lastCall(t, pbx, store.ResultRefused)
	if set, err := a.invite(ctx, "*7290090012345", nil); err == nil {
		mustEnd(t, set, 6*time.Second, "refused forwarding")
	}
	if err := pbx.Srv.CheckDestination("90090012345", exts["111"]); err == nil {
		t.Fatal("forwarding to a barred number is allowed")
	}
	select {
	case leg := <-ch:
		t.Fatalf("barred call reached the carrier: %s", leg.ToUser())
	default:
	}
	out, err := a.invite(ctx, "9002071234567", nil)
	if err != nil {
		t.Fatalf("allowed call: %v", err)
	}
	awaitLeg(t, ch, "carrier")
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// REQ-SEC: 999 needs no trunk prefix, whatever the extension's limits, and is not
// taken for a transfer target. An extension 112 keeps its number.
func TestREQ_SEC_EmergencyWithoutPrefix(t *testing.T) {
	pbx, carrier := trunkPBX(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	exts, err := config.LoadExtensions(filepath.Join(pbx.Dir, "extensions"), 0)
	if err != nil {
		t.Fatal(err)
	}
	exts["111"].OutsideCalls = "none"
	pbx.Srv.ReloadExtensions(exts)
	p := phones(t, pbx, "111", "110", "112")
	ch := carrier.answering()
	call999 := func(what string) {
		t.Helper()
		out, err := p[0].invite(ctx, "999", nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		leg := awaitLeg(t, ch, "carrier")
		if leg.ToUser() != "999" {
			t.Fatalf("%s: carrier was asked for %q", what, leg.ToUser())
		}
		pa, pc := startProbe(ctx, t, "111", out, toneA), startProbe(ctx, t, "carrier", leg, toneC)
		mustTalk(t, what, pa, toneA, pc, toneC)
		_ = out.Hangup(ctx)
		mustEnd(t, leg, 3*time.Second, what)
	}
	call999("999")
	noCallsLeft(t, pbx)

	ch112 := p[2].answering()
	out, err := p[0].invite(ctx, "112", nil)
	if err != nil {
		t.Fatalf("extension 112: %v", err)
	}
	awaitLeg(t, ch112, "112")
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)

	ch110 := p[1].answering()
	first, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatal(err)
	}
	other := awaitLeg(t, ch110, "110")
	if x, err := p[0].invite(ctx, "*77", nil); err == nil {
		mustEnd(t, x, 5*time.Second, "*77")
	}
	call999("999 after the transfer code")
	_ = first.Hangup(ctx)
	_ = other.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// REQ-SEC: emergency calls use the preferred trunk, and another one when it is down.
func TestREQ_SEC_EmergencyTrunkPreference(t *testing.T) {
	port1, port2 := freeUDPPort(t), freeUDPPort(t)
	carrierAt := func(id, port int) config.TrunkConfig {
		return config.TrunkConfig{ID: id, Name: "Carrier" + strconv.Itoa(id), Prefix: strconv.Itoa(89 + id),
			Server: net.JoinHostPort(trunkHost, strconv.Itoa(port)), Transport: "udp", Keepalive: "off", Enabled: true}
	}
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), BusySeconds: 1, Configure: func(c *config.Config) {
		c.Trunks = []config.TrunkConfig{carrierAt(1, port1), carrierAt(2, port2),
			{ID: 3, Name: "Dead", Prefix: "95", Server: "127.0.0.1:9", Transport: "udp", Keepalive: "options", KeepaliveSeconds: 1, Enabled: true}}
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	a := phones(t, pbx, "111")[0]
	ch1 := newHandsetAt(t, trunkHost, port1, pbx.Port, "carrier1", "").answering()
	ch2 := newHandsetAt(t, trunkHost, port2, pbx.Port, "carrier2", "").answering()
	call999 := func(preferred int, ch <-chan *diago.DialogServerSession, what string) {
		t.Helper()
		if err := pbx.Store.UpdateOptions(func(o *store.Options) { o.EmergencyTrunk = preferred }); err != nil {
			t.Fatal(err)
		}
		out, err := a.invite(ctx, "999", nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if leg := awaitLeg(t, ch, what); leg.ToUser() != "999" {
			t.Fatalf("%s: carrier was asked for %q", what, leg.ToUser())
		}
		_ = out.Hangup(ctx)
		noCallsLeft(t, pbx)
	}
	call999(2, ch2, "preferred trunk")
	call999(0, ch1, "no preference")
	if !waitFor(40*time.Second, func() bool {
		for _, tr := range pbx.Srv.Status().Trunks {
			if tr.ID == 3 {
				return tr.State == trunk.StateUnreachable
			}
		}
		return false
	}) {
		t.Fatal("the dead trunk is not seen as down")
	}
	call999(3, ch1, "preferred trunk down")
}

// REQ-SEC: blocked and withheld numbers do not ring, others do.
func TestREQ_SEC_BlockedCallers(t *testing.T) {
	pbx, carrier := trunkPBX(t, &store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110"})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	b := phones(t, pbx, "110")[0]
	ch := b.answering()
	out, err := carrier.invite(ctx, "0201234567", nil)
	if err != nil {
		t.Fatalf("before blocking: %v", err)
	}
	awaitLeg(t, ch, "110")
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)

	if err := pbx.Store.BlockCaller("07700 900123", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = carrier.invite(ctx, "0201234567", nil); inviteStatus(err) != int(sip.StatusGlobalDecline) {
		t.Fatalf("blocked caller got %v, want 603", err)
	}
	lastCall(t, pbx, store.ResultBlocked)

	_ = pbx.Store.UnblockCaller(1)
	_ = pbx.Store.UpdateOptions(func(o *store.Options) { o.BlockWithheld = true })
	hidden, _, err := carrier.clientDg.Invite(ctx, carrier.uri("0201234567"), diago.InviteOptions{Headers: []sip.Header{sip.NewHeader("Privacy", "id")}})
	if err == nil { // answered to play the announcement
		mustEnd(t, hidden, 5*time.Second, "withheld number")
	}
	select {
	case <-ch:
		t.Fatal("a refused call rang the phone")
	default:
	}
}

// REQ-PBX: closed, calls go elsewhere; open, they ring; nobody answers, the
// alternative gets them.
func TestREQ_PBX_OpeningHoursAndNoAnswer(t *testing.T) {
	pbx, carrier := trunkPBX(t, &store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110", Closed: "112", NoAnswer: "111"})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	p := phones(t, pbx, "110", "112", "111")
	open, closed, alt := p[0].answering(), p[1].answering(), p[2].answering()
	call := func(ch <-chan *diago.DialogServerSession, who string) {
		t.Helper()
		out, err := carrier.invite(ctx, "0201234567", nil)
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		awaitLeg(t, ch, who)
		_ = out.Hangup(ctx)
		noCallsLeft(t, pbx)
	}
	mode := func(m string) {
		_ = pbx.Store.UpdateOptions(func(o *store.Options) { o.HoursEnabled, o.HoursMode = true, m })
	}
	mode(hours.Closed)
	call(closed, "112 (closed)")
	mode(hours.Open)
	call(open, "110 (open)")
	mode(hours.Auto)
	_ = pbx.Store.SaveOpeningHours([7]string{"00:00-24:00", "00:00-24:00", "00:00-24:00", "00:00-24:00", "00:00-24:00", "00:00-24:00", "00:00-24:00"})
	call(open, "110 (timetable)")
	today := time.Now().Format(time.DateOnly)
	_ = pbx.Store.AddHoliday(hours.Holiday{From: today, Name: "Today"})
	call(closed, "112 (holiday)")
	mode(hours.Open)
	p[0].rejecting(sip.StatusBusyHere, "Busy Here")
	call(alt, "111 (nobody answers)")
}

// REQ-PBX: a menu connects by key, by extension number, and by itself after a pause.
func TestREQ_PBX_Menu(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), SoundsDir: soundsWith(t, map[string]float64{"option-is-invalid.wav": toneD}),
		Hunts: []huntSpec{{Number: "500", Strategy: "simultaneous", RingSecs: 5, Members: []string{"112"}}},
		Setup: func(st *store.Store, dir string) {
			if err := st.SaveAttendant(store.Attendant{Name: "Main", Number: "700", DirectDial: true, TimeoutSeconds: 1, TimeoutTarget: "112", Enabled: true, Keys: map[string]string{"1": "110"}}); err != nil {
				t.Fatal(err)
			}
			if err := st.SaveAttendant(store.Attendant{Name: "Two", Number: "701", TimeoutSeconds: 5, Enabled: true, Keys: map[string]string{"2": "500"}}); err != nil {
				t.Fatal(err)
			}
			writeSine(t, filepath.Join(dir, "menus", "700.wav"), toneB, 2)
			writeSine(t, filepath.Join(dir, "menus", "701.wav"), toneB, 2)
		}})
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110", "112")
	a, b110, b112 := p[0], p[1].answering(), p[2].answering()
	menu := func(number, keys string, ch <-chan *diago.DialogServerSession, who string) {
		t.Helper()
		out, err := a.invite(ctx, number, nil)
		if err != nil {
			t.Fatalf("menu %s: %v", number, err)
		}
		pa := startProbe(ctx, t, "111", out, toneA)
		pa.mustHear(t, toneB, "menu greeting")
		if keys != "" {
			pa.pauseWriting()
			if err := sendDTMF(out, keys); err != nil {
				t.Fatal(err)
			}
			pa.mute(false)
		}
		leg := awaitLeg(t, ch, who)
		pc := startProbe(ctx, t, who, leg, toneC)
		mustTalk(t, "after the menu", pa, toneA, pc, toneC)
		_ = out.Hangup(ctx)
		mustEnd(t, leg, 3*time.Second, who)
		noCallsLeft(t, pbx)
	}
	menu("700", "1", b110, "110 (key 1)")
	menu("700", "110", b110, "110 (dialled)")
	menu("700", "", b112, "112 (no key)")
	menu("701", "2", b112, "112 (group)")

	out, err := a.invite(ctx, "701", nil)
	if err != nil {
		t.Fatal(err)
	}
	pa := startProbe(ctx, t, "111", out, toneA)
	pa.mustHear(t, toneB, "menu greeting")
	pa.pauseWriting()
	_ = sendDTMF(out, "9")
	pa.mustHear(t, toneD, "invalid key")
	pa.mustHear(t, toneB, "greeting again")
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// REQ-REC: both parties hear the announcement, then the call is recorded with both
// voices; *68 stops it.
func TestREQ_REC_AlwaysRecorded(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), SoundsDir: soundsWith(t, map[string]float64{"this-call-may-be-monitored-or-recorded.wav": toneD}),
		ExtSetup: func(ext string, e *config.Extension) {
			if ext == "110" {
				e.RecordCalls = "all"
			}
		}})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	ch := p[1].answering()
	out, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatal(err)
	}
	pa := startProbe(ctx, t, "111", out, toneA)
	in := awaitLeg(t, ch, "110")
	pb := startProbe(ctx, t, "110", in, toneB)
	heard := make(chan bool, 1)
	go func() { heard <- waitFor(3*time.Second, func() bool { return pb.hears(toneD) }) }()
	if !waitFor(3*time.Second, func() bool { return pa.hears(toneD) }) || !<-heard {
		t.Fatal("not both parties heard that the call is recorded")
	}
	mustTalk(t, "recorded call", pa, toneA, pb, toneB)
	time.Sleep(2 * time.Second)
	_ = out.Hangup(ctx)
	checkRecording(t, pbx, "111", "110")
	noCallsLeft(t, pbx)
}

func checkRecording(t *testing.T, pbx *testPBX, caller, callee string) {
	t.Helper()
	var list []store.Recording
	if !waitFor(4*time.Second, func() bool { list, _ = pbx.Store.ListRecordings(10); return len(list) == 1 }) {
		t.Fatalf("recordings = %+v, want one", list)
	}
	r := list[0]
	if r.Caller != caller || r.Callee != callee || r.CallLogID == 0 {
		t.Fatalf("recording = %+v", r)
	}
	path := filepath.Join(pbx.Dir, "recordings", r.File)
	for _, f := range []float64{toneA, toneB} {
		if level, length := wavLevel(t, path, f); level < 1000 || length < 1500*time.Millisecond {
			t.Fatalf("recording has tone %.0f at level %.0f, length %s", f, level, length)
		}
	}
}

// REQ-REC: *68 keyed during a call starts and stops a recording; the call goes on.
func TestREQ_REC_OnDemand(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), SoundsDir: soundsWith(t, map[string]float64{"this-call-may-be-monitored-or-recorded.wav": toneD})})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	out, _, pa, pb := callUp(t, ctx, p[0], toneA, p[1], toneB)
	key := func() {
		pa.pauseWriting()
		if err := sendDTMF(out, "*68"); err != nil {
			t.Fatal(err)
		}
		pa.mute(false)
	}
	key()
	if !waitFor(4*time.Second, func() bool { return pb.hears(toneD) }) {
		t.Fatal("the other party was not told about the recording")
	}
	mustTalk(t, "while recording", pa, toneA, pb, toneB)
	time.Sleep(2 * time.Second)
	key()
	checkRecording(t, pbx, "111", "110")
	mustTalk(t, "after the recording", pa, toneA, pb, toneB)
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// REQ-SEC: a source that keeps sending wrong passwords is locked out; a registered
// phone at the same address goes on working.
func TestREQ_SEC_LoginGuard(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	_ = pbx.Store.UpdateOptions(func(o *store.Options) { o.GuardFailures = 3 })
	if err := pbx.Srv.ApplyOptions(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	try := func(host, password string) error {
		h := newHandsetAt(t, host, 0, pbx.Port, "112", password)
		rtx, err := h.serverDg.RegisterTransaction(ctx, h.uri("112"), diago.RegisterOptions{Username: "112", Password: password, Expiry: time.Minute})
		if err != nil {
			return err
		}
		return rtx.Register(ctx)
	}
	for range 3 {
		if try("127.0.0.9", "wrong") == nil {
			t.Fatal("wrong password accepted")
		}
	}
	if len(pbx.Srv.Guard().List()) != 1 {
		t.Fatalf("blocked = %+v", pbx.Srv.Guard().List())
	}
	if try("127.0.0.9", "testpass") == nil {
		t.Fatal("a blocked address could still log in")
	}
	if err := try("127.0.0.8", "testpass"); err != nil {
		t.Fatalf("another address is blocked too: %v", err)
	}
	pbx.Srv.Guard().Forget("phone", "127.0.0.9")
	if err := try("127.0.0.9", "testpass"); err != nil {
		t.Fatalf("still blocked after unblocking: %v", err)
	}
}

// REQ-PBX: a trunk that stops answering raises an alert: webhook and phone message.
func TestREQ_PBX_TrunkDownAlert(t *testing.T) {
	got := make(chan map[string]any, 4)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &m)
		got <- m
	}))
	defer hook.Close()
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(),
		Configure: func(c *config.Config) {
			c.Trunks = []config.TrunkConfig{{ID: 1, Name: "Dead", Prefix: "90", Server: "127.0.0.1:9", Transport: "udp", Keepalive: "options", KeepaliveSeconds: 1, Enabled: true}}
		},
		Setup: func(st *store.Store, _ string) {
			_ = st.UpdateOptions(func(o *store.Options) {
				o.AlertAfterMinutes, o.AlertWebhook, o.AlertExtensions = 0, hook.URL, []string{"110"}
			})
		}})
	texts := make(chan string, 4)
	newSIPEndpoint(t, pbx.Port, "110", "testpass", func(req *sip.Request, tx sip.ServerTransaction) {
		if req.Method == sip.MESSAGE {
			texts <- string(req.Body())
		}
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	}).h.register()
	select {
	case m := <-got:
		if m["event"] != "trunk_down" || m["trunk"] != "Dead" {
			t.Fatalf("webhook got %v", m)
		}
	case <-time.After(50 * time.Second):
		t.Fatalf("no alert; trunk status %+v", pbx.Srv.Status().Trunks)
	}
	select {
	case s := <-texts:
		if !strings.Contains(s, "Dead") {
			t.Fatalf("message %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no text message")
	}
	if d := pbx.Srv.TrunksDown(); len(d) != 1 {
		t.Fatalf("TrunksDown = %v", d)
	}
}

// REQ-SEC: a transfer is no way around the limits of an extension.
func TestREQ_SEC_TransferToBarredNumber(t *testing.T) {
	pbx, carrier := trunkPBX(t, nil)
	exts, err := config.LoadExtensions(filepath.Join(pbx.Dir, "extensions"), 0)
	if err != nil {
		t.Fatal(err)
	}
	exts["111"].OutsideCalls = "none"
	pbx.Srv.ReloadExtensions(exts)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	ch := carrier.answering()
	out, _, _, _ := callUp(t, ctx, p[0], toneA, p[1], toneB)
	if code := finalNotify(t, referNotify(t, ctx, out, sip.Uri{Scheme: "sip", User: "905551234", Host: "127.0.0.1", Port: pbx.Port}), 8*time.Second); code < 300 {
		t.Fatalf("transfer to a barred number: %d", code)
	}
	select {
	case <-ch:
		t.Fatal("the carrier was called")
	default:
	}
	_ = out.Hangup(ctx)
	noCallsLeft(t, pbx)
}

// When closed, "No answer" leaves the call unanswered: no phone rings, the caller
// hears ringing for the ring time and then busy tone, as for do not disturb.
func TestREQ_PBX_ClosedNoAnswer(t *testing.T) {
	port := freeUDPPort(t)
	pbx := startPBX(t, pbxOptions{
		Extensions: threeExts(), RingSecs: 2, BusySeconds: 1,
		Configure: func(c *config.Config) {
			c.Trunks = []config.TrunkConfig{{
				ID: 1, Name: "Carrier", Prefix: "90", Server: net.JoinHostPort(trunkHost, strconv.Itoa(port)),
				Username: "acct", Password: "pw", Transport: "udp", Keepalive: "off", Enabled: true,
			}}
		},
		Setup: func(st *store.Store, _ string) {
			if err := st.SaveTrunkRoute(store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110", Closed: store.ClosedNoAnswer, NoAnswer: "111"}); err != nil {
				t.Fatal(err)
			}
		},
	})
	carrier := newHandsetAt(t, trunkHost, port, pbx.Port, "07700900123", "")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	p := phones(t, pbx, "110", "111")
	rang110, _ := p[0].ringingOnly()
	rang111, _ := p[1].ringingOnly()
	_ = pbx.Store.UpdateOptions(func(o *store.Options) { o.HoursEnabled, o.HoursMode = true, hours.Closed })

	var ringing atomic.Bool
	start := time.Now()
	out, err := carrier.invite(ctx, "0201234567", func(r *sip.Response) error {
		if r.StatusCode == sip.StatusRinging {
			ringing.Store(true)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("closed: %v", err)
	}
	if took := time.Since(start); !ringing.Load() || took < 1500*time.Millisecond {
		t.Fatalf("caller heard ringing: %v, for %v; want the ring time", ringing.Load(), took)
	}
	mustEnd(t, out, 5*time.Second, "busy tone after ringing")
	noCallsLeft(t, pbx)
	select {
	case <-rang110:
		t.Fatal("110 rang although closed")
	case <-rang111:
		t.Fatal("the no-answer destination rang although No answer was chosen")
	default:
	}
	if !waitFor(5*time.Second, func() bool {
		log, _ := pbx.Store.ListCallLog(10)
		return len(log) == 1 && log[0].Result == store.ResultUnanswered && log[0].Seconds == 0
	}) {
		log, _ := pbx.Store.ListCallLog(10)
		t.Fatalf("call log = %+v", log)
	}
}

// When closed, the call goes to the closed destination, and if that does not answer
// its own no-answer setting applies: a hunt group's, or an extension's forwarding.
// The trunk rule's "If nobody answers" is only for when open.
func TestREQ_PBX_ClosedDestinationUsesItsOwnNoAnswer(t *testing.T) {
	port := freeUDPPort(t)
	pbx := startPBX(t, pbxOptions{
		Extensions: threeExts(), RingSecs: 2, BusySeconds: 1,
		Hunts: []huntSpec{{Number: "500", Strategy: "simultaneous", RingSecs: 2, Members: []string{"112"}}},
		ExtSetup: func(ext string, e *config.Extension) {
			if ext == "112" {
				e.ForwardNoAnswer, e.RingSeconds = "110", 2
			}
		},
		Configure: func(c *config.Config) {
			c.Trunks = []config.TrunkConfig{{
				ID: 1, Name: "Carrier", Prefix: "90", Server: net.JoinHostPort(trunkHost, strconv.Itoa(port)),
				Username: "acct", Password: "pw", Transport: "udp", Keepalive: "off", Enabled: true,
			}}
		},
		Setup: func(st *store.Store, _ string) {
			if err := st.SaveTrunkRoute(store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110", NoAnswer: "111", Closed: "500"}); err != nil {
				t.Fatal(err)
			}
		},
	})
	g, err := pbx.Store.GetHuntGroupByNumber("500")
	if err != nil || g == nil {
		t.Fatalf("group: %v", err)
	}
	if err := pbx.Store.SetHuntNoAnswer(g.ID, "110"); err != nil {
		t.Fatal(err)
	}
	carrier := newHandsetAt(t, trunkHost, port, pbx.Port, "07700900123", "")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	p := phones(t, pbx, "110", "111", "112")
	took := p[0].answering()
	rang111, _ := p[1].ringingOnly()
	rang112, _ := p[2].ringingOnly()
	_ = pbx.Store.UpdateOptions(func(o *store.Options) { o.HoursEnabled, o.HoursMode = true, hours.Closed })
	call := func(who string) {
		t.Helper()
		out, err := carrier.invite(ctx, "0201234567", nil)
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		select {
		case <-rang112:
		default:
			t.Fatalf("%s: the closed destination did not ring first", who)
		}
		awaitLeg(t, took, who)
		_ = out.Hangup(ctx)
		noCallsLeft(t, pbx)
		select {
		case <-rang111:
			t.Fatalf("%s: the trunk's If nobody answers rang while closed", who)
		default:
		}
	}
	call("110 (the hunt group's own no-answer)")

	if err := pbx.Store.SaveTrunkRoute(store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110", NoAnswer: "111", Closed: "112"}); err != nil {
		t.Fatal(err)
	}
	call("110 (forwarding of 112 on no answer)")
}
