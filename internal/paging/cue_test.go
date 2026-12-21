package paging

import (
	"slices"
	"testing"
	"time"
)

func TestCue(t *testing.T) {
	const ms = time.Millisecond
	for name, tc := range map[string]struct {
		voice [][2]time.Duration // from, to
		ready time.Duration
		beeps []time.Duration
	}{
		"steady caller":                  {[][2]time.Duration{{300 * ms, 9000 * ms}}, 570 * ms, []time.Duration{580 * ms}},
		"voice later than phones":        {[][2]time.Duration{{900 * ms, 9000 * ms}}, 0, []time.Duration{1000 * ms}},
		"microphone restarts, as Zoiper": {[][2]time.Duration{{320 * ms, 1400 * ms}, {3680 * ms, 9000 * ms}}, 570 * ms, []time.Duration{580 * ms, 3780 * ms}},
		"microphone slow, as Zoiper":     {[][2]time.Duration{{2500 * ms, 9000 * ms}}, 870 * ms, []time.Duration{2600 * ms}},
		"microphone very slow":           {[][2]time.Duration{{4000 * ms, 9000 * ms}}, 0, []time.Duration{3000 * ms, 4100 * ms}},
		"phone silent until spoken to":   {[][2]time.Duration{{7000 * ms, 9000 * ms}}, 0, []time.Duration{3000 * ms}},
		"pause during the page":          {[][2]time.Duration{{0, 7000 * ms}, {8500 * ms, 9000 * ms}}, 0, []time.Duration{100 * ms}},
	} {
		t0 := time.Now()
		c := &cue{answered: t0}
		var got []time.Duration
		for at := time.Duration(0); at < 9000*ms; at += 20 * ms {
			if at >= tc.ready && c.ready.IsZero() {
				c.phonesReady(t0.Add(at))
			}
			for _, v := range tc.voice {
				if at >= v[0] && at < v[1] {
					c.voice(t0.Add(at))
				}
			}
			if c.due(t0.Add(at)) {
				got = append(got, at)
			}
		}
		if !slices.Equal(got, tc.beeps) {
			t.Errorf("%s: beeps at %v, want %v", name, got, tc.beeps)
		}
	}
}
