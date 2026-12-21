package pcmcodec

import (
	"slices"
	"sync"
	"testing"

	diagomedia "github.com/emiago/diago/media"
)

// Calls run side by side; each must get the audio it would get alone.
func TestG729CallsDoNotDisturbEachOther(t *testing.T) {
	codec := diagomedia.Codec{Name: "G729", PayloadType: 18, SampleRate: 8000, NumChannels: 1}
	code := func() []int16 {
		h, err := New(codec)
		if err != nil {
			t.Error(err)
			return nil
		}
		var out []int16
		for f := range 25 {
			pcm := make([]int16, 160)
			for i := range pcm {
				pcm[i] = int16(((f*160+i)%40 - 20) * 1600) // loud, so it overflows
			}
			payload, err := h.Encode(pcm)
			if err != nil {
				t.Error(err)
				return nil
			}
			dec, err := h.Decode(payload)
			if err != nil {
				t.Error(err)
				return nil
			}
			out = append(out, dec...)
		}
		return out
	}
	want := code()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !slices.Equal(code(), want) {
				t.Error("audio differs from that of a single call")
			}
		}()
	}
	wg.Wait()
}

func BenchmarkG729Frame20ms(b *testing.B) {
	h, err := New(diagomedia.Codec{Name: "G729", PayloadType: 18, SampleRate: 8000, NumChannels: 1})
	if err != nil {
		b.Fatal(err)
	}
	pcm := make([]int16, 160)
	for i := range pcm {
		pcm[i] = int16((i%40 - 20) * 400)
	}
	for b.Loop() {
		p, _ := h.Encode(pcm)
		_, _ = h.Decode(p)
	}
}
