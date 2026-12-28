# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
From v1.0.0 releases are standard releases; earlier ones carried an `alpha` or `beta`
suffix.

## [v1.0.0] - 2026-12-28

The first standard release.

### Changed

- The Status page is removed: its active calls (with state, trunk, duration and park slots) are on the Dashboard, and the call history is on the Calls page. `/status` leads to the Dashboard
- Recordings has its own place in the menu, between Voicemail and Extensions, for administrators
- Backup is called Backup/Update in the menu

### Added

- Updates: the PBX checks for a newer release a minute after starting and then daily, and the Dashboard says when one is available. Backup/Update installs it: the program for this system is downloaded, checked against the release's SHA256SUMS, tried with `-version`, put in place (the old one kept as `voip-server.previous`), and the PBX restarts into it

## [v0.2.5beta] - 2026-12-28

### Added

- Inbound routing has its own panel on the Trunks page: one rule per trunk, each naming its trunk, with Edit (which can move a rule to a trunk without one) and Delete
- "When closed" (outside opening hours, on holidays, or while set to Closed) can be "No answer": no phone rings and the caller hears ringing for the ring time, then busy tone
- Trunk registrations carry the User-Agent `Voip-Server`, so they can be told apart in the provider's list of registered devices

### Changed

- Every destination is chosen in two steps: the kind (extension, hunt group, menu, conference, voicemail or another number), then which of the configured ones

### Fixed

- A provider that delivers one call twice, from two servers with two Call-IDs, rang the phones twice and logged two calls. A second copy that arrives from the same trunk, from the same caller to the same number, while the first is still in progress is now refused with 482 Loop Detected
- Calls to a wrong number, to the caller's own number, rejected as busy, or from a disabled extension were missing from the call log. They are logged with the result "wrong number", "busy" or "not allowed", which the Calls page can filter on
- Stopping the PBX, or changing or disabling a trunk, left its registration at the provider until it expired, so after a restart calls could arrive twice for up to an hour. The registration is now removed, for this PBX's own contact only

## [v0.2.4beta] - 2026-12-21

### Added

- How often the Dashboard and Status pages refresh can be chosen on the Settings page: every 1, 2, 5, 10, 30 or 60 seconds, or off. Saved per user account; 5 seconds stays the default
- Multicast paging in the formats of different phones: basic (plain RTP, all makes), Yealink, Grandstream and Polycom channels, Polycom push-to-talk and Linksys/Cisco SPA. Chosen per group on the Paging page, which offers the channels those phones have
- Callers of a multicast page hear a beep when the phones are ready, and again if their own phone stops sending sound in the first seconds, as some apps do while they start the microphone
- Voicemail for each extension: a greeting (recorded on the phone, from the web UI, or uploaded), `*70` to listen, a message light on the phones (MWI), and a Voicemail page with playback. A PIN opens the mailbox from other phones and from outside. Users who are not administrators see only the mailbox of the extension set in their account
- Shared voicemail for hunt groups: takes the calls nobody in the group answers, lights the message light of every member, and opens from any phone with `*70` and the group's number, e.g. `*70500`. An optional PIN limits it to members
- Call forwarding: always, when busy, on no answer and when the phone is offline, to an extension, a group or an outside number. Set with `*72` to `*76` or on the Extensions page. How long the phone rings can be set per extension
- Login protection: an address that fails to log in 10 times in 10 minutes, as a phone or on the web pages, is blocked for an hour. The limits, exceptions and the list of blocked addresses are on the new Security page
- Limits on the outside numbers an extension can call: none, only some or all except some. They apply to forwarding and transfers too. Emergency numbers always work
- Opening hours with a weekly timetable, holidays and a manual open/closed switch. Each trunk's route has a destination for calls while closed
- Blocked callers: numbers, beginnings of numbers and withheld numbers, with a Block button in the call log
- Menus ("press 1 for…") on 700–799, with an optional direct dial of extensions
- Unanswered calls to a hunt group or from a trunk can go to another number
- Calls page: search the call log by number, name, date, direction and result, and export it as CSV. The log now has the result and length of each call
- Call recording, per extension or with `*68` during a call. Both parties hear an announcement first, unless it is switched off. Recordings are deleted after 90 days by default
- An alert when a trunk goes down and when it is back: on the web pages, as a text message to phones, and to a webhook
- Multicast paging groups can use G.722 instead of G.711 µ-law. Phones play a basic page only in the codec they are set to. Existing groups stay on G.711 µ-law
- Emergency numbers (999, 112, 911) can be dialled without a trunk prefix. The Trunks page chooses which trunk they use; if it is down, they go over the first enabled trunk that is not

### Changed

- The web UI's navigation has a line of its own under the title
- Backups include voicemail and menu greetings; voicemail messages are optional

### Fixed

- A number chosen for a trunk's route, a hunt group, a menu or a forwarding could only be set back to the default by emptying the field, and the list then hid the other choices. These are dropdowns now, with the default first and "Another number…" last
- The trunk form accepted dial prefixes that never worked, such as 9. The prefix is now chosen from the unused numbers 90–99
- The Channel of a multicast paging group had no effect: pages always went out as plain RTP (channel 0), so phones listening on another channel ignored them. Existing groups with a channel now use the Yealink format
- A multicast page stopped while the caller's phone sent nothing during silence; silence is sent instead

## [v0.2.3beta] - 2026-12-21

### Added

- Settings page in the web UI. Every user can choose one of seven themes and Light, Dark or Auto (follows the device); Light/Dark/Auto is also in the top bar of every page. The choice is saved per user account
- Music on hold can be managed on the Settings page (admins): listen, upload, download and delete WAV files, and choose which play and in what order (drag the rows or use the arrows), or in random order. The choice is stored as `playlist.txt` in the MOH directory and is part of backups that include MOH; without it all files play by name, as before
- New web UI design: light and dark versions, a navigation bar that stays in view and marks the current page, layouts for phones, and a new logo. It still loads nothing from the internet
- Trunks can be added, edited and deleted on the web UI's Trunks page, like extensions. Registering and the OPTIONS keepalive are separate settings there (`register = true`, `keepalive = "options"`/`"off"`); the form says that registering is what lets calls in, and new trunks do both. The old `keepalive = "register"` still loads, as both. Each is stored in `trunks/trunk-<id>.toml` (`paths.trunks_dir`); trunks in `config.toml` are shown read-only. Backups include the trunk files
- Dashboard: trunks configured and connected next to the extension totals; a live panel with one line per trunk (state, since, last check, calls, detail) and one with one line per extension (registered line: contact, transport, source, device, registered since, expiry, calls)
- Status page: the same trunk and extension panels, a Trunk column in active calls, and a Trunk calls panel (calls over trunks now and the last 20 logged)

### Fixed

- The server could crash while shutting down if a SIP request (transfer progress, hold, keepalive) was still waiting for its reply
- Restored backup files were world-readable; they are written mode 0640 (config, extensions and trunks hold passwords)
- Trunk calls through a NAT router had no audio, and the caller stayed on the line after the extension hung up: the provider was told the PBX's private address, so its ACK never arrived. The PBX now takes its public address and port from the provider's replies and uses them on trunk calls; phones still get `external_host`
- Hanging up a call whose ACK never arrived sends BYE to the caller
- Trunk registration failed at random with 401 when the provider's name stands for several servers: the login reply could go to a different server than the challenge came from. Requests now stay on one server and move on when it stops answering; the keepalive pings all of them
- Edit and Delete buttons in web UI tables stay side by side
- Routing a trunk to "All extensions" clears the target and hides its box
- Registering and the keepalive were one setting (`keepalive = "register"` or `"options"`), so a registered trunk sent nothing between registrations (about every 45 minutes) and a NAT router closed the way in for the provider's calls. They are now separate: a trunk can register and be pinged with OPTIONS every `keepalive_seconds`

## [v0.2.2beta] - 2026-12-21

### Fixed

- Park (`*85`) keyed during a call did nothing: only `*85` dialled as a new call parked. Keyed during the call (RFC 4733 DTMF), it now parks the call in the keying extension's slot. The digits still reach the other party

## [v0.2.1beta] - 2026-12-21

### Added

- Transfer by hanging up after dialling the target (REQ-XFER-2), also while it rings; `[features] transfer_on_hangup`
- Multicast paging
- `inbound_hosts` for trunks whose provider calls from other addresses
- `[media] rtp_port_start` / `rtp_port_end`, a fixed port range for firewalls
- Conference rooms without a PIN
- Clean shutdown: SIGTERM hangs up all calls
- Registrations survive a restart, so phones can be called at once instead of after their next REGISTER
- Half a second of silence before announcements, while the phone opens its audio
- A `call ended` log line for every call from an extension or trunk: who called whom, the route, how long it lasted, whether a phone answered, ring and talk time, and the SIP status if the PBX refused it

### Fixed

- Calls stay up after transfer, park and retrieve when the party that arranged them hangs up
- A failed transfer gives the call back instead of dropping it
- Resuming within about two seconds of holding left the call silent
- G.729 and G.723 could never be negotiated; phones with their own dynamic payload numbers (G.726) were not heard
- One RTP packet of an unexpected payload type could block a call's audio for good
- A stray packet reaching a call's media port before the phone's own audio could leave the call silent in one direction (phones behind NAT)
- A conference could lock up when a participant put it on hold
- G.729 data race between simultaneous calls
- Malformed SIP, SDP or RTP no longer stops the server
- Video is set up with the call, without extra re-INVITEs; `external_host` is no longer needed for it
- `[[web.users]]` in `config.toml` was ignored; passwords changed in the web UI now survive a restart
- The web UI reports failed saves instead of hiding them, and works without internet access
- `deploy.sh` always builds, and stops if the build fails

### Changed

- **Callers that are neither an extension nor a trunk are refused.** Star codes, paging and trunk calls need a registered address or the password
- Video needs `video_enabled` on both extensions
- The ring timeout of a sequential hunt group applies to each member
- Parking on an occupied slot is refused
- `extensions/example.toml` is never loaded as an extension
- An empty or default `session_secret` is replaced by a random one, so logins end at a restart
- Keepalive intervals of 0 turn the keepalive off
- G.723 is offered last
- diago upgraded from v0.29.0 to v0.42.2 and sipgo from v1.4.0 to v1.7.5. Our remaining diago changes are listed in `third_party/diago/VOIP_SERVER_PATCHES.md`

## [v0.2.0beta] - 2026-07-04

[Release](https://github.com/sappsys/VoIP_Server/releases/tag/v0.2.0beta)

First public **beta** release. Supersedes prior alpha tags (`v0.1.3alpha`–`v0.1.6alpha`), which were removed from GitHub.

### Added

- Third-party notices in `LICENSE` (Go modules, vendored diago/MPL-2.0, Asterisk CC BY-SA pointers)
- `assets/moh/README.md` — MOH is user-supplied; not published in the repo

### Changed

- Public-repo licensing: hold music and unclear third-party audio are not bundled; Asterisk English prompts remain with bundled LICENSE/CREDITS files
- Deploy installs root `LICENSE` and MOH README alongside assets

### Included from prior alpha work

- Go SIP PBX with hold/MOH, PCM bridge, conferences, hunt groups, web admin, integration tests (`REQUIREMENTS.md`)
- Conference hold no longer triggers solo MOH when two+ participants are admitted (REQ-CONF-5)
- Phone-initiated hold with dial tone + MOH on first press; unhold codec/bridge fixes

## [v0.1.6alpha] - 2026-07-04

(Superseded by v0.2.0beta — release removed from GitHub.)

### Fixed

- Conference hold no longer starts Music on Hold when two or more participants are admitted; held phones remain in the room (REQ-CONF-5)
- Conference mixer refreshes on hold/unhold media updates without treating hold as a participant leaving

## [v0.1.5alpha] - 2026-07-04

[Release](https://github.com/sappsys/VoIP_Server/releases/tag/v0.1.5alpha)

### Added

- Phone-initiated hold: holder hears dial tone, held party hears MOH on first press (real IP phone / unregistered caller path)
- PCM transcoding bridge with requirement tests for hold, transfer, conference, and mixed-codec calls
- `REQUIREMENTS.md` traceability for hold, bridge, and signalling behaviour
- Symmetric RTP (`RTPNAT`) for unregistered callers and NAT-learned media paths
- Regional dial/busy/ring tone profiles via `[tones]` in `config.toml`
- MP3 voice prompt playback where supported

### Fixed

- Hold entry taking 7+ seconds: dial tone on recvonly phone-hold leg without a racing server re-INVITE
- Hold release during slow entry leaving MOH running or activating hold after the user already released
- Corrupted audio after unhold: re-INVITE codec reorder (e.g. G722 before PCMU) no longer breaks the PCM bridge
- Pre-hold bridge codecs restored before bridge restart on unhold
- MOH and dial tone via pcmcodec RTP path for G722 and post-hold SDP churn

## [v0.1.4alpha] - 2026-07-02

[Release](https://github.com/sappsys/VoIP_Server/releases/tag/v0.1.4alpha)

### Added

- SIP instant messaging (`MESSAGE`) relay between registered extensions (text/plain and other content types)
- SIP presence via `SUBSCRIBE`/`NOTIFY` with PIDF XML (`open` / `closed` / `busy`)
- Offline message queue in SQLite, delivered when the recipient registers
- Admin backup/restore of `config.toml`, extensions, SQLite database, and optional MOH/phonebook files
- Trunk keepalive: per-trunk SIP `OPTIONS` pings (`keepalive_seconds`, default 30s) and optional `keepalive = "register"` with `register_expiry_seconds` (default 3600s); OPTIONS use the bound SIP socket for NAT pinholes
- Conference MOH: music on hold plays when only one participant is in a conference room; mixing starts when a second person joins
- MOH fallback finds `assets/moh.wav` when `assets/moh/` is empty; conference answers before PIN collection
- Configurable voice prompts via `[sounds]` in `config.toml`: busy (no call waiting), invalid/unknown number, conference PIN request, conference PIN incorrect (with re-request, up to 3 attempts), extension unavailable, and extension prompt for park retrieve (`*86` without slot)
- Dual DTMF detection for PIN/extension entry: RFC 2833 (`telephone-event`) and in-band G.711 tones
- WAV resampling for MOH/prompts: non-8 kHz stereo files are converted automatically for G.711 playback

### Fixed

- Conference PIN rejected when phones send DTMF on negotiated `telephone-event` PT (e.g. 95) instead of default 101; codec list patched at answer time
- PIN and extension digit entry require `#` to submit (timeout without `#` no longer accepted)
- MOH sounding like noise: resampled PCM now encoded to G.711 (`audio/pcm`) instead of sent as raw RTP
- MOH playback loop calling `Play()` repeatedly on the same file, causing cutouts and early stop
- Outbound hold MOH using raw WAV bytes without decode/encode

## [v0.1.3alpha] - 2026-07-02

[Release](https://github.com/sappsys/VoIP_Server/releases/tag/v0.1.3alpha)

### Added

- Configurable log level via `[logging] level` in `config.toml` (`debug`, `info`, `warn`, `error`)
- SIP OPTIONS keepalive for registered extensions (`options_keepalive_seconds`, default 30s)
- `DialTarget()` for outbound INVITE routing (URI, destination host:port, transport from Contact)
- NAT-aware contact rewrite when packet source differs from Contact host/port
- Cancel button on web Edit forms (extensions, hunt, conferences, paging, users, phonebook)
- `utils/test-*.sh` tiered test runners and extension-to-extension integration test
- `SIPBindHost()` — uses `external_host` when `bind_host` is all-interfaces (Docker/multi-homed fix)

### Changed

- Symmetric SIP routing for extension-to-extension, hunt, paging, and transfer outbound legs
- Outbound INVITE uses `SetDestination()` with registered contact dial targets
- Registrar expiry bounds, binding GC, and debug logging for REGISTER/OPTIONS
- `config.example.toml` documents `external_host` for multi-homed and Docker hosts

### Fixed

- Extension-to-extension calls failing with `bind: address already in use` when `bind_host = 0.0.0.0` and Docker bridge was selected for outbound SIP
- Phones appearing offline / calls not connecting due to NAT contact and outbound routing issues
- RTP/media bind IP now follows `external_host` instead of auto-picked docker0 on wildcard bind

## [v0.11alpha] - 2026-07-02

[Release](https://github.com/sappsys/VoIP_Server/releases/tag/v0.11alpha)

### Added

- Dark themed web control panel with panels, stat cards, and aligned form layouts
- Admin vs view-only (`user`) web roles with server-side enforcement
- Per-row **Edit** actions for extensions, hunt groups, conferences, paging groups, web users, and phonebook entries
- VoIP favicon, logo, and PWA manifest assets under `/web/*`
- `build.sh` for portable CGO-free binaries (current arch + full cross-compile matrix)
- Web tests for PRG redirects, role-based access, edit flows, and static assets

### Changed

- Default web UI listen port from `8080` to `7030`
- Form saves use POST + redirect (PRG) instead of HTMX full-page swaps, fixing duplicate layouts
- Phonebook admin uses the same Edit + bottom form pattern as other artifact pages
- README documents portable builds and updated quick-start paths

### Fixed

- Duplicate page headings when saving settings via the web UI
- View-only users no longer see admin mutation controls

## [v0.10alpha] - 2026-07-02

[Release](https://github.com/sappsys/VoIP_Server/releases/tag/v0.10alpha)

### Added

- Initial tagged alpha release of the Go SIP PBX (sipgo / diago)
- Extension registration with digest auth via `extensions/*.toml`
- Extension-to-extension calls, call waiting, and per-extension simultaneous call limits
- Hunt groups (500–599), conferences with PIN IVR (600–699), and paging (`*80`–`*99`)
- SIP trunks with outbound prefix routing and inbound routing via web UI + SQLite
- Music on hold from looping WAV playlists; blind and attended transfer; call park
- Configurable star codes (redial, call return, transfer, park, DND)
- Remote Yealink/Grandstream phonebook at `/phonebook/directory.xml`
- Web admin UI with live **Status** page (registered extensions, active calls, parked calls)
- Call audit log with filters for internal, inbound trunk, and outbound trunk calls
- Codec negotiation: PCMU, PCMA, G722, G723, G729, G726
- Portable statically linked release binaries for Linux, Windows, and macOS
