package pcmcodec

import (
	"strings"

	diagomedia "github.com/emiago/diago/media"
)

// TimestampTicks returns how far an RTP payload of n bytes advances the RTP clock
// (8 kHz for every supported codec, G.722 included: RFC 3551 4.5.2). It follows the
// payload, not the codec's nominal frame, because phones choose their own ptime.
func TimestampTicks(c diagomedia.Codec, n int) uint32 {
	switch strings.ToUpper(c.Name) {
	case "PCMU", "PCMA", "G722": // 64 kbit/s: one byte per tick
		return uint32(n)
	case "G729":
		ticks := n / g729FrameBytes * g729FrameSamples
		if n%g729FrameBytes == g729SIDBytes {
			ticks += g729FrameSamples
		}
		return uint32(ticks)
	case "G726-16":
		return uint32(n * 4)
	case "G726-24":
		return uint32(n * 8 / 3)
	case "G726-32", "G726":
		return uint32(n * 2)
	case "G726-40":
		return uint32(n * 8 / 5)
	case "G723": // 30 ms frames of 24 or 20 bytes
		if n%24 == 0 {
			return uint32(n / 24 * 240)
		}
		return uint32(max(1, n/20) * 240)
	}
	return c.SampleTimestamp()
}
