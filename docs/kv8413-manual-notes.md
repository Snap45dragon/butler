# KV8413 manual notes

Source: Hikvision "Video Intercom Villa Door Station User Manual" V2.2.65 (2025-06-25),
88 pages. It covers DS-KV8113/8213/8413-WME1(C), surface and flush versions. These notes are
summaries in our own words and page references for what matters to this project. Page
numbers are the manual's printed page numbers.

**What the manual does not cover:** anything about the SIP or ISAPI protocols. It has no
call-control endpoints and no SIP message details. It is a guide to the web UI, so it tells
us which settings exist, not how the wire protocol behaves. Phase 0 captures remain the
source of truth.

## Settings that affect our design

| Setting (web UI path) | Page | What it does | Why it matters |
| --- | --- | --- | --- |
| Video Intercom → Call Priority | 54 | Ring duration per call-priority level; the next level is called when one times out | This is probably where the **~60 s no-answer timeout** comes from. The iVMS section (p.70) gives a 15 to 60 s range |
| Video Intercom → Call Parameters → Call Settings | 54 | **Max. communication time 90 to 1800 s** | The station will end an *answered* call after this. Expect a BYE from the station. Set it to a few minutes |
| Video Intercom → Call Parameters → Press Button to Call | 55 | Maps each button to a room number, with an optional **time schedule** | Where our 4 buttons get their targets. A schedule could disable a button at night |
| Video Intercom → Call Parameters → Number Settings | 55 | Maps a room number to a SIP number | Where `10010110001..4` come from |
| Intercom → Video Intercom Network (also wizard 5.5) | 27, 53 | Registration password, main station IP, private (SIP) server IP, "Protocol 1.0" toggle | The "registration password" is probably the SIP session password. The station did not challenge our REGISTERs; check whether this field is empty or ignored in the current mode |
| Network → Device Access → VoIP | 43 | **VoIP gateway mode:** the station registers as a client to an external SIP server (IP, port, user, password, expiry 15 to 99 min) | An alternative architecture: our Go service is the SIP registrar and the station calls us. Not needed now (the current mode works), but worth knowing if the current mode turns out limited |
| Video/Audio → Audio → SIP Audio Encoding | 45 | Enable, disable and reorder SIP audio codecs | We could offer only PCMU/PCMA, which simplifies SDP and the go2rtc audio path |
| Video/Audio → Video | 43 | Stream type, resolution, bitrate, codec, I-frame interval | Tune the go2rtc/Frigate stream |
| Network → Network Service → RTSP | 40 | RTSP port | The go2rtc camera source |
| Network → Network Service → WebSocket(s) | 43 | WebSocket ports | Possibly an event channel; unexplored |
| Event → Linkage Settings | 48 | Tamper alarm and door-open-timeout events, with "Notify Surveillance Center" | Tamper events for health alerts (build plan section 11), probably via the ISAPI alert stream |
| Access Configuration → I/O Settings | 37 | Output 1 = electric lock (default); Output 2 = disabled, mechanical doorbell or electric lock | We use the Yale BLE lock, not these relays. Note: the INVITE's `a=lockNum:1` matches one lock output |
| Access Control → Door Parameters | 50 | Relay open duration | Only relevant if a relay lock is ever wired |
| Network → Device Access → Hik-Connect | 41 | Hikvision cloud app | Check whether it is enabled. It is another path into the device; turn it off if unused |

## Tools on the device that help Phase 0b

- **Protocol Testing** (Maintenance → Protocol Testing, p.56): a built-in console that sends
  a protocol request (ISAPI) to the device and shows the response headers and body. Use it
  to explore call-control endpoints from the browser before writing Go code.
- **Capture Network Packet** (Maintenance → Device Debugging, p.58): the device records its
  own traffic for a set duration and size. Use it to capture what the official app or iVMS
  sends when it answers, hangs up or unlocks, and so find the real ISAPI calls.
- **Log** (Maintenance → Log, p.59): device logs with remote host IPs, useful to confirm our
  requests arrive.
- **SSH** (Device Debugging, p.58): leave it disabled.

## Facts confirmed by the manual

- Hikvision documents only Hik-Connect, iVMS-4200 and Hikvision indoor stations as ways to
  answer calls. Our SIP approach is not officially documented.
- The iVMS client can answer, hang up and unlock remotely (p.70). Those actions exist in the
  device's API, so capturing iVMS traffic is a good way to find them.
- One video intercom device can connect to only one client software instance at a time
  (p.70). Watch for conflicts if iVMS or Hik-Connect is also connected.
- Admin password rules (p.36): 8 to 16 characters, at least 2 character types. Use a
  dedicated limited ISAPI user if the device allows it (build plan section 17).

## Settings to check on our device (next session)

1. Call Priority → ring duration. Confirm 60 s; that explains the timeout.
2. Call Settings → max communication time. Set it to around 300 s.
3. Video Intercom Network → registration password, and whether "Protocol 1.0" is on.
4. SIP Audio Encoding → current codec order. Consider only PCMU and PCMA.
5. Hik-Connect → on or off.
6. Firmware version (Overview → Basic Information). Record it in `docs/sip-findings.md`.
