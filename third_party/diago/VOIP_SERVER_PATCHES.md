# VoIP_Server patches to diago

This is diago v0.42.2 (with sipgo v1.7.5) as published, plus the changes below. Each is
marked `VoIP_Server patch` in the source. To upgrade: copy the new release over this
directory, then carry over the changes upstream has not made itself, and run
`go test ./...` here and the VoIP_Server suites.

## Dialogs

- `Media()` and `MediaSession()` on server and client dialogs: a PBX keeps the dialog and
  needs its audio again on hold, transfer and park. `InitMediaSession` on a dialog lets
  tests attach audio to a dialog without SIP state.
- `SetMediaSections` / `InviteOptions.MediaSections` (`media_sections.go`,
  `media/sdp/sections.go`): SDP sections other than audio (video) are offered and
  answered by the PBX; diago handles only the audio.
- `DialogMedia.SetOnMediaUpdate`: a transferred leg gets the re-INVITE handling of
  its new call.
- `ReInviteMediaMode`, `DialogClientSession.SetCodecs`: hold re-INVITEs from the PBX.
- After `Unhold`, a sendonly or inactive offer from the phone is refused with 488 (the
  PBX's dial-tone offer crossing the user's release).
- A client re-INVITE answered without Contact does not crash.
- `waitAnswer` keeps waiting after sipgo's limit of ten provisional responses (phones
  that repeat 180 Ringing).
- `WithReferHandler` (`refer_request.go`): the PBX handles REFER itself.
- `SetAdvertisedAddress` (`advertise.go`) on server and client dialogs: the Contact and
  SDP address of one call, for a provider that reaches the PBX at its public address
  while phones use the private one.
- `Hangup` of an answered call whose ACK never came sends BYE (`advertise.go`,
  `hangupUnacked`). Upstream sent 480 after the 200, and the caller stayed on the line.
- Request handlers recover from panics; requests without From or To are logged safely.
- `ContactBehindNAT` (`nat_contact.go`): a phone behind NAT is reached at the address
  its request came from. `MediaConfig.RTPNAT` sets symmetric RTP for all calls; an
  option value of 0 keeps it.

- A request always gives a response or an error (`client_do.go`). sipgo's `Do` can return
  neither when the transaction is terminated from elsewhere, and the caller crashed. Test:
  `client_do_test.go`.

## Media

- Codec matching ignores name case and treats no channel count as one. A codec without
  a frame duration takes it from the configured codec.
- Static payload types 2 (G.726-32) and 4 (G.723) are known without an rtpmap.
- With `SDPCodecPreferLocalOrder`, the local codec order also applies to answers to our
  offers (a phone answering a hold re-INVITE).
- `SetNegotiatedMode`, `RestorePrimaryCodec`: hold and resume without a second
  re-INVITE. A sendrecv offer is answered sendrecv unless local media is inactive.
- `Fork` keeps the RTP and RTCP addresses learned for symmetric RTP.
- Symmetric RTP learns the phone's address only from packets of a negotiated payload
  type. A stray RTCP packet or RTP of an older call on a reused port was taken as the
  phone's address, and the call lost audio in one direction. Test:
  `rtp_nat_learn_test.go`.
- `ListenPair`: an RTP/RTCP port pair for video inside the configured port range.
- A read stopped with `StopRTP` stays stopped when a session swap (re-INVITE) came just
  before it. Upstream's swap wake-up cleared the stop's deadline too, so a reader could
  block for good: a conference put on hold locked up. Test: `rtp_reader_stop_test.go`.
- An RTP packet of inconsistent length is dropped instead of panicking. A writer with
  its clock disabled does not crash.

## Tests

`bridge_test.go` and `dialog_client_session_test.go` give tests that ran on the same
fixed port their own ports (5094, 15062, 15064). The port was still held by the test
before them, so the suite failed or hung at random.
