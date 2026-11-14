# Butler: build plan

A standalone video doorbell for a Hikvision KV8413 villa door station: a Go service, a web
call page installed as a web app (PWA) with push alerts, and a native Android app only
if alerts prove not enough. No Home Assistant, Frigate or go2rtc.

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
door station ──SIP + RTP──▶ internal/door ──events, media──▶ internal/call ◀──▶ internal/web ◀──HTTPS──▶ browser / installed web app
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

Later: `internal/push` (Web Push), `internal/unlock` (Yale via ESPHome),
`internal/isapi` (snapshot), `internal/store` (SQLite) once call history needs it.

## 4. Phases

**Phase 1: doorbell on the LAN (door-tested 2026-11-07)**
- `butler` registers, rings every open call page, answer from any page, two-way audio and
  video, hang up from the page or the door, missed calls when nobody answers.
- Done when: at the real door, two browsers ring, one answers and talks, the other shows
  "answered elsewhere"; hang-up works from both sides; an unanswered press ends as missed.
- 2026-11-07: two devices rang, one answered, two-way talk and smooth video (after
  fixing duplicate-packet handling). Still to confirm explicitly: hang-up from the door
  and the missed-call notice.

**Phase 2: doorbell alerts with an installable web app** (detailed plan:
[phase-2-plan.md](phase-2-plan.md), changed 2026-11-14 from a native app)
- A real certificate (Let's Encrypt DNS-01 on your domain). Service workers, and so push
  and install, refuse self-signed certificates.
- The call page becomes an installable web app: manifest, service worker, one-tap
  Answer.
- `internal/push` sends Web Push itself (VAPID, standard library only, no Firebase):
  "someone at the door" repeated while ringing, then "answered by …" or "missed".
- Done when: two or three Android phones (locked, browser closed) get the alert within
  ~5 s, one answers from it, and the others show who answered.
- The native Android app ([android-app-plan.md](android-app-plan.md)) waits until a
  notification proves too easy to miss.

**Phase 3: unlock**
- `Unlocker` interface; Home Assistant REST fallback first, then native Yale BLE through
  the ESPHome Bluetooth proxy (port `yalexs-ble` after checking its licence).
- Unlock only during a call or within 10 s of its end; audit every unlock.
- Done when: unlock from the call page works in under ~5 s and fails safely.

**Phase 4: remote access and hardening**
- Answering away from home. The home connection is behind CGNAT (no public IP, no port
  forwarding), so it needs an outbound tunnel for signalling (Cloudflare Tunnel or
  Tailscale) and a TURN relay outside the house for media. Also health alerts, backups
  and install docs. (The real certificate moved to
  Phase 2.)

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
  Phase 2 keeps it. Per-phone tokens come when there is a reason (for example, remote
  access in Phase 4).
- HTTPS for anything beyond `localhost` (the microphone needs it), with a real
  certificate from Phase 2. Secrets come from the environment or 0600 files, never from
  git or logs.

## 7. Deployment (Proxmox)

Guide: [deploy.md](deploy.md). One static Go binary (the web page is embedded) in a
Debian LXC container on the LAN bridge, run by systemd as its own user on port 443, a
DHCP reservation (the hostname points at it), a persistent data directory (VAPID key, push
subscriptions) and the certificate files renewed by `lego` on a timer.

## 8. Working agreements

- The developer is learning Go: idiomatic, well-commented Go, standard library first,
  small packages, `context.Context`, `errors.Is/As`, table-driven tests.
- Don't guess device behaviour: anything not in `kv8413-findings.md` is tested first.
- Verify library versions, APIs and licences before depending on them.
- Never log or commit secrets.
- Keep logic in Go; the web app stays plain JS with no build step.
