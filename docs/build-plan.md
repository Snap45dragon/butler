# Butler: build plan

A standalone video doorbell for a Hikvision KV8413 villa door station: a Go service, a web
call page, and later a thin Android app. No Home Assistant, Frigate or go2rtc.

This plan replaces the original brief (in git history at commit `eeee6e3`). The original
was written before the door had been tested and planned around unknowns. Phase 0
answered them all; the device reference is [kv8413-findings.md](kv8413-findings.md) and
the key decision is [decisions/0001-call-audio-path.md](decisions/0001-call-audio-path.md).

## 1. Goal

When a visitor presses one of the 4 buttons, the family's phones ring. Anyone can answer,
see the visitor, talk both ways, and unlock the Yale Zuri door. The first to answer wins;
the others stop ringing. Unanswered calls become a missed-call notification. Elders use
it, so it must be trivially simple.

## 2. What we know (proven at the real door)

- **SIP, private mode, no password.** Butler registers the four button identities
  (`10010110001`..`4`) on the door's SIP server `:5065` from one UDP port. A press sends
  an INVITE to that button's identity. Visitor or ring timeout (65 s) sends CANCEL.
- **Answer = SIP `200 OK`** whose SDP copies the door's session `a=` attributes (never
  `lockNum`), accepting PCMU audio and H.264 video. Without the attributes the door
  stays silent.
- **Media is plain RTP:** PCMU 40 ms packets from the door, H.264 1280×720 Baseline
  (keyframe every 2 s, packets up to 1400 bytes). We send PCMU 40 ms back.
- **Hang up = BYE sent directly to the door's `:5060`** (via its `:5065` proxy it is
  ignored). The door hangs up by BYE: second button press, or 300 s talk limit.
- **The bridge works:** relaying that RTP to a browser over WebRTC (pion), without
  transcoding, gave two-way audio and live video in Chrome.
- **ISAPI is only needed for extras** (a snapshot for missed calls).

## 3. Architecture

```
door station ──SIP + RTP──▶ internal/door ──events, media──▶ internal/call ◀──▶ internal/web ◀──HTTPS──▶ browser / Android WebView
                                                                │                    │
                                                                └── internal/bridge (WebRTC, one session per browser) ◀──UDP──┘
```

| Package | Job |
| --- | --- |
| `internal/door` | Everything KV8413-specific: registration, rings, answer SDP, direct BYE, RTP sockets (door IP only) |
| `internal/bridge` | WebRTC session per browser: door RTP out, microphone in. No transcoding |
| `internal/call` | One call at a time: ringing → answered → ended. First answer wins. Routes door media to the person who answered |
| `internal/web` | Call page, token check, live call status (Server-Sent Events), answer / hang-up API, WebRTC offer |
| `cmd/butler` | Configuration and wiring |

Later: `internal/store` (SQLite), `internal/notify` (FCM), `internal/unlock`
(Yale via ESPHome), `internal/isapi` (snapshot).

## 4. Phases

**Phase 1: doorbell on the LAN (door-tested 2026-11-07)**
- `butler` registers, rings every open call page, answer from any page, two-way audio and
  video, hang up from the page or the door, missed calls when nobody answers.
- Done when: at the real door, two browsers ring, one answers and talks, the other shows
  "answered elsewhere"; hang-up works from both sides; an unanswered press ends as missed.
- 2026-11-07: two devices rang, one answered, two-way talk and smooth video (after
  fixing duplicate-packet handling). Still to confirm explicitly: hang-up from the door
  and the missed-call notice.

**Phase 2: Android app and notifications**
- Thin Kotlin app: FCM high-priority data message → Telecom self-managed incoming call →
  full-screen WebView of the call page. Pairing by QR, no logins.
- Go: `internal/notify` (FCM), `internal/store` (people, devices, button mapping, call
  history), per-person tokens, missed-call notification with an ISAPI snapshot.
- Done when: three real phones ring (locked, app killed), one answers, the others stop
  within ~2 s, and a missed call shows a snapshot.

**Phase 3: unlock**
- `Unlocker` interface; Home Assistant REST fallback first, then native Yale BLE through
  the ESPHome Bluetooth proxy (port `yalexs-ble` after checking its licence).
- Unlock only during a call or within 10 s of its end; audit every unlock.
- Done when: unlock from the call page works in under ~5 s and fails safely.

**Phase 4: remote access and hardening**
- HTTPS with a real certificate (split DNS on the LAN), Cloudflare Tunnel for signalling,
  TURN for media off the home network, health alerts, backups, install docs.

## 5. Call rules

- One call at a time. A second INVITE while a call is active gets `486 Busy Here` (the
  door ends its own call before ringing again anyway).
- Answer is atomic: the first `answer` wins, others get `409` with who answered.
- Every end path (CANCEL, door BYE, our hang-up, ring fallback timeout at 70 s) goes
  through one place that publishes the final state.
- A browser's microphone is sent to the door only while that browser holds the call.

## 6. Security rules

- Door media is accepted only from the door's IP and only during an answered call. The
  microphone is only ever sent to the door's IP.
- Phase 1: one shared web token (`BUTLER_WEB_TOKEN`, or generated and printed at start).
  Phase 2: per-person tokens bound to devices.
- HTTPS for anything beyond `localhost` (the microphone needs it). Secrets come from the
  environment, never from git or logs.

## 7. Deployment (Proxmox)

One static Go binary (the web page is embedded) in a VM or LXC with host networking, a
DHCP reservation, and a persistent directory for SQLite from Phase 2.

## 8. Working agreements

- The developer is learning Go: idiomatic, well-commented Go, standard library first,
  small packages, `context.Context`, `errors.Is/As`, table-driven tests.
- Don't guess device behaviour: anything not in `kv8413-findings.md` is tested first.
- Verify library versions, APIs and licences before depending on them.
- Never log or commit secrets.
- Keep Android code minimal; keep logic in Go.
