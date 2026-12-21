// SPDX-License-Identifier: MPL-2.0

package sdp

import "strings"

// VoIP_Server patch: SessionDescription is a flat map, so the attributes of every
// media section end up in one list. These helpers keep sections apart.

// Split separates an SDP body into its session part and its media sections. Every
// part consists of complete lines ending in CRLF.
func Split(body []byte) (session string, sections []string) {
	var b strings.Builder
	first := true
	flush := func() {
		if first {
			session = b.String()
		} else {
			sections = append(sections, b.String())
		}
		first = false
		b.Reset()
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "m=") {
			flush()
		}
		b.WriteString(line)
		b.WriteString("\r\n")
	}
	flush()
	return session, sections
}

// IsAudio reports whether a media section is an accepted or offered audio stream.
func IsAudio(section string) bool {
	f := mediaFields(section)
	return len(f) > 3 && f[0] == "audio" && f[1] != "0"
}

// Rejected returns the section that declines the given one (RFC 3264 6).
func Rejected(section string) string {
	f := mediaFields(section)
	if len(f) < 4 {
		return ""
	}
	f[1] = "0"
	return "m=" + strings.Join(f, " ") + "\r\n"
}

func mediaFields(section string) []string {
	line, _, _ := strings.Cut(section, "\r\n")
	return strings.Fields(strings.TrimPrefix(line, "m="))
}

// Audio reduces an SDP body to what applies to its audio stream. Attributes and
// the address of the audio section win over those of the session.
func Audio(body []byte) []byte {
	session, sections := Split(body)
	audio := ""
	for _, s := range sections {
		if IsAudio(s) {
			audio = s
			break
		}
	}
	if audio == "" {
		return body
	}
	if strings.Contains(audio, "\r\nc=") {
		var b strings.Builder
		for _, line := range strings.SplitAfter(session, "\r\n") {
			if !strings.HasPrefix(line, "c=") {
				b.WriteString(line)
			}
		}
		session = b.String()
	}
	return []byte(session + audio)
}
