# Research: why the door station doesn't play our SIP audio (2026-10-25)

## Problem

In the current setup (the station's built-in Hikvision SIP server on 5065, our service
registered as four "indoor station" identities), answering with SIP `200 OK` gives
**one-way audio**. The station sends clear PCMU to us, but plays nothing we send, not even
an echo of its own packets (see `sip-findings.md`, sessions 7 and 8).

## What others do

### A. The station as a standard SIP client ("VoIP Gateway" mode): two-way audio works

- **arturzx/sip-indoor-station** is a Home Assistant add-on: a minimal SIP server plus an
  RTP-to-WebRTC bridge, which is exactly our Option B. Tested on **Hikvision
  DS-KV6113-WPE1(B) fw 2.2.53**, a sibling of the KV8413, plus Dahua and DNAKE. The door
  station is configured as a SIP client that **registers to the add-on**. Read for
  behaviour only (the repo has no licence, so nothing was copied):
  - Its SDP answer is the same as ours: one G.711 codec (it prefers PCMA), video declined
    with port 0.
  - RTP goes out from the same bound port it receives on, as in ours.
  - It sends **no ISAPI answer**. Hikvision ISAPI is used only for `reject` / `hangUp`
    (`PUT /ISAPI/VideoIntercom/callSignal?format=json`), `callStatus`, snapshots
    (`/ISAPI/Streaming/channels/101/picture`) and door relays.
  - So with the station in standard SIP mode, a plain `200 OK` gives two-way audio.
- **Yeastar and VoiceX** (business phone systems) list **DS-KV8413-WME1(B), fw
  V2.2.45**, as tested in this mode: Network → SIP → **"Enable VOIP Gateway"**, register to
  the phone system, with door-open by `#` during the call (innovaphone wiki for the KV8113).
- Button routing in this mode: *Video Intercom → Press Button to Call* maps each button
  to a room number, and *Number Settings* maps room numbers to SIP numbers (innovaphone
  wiki; our manual notes p.55). Whether each of the 4 buttons can dial a **different** SIP
  number on the villa firmware is not confirmed yet.

### B. Hikvision-Addons (pergolafabio): no SIP audio at all

- Ring detection through the Hikvision SDK or ISAPI. To talk, the button script does
  "answer → 300 ms → hangup" on the **indoor station**, then opens go2rtc's ISAPI
  two-way audio (`isapi://…` source next to the RTSP source).
- The reason given: an active ring holds the outdoor speaker, so talk-back fails until the
  call is ended. That matches our session 6: go2rtc talk failed during the SIP call and
  worked right after.
- Caveats: answer needs Hik-Connect (error 29 otherwise); `reject` makes a "beep beep
  beep" at the door; the close is
  `PUT /ISAPI/System/TwoWayAudio/channels/1/close`.

### C. Our current mode (private Hikvision SIP, us as indoor stations)

- Nobody documents third-party two-way audio in this mode. Forum reports say older
  firmware makes you choose between Hikvision "private SIP" and standard SIP.
- The station's REGISTER replies carry a proprietary `<regXML>` body, and its offer has
  `a=isConfirm` / `a=responseType` attributes. Both suggest this mode expects real
  Hikvision indoor stations, with some proprietary step we don't know about.
- The build plan says "ISAPI answer **and** SIP 200 OK (confirmed necessary)", but none of
  the sources found send an ISAPI `answer` to a door station. Hikvision-Addons sends it to
  the indoor station. That claim is unverified.

## Assessment of our approach

The Go design (SIP signalling, RTP-to-WebRTC bridge, go2rtc for video, ISAPI for
snapshots) holds up. **The weak point is the SIP topology.** We picked the mode the
station was already in (its private SIP server), when the proven path for third-party
two-way audio is **standard SIP with the station registering to us**.

## Recommendation

1. **Switch to VoIP Gateway mode (A).** The Go service becomes a small SIP registrar
   (digest-authenticated REGISTER from the station) and receives the station's INVITEs.
   Most of the probe carries over: INVITE/180/200/SDP/ACK, direct BYE, RTP, tone/record.
   Two-way audio is evidenced on the sibling KV6113 and on the KV8413 itself in phone
   systems.
   Things to verify on the device, with the probe in a new registrar mode:
   - Does a plain `200 OK` give two-way audio (tone heard at the door)?
   - Can buttons 1 to 4 dial four different SIP numbers?
   - Does enabling VoIP Gateway disable the private SIP server, Hik-Connect, or go2rtc
     RTSP video?
   - Ring timeout and BYE behaviour in this mode.
2. **Fallback: B.** Keep SIP only for ring detection, send ISAPI `hangUp` to stop
   ringing, and talk through go2rtc's ISAPI two-way audio (already proven idle in session
   6). It's crude: the station shows "idle" while people talk.
3. **Stop investing in C** unless A and B both fail. Its missing step is undocumented
   and could only be found by capturing a real Hikvision indoor station's traffic.

## Sources

- SIP Indoor Station (HA community):
  https://community.home-assistant.io/t/sip-indoor-station-complete-solution-for-sip-capable-door-stations/1014134
- Source: https://github.com/arturzx/sip-indoor-station (no licence; read only)
- Hikvision-Addons two-way audio guide:
  https://raw.githubusercontent.com/pergolafabio/Hikvision-Addons/HEAD/advanced_card/twowayaudio.with.advanced.camera.card.md
- Yeastar: Hikvision intercom integration (KV8413 tested):
  https://help.yeastar.com/en/p-series/integrations/hikvision/integrate-yeastar-p-series-pbx-system-with-hikvision-intercom-video-devices.html
- VoiceX integration guide:
  https://docs.ipvoice.uk/voicex/integration-guide/ip-intercom/hikvision-intercom-device/integrate-voicex-with-hikvision-intercom-video-devices/
- innovaphone wiki, DS-KV8113: https://wiki.innovaphone.com/?i=12258
- HA community, Hikvision doorbell integration (callStatus idle/ring/onCall):
  https://community.home-assistant.io/t/hikvision-doorbell-videointercom-integration/532796
- go2rtc ISAPI source: https://go2rtc.org/internal/isapi/

## Follow-up (2026-10-26): do real Hikvision indoor stations use SIP audio?

**Yes, as far as anyone can see, in Hikvision's private dialect of SIP.** Details:

- Hikvision's own "Video intercom SIP function Introduction" (2019-12-03) says devices
  from v1.5.0 switch between a **private protocol** and **standard SIP**. Indoor features
  (Hik-Connect, live view, indoor extensions, calling the door station) work only in the
  private protocol, and Hikvision recommends private when every device is Hikvision.
  Standard SIP is for third-party terminals and limits Hikvision features.
- Our captures show the private protocol **is SIP-based**: REGISTER to the station's
  `sipServer` on 5065, INVITE with SDP from `HKVS/2.0`, RTP from the SDP port. A real
  indoor station answering in this mode obviously gets two-way audio, so the station does
  play SIP RTP from a client that behaves like an indoor station.
- **Someone else hit our exact wall:** a forum user registered a generic SIP client
  (Linphone) straight to a Hikvision door station's private SIP server to imitate an
  indoor station. It registered, but there was **no audio** (use-ip.co.uk forum,
  DS-KD8003 thread, page 3).
- Nobody has published the private dialect. The clues we have: the `<regXML>` body in
  REGISTER replies (the `random` value differs for identity 1), and the
  `a=isConfirm:0` / `a=responseType:0` / `a=isCall:1` attributes in the INVITE's SDP. An
  indoor station probably adds its own attributes to the 200 OK, or sends an extra
  confirm message (INFO/MESSAGE/XML) after answering, which "unmutes" the station.

**What this means:** full indoor-station emulation over SIP audio is possible in
principle, because Hikvision's own indoor stations do it. But guessing the missing step
would mean more blind door tests. The reliable route is to **watch a real Hikvision
answerer once** and copy what it sends:

1. **iVMS-4200** (free Hikvision PC client) can receive and answer door-station calls
   with two-way audio and remote unlock (manual p.70). Capture its traffic with
   Wireshark on the PC, or with the door station's own **Capture Network Packet**
   (Maintenance → Device Debugging, manual p.58), which needs no port mirroring.
   Caveat: iVMS may use Hikvision's SDK protocol (TCP 8000) rather than SIP. That is still
   useful, but it would not show the SIP dialect.
2. **A real indoor station** (e.g. DS-KH6320), captured the same way with the door
   station's packet capture. This is definitive for the SIP dialect, but means buying or
   borrowing hardware.

Sources:
- Hikvision video intercom SIP function Introduction (2019-12-03):
  https://www.videosprechanlagen.info/mediafiles/Sonstiges/Hikvision%20video%20intercom%20SIP%20function%20Introduction%20-%2020191203.pdf
- Forum, Linphone registered to door station, no audio:
  https://www.use-ip.co.uk/forum/threads/hikvision-ds-kd8003-door-station-how-to-dial-a-sip-extension.5800/page-3
- Two-way audio in standard SIP mode with Asterisk + Linphone:
  https://community.asterisk.org/t/help-with-hikvision-doorbell-registered-to-asterisk/107728
- ipcamtalk DS-KD8003 thread (standard SIP audio works):
  https://ipcamtalk.com/threads/hikvision-ds-kd8003-ime-new-video-doorbell.36673/page-10

## Follow-up (2026-10-26): does iVMS-4200 use SIP or the SDK?

**The SDK (TCP 8000), not SIP.** So capturing iVMS would not show the SIP dialect.

- Hikvision's configuration guides add devices to iVMS-4200 on "device port… default
  8000", the HCNetSDK server port. Hikvision's port-forwarding FAQ describes 8000 as the
  port iVMS and Hik-Connect use.
- Villa door station to iVMS calls go through the station's **master station / iVMS**
  setting, not its SIP server. Hikvision's villa guide: add the station to iVMS, then
  **long-press** the call button and iVMS pops up a call to answer. A **short press**
  calls the indoor station(s), which are our SIP identities.
- A user verified with **Wireshark** that "iVMS-4200 receives call events through the
  SDK connection on port 8000" (DS-KB8112-IM villa station, fw V1.4.6; GitHub issue
  below). It is a different villa model, but the same SDK architecture.
- iVMS talk-back would then use the SDK's own voice channel, which is proprietary and
  closed, while the SIP dialect stays unseen.

**Conclusion:** iVMS is not a way to learn the private SIP dialect. What's left:

1. **A real Hikvision indoor station** registered to the door station, captured with the
   station's built-in *Capture Network Packet*. Definitive, but needs hardware.
2. **SSH into our own door station** (manual p.58: Maintenance → Device Debugging →
   Enable SSH). Its SIP server's logs or config might show what it expects after
   200 OK. Unknown how much a Hikvision shell exposes (often a restricted shell). Disable
   SSH again afterwards.
3. **Read the strings in Hikvision firmware** (door or indoor station) for the SDP
   attributes (`isConfirm`, `responseType`) and any post-answer messages. This is
   interoperability research on our own device's firmware, but heavier work and a
   legal/ToS grey area; last resort.

Sources:
- GitHub issue, Wireshark: iVMS gets call events via SDK on 8000:
  https://github.com/TimLuist1/hikvision-intercom/issues/2
- Hikvision villa guide, "How to Set Villa Door Station to Call iVMS or Master Station"
  (long-press calls iVMS): https://www.hikvisioneurope.com/eu/portal/portal/Technical%20Materials/07%20%20Video%20Intercom/03%20%20How%20to%20Guidance/1st%20Gen/How%20to%20Set%20Villa%20Door%20Station%20to%20Call%20iVMS%20or%20Master%20Station.pdf
- Hikvision indoor station configuration guide (device port 8000):
  https://assets.hikvision.com/prd/public/all/doc/m000066094/UD22939B-A_Baseline_Video-Intercom-Indoor-Station-R0-Platform_Configuration-Guide_V2.1.14_20221117.pdf
- Hikvision port-forwarding FAQ (8000 = iVMS/Hik-Connect server port):
  https://supportusa.hikvision.com/support/solutions/articles/17000128725-what-port-forwards-are-required-for-direct-ip-remote-access-

## Follow-up (2026-11-07): solved without a capture

The missing private-mode step turned out to be in the SDP answer, so no capture of a real
indoor station was needed.
- **The step:** copy every session-level `a=` attribute from the door's offer (`doorFloor`,
  `responseType:0`, `doorType`, `isSpecialType`, `isConfirm`, `version`, `isCall`) into
  the `200 OK`.
- **The result:** the door then plays our RTP, giving two-way audio, and H.264 video when
  accepted.
- **No other changes needed:** registration and everything else stay as the Go probe
  does them.
- **Why the forum reports failed:** Linphone and similar clients answer with plain SDP,
  which explains their "registered, no audio".

Tested with the `kv8413-sip-lab` tool and a listener at the door. Details are in
`docs/kv8413-findings.md` §2.5, and the consequences in decision 0001's 2026-11-07 update.
