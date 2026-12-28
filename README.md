# VoIP PBX Server

**Version: v1.0.0** — see [CHANGELOG.md](CHANGELOG.md) for release history.

Go SIP PBX using [sipgo](https://github.com/emiago/sipgo) and [diago](https://github.com/emiago/diago).

Repository: [sappsys/VoIP_Server](https://github.com/sappsys/VoIP_Server)

## Features

- Extension registration (digest auth) via `extensions/*.toml`
- Extension-to-extension calls with caller display name (`P-Asserted-Identity`)
- SIP instant messaging (`MESSAGE`) between registered extensions
- SIP presence (`SUBSCRIBE`/`NOTIFY`) with online, offline, and busy (DND/in-call) states
- Offline message storage — messages to unregistered extensions are delivered on next register
- Web admin backup/restore — download or upload a `.tar.gz` of `config.toml`, extensions, and SQLite DB
- Call waiting and per-extension simultaneous call limits
- Hunt groups 500–599 (simultaneous / sequential) — web UI + SQLite
- Conferences 600–699 with PIN IVR (PIN optional) and audio mixing — web UI + SQLite
- SIP trunks (prefix 90–99 outbound) — add, edit and delete them in the web UI, or write them in `config.toml`; inbound routing via web UI
- Paging `*80`–`*99` — unicast intercom (default) or multicast per group
- Hold with music-on-hold (WAV loop), blind transfer (SIP REFER, or hang up after dialling the target), attended transfer
- H.264 video passthrough between two extensions that both have `video_enabled`
- Configurable star codes — redial, call return, transfer, park, DND (see below)
- Voicemail with greetings, PIN, message light (MWI) and playback in the web UI, for extensions and shared by hunt groups
- Call forwarding: always, busy, no answer, offline
- Menus ("press 1 for…") 700–799, opening hours with holidays
- Call recording, always or on request, with an announcement to both parties
- Login protection, blocked callers, and limits on outside calls per extension
- Searchable call log with CSV export; alerts when a trunk goes down
- Remote phonebook (Yealink/Grandstream XML) — web UI to manage, served at `/phonebook/directory.xml`
- **Dashboard** — extensions and trunks configured/registered, active calls (state, trunk, duration, park slots), one line per trunk (state, last check) and per extension (registered line: contact, transport, device, expiry); refreshes itself
- **Recordings** — recorded calls to play, download or delete (administrators)
- **Updates** — the PBX checks GitHub for a newer release a minute after it starts and then daily, shows it on the Dashboard, and installs it from **Backup/Update** with a restart (administrators)
- Web admin (default login `admin` / `admin`)

See [OPERATIONS.md](OPERATIONS.md) for star codes, Yealink setup, and troubleshooting.

## Quick start

```bash
cp config.example.toml config.toml
mkdir -p assets data extensions
./build.sh
./voip-server -config config.toml
```

`build.sh` produces a portable, statically linked binary for your current
platform in `bin/` and creates a `./voip-server` symlink pointing at it.

| Service | Default |
|---------|---------|
| SIP | UDP `0.0.0.0:5060` |
| Web UI | `http://localhost:7030` |

Music on hold is **not bundled** in this repo. After install, add your own royalty-cleared `.wav` files under `assets/moh/` (see [assets/moh/README.md](assets/moh/README.md)). You can also upload them on the web UI's Settings page (admins) and choose there which play and in what order, or in random order. Without such a playlist all tracks play in alphanumeric filename order. They loop. Use 8 kHz mono WAV for best phone compatibility.

## Numbering plan

| Range | Use |
|-------|-----|
| 100–499 | Extensions |
| 500–599 | Hunt groups |
| 600–699 | Conferences (PIN) |
| 700–799 | Menus (web-managed) |
| 90–99 + digits | Outbound via trunk prefix |
| 999, 112, 911 | Emergency call over a trunk, without prefix |
| *80–*99 | Paging groups (web-managed) |

## Configuration

| File / store | Purpose |
|--------------|---------|
| `config.toml` | Server, limits, web, trunks, **feature star codes** |
| `extensions/<ext>.toml` | Per-phone auth, DND state, video, call waiting |
| `data/pbx.db` (SQLite) | Hunt, conferences, paging, menus, opening hours, trunk inbound routes, call history, web users, settings |
| `data/voicemail/`, `data/menus/`, `data/recordings/` | Messages and greetings, menu greetings, recorded calls (always next to the database) |

### Feature star codes (`[features]` in config.toml)

Default codes (all configurable):

| Code | Feature |
|------|---------|
| `*66` | Redial last number you dialed |
| `*69` | Call return — dial last caller |
| `*77` | Attended transfer — hold other party, then dial target ext |
| `*85` | Park call (slot = your extension number): key it during the call, or dial it on a second line |
| `*86<ext>` | Retrieve parked call (e.g. `*86101`) |
| `*78` | DND on |
| `*79` | DND off |
| `*70` | Your voicemail; `*70<ext>` opens another mailbox with its PIN, `*70<group>` that of a hunt group |
| `*71<ext>` | Leave a message without ringing the phone; also `*71<group>` |
| `*72<number>` | Forward all calls; `*72` alone stops it |
| `*74<number>` / `*75<number>` / `*76<number>` | Forward when busy / on no answer / when the phone is offline |
| `*73` | Stop all forwarding |
| `*68` | Start or stop recording: key it during the call |

Example:

```toml
[features]
redial = "*66"
call_return = "*69"
transfer = "*77"
park = "*85"
park_retrieve = "*86"
dnd_activate = "*78"
dnd_deactivate = "*79"
voicemail = "*70"
voicemail_leave = "*71"
forward_always = "*72"
forward_cancel = "*73"
forward_busy = "*74"
forward_no_answer = "*75"
forward_offline = "*76"
record = "*68"
```

The codes from `voicemail` on are new. If your file does not have them, the defaults are used, except where
you already use the same code for something else.

`transfer_on_hangup` (default `true`): hanging up after dialling the target, with the
other call on hold, transfers the held party. Set it to `false` to end the held call instead.

Values may be written with or without `*`. Codes must be unique. Reload via web UI or restart after changes.

### Extension fields (`extensions/<ext>.toml`)

| Field | Description |
|-------|-------------|
| `extension` | Extension number (required) |
| `display_name` | Caller ID name |
| `password` | SIP digest password (required) |
| `enabled` | Allow registration and calls (default true) |
| `call_waiting` | Allow one extra call when at `max_simultaneous_calls` |
| `max_simultaneous_calls` | Per-extension active call limit (default from `[limits] max_calls_per_extension`, 5) |
| `video_enabled` | Allow video on calls with another extension that also has it |
| `voicemail` | Unanswered calls can leave a message |
| `voicemail_pin` | 4–15 digits that open the mailbox from other phones; without it only the extension's own phone can |
| `forward_always`, `forward_busy`, `forward_no_answer`, `forward_offline` | Number that gets the calls: extension, group, menu, or an outside number with the trunk's prefix |
| `ring_seconds` | How long the phone rings (default `[limits] ring_timeout_seconds`) |
| `outside_calls`, `outside_numbers` | Outside calls: empty (all), `"none"`, `"only"` or `"except"` the numbers that start with one of the list |
| `record_calls` | Empty (only with `*68`), `"outside"` or `"all"` |
| `dnd` | Do not disturb (usually toggled via `*78` / `*79`) |

### Trunks

Add trunks on the web UI's **Trunks** page (name, dial prefix `90`–`99`, server, transport, account,
register, keepalive). Registering and the keepalive are separate settings:

- **Register** (`register = true`) sends SIP REGISTER to the provider: that is how it learns where to
  send the account's calls, so a trunk must register to receive calls (unless the provider is set up
  to send calls to a fixed address). "Enabled" alone only lets the trunk be used.
- **Keepalive** (`keepalive = "options"` or `"off"`) pings the provider with OPTIONS every
  `keepalive_seconds`. It shows whether the provider answers, and keeps a NAT router's mapping open
  between registrations (a REGISTER refresh comes only about every 45 minutes).

New trunks do both. An old `keepalive = "register"` still works and means both. Each is stored in its own file in the trunks directory (`paths.trunks_dir`, default `trunks/`
next to `config.toml`; the files hold the provider password and are not world-readable). Trunks can
also be written in `config.toml` as `[[trunks]]`; those are shown on the page but changed only in the
file. Inbound routing for every trunk: web UI → Trunks page → SQLite.

The dashboard shows each trunk's state: `registered` (registration accepted by the
provider), `reachable` (not registering; provider answers the keepalive), `unreachable` / `register failed`,
`checking`, `not monitored` (neither registering nor keepalive) or `disabled`. "Trunks connected" counts the registered and
reachable ones.

Calls count as trunk calls when they come from the trunk's `server`, or from a host, address or
network listed in its `inbound_hosts` (for providers that send calls from other addresses).

Set `external_host` in `config.toml` to your PBX LAN/WAN IP for correct SDP (needed on hosts with several addresses, behind NAT, and by some phones).

### Who may call

- Callers that are neither an extension nor a trunk are refused (403).
- Star codes, paging and trunk calls need a request from the extension's registered address, or its password.
- Trunk callers cannot use star codes, paging or outbound trunks.
- An address that keeps failing to log in is blocked, and unwanted callers can be: see the **Security** page.
- `outside_calls` limits which outside numbers an extension can call, also by forwarding or transfer. The numbers in `[security] emergency_numbers` always work.
- Emergency numbers (999, 112 and 911 unless changed) can be dialled without a trunk prefix. They go out over the trunk chosen under "Emergency calls" on the Trunks page, or, if that one is down or none is chosen, over the first enabled trunk that is not down. If you have an extension with the same number, such as 112, that extension rings instead.

### Voice codecs

The PBX advertises these codecs in SDP (configurable via `[media] codecs` in `config.toml`):

| Codec | Config ID | Notes |
|-------|-----------|--------|
| G.711 μ-law | `PCMU` | Fully supported |
| G.711 A-law | `PCMA` | Fully supported |
| G.722 | `G722` | Wideband between two G.722 phones; 8 kHz when transcoded |
| G.729 / G.729A | `G729` | Transcoded when needed |
| G.723 6.3 kbps | `G723-63` | Payload type 4; passthrough only, both phones must use it |
| G.723 5.3 kbps | `G723-53` | Dynamic payload type 104; passthrough only |
| G.726 32 kbps | `G726-32` | Payload type 2 (RFC 3551) |
| G.726 16/24/40 kbps | `G726-16` / `G726-24` / `G726-40` | Dynamic payload types |

Two phones with the same codec are connected without transcoding; different codecs are transcoded. **G.723 is the exception**: there is no G.723 codec, so it only works between two phones that both use it, and not with hold music, tones, prompts or conferences. G.711 (PCMU/PCMA) is listed first by default for maximum compatibility. DTMF (`telephone-event`) is added automatically unless already configured.

By default the system picks the RTP ports. Set `rtp_port_start` and `rtp_port_end` under `[media]` to open a fixed range on a firewall; an audio call uses 4 ports, a video call 8. Changes need a restart.

## Dashboard

The **Dashboard** (the first page of the web admin) shows:

- Totals of extensions and trunks, configured and registered or connected
- Active calls: caller, callee, trunk, state (connected, on hold, transfer ready, parked or connecting) and how long, plus the park slots in use
- One line per trunk and one per extension, with its registration

Its live sections refresh every 5 seconds. Each user can change this on the **Settings** page, from every second to every minute, or switch it off. The call history, with search and CSV export, is on the **Calls** page; recorded calls are on the **Recordings** page. The current release version is shown in the nav bar and on the dashboard. The old `/status` address leads to the dashboard.

## Remote phonebook

A shared remote phonebook is served for IP phones (Yealink, Grandstream, and other `IPPhoneDirectory` XML clients):

```
http://<web-ip>:<web-port>/phonebook/directory.xml
e.g. http://192.168.1.100:7030/phonebook/directory.xml
```

- Manage entries (create / edit / delete) in the web UI under **Phonebook**.
- Entries are stored in SQLite; each has a name, number, and optional label.
- Numbers accept extensions (`101`), `user@host` (`302@192.168.2.121`), or SIP URIs (`sip:301@host`).
- The XML endpoint is **public** (no login), matching how phones fetch remote phonebooks.
- Static XML files dropped into `phonebook_dir` (default `phonebook/`) are also served at `/phonebook/<name>.xml`.

On a Yealink phone: **Directory → Remote Phone Book**, set the URL above.

## Project layout

```
cmd/voip-server/     Main entry
internal/config/     TOML loading, feature codes
internal/store/      SQLite persistence
internal/pbx/        SIP server, routing, star-code handlers
internal/call/       B2BUA bridge, registry, park, MOH, DND ring
internal/router/     Dial plan
internal/web/        Admin UI + remote phonebook XML
extensions/          Per-extension config
phonebook/           Optional static remote-phonebook XML files
deploy/              systemd unit
assets/              MOH audio
```

## Development

```bash
go test ./...
go test ./... -cover
go test -tags=integration ./test/integration/...
(cd third_party/diago && go test ./...)     # the vendored, patched SIP media library
./build.sh
```

### Building portable binaries

`build.sh` builds CGO-free, statically linked binaries (`-s -w -trimpath`) that
run without a specific glibc/musl and stamps the version via `-ldflags`. All
output goes to `bin/`.

```bash
./build.sh                 # current OS/arch (default) + ./voip-server symlink
./build.sh all             # full cross-compile matrix
./build.sh linux/amd64 windows/amd64 darwin/arm64   # explicit targets
./build.sh --list          # list supported matrix targets
```

Supported matrix: Linux (386/amd64/arm64/arm), Windows (386/amd64/arm64),
macOS (amd64/arm64). Here `386` is 32-bit x86 (i386/i686), `amd64` is x86-64/x64,
and `arm64` is 64-bit ARM. A `./voip-server` symlink in the project root always
points at the binary for the current host.

### Test tiers

| Tier | Scope | Location |
|------|--------|----------|
| 1 | Unit: router, config, store, call, media | `internal/*/*_test.go` |
| 2 | PBX handlers with mock dialer / ring hooks | `internal/pbx/*_test.go` |
| 3 | Hunt, conference, registrar, trunk, web auth | respective `internal/*/_test.go` |
| 4 | Simulated phones over loopback: calls, hold, transfer, conferences, video, trunks | `test/integration/` (`-tags=integration`) |

## systemd

Deploy to `/opt/voip-server` and manage the service:

```bash
sudo ./deploy/deploy.sh install      # build, install, enable, start
sudo ./deploy/deploy.sh update       # stop, replace binary, start
sudo ./deploy/deploy.sh start
sudo ./deploy/deploy.sh stop
sudo ./deploy/deploy.sh restart
sudo ./deploy/deploy.sh status
```

`install` copies assets and creates `config.toml` from `config.example.toml` only
when missing (upgrades keep your config, database, and extensions).

```bash
git pull
sudo ./deploy/deploy.sh update       # quick binary-only upgrade
# or: sudo ./deploy/deploy.sh install   # full upgrade (assets, unit, etc.)
```

Install options: `--no-build`, `--binary PATH`, `--no-start`, `--install-dir PATH`.
See `./deploy/deploy.sh --help`.

## Third-party credits

VoIP Server uses and depends on third-party open source software and audio assets:

- SIP/media: [sipgo](https://github.com/emiago/sipgo), [diago](https://github.com/emiago/diago) (vendored under `third_party/diago`), Pion RTP/RTCP/STUN/DTLS/SRTP modules, and Go `x/*` modules.
- Codecs/audio/config/storage: BurntSushi TOML, goertzel, G.711, G.722, G.726, G.729, MP3 decoding, Opus bindings, and modernc SQLite/libc support libraries.
- WebSocket/HTTP/support utilities: gobwas modules, Google UUID, digest auth, humanize, errors, anet, and related transitive Go modules listed in `go.mod` / `go.sum`.
- Bundled Asterisk English sound prompts are credited in `assets/sounds/CREDITS-*` and licensed under CC BY-SA in the bundled `assets/sounds/LICENSE-*` files.
- Music on hold is **not** included in the repository; supply your own WAV files locally (see `assets/moh/README.md`).

See `LICENSE` for third-party Go module notices and audio licensing pointers.
