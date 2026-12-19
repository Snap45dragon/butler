# Roadmap

**Goal:** when a visitor presses one of the door's 4 buttons, the household's phones ring.
Anyone can answer, see the visitor, talk both ways, and unlock the Yale door. The first to
answer wins; the others stop ringing. Unanswered calls become a missed-call notice.
Non-technical people use it, so it must be trivially simple. No Hik-Connect, Home
Assistant or go2rtc.

## Phase 1: doorbell on the LAN — built, door-tested

- butler registers, rings every open call page, answers from any page, two-way audio and
  video, hangs up from the page or the door, and shows missed calls.
- **2026-11-07 at the real door:** two devices rang, one answered, two-way talk and smooth
  video (after dropping duplicate packets).
- **Still to confirm at the door:** hang-up from the door, the missed-call notice, and the
  Python version end to end (it was tested against a fake door over loopback).

## Phase 2: installable web app with push alerts — in progress

Plan and platform research: [web-push-plan.md](web-push-plan.md).

- **Done:** HTTPS with `--tls-cert`/`--tls-key` and hot reload; the Proxmox deployment
  with certbot DNS-01 through Cloudflare ([deploy.md](deploy.md)).
- **Built, phone check to do:** web app shell (manifest, icons, service worker with an
  offline page, the page connects on open, one-tap Answer, install button).
- **Built, phone check to do:** `butler/push.py` (Web Push with VAPID, no Firebase),
  the phones list in `--data`, "Turn on doorbell alerts" and a test alert.
- **Next:** ring / answered / missed
  alerts and a per-phone setup guide.
- **Done when:** two or three Android phones (locked, browser closed) get the alert within
  ~5 s, one answers from it, and the others show who answered.

## Phase 3: unlock — built, not yet tested with the lock

- The Unlock button opens the Yale lock with `yalexs-ble` through the ESPHome Bluetooth
  proxy, as Home Assistant does. It asks for confirmation and logs which page unlocked.
  Setup: [yale-lock.md](yale-lock.md).
- **To decide:** allow unlock only during a call or shortly after; a stored audit of
  unlocks.
- **Done when:** unlock from the call page works in under ~5 s and fails safely.

## Phase 4: remote access and hardening

- Answering away from home. The home connection is behind CGNAT (no public IP, no port
  forwarding), so it needs an outbound tunnel for signalling (Cloudflare Tunnel or
  Tailscale) and a TURN relay outside the house for media.
- Health alerts and backups.

## Later

- A snapshot for missed calls (ISAPI picture, after a read-only check on the door).
- Call history (SQLite once it's needed).
- The open device questions in [kv8413-findings.md](kv8413-findings.md) §7.
