# 0001: Call audio and video path

**Decided 2026-11-07: answer over the door's private SIP with its session attributes
copied, and bridge the call's own RTP (PCMU audio, H.264 video) to the browser over
WebRTC.** Implemented in `butler/door.py`, `butler/sip.py` and `butler/bridge.py`.

## Context

Answering takes a SIP `200 OK`; without it the door keeps ringing. Once answered, the
door sends media to the address in our SDP. The door offers Opus, PCMU and PCMA audio and
H.264 Constrained Baseline video (`packetization-mode=1`), all of which a browser's
WebRTC plays natively, so no path needs transcoding. SIP media flows only after answer.

## Options considered

| Option | Idea | Outcome |
| --- | --- | --- |
| **A. go2rtc for media** | SIP only answers and ends the call; go2rtc pulls RTSP and talks back through ISAPI two-way audio | **Failed** (2026-10-25). During an answered SIP call go2rtc's talk-back didn't work, and the door's SIP RTP dropped from ~25 to ~0.5 packets/s. It worked again as soon as the SIP call ended: the door has **one talk channel**, and SIP owns it during a call |
| **C. Ring over SIP, talk over ISAPI** | Answer, end the door's call at once (direct BYE, or ISAPI `hangUp`), then talk via go2rtc's ISAPI backchannel | Workable, but the door then shows idle while you talk, its talk limit stops applying, and a second press starts a new ring. ISAPI `reject` beeps at the door. Dropped |
| **VoIP Gateway mode** | Switch the door to standard SIP so it registers to our own server | Others report two-way audio this way, but it loses Hik-Connect and indoor-station features and needs a server. Dropped once private mode worked |
| **B. Bridge SIP media in private mode** | Stay registered as the button identities; answer; relay RTP to WebRTC | **Chosen** |

## What unblocked B

Private-mode SIP audio first looked one-way: the door never played our audio. The cause
was our SDP answer, not the mode. The door plays our RTP once the `200 OK` copies every
session-level `a=` attribute from its offer (`doorFloor`, `responseType:0`, `doorType`,
`isSpecialType`, `isConfirm`, `version`, `isCall`). `responseType:0` alone isn't enough;
`lockNum` is never sent back. A plain, unauthenticated REGISTER is enough, and accepting
video or `ptime` doesn't matter. Details: [kv8413-findings.md](../kv8413-findings.md)
§2.5.

## Consequences

- The door keeps its own call state: a press hangs up, the talk limit applies, and it
  shows the call as active.
- No ISAPI credentials, no mode change; Hik-Connect stays available (whether our answer
  affects Hik-Connect calls is untested).
- Our hang-up is a BYE sent directly to the door's `:5060`; through its `:5065` proxy it
  is ignored.
- go2rtc isn't needed for calls. It must never start ISAPI talk during a call (exclusive
  talk channel). It stays an option for a preview while ringing.

## Evidence (real door, 2026-11-07, button 1)

- Two-way audio: a listener at the door heard our beep and an echo of their own voice.
- Through the bridge, Chrome got two-way audio and live video.
- Door audio: PCMU, 25 packets/s, 40 ms each. Door video: ~50–57 packets/s, at most 1400
  bytes each, a keyframe every 2.0 s. Media started ~70 ms (video) and ~300 ms (audio)
  after the door's ACK.

## Still open

- Buttons 2 to 4 for two-way audio (only button 1 was tested).
- Visitor-side audio quality and echo on a real call through the bridge.
- A preview while ringing: RTSP, or the door's live view over SIP (findings §2.8).
- Answering away from home needs ICE/TURN ([roadmap.md](../roadmap.md), Phase 4).
