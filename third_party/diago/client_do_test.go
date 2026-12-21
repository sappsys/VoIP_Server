package diago

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

func TestAnsweredNeverReturnsNothing(t *testing.T) {
	if res, err := answered(nil, nil); res != nil || err == nil {
		t.Fatalf("%v, %v", res, err)
	}
}

// Closing the client while requests wait for a response must give each an error.
func TestClientDoWhileClosing(t *testing.T) {
	silent, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	for range 20 {
		ua, err := sipgo.NewUA()
		if err != nil {
			t.Fatal(err)
		}
		client, err := sipgo.NewClient(ua)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := sip.NewRequest(sip.OPTIONS, sip.Uri{Host: "127.0.0.1", Port: silent.LocalAddr().(*net.UDPAddr).Port})
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if res, err := ClientDo(ctx, client, req); res == nil && err == nil {
					t.Error("neither response nor error")
				}
			}()
		}
		time.Sleep(20 * time.Millisecond)
		_ = ua.Close()
		wg.Wait()
	}
}
