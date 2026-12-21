//go:build integration

package integration_test

import (
	"context"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
)

// talkCodec sends a tone in any supported codec and measures the level received.
func talkCodec(t *testing.T, ctx context.Context, leg diago.DialogSession, codec media.Codec, freq float64) *atomic.Int64 {
	t.Helper()
	enc, err := pcmcodec.New(codec)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := pcmcodec.New(codec)
	if err != nil {
		t.Fatal(err)
	}
	w, err := legMedia(leg).AudioWriter()
	if err != nil {
		t.Fatal(err)
	}
	r, err := legMedia(leg).AudioReader()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for n := 0; ctx.Err() == nil && leg.Context().Err() == nil; {
			var packet []byte // 20 ms, which is what the writer's clock expects
			for n0 := n; n-n0 < 160; {
				pcm := make([]int16, enc.HubFrameSamples())
				for i := range pcm {
					pcm[i] = int16(8000 * math.Sin(2*math.Pi*freq*float64(n)/8000))
					n++
				}
				payload, err := enc.Encode(pcm)
				if err != nil {
					t.Error(err)
					return
				}
				packet = append(packet, payload...)
			}
			if _, err := w.Write(packet); err != nil { // paced by the RTP clock
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()
	level := &atomic.Int64{}
	go func() {
		buf := make([]byte, media.RTPBufSize)
		for ctx.Err() == nil && leg.Context().Err() == nil {
			n, err := r.Read(buf)
			if err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			pcm, err := dec.Decode(buf[:n])
			if err != nil || len(pcm) == 0 {
				continue
			}
			var sum float64
			for _, s := range pcm {
				sum += float64(s) * float64(s)
			}
			level.Store(int64(math.Sqrt(sum / float64(len(pcm)))))
		}
	}()
	return level
}

// REQ-BRIDGE-5: a phone with any one of the README codecs talks to a G.711 phone.
func TestREQ_BRIDGE_EveryCodecToG711(t *testing.T) {
	for _, codec := range []media.Codec{
		{Name: "G722", PayloadType: 9, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1},
		{Name: "G729", PayloadType: 18, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1},
		{Name: "G726-32", PayloadType: 2, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1},
		{Name: "G726-16", PayloadType: 98, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1}, // not our number
		{Name: "G726-40", PayloadType: 96, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1},
	} {
		t.Run(codec.Name, func(t *testing.T) {
			pbx := startPBX(t, pbxOptions{Extensions: map[string]string{"110": "testpass", "111": "testpass"}})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			a, b := newHandset(t, pbx.Port, "110", "testpass", codec), newHandset(t, pbx.Port, "111", "testpass")
			a.register()
			b.register()
			ch := b.answering()
			out, err := a.invite(ctx, "111", nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := out.Ack(ctx); err != nil {
				t.Fatal(err)
			}
			in := awaitLeg(t, ch, "111")
			level := talkCodec(t, ctx, out, codec, 600)
			pb := startProbe(ctx, t, "111", in, 900)
			defer pb.stop()
			pb.mustHear(t, 600, codec.Name+" to G.711")
			if !waitFor(3*time.Second, func() bool { return level.Load() > 2000 }) {
				t.Errorf("G.711 to %s: level %d", codec.Name, level.Load())
			}
			_ = out.Hangup(ctx)
		})
	}
}
