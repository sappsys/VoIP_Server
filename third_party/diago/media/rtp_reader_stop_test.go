package media

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// VoIP_Server patch: a read stopped with StopRTP stays stopped when a session swap
// came just before it. The swap's wake-up must not clear the stop's deadline.
func TestRTPPacketReaderStopAfterSwap(t *testing.T) {
	portStart, portEnd := RTPPortStart, RTPPortEnd
	RTPPortStart, RTPPortEnd = 0, 0
	t.Cleanup(func() { RTPPortStart, RTPPortEnd = portStart, portEnd })

	m := &MediaSession{Laddr: net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, Codecs: []Codec{CodecAudioAlaw}, Mode: "sendrecv"}
	require.NoError(t, m.Init())
	t.Cleanup(func() { m.Close() })
	reader := NewRTPPacketReaderSession(NewRTPSession(m))

	// A re-INVITE swaps the session while nobody reads, then the call stops reading.
	fork := m.Fork()
	reader.UpdateRTPSession(NewRTPSession(fork))
	require.NoError(t, fork.StopRTP(1, 0))

	done := make(chan error, 1)
	go func() {
		_, err := reader.Read(make([]byte, RTPBufSize))
		done <- err
	}()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(2 * time.Second):
		m.Close() // let the reader go
		t.Fatal("read stopped with StopRTP after a swap did not return")
	}

	// StartRTP lets it read again.
	require.NoError(t, fork.StartRTP(1))
	sender := &MediaSession{Laddr: net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, Codecs: []Codec{CodecAudioAlaw}, Mode: "sendrecv"}
	require.NoError(t, sender.Init())
	t.Cleanup(func() { sender.Close() })
	sender.SetRemoteAddr(&m.Laddr)
	go func() {
		_, err := reader.Read(make([]byte, RTPBufSize))
		done <- err
	}()
	pkt := []byte{0x80, 8, 0, 1, 0, 0, 0, 160, 0, 0, 0, 1, 'a', 'b'}
	deadline := time.After(2 * time.Second)
	for {
		_, _ = sender.WriteRTPRaw(pkt)
		select {
		case err := <-done:
			require.NoError(t, err)
			return
		case <-deadline:
			t.Fatal("no read after StartRTP")
		case <-time.After(20 * time.Millisecond):
		}
	}
}
