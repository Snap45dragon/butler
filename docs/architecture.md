# Architecture

butler is one Python (asyncio) process. It registers with the door station as its four
indoor stations, rings the paired Android apps through Firebase, bridges the answered call
to that phone over WebRTC, and opens the Yale lock over Bluetooth. Why calls go through SIP media and not
go2rtc or ISAPI: [decisions/0001-call-audio-path.md](decisions/0001-call-audio-path.md).
How the door behaves on the wire: [kv8413-findings.md](kv8413-findings.md).

```
door station ──SIP + RTP──▶ door ──events, media──▶ calls ◀──▶ web ◀──HTTPS──▶ Android app
                                                      │          │
                                                      └── bridge (WebRTC, one session per phone) ◀──UDP──┘
Yale lock ◀──Bluetooth── ESPHome proxy ◀──TCP 6053── lock ◀── web (Unlock)
```

| Module | Job |
| --- | --- |
| `butler/sip.py` | SIP message parsing and building, and the SDP answer: the door's session `a=` attributes copied, never `lockNum` |
| `butler/door.py` | Everything KV8413-specific on asyncio UDP: registers the four button identities (no password), rings, answers (`200 OK` retransmitted until ACK), hangs up with a BYE sent directly to the door's `:5060`, carries RTP (door IP only, answered calls only) |
| `butler/camera.py` | One JPEG from the door's camera over ISAPI (digest login), taken when a visitor rings, for the ringing screens |
| `butler/doors.py` | Which doors there are, from the settings: door n's station, name, lock and proxy (`BUTLER_DOOR_2`, …) |
| `butler/calls.py` | One call per door: ringing → answered → ended. First answer wins; door media goes to whoever answered. Each door station has its own `Door`, `Calls` and lock, and its own ports |
| `butler/bridge.py` | WebRTC session per connected app (aiortc). The door's PCMU and H.264 are handed over as encoded packets, without transcoding; the microphone is regrouped into 40 ms PCMU frames for the door |
| `butler/web.py` | aiohttp: the apps' JSON API ([app-protocol.md](app-protocol.md)) behind the bearer token: Server-Sent Events for call state, connect / answer / hang-up / unlock, history, and registering phones to ring |
| `butler/ringer.py`, `butler/fcm.py` | The phones that ring (push tokens in `--data`, 0600) and the ring / answered / missed messages, sent through Firebase Cloud Messaging's HTTP v1 API without the Firebase SDK |
| `butler/history.py` | Each call's outcome and each unlock, for the apps' History |
| `butler/pair.py` | Prints the pairing QR code (`butler://pair?host=…&token=…`) |
| `butler/lock.py` | The Yale lock via `yalexs-ble`'s `Lock` (connected while a call rings or is answered, disconnected after unlocking or the call ends) through the ESPHome Bluetooth proxy (`bleak-esphome` + `habluetooth`, whose bleak client wrappers route connections through the proxy), as Home Assistant does |
| `butler/try_lock.py` | Tries a proxy, key and lock from a computer, without butler (`python -m butler.try_lock [--door 2]`) |
| `butler/__main__.py` | Options (flags or environment), TLS certificate reload, wiring |

The door, notifier and unlocker are duck-typed (Protocols) so tests can fake them.

## Call rules

- One call at a time. A second INVITE while a call is active gets `486 Busy Here` (the
  door ends its own call before ringing again anyway).
- Answer is atomic: the first answer wins, others get `409`.
- Every end path (CANCEL, door BYE, our hang-up, the ring fallback timeout at 70 s) goes
  through one place that publishes the final state.
- A page's microphone is sent to the door only while that page holds the call.
- When the door rings, butler starts connecting to the lock in the background; it
  disconnects when the call ends or the door is unlocked ([yale-lock.md](yale-lock.md)).
  Meanwhile the call state carries the lock's state (`lock`), which pages show.

## Media

- **Door → page:** PCMU in 40 ms packets and H.264 1280×720 Baseline with a keyframe
  every 2 s. The door's video packets are up to 1400 bytes, so the bridge splits them into
  smaller FU-A fragments for WebRTC. Nothing is transcoded.
- **Duplicates are dropped.** Wi-Fi delivers duplicate RTP packets (23 in 90 s in one
  test, none lost). Treated as new data, each one corrupted the renumbered stream and
  froze the video until the next keyframe; dropping them fixed choppy video over Wi-Fi.
- **Timestamps stay continuous across calls** on the same page's WebRTC session.
- **Keyframes only on the door's schedule.** The door ignores RTCP PLI/FIR and SIP INFO
  `picture_fast_update`, so a lost video packet breaks the picture until the next
  keyframe (up to 2 s). At the end of each call butler logs
  `call media from the door: ... video N (M lost ...)`; losses there happened between
  the door and butler, so run butler on a wired connection. Lowering the door's
  **I-frame interval** (web UI: Video/Audio → Video) from 50 to 25 halves the worst
  freeze, at some cost in bitrate. The phone's own losses don't show in butler's log.

## Security rules

- Door media is accepted only from the door's IP and only during an answered call. The
  microphone is only ever sent to the door's IP.
- One shared token (`BUTLER_WEB_TOKEN`), handed to each app in the pairing QR code and
  sent as `Authorization: Bearer`; there is no browser sign-in. It also allows unlocking;
  changing it unpairs every phone. Per-phone tokens come when there is a reason (for
  example, remote access).
- HTTPS with a real certificate: the app connects only to `https://<BUTLER_HOST>`.
- Secrets come from the environment or 0600 files, never from git, flags or logs. On the
  server they all come from one `secrets.env` ([deploy.md](deploy.md)).
- Never send the door's `lockNum` or ISAPI door commands. The only unlock path is the
  Yale lock.
- The door's private SIP server accepts unauthenticated registrations: anyone on its
  network can ring, answer and watch. Keep the door on a trusted network or VLAN.
