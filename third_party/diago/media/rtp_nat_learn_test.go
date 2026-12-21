package media

import (
	"net"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

// VoIP_Server patch: symmetric RTP learns the phone's address from the call's own
// media only. An RTCP packet on the RTP port (payload type 72 to an RTP parser)
// must not take its place.
func TestRTPNATLearnsOnlyCallMedia(t *testing.T) {
	portStart, portEnd := RTPPortStart, RTPPortEnd
	RTPPortStart, RTPPortEnd = 0, 0
	t.Cleanup(func() { RTPPortStart, RTPPortEnd = portStart, portEnd })

	newSession := func() *MediaSession {
		m := &MediaSession{Laddr: net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, Codecs: []Codec{CodecAudioAlaw}, Mode: "sendrecv"}
		require.NoError(t, m.Init())
		t.Cleanup(func() { m.Close() })
		return m
	}
	pbx, phone := newSession(), newSession()
	pbx.RTPNAT = RTPNATSymetric
	pbx.SetRemoteAddr(&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}) // the SDP address, behind NAT

	stray, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer stray.Close()
	// RTCP sender report: version 2, packet type 200 (payload type 72 to RTP).
	sr := make([]byte, 28)
	sr[0], sr[1], sr[3], sr[7] = 0x80, 200, 6, 1
	_, err = stray.WriteTo(sr, &pbx.Laddr)
	require.NoError(t, err)

	phone.SetRemoteAddr(&pbx.Laddr)
	require.NoError(t, phone.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 8, SequenceNumber: 1, SSRC: 7}, Payload: []byte("audio")}))

	buf := make([]byte, RTPBufSize)
	for i := 0; i < 2; i++ {
		require.NoError(t, pbx.rtpConn.SetReadDeadline(time.Now().Add(2*time.Second)))
		_, _ = pbx.ReadRTP(buf, &rtp.Packet{})
	}
	learned := pbx.learnedRTPFrom.Load()
	require.NotNil(t, learned)
	require.Equal(t, phone.Laddr.String(), learned.String())
}
