# Roadmap

**Goal:** when a visitor presses one of the door's 4 buttons, the household's phones ring.
Anyone can answer, see the visitor, talk both ways, and unlock the Yale door. The first to
answer wins; the others stop ringing. Unanswered calls become a missed-call notice.
Non-technical people use it, so it must be trivially simple. No Hik-Connect, Home
Assistant or go2rtc.

## Phase 1: doorbell on the LAN — built, door-tested

- butler registers, rings every open call page (the web app of the time), answers from
  any page, two-way audio and video, hangs up from the page or the door, and shows missed calls.
- **2026-11-07 at the real door:** two devices rang, one answered, two-way talk and smooth
  video (after dropping duplicate packets).
- **Still to confirm at the door:** hang-up from the door, the missed-call notice, and the
  Python version end to end (it was tested against a fake door over loopback).

## Phase 2: the Android app — in progress

Plan: [mobile-app-plan.md](mobile-app-plan.md). Phones use a native Android app (Kotlin)
that rings like a WhatsApp call; the iPhone may follow. The installable web app with Web
Push (commits 36dec2d and 3c6005e, [web-push-plan.md](web-push-plan.md)) was removed in
M4: a web notification can't ring like a call.

- **Done:** HTTPS with `--tls-cert`/`--tls-key` and hot reload; the Proxmox deployment
  with certbot DNS-01 through Cloudflare ([deploy.md](deploy.md)).
- **Built (M1):** QR pairing (`python -m butler.pair`) and the `Authorization: Bearer`
  token for apps; the contract is [app-protocol.md](app-protocol.md).
- **Done (M2):** the Android app in `android/`: QR pairing and the call screen (answer,
  talk, video, unlock) while the app is open; answered and hung up on a Galaxy S25
  (2026-12-19).
- **Done (M3):** `butler/fcm.py` and `butler/ringer.py` send `ring`, `answered` and
  `missed` through Firebase; the app rings like a call (its own ringtone, call-style
  notification). Rang a Galaxy S25 (2026-12-19).
- **Built, to try on the phone:** the redesign: Home with tap-to-unlock at any time, a
  call screen over the lock screen, History (`GET /api/history`, `butler/history.py`) and
  Settings (name, ringing checks, pair again, unpair).
- **Built:** several doors (e.g. ground floor and basement): each door station with its
  own lock and Bluetooth proxy; the app shows which door is calling, unlocks each, and
  each phone picks which doors and buttons ring it. `BUTLER_BUTTONS` names the buttons
  (one per floor), so the app says whom the visitor wants: "Basement · First floor". The second station isn't on the network yet.
- **Built (M4):** the web app and Web Push are gone; the server is the apps' API only.
  `android/build.sh` makes the signed APK; [install-android.md](install-android.md) is
  the setup guide for each phone.
- **Done:** Unlock on the ringing screen, which ends the call for every phone (tested at
  the door 2026-12-19). The live view while ringing didn't work at the door, so it was
  dropped.
- **Done:** a photo of each visitor on the ringing screen, taken over ISAPI
  (`BUTLER_CAMERA_USER`/`BUTLER_CAMERA_PASSWORD`); shown at the door 2026-12-19. The
  fix for photos that arrived cut off is still to see at the door.
- **Known issue (network, not butler):** after the phone moves to another access point
  of the wired mesh, it can't reach butler (or anything on the LAN) for 3–5 minutes,
  though the internet works; moving back fixes it at once. Looks like stale switch or
  access point state; to look into on the Grandstream side (e.g. 802.11r off, a capture
  on the server). butler's event stream now checks in every 10 s and the app reconnects
  after 20 s of silence, which handles connections that break quietly.
- **Next:** install the signed app (0.4.0) on every family phone; connect the second door
  station and its proxy, and try it.
- **Done when:** at the door, two or three locked phones ring like a call within ~5 s,
  one answers, and the others show who answered.

## Phase 3: unlock — works

- The Unlock button opens the Yale lock with `yalexs-ble` through the ESPHome Bluetooth
  proxy, as Home Assistant does. It asks for confirmation and logs which page unlocked.
  Setup: [yale-lock.md](yale-lock.md). Working since 2026-12-19, after the key was
  extracted again.
- **To decide:** allow unlock only during a call or shortly after; a stored audit of
  unlocks.
- **Done when:** unlock from the app works in under ~5 s and fails safely.

## Phase 4: remote access and hardening

- Answering away from home. The home connection is behind CGNAT (no public IP, no port
  forwarding), so it needs an outbound tunnel for signalling (Cloudflare Tunnel or
  Tailscale) and a TURN relay outside the house for media.
- Health alerts and backups.

## Later

- A snapshot for missed calls (ISAPI picture, after a read-only check on the door).
- The open device questions in [kv8413-findings.md](kv8413-findings.md) §7.
