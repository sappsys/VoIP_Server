//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/audio"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// Each simulated phone speaks a tone of its own, so a test can assert who hears
// whom instead of only that "some RTP" moved. The frequencies avoid every
// signalling tone the PBX generates (350/400/425/440/480/620 Hz).
const (
	toneA = 700.0
	toneB = 1100.0
	toneC = 1700.0
	toneD = 2300.0
)

const (
	probeRate   = 8000
	probeFrame  = 160
	probeWindow = 1600 // 200 ms
)

// audioProbe speaks a tone on a leg and analyses what the leg receives (PCMU/PCMA).
type audioProbe struct {
	name   string
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	window   []float64
	last     time.Time
	packets  int
	muted    bool
	pauseAck chan struct{} // closed by the writer once it has seen muted
}

func startProbe(ctx context.Context, t *testing.T, name string, leg diago.DialogSession, freq float64) *audioProbe {
	t.Helper()
	pCtx, cancel := context.WithCancel(ctx)
	p := &audioProbe{name: name, cancel: cancel}

	props := diago.MediaProps{}
	r, err := legMedia(leg).AudioReader(diago.WithAudioReaderMediaProps(&props))
	if err != nil {
		t.Fatalf("probe %s reader: %v", name, err)
	}
	w, err := legMedia(leg).AudioWriter()
	if err != nil {
		t.Fatalf("probe %s writer: %v", name, err)
	}
	alaw := props.Codec.PayloadType == 8

	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		pcm := make([]byte, probeFrame*2)
		enc := make([]byte, probeFrame)
		n := 0
		for pCtx.Err() == nil && leg.Context().Err() == nil {
			p.mu.Lock()
			muted := p.muted
			if muted && p.pauseAck != nil {
				close(p.pauseAck)
				p.pauseAck = nil
			}
			p.mu.Unlock()
			if muted {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			for i := 0; i < probeFrame; i++ {
				s := int16(8000 * math.Sin(2*math.Pi*freq*float64(n)/probeRate))
				pcm[2*i], pcm[2*i+1] = byte(s), byte(uint16(s)>>8)
				n++
			}
			if alaw {
				_, err = audio.EncodeAlawTo(enc, pcm)
			} else {
				_, err = audio.EncodeUlawTo(enc, pcm)
			}
			if err != nil {
				return
			}
			if _, err := w.Write(enc); err != nil { // paced by the RTP clock
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()

	go func() {
		buf := make([]byte, media.RTPBufSize)
		pcm := make([]byte, media.RTPBufSize*2)
		for pCtx.Err() == nil {
			n, err := r.Read(buf)
			if err != nil {
				if leg.Context().Err() != nil {
					return
				}
				time.Sleep(10 * time.Millisecond)
				continue
			}
			var dn int
			if alaw {
				dn, err = audio.DecodeAlawTo(pcm, buf[:n])
			} else {
				dn, err = audio.DecodeUlawTo(pcm, buf[:n])
			}
			if err != nil {
				continue
			}
			p.mu.Lock()
			for i := 0; i+1 < dn; i += 2 {
				p.window = append(p.window, float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)))
			}
			if len(p.window) > probeWindow {
				p.window = append([]float64(nil), p.window[len(p.window)-probeWindow:]...)
			}
			p.last = time.Now()
			p.packets++
			p.mu.Unlock()
		}
	}()
	t.Cleanup(p.stop)
	return p
}

func (p *audioProbe) stop() {
	p.cancel()
	p.wg.Wait()
}

func (p *audioProbe) mute(on bool) {
	p.mu.Lock()
	p.muted = on
	p.mu.Unlock()
}

// pauseWriting stops the probe's tone and returns once its writer has stopped
// writing, so the caller may write on the leg itself (DTMF). mute(false) resumes.
func (p *audioProbe) pauseWriting() {
	ack := make(chan struct{})
	p.mu.Lock()
	p.muted, p.pauseAck = true, ack
	p.mu.Unlock()
	select {
	case <-ack:
	case <-time.After(time.Second): // writer gone (leg ended): nothing writes
	}
}

func (p *audioProbe) reset() {
	p.mu.Lock()
	p.window = nil
	p.packets = 0
	p.mu.Unlock()
}

func (p *audioProbe) packetCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.packets
}

// level returns the amplitude of freq in the last 200 ms of received audio, or 0
// when nothing has arrived recently.
func (p *audioProbe) level(freq float64) float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.window) < probeWindow || time.Since(p.last) > 300*time.Millisecond {
		return 0
	}
	var re, im float64
	for i, s := range p.window {
		a := 2 * math.Pi * freq * float64(i) / probeRate
		re += s * math.Cos(a)
		im += s * math.Sin(a)
	}
	return 2 * math.Sqrt(re*re+im*im) / float64(len(p.window))
}

const audibleLevel = 2500

func (p *audioProbe) hears(freq float64) bool { return p.level(freq) > audibleLevel }

// mustHear requires freq to be heard continuously for a while, so a stray frame
// during call setup does not satisfy it.
func (p *audioProbe) mustHear(t *testing.T, freq float64, what string) {
	t.Helper()
	p.reset()
	streak := 0
	if !waitFor(6*time.Second, func() bool {
		if p.hears(freq) {
			streak++
		} else {
			streak = 0
		}
		return streak >= 15
	}) {
		t.Fatalf("%s: %s does not hear %.0f Hz (level %.0f, packets %d)", what, p.name, freq, p.level(freq), p.packetCount())
	}
}

func mustTalk(t *testing.T, what string, a *audioProbe, fa float64, b *audioProbe, fb float64) {
	t.Helper()
	b.mustHear(t, fa, what)
	a.mustHear(t, fb, what)
}

// mustEnd requires the dialog to be released by the PBX.
func mustEnd(t *testing.T, leg diago.DialogSession, within time.Duration, what string) {
	t.Helper()
	select {
	case <-leg.Context().Done():
	case <-time.After(within):
		t.Fatalf("%s: leg was not released within %s", what, within)
	}
}

// mustStayUp requires the dialog to survive for d.
func mustStayUp(t *testing.T, leg diago.DialogSession, d time.Duration, what string) {
	t.Helper()
	select {
	case <-leg.Context().Done():
		t.Fatalf("%s: leg dropped", what)
	case <-time.After(d):
	}
}

func awaitLeg(t *testing.T, ch <-chan *diago.DialogServerSession, who string) *diago.DialogServerSession {
	t.Helper()
	select {
	case l := <-ch:
		return l
	case <-time.After(8 * time.Second):
		t.Fatalf("%s was not called", who)
		return nil
	}
}

// answering makes the handset answer every call and returns the answered legs.
func (h *handset) answering() <-chan *diago.DialogServerSession {
	ch := make(chan *diago.DialogServerSession, 4)
	h.setInbound(func(in *diago.DialogServerSession) {
		_ = in.Trying()
		_ = in.Ringing()
		if _, err := in.Answer(diago.AnswerOptions{}); err != nil {
			return
		}
		ch <- in
		<-in.Context().Done()
	})
	return ch
}

// rejecting makes the handset refuse every call with code.
func (h *handset) rejecting(code int, reason string) {
	h.setInbound(func(in *diago.DialogServerSession) {
		_ = in.Trying()
		_ = in.Respond(code, reason, nil)
	})
}

// ringingOnly rings until the caller gives up; the channel reports each INVITE
// and done reports each CANCEL.
func (h *handset) ringingOnly() (rang <-chan struct{}, cancelled <-chan struct{}) {
	r, c := make(chan struct{}, 4), make(chan struct{}, 4)
	h.setInbound(func(in *diago.DialogServerSession) {
		_ = in.Trying()
		_ = in.Ringing()
		r <- struct{}{}
		<-in.Context().Done()
		c <- struct{}{}
	})
	return r, c
}

// phones creates and registers one handset per extension.
func phones(t *testing.T, pbx *testPBX, exts ...string) []*handset {
	t.Helper()
	out := make([]*handset, len(exts))
	for i, e := range exts {
		out[i] = newHandset(t, pbx.Port, e, "testpass")
		out[i].register()
	}
	return out
}

// referNotify sends a REFER on leg and returns the NOTIFY status codes.
func referNotify(t *testing.T, ctx context.Context, leg diago.DialogSession, to sip.Uri) <-chan int {
	t.Helper()
	ch := make(chan int, 8)
	onNotify := func(code int) { ch <- code }
	var err error
	switch l := leg.(type) {
	case *diago.DialogClientSession:
		err = l.ReferOptions(ctx, to, diago.ReferClientOptions{OnNotify: onNotify})
	case *diago.DialogServerSession:
		err = l.ReferOptions(ctx, to, diago.ReferServerOptions{OnNotify: onNotify})
	default:
		err = fmt.Errorf("unsupported leg %T", leg)
	}
	if err != nil {
		t.Fatalf("REFER: %v", err)
	}
	return ch
}

// finalNotify waits for the final (>=200) transfer result.
func finalNotify(t *testing.T, ch <-chan int, within time.Duration) int {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case c := <-ch:
			if c >= 200 {
				return c
			}
		case <-deadline:
			t.Fatal("no final transfer NOTIFY")
			return 0
		}
	}
}

func createPaging(t *testing.T, st *store.Store, p pagingSpec) {
	t.Helper()
	if err := st.CreatePagingGroup(store.PagingGroup{Name: "Page " + p.Code, Code: p.Code, Mode: p.Mode, MulticastAddress: p.Addr, Channel: p.Channel, Codec: p.Codec, Phones: p.Phones}); err != nil {
		t.Fatal(err)
	}
	g, err := st.GetPagingByCode(p.Code)
	if err != nil || g == nil {
		t.Fatalf("paging group %s: %v", p.Code, err)
	}
	if err := st.SetPagingMembers(g.ID, p.Members); err != nil {
		t.Fatal(err)
	}
}
