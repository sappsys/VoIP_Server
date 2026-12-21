package media

import (
	"strings"
	"testing"
	"time"
)

// VoIP_Server: phones number dynamic codecs as they like, leave out rtpmap for
// static ones, and our own codec definitions may lack a frame duration.
func TestCodecNegotiation(t *testing.T) {
	old := SDPCodecPreferLocalOrder
	SDPCodecPreferLocalOrder = 1
	t.Cleanup(func() { SDPCodecPreferLocalOrder = old })

	mk := func(name string, pt uint8, dur int) Codec {
		return Codec{Name: name, PayloadType: pt, SampleRate: 8000, SampleDur: time.Duration(dur) * time.Millisecond, NumChannels: 1}
	}
	remote := make([]Codec, 6)
	n, err := CodecsFromSDPRead([]string{"4", "18", "97", "2", "95", "19"},
		[]string{"rtpmap:97 g726-16/8000/1", "rtpmap:95 telephone-event/8000"}, remote)
	if err != nil || n != 5 {
		t.Fatalf("parsed %d %v: %+v", n, err, remote[:n])
	}
	g722 := Codec{Name: "G722", PayloadType: 9, SampleRate: 8000} // no channels, no duration
	local := []Codec{CodecAudioUlaw, mk("G729", 18, 10), mk("G726-16", 111, 20), mk("G726-32", 2, 20), mk("G723", 4, 0), g722, CodecTelephoneEvent8000}
	m := &MediaSession{Codecs: local}
	if got := m.updateRemoteCodecs(remote[:n], true); got != 5 {
		t.Fatalf("matched %d: %+v", got, m.filterCodecs)
	}
	want := []struct {
		name string
		pt   uint8
		dur  time.Duration
	}{{"G729", 18, 10 * time.Millisecond}, {"G726-16", 97, 20 * time.Millisecond}, {"G726-32", 2, 20 * time.Millisecond}, {"G723", 4, 30 * time.Millisecond}, {"telephone-event", 95, 20 * time.Millisecond}}
	for i, w := range want {
		c := m.filterCodecs[i]
		if c.Name != w.name || c.PayloadType != w.pt || c.SampleDur != w.dur {
			t.Errorf("%d: got %s pt %d dur %v, want %+v", i, c.Name, c.PayloadType, c.SampleDur, w)
		}
	}

	m = &MediaSession{Codecs: []Codec{g722}}
	if m.updateRemoteCodecs([]Codec{CodecAudioG722}, false) != 1 || m.filterCodecs[0].SampleDur != 20*time.Millisecond {
		t.Errorf("codec without channel count or duration: %+v", m.filterCodecs)
	}
}

// The answer to our offer keeps our order, so hold does not change the codec.
func TestLocalOrderOnAnswer(t *testing.T) {
	old := SDPCodecPreferLocalOrder
	SDPCodecPreferLocalOrder = 1
	t.Cleanup(func() { SDPCodecPreferLocalOrder = old })
	m := &MediaSession{Codecs: []Codec{CodecAudioUlaw, CodecAudioAlaw, CodecAudioG722}}
	m.updateRemoteCodecs([]Codec{CodecAudioG722, CodecAudioAlaw, CodecAudioUlaw}, false)
	if len(m.filterCodecs) != 3 || m.filterCodecs[0].Name != CodecAudioUlaw.Name {
		t.Fatalf("got %+v", m.filterCodecs)
	}
	m.RestorePrimaryCodec(CodecAudioG722)
	if m.filterCodecs[0].Name != CodecAudioG722.Name || len(m.filterCodecs) != 3 {
		t.Fatalf("restore: %+v", m.filterCodecs)
	}
}

func TestSDPUsesCodecNames(t *testing.T) {
	ms := &MediaSession{Codecs: []Codec{
		{Name: "G726-16", PayloadType: 96, SampleRate: 8000, NumChannels: 1},
		{Name: "telephone-event", PayloadType: 97, SampleRate: 8000, NumChannels: 1},
		{Name: "iLBC", PayloadType: 101, SampleRate: 8000, NumChannels: 1},
	}}
	sdp := string(ms.LocalSDP(false))
	for _, line := range []string{"a=rtpmap:96 G726-16/8000\r\n", "a=rtpmap:97 telephone-event/8000\r\n", "a=fmtp:97 0-16\r\n", "a=rtpmap:101 iLBC/8000\r\n"} {
		if !strings.Contains(sdp, line) {
			t.Errorf("missing %q in\n%s", line, sdp)
		}
	}
}

// VoIP_Server: a phone that offers video must not confuse the audio negotiation.
func TestRemoteSDPIgnoresVideoAttributes(t *testing.T) {
	offer := "v=0\r\no=- 1 1 IN IP4 10.0.0.2\r\ns=-\r\nc=IN IP4 10.0.0.2\r\nt=0 0\r\n" +
		"m=audio 4000 RTP/AVP 96\r\na=rtpmap:96 G726-16/8000\r\na=sendrecv\r\n" +
		"m=video 4002 RTP/AVP 97\r\na=rtpmap:97 H264/90000\r\na=sendonly\r\n"
	m := &MediaSession{Codecs: []Codec{{Name: "G726-16", PayloadType: 111, SampleRate: 8000, SampleDur: 20 * time.Millisecond, NumChannels: 1}}, Mode: "sendrecv"}
	if err := m.RemoteSDP([]byte(offer), false); err != nil {
		t.Fatal(err)
	}
	if m.Raddr.Port != 4000 || m.mode != "sendrecv" || m.filterCodecs[0].PayloadType != 96 {
		t.Fatalf("port %d mode %s codecs %+v", m.Raddr.Port, m.mode, m.filterCodecs)
	}
}
