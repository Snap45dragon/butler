# Butler: doorbell system

Standalone video doorbell for a Hikvision KV8413 villa door station: a Python (asyncio)
service with a call page that becomes an installable web app (PWA) with push alerts in
Phase 2, and an Unlock button for the Yale lock over Bluetooth. The plan is `docs/build-plan.md`; the device reference is
`docs/kv8413-findings.md`.

## Layout

- `butler/__main__.py`: options (flags or environment), TLS reload, wiring.
- `butler/sip.py`: SIP message parsing/building and the SDP answer (session `a=`
  attributes copied, never `lockNum`).
- `butler/door.py`: the KV8413 over private SIP, hand-rolled on asyncio UDP. Registers
  the button identities (no password), rings, answers (200 OK retransmitted until ACK),
  hangs up with a BYE sent directly to the door's `:5060`, carries RTP (door IP only,
  answered calls only).
- `butler/bridge.py`: WebRTC session per browser (aiortc). The door's PCMU and H.264 are
  handed to aiortc as encoded `av.Packet`s (no transcoding); duplicates dropped;
  timestamps kept continuous across calls; the mic regrouped into 40 ms PCMU frames.
- `butler/calls.py`: one call at a time; first answer wins; routes media to the holder.
- `butler/web.py`: aiohttp; call page (`static/`, plain JS, no build step), token →
  cookie login, Server-Sent Events for state, answer/hang-up/unlock API.
- `butler/lock.py`: Yale lock via `yalexs-ble` (`PushLock.unlock`) through the ESPHome
  Bluetooth proxy (`bleak-esphome` + `habluetooth`), as Home Assistant does.

## Working agreements

- Keep the code as simple and concise as possible:
  small modules, comments only for non-obvious choices, pytest with parametrize.
- Don't guess device behaviour. Anything not in `docs/kv8413-findings.md` is tested at
  the door (or in the `kv8413-sip-lab` sibling project) before code relies on it.
- Verify library versions, APIs and licences before depending on them.
- Never log or commit secrets.
- Keep business logic in Python. The web app stays plain JS with no build step. Phones
  use the installable web app (PWA); there is no native app.
- Keep the door, notifier and unlocker duck-typed (Protocols) so tests can fake them.
- Unlocking is the user's explicit request (2026-12-12) and goes through the Yale lock
  only. Still never send the door's `lockNum` or ISAPI door commands.
- The user asked not to use the ghl-ai or aw workflows for this project.

## Commands

- Set up: `python3 -m venv .venv && .venv/bin/pip install -e '.[dev]'`
- Run: `.venv/bin/butler --door <door-ip>:5065 --local-ip <lan-ip>` (see README.md)
- Test: `.venv/bin/pytest`
- Lint: `.venv/bin/ruff check . && .venv/bin/ruff format --check .`

## Status

- Phase 0 (device discovery): done. Two-way audio and video through private SIP proven
  at the real door on 2026-11-07. The reference is `docs/kv8413-findings.md`.
- Phase 1 (doorbell on the LAN): built; door test on 2026-11-07 passed on two devices
  (ring both, answer, two-way talk, video). Video was choppy with butler on Mac Wi-Fi:
  the door ignores keyframe requests (RTCP PLI/FIR, SIP INFO), so each lost packet
  freezes the picture until its next keyframe (every 2 s). Main cause found: the Mac's
  Wi-Fi delivers duplicate packets (23 in 90 s, 0 lost), and each one corrupted the
  bridge's renumbering, freezing video. Fixed, and confirmed at the door the same day:
  video smooth over the Mac's Wi-Fi. Added per-call loss logging (door
  side) and PLI/NACK logging (browser side) to locate the remaining loss.
- Phase 2 is an installable web app with Web Push (`docs/phase-2-plan.md`). It needs a real certificate, because service
  workers refuse self-signed ones. The name is `butler.example.com` (Cloudflare
  DNS, A record to the LAN IP); the home internet is behind CGNAT, which is fine for
  DNS-01. butler runs on the Proxmox server (a Debian container), not the Mac:
  `docs/deploy.md` and `deploy/` (build.sh on the Mac, install.sh on the server, systemd
  unit, certbot deploy hook). Slice 2.1's butler side (`--tls-cert`/`--tls-key` with hot
  reload) is done.
- Yale unlock built 2026-12-12. The certificate comes from Debian's certbot with its
  Cloudflare plugin; `certbot.timer` renews it. This version was tested with a fake door over loopback, not yet at the real door or with the real lock.
- Dependencies verified 2026-12-12: aiohttp 3.14 (Apache-2.0), aiortc 1.17 (BSD-3, with
  PyAV/FFmpeg), yalexs-ble 10.0 (Apache-2.0), bleak-esphome 4.1 (MIT), habluetooth 7.3
  (Apache-2.0), aioesphomeapi 46 (MIT).
