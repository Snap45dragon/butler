# 0001: Call audio path (SIP media vs go2rtc)

> **Implemented (2026-11-07)** in `internal/door` (SIP, attributes copied, direct BYE)
> and `internal/bridge` (WebRTC relay). The probe, its scenarios and the Asterisk kit
> mentioned below were removed once every question was answered; they are in git history
> at commit `eeee6e3`. Their notes moved to [`docs/archive/`](../archive/README.md).

Status: **decided (2026-11-07): Option B in private SIP mode, for audio and video.**
The Go service stays registered to the station's private SIP server, answers with the
station's session attributes copied, and bridges the call's SIP media (PCMU audio,
H.264 video) to the phone over WebRTC. See the last section. Earlier choices (A, B in
VoIP Gateway mode, C) are kept below for the record.

## Context

Answering a call takes a SIP `200 OK`: without it the station keeps ringing. Once we
answer, the station starts sending its media to the address in our SDP, and it probably
expects media back. That gives two possible paths for the talk audio between the visitor
and the phone.

From the session 1 INVITE we know:
- Audio offer: `OPUS/16000`, `PCMU/8000`, `PCMA/8000` and others. Browsers' WebRTC speaks
  Opus and G.711 natively, so **no transcoding** is needed on either path.
- Video offer: `H264`, `profile-level-id=42801F` (constrained baseline),
  `packetization-mode=1`. WebRTC in the browser can play this directly too.
- SIP media only flows **after** answer. The preview while ringing has to come from
  RTSP/go2rtc either way.

## Option A: go2rtc for media, SIP for signalling only (build plan default)

- The phone's WebView talks WebRTC to go2rtc (proxied by the Go service).
- go2rtc pulls video and audio over RTSP and sends talk audio back through Hikvision's ISAPI
  two-way audio channel.
- SIP answers and ends the call. Our SDP points at a sink that discards the station's RTP.
- **Pro:** go2rtc and Frigate already exist; go2rtc handles WebRTC, ICE and TURN; the same
  stream serves the ringing preview and the call.
- **Risk:** during a SIP call the station may route its microphone and speaker to the SIP
  session only. ISAPI two-way audio could then be refused, cut off, or played on top of
  SIP. The manual's "one client at a time" note makes this a real possibility.

## Option B: bridge SIP media to WebRTC in the Go service

- Our SDP answer points at the Go service. It relays RTP between the station and the
  phone's WebRTC peer connection (`github.com/pion/webrtc`), choosing Opus or PCMU on both
  legs so packets pass through unchanged.
- go2rtc is still used for the ringing preview, and optionally for video during the call.
- **Pro:** this is the station's intended call path. Echo cancellation and audio routing on
  the station behave as with a real indoor monitor, and the station's own call lifecycle
  matches the audio.
- **Cost:** more Go code (pion, RTP relay, ICE/TURN config of our own), and an extra
  library to verify.

## How we decide

Scenario 7 in `tools/probe/README.md`:
1. Run `probe -answer -bye-after 60s`. Check the probe logs show `RTP media from station`
   (the station really sends SIP audio after answer) and with which payload type.
2. While that call is up, start two-way audio for the doorbell in go2rtc's web UI.
3. Visitor side: is the go2rtc talk audio heard? Phone side: is the visitor heard over
   go2rtc?

If both directions work during the SIP call, choose **A**. If not, choose **B**, or B for
audio and go2rtc for video.

## Decision (2026-10-25)

Scenario 7 failed for Option A. During an answered SIP call, go2rtc's two-way audio did
not work. It worked again as soon as the SIP call ended. Meanwhile the station's SIP RTP
dropped from ~25 to ~0.5 packets/s. The station has a single talk channel, and SIP owns it
while a call is up.

So:
- **Audio: Option B.** The Go service terminates the SIP RTP and bridges it to the phone's
  WebRTC peer connection. Choose PCMU (or Opus) on both legs so packets pass through
  unchanged.
- **Video:** go2rtc/RTSP for the ringing preview, and for the call too if RTSP video keeps
  working while SIP is up (to confirm). Fallback: accept the SIP `m=video` H.264 stream and
  bridge it the same way.
- **go2rtc talk must not be started** for doorbell calls. It would take the channel away
  from SIP.

Before building it, the probe proves both SIP directions on the real device:
`-tone` (we send a test tone: is it heard at the door?) and `-record` (save the station's
audio: is the visitor intelligible?).

## Update (2026-10-25, after sessions 7 and 8 and research)

In the station's private-SIP mode our talk direction is silent (see `docs/archive/sip-findings.md`).
Research (`docs/archive/research/2026-10-25-sip-talk-audio.md`) shows two-way SIP audio is proven
with the station in **standard SIP / "VoIP Gateway" mode**, registering to our server.
Option B stays, but **the SIP topology is under review**: the proposal is to switch to
VoIP Gateway mode. Pending the user's decision.

## Final decision (2026-10-25): Option C, Hikvision-Addons style

Chosen by the user over switching to VoIP Gateway mode.

- **SIP is used only for ring detection.** We stay registered to the station's private
  SIP server as the four button identities. INVITE means a ring; CANCEL means missed.
  Both are proven in sessions 1 to 5.
- **On answer in our app:** end the station's call so it frees its speaker and mic, then
  open go2rtc's ISAPI two-way audio (`isapi://` backchannel next to the RTSP source).
  Session 6 showed go2rtc talk failing during a SIP call and working right after it ended.
- **How the station's call is ended**, to be decided by a probe comparison at the door:
  1. **ISAPI `hangUp`**: `PUT /ISAPI/VideoIntercom/callSignal?format=json`,
     `{"CallSignal":{"cmdType":"hangUp"}}`. Used by arturzx/sip-indoor-station on the
     sibling KV6113; unverified on the KV8413. Expect a SIP CANCEL from the station.
  2. **SIP answer + immediate BYE** (direct to `:5060`). Already proven to free talk-back
     (session 6) and to be accepted (session 3). It needs no ISAPI credentials.
  3. ISAPI `reject` is not wanted: Hikvision-Addons reports it plays "beep beep beep"
     at the door.
- **Audio path:** phone WebView ⇄ go2rtc WebRTC (proxied by the Go service) ⇄ station
  RTSP (visitor audio and video) + ISAPI backchannel (our voice). No SIP media at all.
  The SIP RTP sink is no longer needed in production.
- **End of conversation:** close go2rtc's backchannel, and if the channel sticks,
  `PUT /ISAPI/System/TwoWayAudio/channels/1/close` (Hikvision-Addons found it necessary).

### Consequences for the build plan
- Once we free it, the station sees the call as over. During the conversation it shows
  idle, its 300 s limit doesn't apply, and **a visitor pressing a button again starts a
  new ring** instead of hanging up. Our own call state machine owns the conversation's
  lifetime (timeout, hang-up) and must ignore or merge a new INVITE that arrives during a
  conversation it already owns.
- Phase 0 questions that still matter: what the visitor sees or hears when we end the
  station's call (a "call ended" prompt could make them walk away), how fast go2rtc talk
  becomes available after it, and that RTSP video keeps running throughout.
- The SIP-media findings (one-way audio, the station's fixed SSRC) are now background
  only.

## Update (2026-10-26): leaning towards VoIP Gateway mode

The user prefers putting the station in **VoIP Gateway** (standard SIP) mode,
registering to our own server: Hik-Connect is not used, so losing it costs nothing.
Before we build our own server, an off-the-shelf end-to-end test (Asterisk + Linphone,
`deploy/sip-test/README.md`) checks the open points:
two-way audio (echo test on extension 600), each button dialling its own number,
hang-up in both directions, ring timeout, and go2rtc video during a SIP call.
If it passes, decision B (bridge SIP RTP to WebRTC in Go) applies in VoIP mode, and
option C stays as the fallback.

## Update (2026-11-07): private-mode SIP audio works

The talk direction was silent because of our SDP answer, not because of the topology.
With the station still in its default private mode, it plays our RTP once the `200 OK`
copies every session-level `a=` attribute from its offer (`doorFloor`, `responseType:0`,
`doorType`, `isSpecialType`, `isConfirm`, `version`, `isCall`).

Tested with the `kv8413-sip-lab` tool and a listener at the door (button 1):
- **Two-way audio:** the beep was heard, and an echo of the listener's own voice was
  heard.
- **H.264 video:** streams for the whole call when `m=video` is accepted.
- **Minimal setup:** a plain, unauthenticated REGISTER (like the Go probe's) is enough.
  Video, `ptime` and the Registration Password are not needed.
- **Not enough:** `responseType:0` alone.

Details are in `docs/kv8413-findings.md` §2.5 and §2.7.

What this changes:
- **Option B** (bridge SIP RTP to the phone's WebRTC in Go) is viable **without** VoIP
  Gateway mode. The Go service registers as the button identities, as now, and answers
  with the attributes copied. PCMU passes through to WebRTC unchanged.
- **Video** can come from the same SIP call (H.264, `packetization-mode=1`) instead of
  go2rtc/RTSP. go2rtc is then needed only for the ringing preview, or not at all.
- **The station's own call state is kept:** a press hangs up, the 300 s intercom limit
  applies, and the station shows the call as active. These were the main costs of
  Option C.
- **No ISAPI credentials** are needed for talking, and no VoIP Gateway switch. Hik-Connect
  stays available. Whether our answer interferes with Hik-Connect calls is untested.

Still to settle before choosing:
- Buttons 2 to 4 (only button 1 was tested).
- Whether the visitor-side experience matches a real indoor station (audio levels, echo).
- Effect on Hik-Connect.

## Decision (2026-11-07): Option B in private mode, audio and video over SIP

Chosen by the user after the private-mode result above.

- **Signalling:** unchanged. Register as the four button identities on the station's
  private server (no password needed), INVITE means a ring.
- **Answer:** SIP `200 OK` whose SDP copies every session-level `a=` attribute from the
  offer except `lockNum`, accepts PCMU audio and the H.264 video stream. No ISAPI call is
  needed to answer or talk.
- **Media:** the Go service terminates the station's RTP and relays it to the phone's
  WebRTC peer connection (`github.com/pion/webrtc`, to be verified before depending on
  it): PCMU passes through unchanged, H.264 is repacketised as RTP without transcoding.
  Phone audio goes back the same way as PCMU to the station.
- **Hang-up:** our BYE goes directly to the station's `:5060` (proven); the station's
  own BYE (second press, 300 s limit) ends the call on our side.
- **go2rtc:** not needed for calls. It stays an option for a ringing preview (RTSP),
  but must not start ISAPI talk during a call (exclusive talk channel).
- **Option C and VoIP Gateway mode** are dropped; probe scenarios 11 and 12 are no
  longer needed.

Bridge spike (2026-11-07): `internal/bridge` and the probe's `-web` mode. In Chrome, the
door's recorded H.264 (1280×720, Baseline, keyframe every ~2.2 s) and audio, replayed as
RTP, played through the bridge with no loss, a 40 ms audio buffer and a 5 ms video
buffer. The browser's microphone direction is covered by tests; the live door test is
probe scenario 14.

**Proven at the real door (2026-11-07, probe scenario 14):** button 1, answered by the
probe with the copied attributes, with Chrome on the Mac connected to the bridge. Two-way
audio and live video both worked. From the probe log:
- Door audio: PCMU, 25 packets/s (332 bytes), steady.
- Door video: ~50–57 packets/s; the door's own packets are at most **1400 bytes**, so the
  bridge's splitting to 1200 bytes is needed. A **keyframe every 2.0 s**.
- Media started ~70 ms (video) and ~300 ms (audio) after the door's ACK.

Still to check, without blocking Phase 1:
- The page's delay figures from a live call (buffer, round trip), and a listening check
  of the delay at the door.
- Buttons 2 to 4 (probe scenario 13).
- Visitor-side audio quality and echo on a real call through the bridge.
- Ringing preview source: RTSP (go2rtc or our own pull) vs the station's live view over
  SIP (`docs/kv8413-findings.md` §2.8).
- Effect on Hik-Connect (not used here, so low priority).
- ICE/TURN for answering off the home network (Phase 5).
