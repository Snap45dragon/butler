# Hikvision DS-KV8413 villa door station: SIP, ISAPI and third-party integration notes

Practical notes for anyone connecting a Hikvision **DS-KV8413** (4-button villa door
station) to their own software: a home-automation system, a custom app, a SIP phone or a
PBX. They cover how the device behaves on the wire, its quirks, what works, what doesn't,
and which integration approach to pick.

The findings come from hands-on tests against one unit on a home LAN (October–November 2026), from
Hikvision's documentation, and from other people's integrations. They probably apply to
the sibling models DS-KV8113 / DS-KV8213 and the -WME1(B/C) variants as well, but that
isn't verified.

**How sure each statement is:**

- ✅ **Tested**: observed on a real KV8413
- 📖 **Documented**: Hikvision manual or vendor guides
- 🔎 **Reported**: other people's integrations or forum posts
- ❓ **Unknown**: not yet established

> Firmware matters with Hikvision. Hikvision itself says SIP support can differ between
> units of the same model. The tested unit used the V2.2.65 manual; its exact firmware
> wasn't recorded. Check your firmware (web UI → Overview → Basic Information) before
> relying on any detail below.

---

## TL;DR

- The door station has **two SIP modes**:
  - **Private Hikvision SIP** (default, for Hikvision indoor stations and Hik-Connect)
  - **Standard SIP / "VoIP Gateway"** (for third-party SIP servers and phones)
- **Private mode:** a third-party client can register as an "indoor station", receive ring
  events, and get **two-way audio plus video** ✅. The one trick: your `200 OK` SDP must
  **copy the door's custom session attributes** (`a=doorFloor`, `a=responseType:0`, …).
  With a plain SDP answer, which is what generic SIP clients send, the door never plays
  your audio, so you get one-way audio. See 2.5. No password, ISAPI or mode change is needed.
- **VoIP Gateway mode** (the door station registers to *your* SIP server) also gives
  two-way SIP audio; others report it working with Asterisk, Yeastar, VoiceX and custom
  servers 🔎.
- **ISAPI two-way audio** (for example go2rtc's `isapi://` source) works once the
  station's SIP call has ended 🔎✅. It was the usual workaround while private-mode SIP
  audio seemed one-way.
- **Talk-back is exclusive.** While a SIP call is active, ISAPI two-way audio doesn't work,
  and vice versa ✅.

---

## 1. Device basics

| | |
| --- | --- |
| Buttons | 4. **No hang-up key**: with no call active, a press starts a call; **during a ringing or answered call, any press ends it** ✅ |
| Ports | UDP **5065**: built-in SIP server/proxy (private mode). UDP **5060**: the station's own intercom SIP user agent. TCP 80: web UI + ISAPI. TCP 554: RTSP. TCP 8000: Hikvision SDK (iVMS-4200, Hik-Connect) 📖✅ |
| SIP User-Agents | `sipServer` (registrar on 5065), `HKVS/2.0` (intercom on 5060) ✅ |
| Relay outputs | Output 1 = electric lock by default; Output 2 = off, mechanical doorbell or lock 📖 |

### Useful settings (web UI) 📖✅

| Setting | Where | Notes |
| --- | --- | --- |
| Max. Ring Duration | Video Intercom → Call Parameters → Call Settings | Manual says 15 to 60 s; the web UI accepted 65 s. The station sends **CANCEL** when it runs out |
| Max. Intercom Duration | same page | 90 to 1800 s. The station sends **BYE** when an answered call reaches it |
| Press Button to Call | Video Intercom → Call Parameters | Button → room number, optional time schedule |
| Number Settings | Video Intercom → Call Parameters | Room number → SIP number |
| SIP Audio Encoding | Video/Audio → Audio | Enable and reorder SIP audio codecs |
| VoIP Gateway | Network → Device Access → VoIP | Standard SIP client: server IP/port, user, password, expiry 15 to 99 min |
| Protocol Testing | Maintenance → Protocol Testing | ISAPI console in the browser |
| Capture Network Packet | Maintenance → Device Debugging | The station captures its own traffic, so no port mirroring is needed |

---

## 2. Private Hikvision SIP mode (default)

In this mode the door station runs a SIP registrar on **UDP 5065**, and "indoor
stations" register to it. A third-party SIP user agent can register as one of those
indoor identities.

### 2.1 Registration ✅

- **Identities:** each button rings a numeric identity, e.g. `10010110001` to
  `10010110004` for buttons 1 to 4 (community/building/unit/floor/room numbering). The
  INVITE's Request-URI user tells you which button was pressed.
- **No authentication for a plain REGISTER:** it gets `200 OK` at once for **any**
  identity, with no 401 challenge, even with the station's *Registration Password* set.
  **Any device on the LAN can register as an indoor identity.** Isolate the station (VLAN
  or firewall on UDP 5065).
- **Indoor-style REGISTER is handled differently:**
  - A REGISTER that looks like a Hikvision indoor station has `User-Agent: eXosip/3.6.0`,
    `Content-Type: text/xml` and the body
    `<regXML><version>V2.0.0</version><regDevName>Room 1</regDevName><regDevSerial>…</regDevSerial><regDevMacAddr>…</regDevMacAddr></regXML>`
    (format 🔎, behaviour ✅).
  - Identities set up as indoor stations get **`401`**: Digest, realm `Hikvision`, MD5,
    with opaque and no qop. The password is the station's *Registration Password*.
  - Other identities get **`404`**. On the tested unit only `10010110001` was set up.
  - Two-way audio does **not** need this style (2.5).
- **No lifetime in the reply:** the `200 OK` has no `Expires` header and no Contact
  binding. Refreshing every ~180 s with `Expires: 300` was always accepted.
  `Expires: 0` (un-register) is accepted.
- **One UDP port** can register all four identities.
- **Proprietary body:** the reply carries
  `<regXML><version>V2.0.0</version><random>…</random></regXML>`.
  - `random` (base64, 16 bytes) is all zeros for identities that aren't set up as indoor
    stations.
  - For the set-up one (`10010110001`) it's non-zero, stays the same across refreshes, but
    changed between October and November.
  - Meaning unknown ❓.
- **Slow first replies:** the first reply can take up to ~700 ms, so expect harmless
  retransmissions. Duplicate replies come with different To-tags.
- **No keep-alives:** the station sent no OPTIONS keep-alives in 12+ minutes.

### 2.2 Incoming call ✅

Example INVITE (addresses replaced):

```
INVITE sip:10010110001@<client-ip>:5060 SIP/2.0
Via: SIP/2.0/UDP <station-ip>:5065;rport=5065;branch=z9hG4bK…
Via: SIP/2.0/UDP <station-ip>:5060;rport=5060;branch=z9hG4bK…
Record-Route: <sip:<station-ip>:5065;lr>
From: OUTDOOR STATION <sip:10010100000@<station-ip>>;tag=…
To: <sip:10010110001@<station-ip>:5065>
Call-ID: 1783958194
CSeq: 20 INVITE
Contact: <sip:10010100000@<station-ip>:5060>
User-agent: HKVS/2.0
Subject: This is a call for conversation
Content-Type: application/sdp
```

SDP offer:

```
c=IN IP4 <station-ip>
a=doorFloor:1
a=responseType:0
a=doorType:2
a=isSpecialType:0
a=isConfirm:0
a=version:V2.0.0
a=lockNum:1
a=isCall:1
m=audio 9654 RTP/AVP 98 115 0 8 103 104 100 18      (G.722.1, Opus/16k, PCMU, PCMA, G.726, AAC-LATM, G.729)
m=video 9856 RTP/AVP 96                             (H.264, profile-level-id=42801F;packetization-mode=1)
```

- There's a proxy (5065) in front of the intercom UA (5060): two Vias, and a
  Record-Route to 5065.
- The `a=isConfirm`, `a=responseType` and other custom attributes are undocumented.
  Copying them into your answer is what makes the door play your audio (2.5) ✅.
  `responseType` also selects talk or "leave a message" (2.7) ✅.

### 2.3 Call lifecycle ✅

| What happens | What the station sends |
| --- | --- |
| Nobody answers | **CANCEL** when Max. Ring Duration runs out |
| Visitor presses any button while it rings | **CANCEL**, identical to the timeout one (no `Reason` header) |
| You answer: `200 OK` + SDP | **ACK** in ~13 ms, sent directly from 5060 with no Route. RTP starts ~300 ms later |
| Visitor presses any button during an answered call | **BYE** via the 5065 proxy |
| Answered call reaches Max. Intercom Duration | **BYE** via 5065, same shape |
| You reject with `603 Decline` | **ACK** in ~12 ms. ❓ whether the visitor sees anything |

- **A second press hangs up**; it never starts a second call. A visitor who presses
  twice "to be sure" cancels their own call.
- **Telling end reasons apart:** a timeout and a visitor's press look identical. Only the
  elapsed time separates them. A ring that lasted about the ring limit means timeout;
  talk that lasted about the intercom limit means the limit.
- **Answering:** a SIP `200 OK` is enough to answer and start the station's media. No
  ISAPI command is needed. For the door to also **play your audio**, the answer's SDP
  must copy the offer's attributes (2.5).

### 2.4 Quirks to code around ✅

1. **Send your BYE straight to the station's Contact (`<station-ip>:5060`), not via the
   Record-Route proxy.**
   - A standards-compliant BYE (sent to 5065 with `Route: <sip:…:5065;lr>`) is **silently
     ignored**: no response, and the call keeps going until the station's own limit.
   - The same BYE sent directly to 5060 with no `Route` gets `200 OK` in ~6 ms.
   - The proxy only relays traffic the station starts.
2. **ACKs for your 4xx/6xx responses arrive with only the 5060 Via.** Same branch, but
   sent-by `:5060` instead of `:5065`. Strict RFC 3261 §17.2.3 matching fails, and your
   stack keeps retransmitting for 32 s. Match on branch + Call-ID + CSeq.
3. **Use one To-tag for every response to the INVITE** (180, 487, 603…). With a
   different tag on the 487-after-CANCEL, the station sent no ACK at all; a 603 with the
   matching tag was ACKed.

### 2.5 Media: two-way audio needs the door's attributes in your answer ✅

**Your answer's SDP decides whether the door plays your audio.** Copy every session-level
`a=` attribute from the door's offer into the SDP of your `200 OK`:

```
v=0
o=- <id> <id> IN IP4 <client-ip>
s=Talk session
c=IN IP4 <client-ip>
t=0 0
a=doorFloor:1
a=responseType:0
a=doorType:2
a=isSpecialType:0
a=isConfirm:0
a=version:V2.0.0
a=isCall:1
m=audio <port> RTP/AVP 0
a=rtpmap:0 PCMU/8000
a=sendrecv
m=video <port> RTP/AVP 96                     (optional: receive the door camera)
a=rtpmap:96 H264/90000
a=fmtp:96 profile-level-id=42801F;packetization-mode=1
a=sendrecv
```

What was tested (a listener at the door judged each call; button 1):

| Answer SDP | Registration | At the door |
| --- | --- | --- |
| Plain: PCMU, no custom attributes; video declined or accepted; our SSRC or the station's | plain or indoor-style | **Silent**: one-way audio |
| `a=responseType:0` only | indoor-style | **Silent** |
| All offer attributes (`lockNum` left out), video declined, no `ptime` | indoor-style | **Plays our audio** |
| All offer attributes, video accepted, `ptime:40` | indoor-style | **Plays our audio.** Sending the door's audio straight back, the listener heard their own voice |
| All offer attributes, video accepted, `ptime:40` | **plain, no password** | **Plays our audio** |

- **The attributes are the key.** Accepting video, `ptime` and authentication don't
  matter. `responseType:0` alone is not enough, and which other attribute is required is
  unknown ❓, so copy them all.
- `lockNum` was never sent back, since its meaning is unknown and it relates to the
  lock. Leaving it out didn't matter.
- **Station → client:** PCMU, **40 ms packets** (332 bytes), about 25 per second, steady
  even if you send nothing. The header is `80 00 …` with a **fixed SSRC `0x55667788`** on
  every call; video uses the same SSRC. Speech is clear.
- **Client → station:** ordinary PCMU RTP to the offer's `c=` address and audio port,
  sent from the port in your answer. Any SSRC works.
- **Video:** accept `m=video` and the door streams H.264 for the whole call: about 55
  packets per second, with SPS and PPS before each keyframe. The stream is 1280×720,
  Baseline profile (the SPS says `42 00 …` although the SDP says `42801F`), with a
  **keyframe every 2 s**. RTP packets are at most **1400 bytes** (FU-A fragments), which
  is larger than WebRTC's usual ~1200-byte payload, so a WebRTC relay must split them.
- **Keyframes come only on the door's schedule ✅.** The door ignores RTCP PLI and FIR
  (sent to its video RTP port and port+1) and SIP INFO `picture_fast_update` (RFC 5168,
  which it acknowledges with `200 OK`): keyframes stayed on their 2 s cadence. So a lost
  video packet breaks the picture until the next keyframe, up to 2 s. The interval is
  set under **Video/Audio → Video → I-frame interval** (in frames; 50 at 25 fps = 2 s);
  a smaller value shortens those freezes at some cost in bitrate.
- **Duplicates and loss on Wi-Fi ✅.** The door doesn't retransmit. Over a host's Wi-Fi,
  a 90 s live-view stream (the indoor → door dial in 2.8) arrived with **0 lost but 23
  duplicated packets** (about one every 4 s, none reordered). A relay that renumbers
  packets must drop duplicates: treating one as new data corrupts the frame and freezes
  the picture until the next keyframe, which looks like choppy video. Recorded calls also
  missed 1 to 3 frames per ~18 s call. RTSP over TCP (as Frigate uses) sees neither.
  With duplicates dropped, relayed call video was smooth over the same Wi-Fi.
- **Relaying to WebRTC works ✅:** forwarding the door's PCMU and H.264 packets unchanged
  (only renumbered, with oversized video packets split into smaller FU-A fragments) to a
  browser gave two-way audio and live video in Chrome. No transcoding is needed.
- **Check by ear, not with a recording.** The door's echo canceller removes your audio
  from its microphone stream, so your test tone never shows up in what the door sends
  back. A person at the door is the reliable test. So is sending the door's audio straight
  back, so the person hears themselves.
- This explains why generic SIP clients that answer with plain SDP get "registered, no
  audio" 🔎, as in the Linphone forum report.

### 2.6 Interaction with ISAPI two-way audio (e.g. go2rtc) ✅

- **While a SIP call is answered,** ISAPI two-way audio (go2rtc `isapi://` backchannel)
  **doesn't work**, and the station's SIP RTP drops to a trickle.
- **As soon as the SIP call ends,** ISAPI two-way audio works again.
- So the station has a **single talk channel**.
- ❓ Whether RTSP video is affected during a SIP call. With video accepted in SIP (2.5),
  you don't need RTSP during the call.

### 2.7 `responseType` and the `<sipMsg>` control channel ✅

- `a=responseType` in your answer chooses what the door does.
  - `0` means talk.
  - `1` makes the door play a **"leave a message" voice prompt**. It also sends a SIP
    `MESSAGE` to the registered identity, through 5065, with a new Call-ID and
    `Content-Type: text/plain`:

    ```
    <sipMsg>
    <header>
    <version>V2.0.0</version>
    <msgId>1</msgId>
    <encrypt>false</encrypt>
    <uri>/SIP/Control/LeaveMessage</uri>
    <from>
    <deviceSN>…</deviceSN>
    <ipAddr>…</ipAddr>
    <phoneNo>10010100000</phoneNo>
    </from>
    </header>
    <body>
    </body>
    </sipMsg>
    ```

    A plain `200 OK` to it was accepted.
  - Other values are untested ❓.
- This `<sipMsg>` + `/SIP/Control/…` format looks like the private dialect's control
  channel. Other URIs are unknown ❓.

### 2.8 Calling the station (indoor → door) ✅

You can also send an INVITE straight to the intercom user agent,
`sip:10010100000@<station-ip>:5060`. No registration is needed.

| Your INVITE | Station's reply |
| --- | --- |
| Plain SDP offer (PCMU + H.264), no Subject | `100 Trying`, then a non-standard **`101 Dialog Establishement`** (with To-tag and Contact), then **H.264 video** to your offered video port. No audio and no final response: a live view |
| `Subject: This is a call for conversation` + the door's own session attributes | As above, plus a **`180 Ringing` whose SDP is your own offer sent back unchanged** (ignore it). Video only, and no `200 OK` within 30 s |

- `CANCEL` ends either one (`200`, then `487`; ACK the 487).
- Useful for live view, and for tests that need nobody at the door.
- Unknown ❓: whether a press at the door answers the "conversation" call.
- ❌ The live view did **not** show while the station was ringing butler's identities
  (tested 2026-12-19: no picture on the apps; the ring and the answer were unaffected).
  butler takes an ISAPI photo instead (section 4).

---

## 3. Standard SIP / VoIP Gateway mode

The station acts as an ordinary SIP client: it registers to *your* SIP server and sends
calls there.

- **Setup** 📖: Network → Device Access → **VoIP**. Enable *VoIP Gateway*; enter server
  IP and port, user name and password; expiry 15 to 99 min.
- **Routing** 📖: *Press Button to Call* sets each button's room number, and *Number
  Settings* maps each room number to the SIP number the station dials.
- **Two-way audio with a plain `200 OK`** is reported on:
  - the sibling **DS-KV6113** (fw 2.2.53) with a custom SIP-to-WebRTC bridge, PCMU/PCMA
    with video declined 🔎
  - the **KV8413** itself (fw V2.2.45) with Yeastar and VoiceX phone systems 🔎
  - Asterisk + Linphone 🔎
- **Door opening:** `#` during the call triggers the station's relay 🔎 (innovaphone,
  KV8113).
- **Codecs:** G.711 μ-law/A-law; H.264 for video 📖🔎.
- **Trade-offs** 📖 (Hikvision's comparison table): standard SIP loses Hik-Connect, indoor
  extensions, live view from indoor stations, and indoor → door calls. Older firmware
  makes you choose one mode; it isn't known whether newer firmware runs both at once ❓.
  Hikvision's standard SIP is described as limited and buggy, mostly for video 🔎.
- **Unverified on the KV8413** ❓:
  - whether each of the 4 buttons can dial a *different* SIP number
  - whether enabling VoIP Gateway turns off the private SIP server
  - re-registration behaviour after the server restarts

**A quick way to test before writing code:** run Asterisk with two PJSIP accounts (one
for the station, one for a phone app such as Linphone) and an echo extension
(`Answer(); Echo()`). Map one button to the echo extension. If you hear yourself from the
door speaker, the station plays SIP audio in this mode.

---

## 4. ISAPI (HTTP, digest auth)

| Endpoint | Status |
| --- | --- |
| `GET /ISAPI/VideoIntercom/callStatus?format=json` → `{"CallStatus":{"status":"idle"\|"ring"\|"onCall"}}` | 🔎 used by several integrations |
| `PUT /ISAPI/VideoIntercom/callSignal?format=json` body `{"CallSignal":{"cmdType":"hangUp"}}` (also `reject`, `answer`, `cancel`) | 🔎 `hangUp`/`reject` used on the sibling KV6113 |
| `reject` | 🔎 plays "beep beep beep" at the door |
| `answer` | 🔎 documented for **indoor** stations (needs Hik-Connect, error 29 otherwise). No source uses it on a door station. It's **not** needed to answer over SIP |
| `GET /ISAPI/Streaming/channels/101/picture` | 🔎 JPEG snapshot. ✅ The KV8413 asks for a login: `401` with `Digest qop="auth"`, realm `DS-…` (2026-12-19). With a login it returns the JPEG while the station rings (2026-12-19), sent in several pieces: read to the end. butler's photo of each visitor |
| `PUT /ISAPI/System/TwoWayAudio/channels/1/open`, `…/audioData`, `…/close` | 🔎 two-way audio channel; `close` frees a stuck channel |
| `PUT /ISAPI/AccessControl/RemoteControl/door/<n>` | 🔎 relay control |

Authentication is HTTP **digest**: expect a 401 challenge, then a retry. ISAPI usually
runs over plain HTTP, so keep it on the LAN and use a limited user if your firmware
allows it.

---

## 5. Choosing an integration approach

| Approach | Ring events | Two-way audio | Station's own call state | Cost / notes |
| --- | --- | --- | --- | --- |
| **A. VoIP Gateway**: station registers to your SIP server | ✅ SIP INVITE | 🔎 Normal SIP RTP (bridge to WebRTC, or use a SIP app) | Kept: press-to-hang-up and the talk limit still work | Loses Hik-Connect and Hikvision indoor stations. Recommended if you don't need those |
| **B. Private SIP + ISAPI audio**: register as an indoor identity, then on answer end the station's call and talk via ISAPI two-way audio (e.g. go2rtc) | ✅ SIP INVITE / CANCEL | ✅ ISAPI backchannel works once the SIP call has ended | Lost: the station shows idle while you talk, its limits don't apply, and a new press starts a new ring | Keeps Hik-Connect. The visitor may notice the call "ending" ❓ |
| **C. Private SIP audio**: register as an indoor identity (plain REGISTER) and answer with the door's SDP attributes copied (2.5) | ✅ SIP INVITE / CANCEL | ✅ SIP RTP both ways (PCMU), plus H.264 video ✅ | Kept: press-to-hang-up and the talk limit still work | No mode change, no ISAPI, no password. Bridge the RTP to WebRTC for a browser or app. Effect on Hik-Connect and on real indoor stations sharing the number untested ❓ |
| **D. SDK / Hik-Connect / iVMS** | ✅ via SDK (TCP 8000) | ✅ in Hikvision's own apps | n/a | Closed SDK; not an open integration path |

**C** was out of reach until the attribute step in 2.5 was found. It's now the most direct
option: it needs nothing but SIP and keeps the station's own call handling.

To end the station's call in approach B:
- **SIP `200 OK` and then an immediate direct BYE** (proven to free the talk channel ✅), or
- **ISAPI `callSignal` `hangUp`** 🔎.

Avoid `reject`: it beeps at the door 🔎.

---

## 6. Security checklist

- A plain private-mode SIP registration is **unauthenticated** (only indoor-style
  registrations are challenged). Restrict UDP 5065 to your server, or isolate the station
  on its own VLAN.
- Anyone who can register an identity can also **answer its calls with two-way audio and
  video** (2.5), and the intercom UA on 5060 streams live video to any INVITE (2.8). Treat
  access to the station's network as access to the camera and the visitor conversation.
- ISAPI uses admin credentials over HTTP digest, usually unencrypted. Use a dedicated
  limited user, keep it LAN-only, and keep credentials out of logs.
- SIP digest responses (VoIP Gateway mode, or indoor-style registration) are derived from
  the password. Redact them in logs.
- Leave **SSH** (Device Debugging) off. Disable Hik-Connect/P2P if you don't use it.

## 7. Open questions

1. Whether ISAPI `callStatus` and `callSignal hangUp` behave the same on the KV8413 as on
   the KV6113, and what the visitor sees when the call is ended.
2. VoIP Gateway on the KV8413: per-button SIP numbers, whether both SIP modes can run
   together, behaviour across server restarts.
3. Whether RTSP video keeps streaming during an active SIP call.
4. Whether `603 Decline` visibly stops the ringing at the door.
5. Which attribute besides `responseType` the door needs for talk (2.5). The meaning of
   `regXML random`, `a=isConfirm` and the other attributes, other `responseType` values,
   and other `/SIP/Control/…` URIs (2.7).
6. Whether buttons 2 to 4 behave like button 1. Only button 1 was tested for two-way audio.
7. Whether answering on a third-party identity affects Hik-Connect app calls or a real
   indoor station on the same number.
8. Which least-privileged station user the ISAPI photo (section 4) needs.

## Sources

- Two-way audio, registration styles, `responseType` and indoor → door calls: hands-on
  tests on 2026-10-25 to 2026-11-07 with a private SIP test tool and a listener at the
  door; the bridge and duplicate-packet results with butler itself.
- Indoor-station REGISTER with a `<regXML>` body and digest auth:
  https://www.pbxforums.com/threads/sip-register-based-on-regxml-how-can-i-do-that.5867 and
  pergolafabio's register script:
  https://github.com/pergolafabio/Hikvision-Addons/blob/main/asterisk/hikvision_register.py
- Hikvision, *Video Intercom Villa Door Station User Manual* V2.2.65 (2025-06-25)
- Hikvision, *Video intercom SIP function Introduction* (2019-12-03), private vs
  standard SIP:
  https://www.videosprechanlagen.info/mediafiles/Sonstiges/Hikvision%20video%20intercom%20SIP%20function%20Introduction%20-%2020191203.pdf
- arturzx/sip-indoor-station: SIP server + WebRTC bridge, tested on DS-KV6113:
  https://github.com/arturzx/sip-indoor-station
- Hikvision-Addons, two-way audio with the Advanced Camera Card (answer/hang-up, then
  ISAPI talk):
  https://raw.githubusercontent.com/pergolafabio/Hikvision-Addons/HEAD/advanced_card/twowayaudio.with.advanced.camera.card.md
- go2rtc ISAPI source: https://go2rtc.org/internal/isapi/
- Yeastar: Hikvision intercom integration (KV8413 listed):
  https://help.yeastar.com/en/p-series/integrations/hikvision/integrate-yeastar-p-series-pbx-system-with-hikvision-intercom-video-devices.html
- VoiceX: Hikvision intercom integration:
  https://docs.ipvoice.uk/voicex/integration-guide/ip-intercom/hikvision-intercom-device/integrate-voicex-with-hikvision-intercom-video-devices/
- innovaphone wiki, DS-KV8113: https://wiki.innovaphone.com/?i=12258
- Asterisk community, Hikvision doorbell with Asterisk + Linphone:
  https://community.asterisk.org/t/help-with-hikvision-doorbell-registered-to-asterisk/107728
- Forum: Linphone on a door station's private SIP server, no audio:
  https://www.use-ip.co.uk/forum/threads/hikvision-ds-kd8003-door-station-how-to-dial-a-sip-extension.5800/page-3
- iVMS-4200 receives calls via SDK on port 8000 (Wireshark):
  https://github.com/TimLuist1/hikvision-intercom/issues/2
- Home Assistant community, Hikvision doorbell integration (callStatus):
  https://community.home-assistant.io/t/hikvision-doorbell-videointercom-integration/532796
