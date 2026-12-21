package diago

import "testing"

const localAudio = "v=0\r\nc=IN IP4 10.0.0.1\r\nm=audio 4000 RTP/AVP 0\r\na=sendrecv\r\n"

func TestCompleteSDP(t *testing.T) {
	video := "m=video 4002 RTP/AVP 96\r\n"
	offer := "v=0\r\nc=IN IP4 10.0.0.9\r\nm=video 5006 RTP/AVP 96\r\na=x\r\nm=audio 5004 RTP/AVP 0\r\n"
	accept := func(string) string { return video }
	session, audio := "v=0\r\nc=IN IP4 10.0.0.1\r\n", "m=audio 4000 RTP/AVP 0\r\na=sendrecv\r\n"
	for _, tc := range []struct {
		name, peer string
		f          MediaSectionFunc
		want       string
	}{
		{"audio only", "", nil, localAudio},
		{"offer with video", "", accept, localAudio + video},
		{"peer without video", "v=0\r\nm=audio 5004 RTP/AVP 0\r\n", accept, localAudio},
		{"declined in order", offer, nil, session + "m=video 0 RTP/AVP 96\r\n" + audio},
		{"accepted in order", offer, accept, session + video + audio},
	} {
		var c dialogCallbacks
		c.SetMediaSections(tc.f)
		c.sections.setPeerSDP([]byte(tc.peer))
		if got := string(c.sections.completeSDP([]byte(localAudio))); got != tc.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}
	var none *mediaSections
	if got := string(none.completeSDP([]byte(localAudio))); got != localAudio {
		t.Errorf("media without dialog: %q", got)
	}
}
