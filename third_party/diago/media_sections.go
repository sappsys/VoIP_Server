// SPDX-License-Identifier: MPL-2.0

package diago

import (
	"strings"
	"sync"

	"github.com/emiago/diago/media/sdp"
)

// VoIP_Server patch.
//
// diago negotiates one audio stream. An answer must nevertheless contain a section
// for every section of the offer, in the same order (RFC 3264 6); phones that offer
// video reject or misread an answer without it. Sections diago does not handle are
// declined unless a MediaSectionFunc takes care of them.

// MediaSectionFunc supplies the SDP section for a stream other than the audio.
// remote is the peer's section, or "" for the first offer to the peer. It returns a
// complete section ("m=..." and attributes, CRLF line ends), or "" for none.
type MediaSectionFunc func(remote string) string

// mediaSections is kept by the dialog and shared with its media.
type mediaSections struct {
	mu      sync.Mutex
	f       MediaSectionFunc
	peerSDP []byte
}

// SetMediaSections makes f responsible for the non-audio streams of the dialog. On
// an outgoing call set it before Invite, on an incoming call before Answer.
func (c *dialogCallbacks) SetMediaSections(f MediaSectionFunc) {
	c.sections.mu.Lock()
	c.sections.f = f
	c.sections.mu.Unlock()
}

// setPeerSDP remembers the peer's last SDP: later offers repeat its sections.
func (s *mediaSections) setPeerSDP(body []byte) {
	if s == nil || len(body) == 0 {
		return
	}
	s.mu.Lock()
	s.peerSDP = body
	s.mu.Unlock()
}

// completeSDP adds the sections besides the audio to a local audio description.
func (s *mediaSections) completeSDP(local []byte) []byte {
	if s == nil {
		return local
	}
	s.mu.Lock()
	peer, f := s.peerSDP, s.f
	s.mu.Unlock()

	if len(peer) == 0 {
		if f == nil {
			return local
		}
		return append([]byte(nil), string(local)+f("")...)
	}
	_, remote := sdp.Split(peer)
	if len(remote) < 2 {
		return local
	}
	session, own := sdp.Split(local)
	if len(own) == 0 {
		return local
	}
	var b strings.Builder
	b.WriteString(session)
	audio := false
	for _, section := range remote {
		if !audio && sdp.IsAudio(section) {
			audio = true
			b.WriteString(own[0])
			continue
		}
		out := ""
		if f != nil {
			out = f(section)
		}
		if out == "" {
			out = sdp.Rejected(section)
		}
		b.WriteString(out)
	}
	if !audio {
		return local
	}
	return []byte(b.String())
}
