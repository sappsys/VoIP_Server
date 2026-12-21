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

### Paging

Dial `*<code>` where code is 80–99 (configured in web UI → Paging). Default mode is unicast intercom to group members. Multicast mode sends the audio to the group’s multicast address; the phones must be set to listen to it.

---

## Yealink T42G setup

1. **Account → Register** — Server host = PBX IP, port 5060, transport UDP.
2. **Username** = extension number, **Password** = from `extensions/<ext>.toml`.
3. Enable **Call Waiting** on the phone if you use multiple lines.
4. Program star codes as speed dials or dial them directly:
   - Speed dial `*66` Redial, `*69` Call return
   - During a call: `*77` transfer, `*85` park
   - Idle: `*78` / `*79` DND, `*86xxx` retrieve

**Recommended**

- Set PBX `external_host` in `config.toml` to the IP phones use to reach the server.
- Open UDP 5060 (SIP) and the RTP ports on the firewall. Set the RTP ports with `rtp_port_start` / `rtp_port_end` under `[media]`; without them any free port may be used.
- Place your own royalty-cleared `.wav` files in the MOH directory (`assets/moh` by default); or manage them on the web UI's Settings page (admins): upload, listen, download, delete, and choose which play and in what order (drag the rows or use the arrows, then Save playlist). With Random on, each caller put on hold hears them in a new random order. The choice is stored as `playlist.txt` in that directory; without it all files play in alphanumeric order. Once there is a playlist, files copied in by hand are listed but not played until selected. A change applies to the next caller put on hold, without a restart. The service user must be able to write to the directory. MOH is not bundled in the public repo — see `assets/moh/README.md`.

---

## Web admin

URL: `http://<server>:7030` (default `admin` / `admin`).

| Page | Purpose |
|------|---------|
| Dashboard | Extensions and trunks configured/registered, one line per trunk and per extension (live) |
| Extensions | Create/edit extension TOML files |
| Hunt / Conferences / Paging | SQLite-managed features |
| Trunks | Add/edit/delete trunks (files in `trunks/`), inbound route targets; `config.toml` trunks are read-only here |
| Reload | Re-read `config.toml` and extensions without restart |

Change the default passwords before production.

- `session_secret`: if it is empty or still `change-me-in-production`, the server uses a random one, and logins end at every restart. Set your own to keep them.
- `[[web.users]]` creates web users. A password changed in the web UI stays until you change that user’s entry in `config.toml`.
- The last admin cannot be deleted.
- `extensions/example.toml` is a template and never becomes an extension.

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
| Star code does nothing | Verify `[features]` in `config.toml`; use Reload or restart |

### Stopping and upgrading

Stopping the service (SIGTERM) hangs up all calls before it exits. `deploy.sh install` and `update` restart the service, so they end calls in progress. Phones stay registered over a restart.

Keepalive intervals of `0` (`options_keepalive_seconds`, `trunk_keepalive_seconds`, per-trunk `keepalive_seconds`) turn the keepalive off.

### Logs

Run in foreground for SIP traces:

```bash
./voip-server -config config.toml
```

Look for `dnd updated`, `call parked`, `transfer complete`, `park retrieve failed`.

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

**Web UI (admin):** **Backup** in the nav bar — download a `.tar.gz` archive or upload one to restore.

The archive includes:

- `config.toml` (server, trunks, features, web users seed)
- `extensions/*.toml` (SIP extension credentials and settings)
- `trunks/trunk-*.toml` (trunks added in the web UI, with their provider credentials). Restoring a backup made before this existed leaves the current trunk files alone
- SQLite database (`data/pbx.db` by default) — hunt groups, conferences, paging, trunk routes, phonebook DB, web users, call log
- Optional: MOH WAV files and static phonebook XML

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
