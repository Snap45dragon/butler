# Doorbell Project: Final Build Plan

Purpose: a complete brief for Claude Code to build a standalone video-doorbell system for a Hikvision KV8413 outdoor station, with no Home Assistant dependency. Written for an experienced developer who is learning Go.

## 1. Goal

When a visitor presses one of 4 buttons on the door station, mapped family members' Android phones ring like a real incoming call (even locked or killed). Anyone can answer, talk two-way with the visitor over video, and unlock the Yale Zuri door lock. The first person to answer wins, the others stop ringing and see who answered. Unanswered calls become a missed-call notification with a snapshot. Elders use it, so setup and the call UI must be trivially simple.

## 2. Locked decisions

| Area | Decision |
| --- | --- |
| Backend | Go, single binary, runs on a Proxmox VM or LXC with LAN access (Docker, host networking) |
| Phone app | Native Android (Kotlin), thin shell, sideloaded APK. All users are on Android |
| Call screen | Android Telecom self-managed call (native incoming-call UI), then a WebView of the TypeScript web app |
| Web UI | Vite + TypeScript (Preact or Lit), embedded in the Go binary with `go:embed` |
| Push | Firebase Cloud Messaging, high-priority data messages, sent via the Go service |
| Call signalling | SIP: the Go service registers to the door station (it is the SIP server) |
| Video and two-way audio | SIP media from the station (PCMU audio, H.264 video), bridged by the Go service to the phone over WebRTC (pion). See `docs/decisions/0001-call-audio-path.md` (changed 2026-11-07; was go2rtc + ISAPI talk) |
| Call control | SIP: 200 OK (with the station's session attributes copied) to answer, direct BYE to hang up. ISAPI only for snapshot and status |
| Unlock | Native Go implementation of Yale Access BLE via an ESPHome Bluetooth proxy (ESP32). A temporary HA REST fallback is allowed behind the same interface |
| Storage | SQLite (pure Go driver, for example `modernc.org/sqlite`) |
| Remote access | Cloudflare Tunnel for HTTPS and signalling, TURN server for remote WebRTC media |
| Notifications of faults | Push to admin people |
| Out of scope | Home Assistant integration, MQTT, tablets and speakers, translations (English only), iOS |

## 3. System architecture

```
KV8413 door station (SIP server :5065, ISAPI :80)
   ^ SIP REGISTER x4, INVITE, CANCEL, BYE         ^ ISAPI answer/hangup/snapshot
   |                                              |
+--------------- Go service (home server) -------------------+
| sip | isapi | call (state machine) | notify (FCM) | web    |
| unlock (Yale BLE) | store (SQLite) | health | go2rtc proxy  |
+--------------------------------------------------------------+
   | ESPHome native API (TCP 6053, Noise)   | HTTPS + WebSocket
   v                                        v
ESP32 BT proxy --BLE--> Yale Zuri      Android app (FCM + Telecom + WebView)
                                              |
                                              v  WebRTC (UDP)
                                         go2rtc / Frigate camera (two-way audio)
```

The door station owns the call session. The Go service only mirrors it, and answers or ends it.

## 4. Repo layout (monorepo)

```
/cmd/doorbell/main.go
/internal/config       YAML + env config, secrets handling
/internal/sip          sipgo client: 4 registrations, INVITE/CANCEL/BYE, 180/200+SDP, RTP sink
/internal/isapi        digest-auth client: answer, hangup, snapshot, event stream (optional)
/internal/call         session state machine, atomic pickup, timers, history
/internal/notify       FCM sender, routing, repeat, clear, missed-call
/internal/unlock       Unlocker interface; ha_rest, yale_ble implementations
/internal/esphome      ESPHome native API client (Noise + BLE proxy messages)
/internal/yale         Yale Access BLE protocol (handshake, lock/unlock, status)
/internal/store        SQLite: people, devices, mappings, call history, tokens
/internal/web          HTTP + WebSocket server, token signing, go2rtc proxy, admin API
/internal/health       connectivity watchdogs and admin alerts
/web                   Vite/TS app: call UI + admin/setup UI
/android               Kotlin app (single module)
/tools/probe           Phase 0 SIP probe
/deploy                Dockerfile, compose, Cloudflare/TURN notes
/docs                  captured traces, protocol notes, decisions
```

## 5. SIP layer (highest-risk, learn from device first)

Identities, registered on `<doorstation-ip>:5065`, password is the session password (keep out of logs and git):

| Button | Username |
| --- | --- |
| 1 | 10010110001 |
| 2 | 10010110002 |
| 3 | 10010110003 |
| 4 | 10010110004 |

Button identification comes from which identity the INVITE targets.

Behaviour to implement:

- REGISTER with digest auth, refresh before expiry (at about 50 to 70 percent of the granted Expires), re-register on 401/timeouts, detect door-station reboot. Expose per-identity state: registered, failed, offline.
- INVITE in: reply 100/180, create a call, set state `calling`, take a snapshot, notify.
- Answer: SIP `200 OK` whose SDP copies the offer's session-level `a=` attributes (never `lockNum`), accepting PCMU and H.264. The Go service relays this RTP to the phone's WebRTC peer. (Changed 2026-11-07, decision 0001; no ISAPI answer, no go2rtc talk.)
- CANCEL in: call ended without answer, so missed. BYE in: the remote ended an answered call.
- Reject: `603 Decline` (or ISAPI reject, whichever the device honours). Hangup after answer: `BYE` plus ISAPI hangup if required.
- Retransmissions, ACK handling, `481` for unknown dialogs, and a safety timer if the device sends nothing on no-answer.
- Duplicate presses within a few seconds map to the same call. A press while another call is active is logged and ignored (confirm behaviour in Phase 0).
- Library: `github.com/emiago/sipgo` (verify current API and licence before depending on it). Fall back to raw UDP if the device is non-standard.
- Networking: bind the local SIP port explicitly (configurable), use host networking, and set the correct Contact/Via IP for the LAN.

### Open questions Phase 0 must answer

1. Exact REGISTER behaviour: auth realm, Expires, one source port for 4 registrations or four?
2. What the INVITE looks like: To/Request-URI, headers, SDP offered codecs (G.711 probably).
3. After 200 OK, does ISAPI answer still need to be called? Order of the two?
4. What does the device send on timeout with no answer (CANCEL, nothing, ISAPI event)?
5. Does the door station keep ringing others or stop when one identity answers? We only answer once, but confirm.
6. Does unlocking or hanging up via ISAPI close the SIP dialog, or must we send BYE?
7. Do audio and video via go2rtc work while the SIP media path is open?
8. Behaviour when a second button is pressed during a call.

## 6. Call state machine

```
idle -> calling -> answering -> answered -> ended
          |            |
          +-> missed   +-> failed
          +-> rejected
```

- One active call at a time, protected by a mutex. Each call has a UUID, button, snapshot path, timestamps, answered\_by, unlocked\_by, end\_reason.
- **Atomic pickup:** `Answer(callID, person)` takes the lock, checks state is `calling`, sets `answering`, then performs SIP 200 and ISAPI answer. The loser receives `409 already answered by X`.
- Every end path (CANCEL, BYE, reject, unlock, own timeout, device offline) goes through one `endCall(reason)` that updates the DB, clears pushes, broadcasts to WebSockets, and stops RTP.
- Unlock is allowed only while a call is `calling`, `answering`, or `answered`, or within 10 seconds of the end. A successful unlock ends the call.
- Fallback timeout (default 45 seconds) if the device never reports the end.

## 7. Notification and call experience (Android)

### Go side (`notify`)

- On `calling`: look up people mapped to that button, find their registered devices (FCM tokens), send **high-priority data-only** FCM messages with: call\_id, button label, snapshot URL, per-person signed token, expiry.
- On answered: send FCM `call_answered` to all other devices (stop ringing, show 'Answered by X' briefly).
- On end: `call_ended`. On missed: FCM that makes the app show a normal notification 'Missed: Front gate' with the snapshot.
- Invalid FCM tokens are removed after errors. Retry transient errors with backoff.
- Optional per-person quiet hours (lower priority, no ring).

### Android app (Kotlin, keep it small)

- `FirebaseMessagingService` receives data messages.
- Register a self-managed `PhoneAccount`, and on `call` messages use `TelecomManager.addNewIncomingCall` to show the native incoming-call UI and ringtone. Needs `MANAGE_OWN_CALLS`.
- On Answer: launch an Activity with a full-screen WebView loading `https://<host>/call/<call_id>?t=<token>`. Grant `RECORD_AUDIO` and camera-less WebRTC via a `WebChromeClient.onPermissionRequest` handler. Keep the screen on and route audio to the speaker or earpiece with a toggle.
- On Decline: notify the service (reject only if configured, otherwise just stop local ringing so others may still answer).
- Fallback if Telecom fails: high-priority notification with full-screen intent on the alarm channel.
- **Pairing:** admin page shows a QR code (server URL + one-time pairing code + person). The app scans it, registers FCM token, and stores the device token. No logins for elders.
- **Setup wizard in app:** permissions (notifications, mic, phone account), battery-optimization exemption, OEM autostart instructions (Xiaomi, Oppo, Vivo, Realme are common), then a 'Send test call' button.
- Update path: sideload APK; the app can show a banner if the server advertises a newer version, with a download link.
- Firebase: free project, `google-services.json` in the app, service-account JSON on the server (secret).

## 8. Web app (TypeScript)

Two parts, one codebase:

**Call UI** (opened by the app WebView, also usable in a browser):

- Shows live video, button label, status (Calling, Answered by Ramesh, Ended).
- Three huge buttons: **Answer**, **Unlock**, **Hang up** (plus Reject). Large type, high contrast, minimal text.
- Answer first starts the microphone and the WebRTC session to go2rtc (via the Go proxy), then calls `POST /api/calls/{id}/answer`. This avoids the visitor hearing silence.
- Unlock requires a deliberate tap (confirm slide or press-and-hold, configurable), calls `POST /api/calls/{id}/unlock`.
- WebSocket `/ws/calls/{id}` pushes state changes in real time.

**Admin UI** (LAN or Cloudflare Access protected):

- People, devices (pairing QR), button-to-people mapping and labels, unlock settings, door station and go2rtc settings, call history with snapshots, health status, test call.

**Identity:** per-person, per-call signed token (HMAC or JWT, short expiry, bound to call\_id and person\_id). The token authorizes answer, unlock and hangup for that call only. All actions are logged with the person.

## 9. Video and audio

> Changed 2026-11-07 (decision 0001): call audio and video come from the SIP call and are bridged to WebRTC by the Go service. go2rtc is optional, for a ringing preview only, and must never start ISAPI talk during a call. The HTTPS, TURN and snapshot notes below still apply.

- go2rtc camera stream (from the Frigate setup) with ISAPI two-way audio. Browser connects via WebRTC. Proxy go2rtc's WebSocket/HTTP signalling through the Go service so the client only knows one origin.
- Microphone requires a secure context. Use HTTPS with a real certificate. Recommended: one domain, split DNS, so on home Wi-Fi it resolves to the server's LAN IP (fast, no tunnel), and remotely resolves to Cloudflare. Obtain the certificate with DNS-01 (Cloudflare DNS) or terminate in the tunnel for remote and in a local reverse proxy for LAN.
- Cloudflare Tunnel carries HTTP and WebSocket only. WebRTC media is UDP. For off-network answering, set up a TURN server (Cloudflare Realtime TURN or coturn) and give its credentials to the browser via the Go API. Do not push video streams through the tunnel.
- Snapshot on call start: fetch from go2rtc/Frigate (`/api/frame.jpeg`) with ISAPI snapshot as a fallback.

## 10. Unlock subsystem (Yale Zuri via ESPHome BT proxy)

```go
type Unlocker interface {
    Unlock(ctx context.Context) error
    State(ctx context.Context) (LockState, error)
}
```

Implementations: `homeassistant` (calls HA REST `button.press` or `lock.unlock`, use as day-one fallback) and `yale_ble` (native).

### Native implementation steps

1. **ESPHome native API client** (`/internal/esphome`): TCP to the proxy on 6053, protobuf messages generated from ESPHome's `api.proto` (pin a version), Noise encryption (`Noise_NNpsk0_25519_ChaChaPoly_SHA256`) using the proxy's API key. Evaluate existing Go clients first, otherwise implement the subset: hello, connect, device info, BLE advertisements subscribe, BLE device connect, GATT services, read, write, notify subscribe, disconnect.
2. **Proxy config:** re-flash the ESP32 with `bluetooth_proxy: active: true`, `api: encryption: key: <generated>`, static IP, and a good Wi-Fi signal near the lock. Use the ESPHome-recommended config; ESP-IDF framework preferred for BLE stability.
3. **Yale protocol** (`/internal/yale`): port from the open-source `yalexs-ble` Python library after reading it and checking its licence: secure session handshake, encrypted command framing, lock and unlock, status. Pre-connect when a call starts to cut latency.
4. **Credentials:** the lock's offline key and key slot were already provisioned by Home Assistant's Yale Access Bluetooth integration. Easiest path: read them once from HA's stored config entry for that integration (`.storage/core.config_entries` inside the HA config, look for the `yalexs_ble` entry), then place them in the Go service's secrets file. Do not log them. Alternatively re-derive via the Yale/August cloud login with 2FA in a one-off tool.
5. **Test:** record known-good traffic by running HA's integration against the proxy, then replay in Go unit tests. Run manual tests with the door open and a physical key at hand.
6. **Reliability:** retries with backoff, clear failure result to the UI, connection-slot awareness (ESP32 has few), and a health check that the lock is reachable.

Safety: keep a physical key or keypad fallback. Never unlock outside the rules in section 6.

## 11. Health and admin alerts

Send FCM to admin people (and show in admin UI) for: door station unreachable, SIP registration failed or lost, ISAPI auth failure, go2rtc/camera down, ESP32 proxy offline, lock unreachable, FCM errors, tamper event (if exposed by ISAPI), RTP/SDP failures. Debounce alerts and send a recovery message. Also expose `/healthz` for external monitoring.

## 12. Data model (SQLite)

- `people(id, name, is_admin)`
- `devices(id, person_id, fcm_token, label, last_seen, app_version)`
- `buttons(id 1..4, label, sip_username)`
- `button_people(button_id, person_id)`
- `calls(id, button_id, started_at, answered_at, ended_at, answered_by, unlocked_by, end_reason, snapshot_path)`
- `events(id, call_id, ts, type, person_id, detail)` (audit log)
- `pairing_codes(code, person_id, expires_at, used)`

## 13. Configuration and secrets

YAML config plus environment-variable overrides. Secrets (door station password, SIP session password, FCM service account, token signing key, ESPHome key, Yale key and slot, HA token if used) come from a secrets file or env, never committed. Redact secrets and digest `response=` values in logs. Provide a `config.example.yaml`.

## 14. Deployment on Proxmox

- A small VM or privileged LXC with Docker, `network_mode: host` (SIP needs predictable UDP source port and reachability from the door station).
- Persistent volume for SQLite and snapshots.
- Reverse proxy or `cloudflared` for HTTPS. TURN server separate or Cloudflare.
- Static IP or DHCP reservation. Door station SIP target is the door station itself, so the service needs only outbound UDP to it plus inbound for replies.
- Systemd or compose restart policy, log rotation.

## 15. Build phases and acceptance criteria

**Phase 0a: SIP probe (`/tools/probe`)**

- Go program registers all 4 identities on `<ip>:5065`, logs every raw SIP message with timestamps, replies 180 to INVITEs, and with a flag sends 200 OK + minimal SDP, then BYE after N seconds.
- Done when: raw logs captured for press on each button, answer, cancel by visitor, timeout, and second press during call. Answers to section 5 questions written into `/docs/sip-findings.md`. Passwords redacted.

**Phase 0b: ISAPI probe**

- Curl or Go calls for device info, snapshot, and the answer/hangup/reject call-control endpoints (find the right ones via the device's ISAPI docs or capture from iVMS). Document results.

**Phase 0c: Android spike**

- Throwaway app receiving an FCM data message on a locked, killed device and showing a Telecom incoming call, then opening a WebView with mic permission and WebRTC to go2rtc over HTTPS. Test on the elders' actual phone models.

**Phase 0d: ESPHome/BLE spike**

- Go connects to the encrypted proxy API, scans, finds the lock, opens a GATT connection and lists services.

**Phase 1: Core service**

- Config, store, SIP registrations, call state machine, ISAPI client, snapshots, health logging.
- Done when: pressing each button creates the right call in the DB, and end paths (cancel, timeout) are correct with unit tests using a fake SIP peer.

**Phase 2: Control and web**

- Atomic answer, hangup, reject, tokens, WebSocket updates, call UI with go2rtc WebRTC and two-way audio, admin UI skeleton.
- Done when: two browsers race to answer and exactly one wins; the other shows who answered.

**Phase 3: Android app and notifications**

- Pairing QR, FCM, Telecom call, WebView, answered/ended/missed handling, setup wizard.
- Done when: three real phones ring, one answers, the others stop within about 2 seconds, and a missed call produces a snapshot notification.

**Phase 4: Unlock**

- `Unlocker` with HA fallback first, unlock rules, audit logging, then native Yale BLE with retries and tests.
- Done when: unlock from the call UI works end to end in under about 5 seconds, and fails safely when the proxy or lock is unreachable.

**Phase 5: Polish and hardening**

- Health alerts, call history UI, quiet hours, remote access with TURN, backups, security review, install docs.

## 16. Testing strategy

- Unit tests for the state machine, token signing, and notification routing.
- A fake SIP door station (Go test server using sipgo) replaying captured dialogs from Phase 0.
- Race test for simultaneous answers (`go test -race`).
- Golden tests for Yale frames against captured sessions.
- Manual device checklist before each release: all four buttons, answer on LAN and cellular, cancel, timeout, unlock, offline recovery, battery-optimised phones.

## 17. Security rules

- Tokens are per person and per call, short-lived, bound to call\_id. Unlock and answer need a valid token.
- HTTPS only. Admin UI behind LAN access or Cloudflare Access.
- Rate-limit unlock attempts. Audit log every answer, unlock, and hangup with person and time.
- ESPHome API encryption on. ISAPI uses a dedicated limited-privilege door-station user if the device supports it.
- Secrets never in git, logs, or snapshots.

## 18. Working agreements for Claude Code

Copy this block into the repo's `CLAUDE.md`:

- The developer is learning Go. Write idiomatic, well-commented Go, explain non-obvious choices briefly, prefer the standard library, keep packages small, and use `context.Context`, `errors.Is/As`, and table-driven tests.
- Do not guess device behaviour. Where the SIP, ISAPI, ESPHome or Yale protocol is not verified by a captured trace or source reading, say so and put it behind an interface with a TODO linking to `/docs`.
- Verify library versions, APIs and licences before depending on them (`sipgo`, protobuf, Noise, SQLite driver, Firebase Admin).
- Build in phases. Finish and verify each phase's acceptance criteria before moving on. Ask for the Phase 0 captures when needed rather than inventing them.
- Never log or commit secrets. Redact SIP digest responses.
- Keep Android code minimal and in a single module. Keep business logic in Go.
- Keep the Unlocker, Notifier and DoorStation (SIP+ISAPI) behind interfaces so they can be faked in tests.

## 19. Things still to decide or check

1. Exact ISAPI call-control endpoints on the KV8413 (answer, hangup, reject, unlock-relay not needed).
2. Whether FCM data messages deliver reliably on the elders' phone brands.
3. TURN provider choice and whether your ISP uses CGNAT (affects port-forward options).
4. Whether ESP32 proxy placement gives stable BLE range to the Zuri.
5. Whether to keep the HA fallback after native BLE proves stable.
6. Quiet hours: wanted or not.
