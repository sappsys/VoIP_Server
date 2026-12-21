package call

import (
	"testing"
	"time"
)

func TestCallDigitsPerSideWithGapReset(t *testing.T) {
	var c callDigits
	t0 := time.Now()
	c.add(true, '*', t0)
	c.add(false, '1', t0)
	if got := c.add(true, '8', t0.Add(time.Second)); got != "*8" {
		t.Fatalf("caller digits = %q, want *8", got)
	}
	if got := c.add(true, '5', t0.Add(2*time.Second)); got != "*85" {
		t.Fatalf("caller digits = %q, want *85", got)
	}
	if got := c.add(false, '2', t0.Add(2*time.Second)); got != "12" { // sides are kept apart
		t.Fatalf("callee digits = %q, want 12", got)
	}
	if got := c.add(true, '*', t0.Add(2*time.Second+inCallDigitGap+time.Millisecond)); got != "*" {
		t.Fatalf("after a pause digits = %q, want *", got)
	}
	c.clear(true)
	if got := c.add(true, '9', t0.Add(7*time.Second)); got != "9" {
		t.Fatalf("after clear digits = %q, want 9", got)
	}
}

func TestCallDigitsBounded(t *testing.T) {
	var c callDigits
	now := time.Now()
	var got string
	for i := 0; i < 40; i++ {
		got = c.add(true, '1', now)
	}
	if len(got) != maxInCallDigits {
		t.Fatalf("kept %d digits, want %d", len(got), maxInCallDigits)
	}
}
