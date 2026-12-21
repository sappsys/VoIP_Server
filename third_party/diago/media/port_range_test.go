package media

import (
	"net"
	"testing"
)

func TestListenPairRangeWrapsAround(t *testing.T) {
	start, end := RTPPortStart, RTPPortEnd
	defer func() { RTPPortStart, RTPPortEnd = start, end; rtpPortOffset.Store(0) }()
	RTPPortStart, RTPPortEnd = 15990, 15995 // three pairs
	rtpPortOffset.Store(0)
	ip := net.IPv4(127, 0, 0, 1)
	open := func() (int, func()) {
		a, b, err := ListenPair(ip)
		if err != nil {
			t.Fatal(err)
		}
		return a.LocalAddr().(*net.UDPAddr).Port, func() { _ = a.Close(); _ = b.Close() }
	}
	p1, close1 := open()
	_, close2 := open()
	defer close2()
	_, close3 := open()
	defer close3()
	if _, _, err := ListenPair(ip); err == nil {
		t.Fatal("got a fourth pair out of three")
	}
	close1()
	p, done := open()
	defer done()
	if p != p1 {
		t.Fatalf("port %d, want the freed %d", p, p1)
	}
}
