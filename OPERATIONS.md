# Operations Guide

Day-to-day use of the VoIP PBX: star codes, phones, and troubleshooting.

## Star codes

All codes are configurable in `config.toml` under `[features]`. Defaults below.

### Making calls

| Dial | Action |
|------|--------|
| `*66` | **Redial** — calls the last number you dialed |
| `*69` | **Call return** — calls back whoever last called you |

History is stored in SQLite (`extension_call_history`).

### Transferring calls

| Dial | Action |
|------|--------|
| `*77` | **Attended transfer** — puts the other party on hold (MOH), then dial the target extension to complete |
| `*85` | **Park** — parks the call; slot is your extension number |
| `*86<ext>` | **Retrieve** — connect to a call parked by extension `<ext>` (e.g. `*86101`) |

**Attended transfer flow**

1. You are on a call with party B.
2. Dial `*77` (you may get a brief confirmation; other party hears hold music).
3. Dial extension C (e.g. `103`).
4. B is bridged to C; your legs drop.

**Park flow**

1. On a call, dial `*85`.
2. Other party is on hold with MOH at your extension slot (e.g. 101).
3. Anyone dials `*86101` to pick up that parked call.

Blind transfer also works in two other ways:

- the phone’s transfer key (SIP REFER);
- put the call on hold, dial the target, and hang up, while it rings or after it answers. Set `transfer_on_hangup = false` under `[features]` to turn this off.

If the target is busy or does not answer, a transfer by REFER or `*77` gives you the call back.

A park slot holds one call. Parking on an occupied slot is refused.

### Do not disturb

| Dial | Action |
|------|--------|
| `*78` | **DND on** — callers hear ringing; your phone never rings |
| `*79` | **DND off** |

DND state is saved in `extensions/<your-ext>.toml` (`dnd = true/false`).

In a sequential hunt group the ring timeout applies to each member in turn.

Hunt groups skip members who are on DND. If every member is on DND, the caller rings with no answer.

### Voicemail

| Dial | Action |
|------|--------|
| `*70` | Listen to your messages |
| `*70<ext>` | Open another mailbox; asks for its PIN |
| `*70<group>` | Listen to the messages of a hunt group, e.g. `*70500` |
| `*71<ext>` | Leave a message without ringing the phone; also `*71<group>` |

Switch voicemail on in the settings of an extension (web UI → Extensions). It takes calls that are not answered, that come while the phone is busy, offline or on do not disturb, and calls that a forwarding could not deliver.

While listening: **5** repeats, **4** goes back, **6** goes on, **7** deletes, **0** records your greeting, **#** ends. New messages come first. After the last one, **0** records the greeting.

- From outside: call the extension, press `*` during the greeting and enter the PIN. A mailbox without a PIN cannot be opened this way. After 10 wrong PINs in a row it stays closed to other phones for an hour.
- Callers can press `#` to skip the greeting, and `#` again when they have finished.
- The phone's message light needs no setup on most phones. On a Yealink, set **Account → Advanced → Voice Mail** to `*70` so that its message key dials the mailbox.
- A mailbox holds 100 messages of up to 3 minutes; change this under `[voicemail]` in `config.toml`.
- Administrators can open every mailbox in the web UI. Other users see the mailbox of the extension set in their account.
- Deleting an extension deletes its messages and greeting: its number may be given to somebody else.

#### Shared voicemail of a hunt group

The voicemail of the members does not take calls to a group. Switch on **Shared voicemail** in the settings of the group (web UI → Hunt), and the group has a mailbox for the calls nobody answers. If the group also has a number under "If nobody answers", that is tried first.

- The message light of every member goes on. It goes off for all when one of them has listened: the messages are shared, and so is deleting them.
- `*70<group>` works from every phone of the PBX. With a PIN, phones that are not in the group have to enter it. From outside the mailbox opens only with a PIN.
- `*70` on a member's phone plays the group's new messages after its own.
- Only members, and callers who entered the PIN, can record the group's greeting on the phone.
- In the web UI, administrators and the users of the members' extensions see the mailbox.
- To send a trunk's unanswered calls there without a group ringing, use `*71<group>` as the trunk's "If nobody answers" or "When closed" number.

### Call forwarding

| Dial | Action |
|------|--------|
| `*72<number>` | Forward all calls |
| `*74<number>` | Forward when busy or on do not disturb |
| `*75<number>` | Forward if nobody answers |
| `*76<number>` | Forward while the phone is offline |
| `*72`, `*74`, `*75`, `*76` | Stop that forwarding |
| `*73` | Stop all forwarding |

For an outside number, dial it as you would call it, with the trunk's prefix: `*729007700900123`. The call to it goes out over your trunk and is charged to you.

- A call to a hunt group, or from a trunk that rings all extensions, does not follow the forwarding of its members.
- Transfers follow "forward all calls" only.
- An extension cannot forward to a number it may not call.
- Calls that would go round in circles end with busy tone or voicemail.

### Recording a call

Key `*68` during a call to start recording and again to stop. Both parties hear an announcement before it starts. Calls can also be recorded always, per extension. Recordings are on the web UI's Calls → Recordings page, for administrators only, and are deleted after 90 days (Settings page).

**The law:** in the UK and most other countries people must know that they are recorded and why, and recordings are personal data. The announcement can be switched off on the Settings page; do that only if you tell people in another way. With the announcement on, a call is not recorded if it cannot be played.

### Paging

Dial `*<code>` where code is 80–99 (configured in web UI → Paging). Default mode is unicast intercom to group members.

Multicast mode sends the audio to the group's multicast address. Nothing rings: the phones must be set to listen to that address and port, on the same channel. **Multicast phones** chooses the paging format:

| Multicast phones | Channel | Notes |
|------------------|---------|-------|
| All phones (basic paging) | 0 | Plain RTP: Yealink and Grandstream channel 0, Snom (G.711 µ-law only), Fanvil, Algo, Barix, Home Assistant. The phones must be set to the group's codec (G.711 µ-law or G.722) |
| Yealink | 1–30 | The channel set on the phone; 1–25 also reach the same Polycom paging groups |
| Grandstream | 1–50 | The Multicast Channel Number set on the phone |
| Polycom / Poly group paging | 1–25 | The paging group; 24 is priority, 25 emergency |
| Polycom / Poly push-to-talk | 1–25 | The push-to-talk channel; 24 is priority, 25 emergency |
| Linksys / Cisco SPA | – | Phones are told to listen on UDP port 6061 of the address; usual address 224.168.168.168:34567 |

The caller hears a short beep when the phones are ready: speak after it. A second beep in the first seconds means that the caller's phone had stopped sending sound, so what was said before it is lost.

Except for basic paging and Linksys, the page is announced to the phones first and listeners hear it up to a second late; nothing said is lost.

---

## Yealink T42G setup

1. **Account → Register** — Server host = PBX IP, port 5060, transport UDP.
2. **Username** = extension number, **Password** = from `extensions/<ext>.toml`.
3. Enable **Call Waiting** on the phone if you use multiple lines.
4. Program star codes as speed dials or dial them directly:
   - Speed dial `*66` Redial, `*69` Call return
   - During a call: `*77` transfer, `*85` park
   - Idle: `*78` / `*79` DND, `*86xxx` retrieve
5. **Account → Advanced → Voice Mail** = `*70`: the message key then opens the mailbox.

**Recommended**

- Set PBX `external_host` in `config.toml` to the IP phones use to reach the server.
- Open UDP 5060 (SIP) and the RTP ports on the firewall. Set the RTP ports with `rtp_port_start` / `rtp_port_end` under `[media]`; without them any free port may be used.
- Place your own royalty-cleared `.wav` files in the MOH directory (`assets/moh` by default); or manage them on the web UI's Settings page (admins): upload, listen, download, delete, and choose which play and in what order (drag the rows or use the arrows, then Save playlist). With Random on, each caller put on hold hears them in a new random order. The choice is stored as `playlist.txt` in that directory; without it all files play in alphanumeric order. Once there is a playlist, files copied in by hand are listed but not played until selected. A change applies to the next caller put on hold, without a restart. The service user must be able to write to the directory. MOH is not bundled in the public repo — see `assets/moh/README.md`.

---

## Web admin

URL: `http://<server>:7030` (default `admin` / `admin`).

| Page | Purpose |
|------|---------|
| Dashboard | Extensions and trunks configured/registered, active calls, one line per trunk and per extension (live) |
| Extensions | Create/edit extension TOML files |
| Hunt / Conferences / Paging | SQLite-managed features |
| Trunks | Add/edit/delete trunks (files in `trunks/`), inbound routing rules per trunk, emergency trunk; `config.toml` trunks are read-only here |
| Calls | Search the call log, export it as CSV, block callers |
| Voicemail | Messages and greetings |
| Recordings | Recorded calls: play, download, delete (administrators) |
| Backup/Update | Download or restore a backup; check for and install a newer release (administrators) |
| Menus | "Press 1 for…" menus on 700–799 |
| Hours | Opening hours and holidays |
| Security | Blocked callers, withheld numbers, login protection |
| Settings | Theme and refresh; for administrators call recording, trunk alerts and hold music |
| Reload | Re-read `config.toml` and extensions without restart |

Change the default passwords before production.

- `session_secret`: if it is empty or still `change-me-in-production`, the server uses a random one, and logins end at every restart. Set your own to keep them.
- `[[web.users]]` creates web users. A password changed in the web UI stays until you change that user’s entry in `config.toml`.
- The last admin cannot be deleted.
- `extensions/example.toml` is a template and never becomes an extension.

### Updates

The PBX asks GitHub for the latest release a minute after it starts and then once a day. When a newer one is published, the Dashboard says so, and **Backup/Update → Update** offers to install it (administrators only); **Check now** asks straight away.

Installing downloads the program for this system from the release, checks it against the release's `SHA256SUMS`, and runs it once with `-version` to see that it starts and is the release it claims to be. Only then does it replace the running program; the old one is kept next to it as `voip-server.previous`. The PBX then ends any calls, removes its trunk registrations, stops, and starts the new program in the same process, so the service does not need restarting. On Windows it exits instead, for the service manager to start it again.

To go back, stop the service, rename `voip-server.previous` to `voip-server`, and start it. The service user needs write access to the program's folder; the systemd unit from `deploy/` gives it `/opt/voip-server`. The checksums come from the same release as the program: they catch a damaged download, not a release published by someone else.

### Where trunk calls go

The Inbound routing panel on the Trunks page holds one rule per trunk, so that each trunk can send its calls somewhere else. A rule names its trunk; a trunk without a rule rings all extensions, with busy tone if nobody answers. Edit moves a rule to a trunk that has none yet; Delete returns the trunk to the default.

Each destination is two dropdowns: first what kind (Extension, Hunt group, Menu, Conference, Voicemail, or Another number…), then which of the configured ones. Only kinds that have something configured are offered. The first choice of the first dropdown is the default and can always be chosen again. "Another number…" is for numbers that are not in the lists, such as a mobile with the trunk's prefix.

- **Calls ring**: all extensions (the default), or the destination chosen.
- **If nobody answers (when open)**: a number, a menu, or a mailbox. An extension with voicemail takes the message itself. The default is busy tone. While closed it is not used: a closed destination that does not answer follows its own setting, such as a hunt group's "If nobody answers" or an extension's forwarding and voicemail.
- **When closed**: used outside the opening hours, on holidays, or while the Hours page is set to Closed. "Same as when open" means that calls ring as usual. "No answer" leaves them unanswered: no phone rings and no message can be left; the caller hears ringing for the ring time, then busy tone, as for an extension on do not disturb. Opening hours use the server's time, which the Hours page shows.

### Menus

Add a menu with a number from 700 to 799, then record or upload its greeting: it has to tell callers what to press. A menu without a greeting asks for an extension number. Try it by dialling 700 from a phone, then choose it in the trunk's route. With direct dial on, callers can also enter an extension (100–499) or a hunt group; they never reach trunks or star codes.

### Security

- **Failed logins** are counted for each address, separately for phones and the web pages. Trunks and registered phones are never blocked. Phones behind one router share an address: enter it under "Never block" if a wrongly configured phone keeps locking the others out. The list is forgotten at a restart.
- The web pages see the address of the connection. Behind a reverse proxy all users have the proxy's address, so add it to "Never block".
- **Blocked callers** hear that the call is refused (603). Callers without a number, if those are refused, hear that unidentified calls are not accepted.
- **Outside calls** can be limited per extension. A PBX that can be reached from the internet should allow only what each phone needs: stolen logins are used to call expensive numbers.

### Trunk alerts

A trunk counts as down when it does not answer the keepalive or its registration fails for 2 minutes (Settings page). The webhook gets a JSON POST:

```json
{"event":"trunk_down","trunk":"Provider","state":"unreachable","detail":"…","since":"2026-12-21T09:00:00Z","text":"Trunk Provider has been down since 09:00 on 21 December: unreachable."}
```

`event` is `trunk_down`, `trunk_up` or `test`. A trunk with neither registration nor keepalive is not monitored.

---

## Voice codecs

Configured in `config.toml` under `[media] codecs` (preference order). Defaults include:

`PCMU`, `PCMA`, `G722`, `G729`, `G726-32`, `G726-16`, `G726-24`, `G726-40`, `G723-63`, `G723-53`

| Symptom | Check |
|---------|--------|
| No audio on bridged call | Codecs are transcoded, except G.723, which both phones must use. Check `external_host` and the firewall |
| Phone only offers G.729 | Works with any codec except G.723; `G729` must be in `[media] codecs` |
| G.723 modes | Use `G723-63` (6.3 kbps, PT 4) and `G723-53` (5.3 kbps, dynamic PT 104) |

---

## Troubleshooting

| Symptom | Check |
|---------|--------|
| Phone won’t register | Extension exists, `enabled = true`, password matches, UDP 5060 reachable |
| One-way audio | Set `external_host`; verify RTP/firewall |
| No hold music | MOH directory exists with your own `.wav` files; `moh_dir` in `config.toml` (not bundled in repo) |
| Redial / return empty | At least one prior call to populate SQLite history |
| Park retrieve fails | Slot = parker’s extension; dial `*86` + that number |
| DND still rings phone | Confirm `*78` saved (`dnd = true` in extension TOML); reload extensions |
| Video not working | Both extensions `video_enabled = true`; both offer H.264; a direct call between extensions (not hunt groups or trunks) |
| Inbound trunk calls refused | Log shows `call refused: unknown caller`: add the source address to the trunk’s `inbound_hosts` |
| Star code or outside call refused | The phone must be registered, or answer the password challenge |
| Message light stays off | The extension has voicemail and is registered; the phone accepts NOTIFY `message-summary` |
| Forwarded call to a mobile fails | The number needs the trunk's prefix; the extension must be allowed to call it; some providers refuse calls that show another caller's number |
| Phone cannot register, password is right | Its address may be blocked: Security page → Blocked logins |
| Star code does nothing | Verify `[features]` in `config.toml`; use Reload or restart |

### Stopping and upgrading

Stopping the service (SIGTERM) hangs up all calls before it exits. `deploy.sh install` and `update` restart the service, so they end calls in progress. Phones stay registered over a restart.

Keepalive intervals of `0` (`options_keepalive_seconds`, `trunk_keepalive_seconds`, per-trunk `keepalive_seconds`) turn the keepalive off.

### Logs

Run in foreground for SIP traces:

```bash
./voip-server -config config.toml
```

Look for `call forwarded`, `voicemail left`, `caller refused`, `address blocked after failed logins`, `trunk alert`, `dnd updated`, `call parked`, `transfer complete`, `park retrieve failed`.

Every call from an extension or trunk ends with one `call ended` line (level INFO):

```
msg="call ended" from=111 to=110 route=extension duration=20s answered=true ring=4.6s talk=15s call_id=…
```

- `route`: `extension`, `hunt`, `trunk`, `inbound-trunk`, `conference`, `paging`, a feature (`park`, `redial`, `dnd-on`, …) or `unknown` (wrong number).
- `answered` appears only for routes that ring a phone. `false` means nobody picked up, even if the caller heard busy tone or an announcement.
- `ring` and `talk` appear for answered calls; `status` (e.g. `403`, `486`) when the PBX refused the call with an error response.
- Who hung up is not logged.
- Calls from unknown addresses are refused and logged as `call refused: unknown caller` instead.

### Database

SQLite path: `data/pbx.db` (default). Call history table: `extension_call_history`.

### Backup and restore

**Web UI (admin):** **Backup/Update** in the nav bar — download a `.tar.gz` archive or upload one to restore.

The archive includes:

- `config.toml` (server, trunks, features, web users seed)
- `extensions/*.toml` (SIP extension credentials and settings)
- `trunks/trunk-*.toml` (trunks added in the web UI, with their provider credentials). Restoring a backup made before this existed leaves the current trunk files alone
- SQLite database (`data/pbx.db` by default) — hunt groups, conferences, paging, menus, opening hours, blocked callers, trunk routes, phonebook DB, web users, call log
- Greetings of mailboxes and menus
- Optional: voicemail messages, MOH WAV files and static phonebook XML

Recorded calls are **not** in the archive; copy `data/recordings/` yourself if you need them. Archives are limited to 500 MB.

Restore replaces those files and reloads the running PBX configuration (no restart required for SIP/extensions or trunks: trunk keepalives pick up changes within 10 seconds; restart after listen-address changes). Restored files are written mode 0640.

Manual database backup before upgrades:

```bash
cp data/pbx.db data/pbx.db.bak
```

---

## Capacity defaults

| Limit | Default |
|-------|---------|
| Max concurrent calls | 200 (system-wide `[limits] max_calls`) |
| Max extensions | 400 |
| Per-extension calls | 5 (default via `[limits] max_calls_per_extension`; override per extension) |

Adjust in `config.toml` `[limits]` and per-extension `max_simultaneous_calls`.
