package sdp

import (
	"strings"
	"testing"
)

const videoOffer = "v=0\r\no=- 1 1 IN IP4 10.0.0.9\r\ns=-\r\nc=IN IP4 10.0.0.9\r\nt=0 0\r\na=sendrecv\r\n" +
	"m=video 5006 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=inactive\r\n" +
	"m=audio 5004 RTP/AVP 0\r\nc=IN IP4 10.0.0.7\r\na=rtpmap:0 PCMU/8000\r\na=sendonly\r\n"

func TestAudioIgnoresOtherSections(t *testing.T) {
	sd := SessionDescription{}
	if err := Unmarshal(Audio([]byte(videoOffer)), &sd); err != nil {
		t.Fatal(err)
	}
	if d := sd.MediaDirection(); d != ModeSendonly {
		t.Errorf("direction %q, want that of the audio section", d)
	}
	ci, err := sd.ConnectionInformation()
	if err != nil || ci.IP.String() != "10.0.0.7" {
		t.Errorf("address %v %v, want that of the audio section", ci.IP, err)
	}
	if strings.Contains(strings.Join(sd.Values("a"), " "), "H264") {
		t.Error("video attributes leaked into the audio description")
	}
}

func TestSplitToleratesLineEnds(t *testing.T) {
	session, sections := Split([]byte("v=0\n\ns=-\nm=audio 1 RTP/AVP 0\na=x"))
	if session != "v=0\r\ns=-\r\n" || len(sections) != 1 || sections[0] != "m=audio 1 RTP/AVP 0\r\na=x\r\n" {
		t.Fatalf("got %q %q", session, sections)
	}
	if err := Unmarshal([]byte("v=0\n\ns=-\n"), &SessionDescription{}); err != nil {
		t.Fatal(err)
	}
}

func TestRejected(t *testing.T) {
	if got := Rejected("m=video 5006/2 RTP/AVP 96 97\r\na=x\r\n"); got != "m=video 0 RTP/AVP 96 97\r\n" {
		t.Fatalf("got %q", got)
	}
}
