package audiobridge

import (
	"testing"

	"github.com/pion/rtp"
)

func TestEventDigit(t *testing.T) {
	cases := map[byte]rune{0: '0', 5: '5', 9: '9', 10: '*', 11: '#', 12: 'A', 15: 'D'}
	for code, want := range cases {
		if got, ok := eventDigit(code); !ok || got != want {
			t.Errorf("eventDigit(%d) = %q,%v want %q", code, got, ok, want)
		}
	}
	if _, ok := eventDigit(16); ok {
		t.Error("event 16 (not DTMF) must not be a digit")
	}
}

// A key press arrives as several packets sharing one timestamp, the last three
// with the end bit; it must be reported once, at the first end packet.
func TestRelayReportsEachKeyPressOnce(t *testing.T) {
	var got []rune
	var sides []bool
	r := &relay{aToB: true, onDigit: func(fromA bool, d rune) { got = append(got, d); sides = append(sides, fromA) }}
	press := func(code byte, ts uint32) {
		for i := 0; i < 3; i++ {
			r.noteDigit([]byte{code, 10, 0, byte(i * 160)}, &rtp.Header{Timestamp: ts})
		}
		for i := 0; i < 3; i++ {
			r.noteDigit([]byte{code, 0x80 | 10, 3, 0}, &rtp.Header{Timestamp: ts})
		}
	}
	press(10, 1000)
	press(8, 2000)
	press(5, 3000)
	press(5, 4000) // the same key again is a new press
	if string(got) != "*855" {
		t.Fatalf("digits = %q, want *855", string(got))
	}
	for _, s := range sides {
		if !s {
			t.Fatal("digits from leg A must be reported as fromA")
		}
	}
	r.noteDigit([]byte{1, 0x80}, &rtp.Header{Timestamp: 5000}) // short packet
	if string(got) != "*855" {
		t.Fatalf("short packet reported a digit: %q", string(got))
	}
}

// Some senders give consecutive presses one timestamp; each press still counts.
func TestRelayDigitsSharingATimestamp(t *testing.T) {
	var got []rune
	r := &relay{onDigit: func(_ bool, d rune) { got = append(got, d) }}
	for _, code := range []byte{10, 8, 5, 5} {
		for i := 0; i < 4; i++ {
			r.noteDigit([]byte{code, 10, 0, 0}, &rtp.Header{Timestamp: 7680})
		}
		for i := 0; i < 3; i++ {
			r.noteDigit([]byte{code, 0x80 | 10, 3, 0}, &rtp.Header{Timestamp: 7680})
		}
	}
	if string(got) != "*855" {
		t.Fatalf("digits = %q, want *855", string(got))
	}
	// A press seen only by its end packets (the rest were lost) still counts.
	r.noteDigit([]byte{1, 0x80, 3, 0}, &rtp.Header{Timestamp: 9000})
	r.noteDigit([]byte{1, 0x80, 3, 0}, &rtp.Header{Timestamp: 9000})
	if string(got) != "*8551" {
		t.Fatalf("digits = %q, want *8551", string(got))
	}
}
