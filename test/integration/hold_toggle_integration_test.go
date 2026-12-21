//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// REQ-HOLD-3: resuming before the server has finished starting hold music must bring
// the audio back, again and again.
func TestREQ_HOLD_QuickResume(t *testing.T) {
	for _, held := range []time.Duration{400 * time.Millisecond, 700 * time.Millisecond, time.Second, 1500 * time.Millisecond} {
		t.Run(fmt.Sprint(held), func(t *testing.T) {
			pbx := startPBX(t, pbxOptions{Extensions: map[string]string{"110": "testpass", "111": "testpass"}})
			p := phones(t, pbx, "110", "111")
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			ch := p[1].answering()
			out, err := p[0].invite(ctx, "111", nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = out.Ack(ctx)
			in := awaitLeg(t, ch, "111")
			pa, pb := startProbe(ctx, t, "caller", out, 600), startProbe(ctx, t, "callee", in, 900)
			defer pa.stop()
			defer pb.stop()
			mustTalk(t, "before", pa, 600, pb, 900)
			for round := 1; round <= 3; round++ {
				if err := out.Hold(ctx); err != nil {
					t.Fatal(err)
				}
				time.Sleep(held)
				if err := out.Unhold(ctx); err != nil {
					t.Fatal(err)
				}
				mustTalk(t, fmt.Sprintf("after resume %d", round), pa, 600, pb, 900)
			}
			_ = out.Hangup(ctx)
		})
	}
}
