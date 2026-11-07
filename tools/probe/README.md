# Phase 0a: SIP probe

Registers the four button identities on the KV8413 and logs every raw SIP datagram, so we
can learn how the door station really behaves before writing `internal/sip`. Digest
`response=` and `cnonce=` values are redacted in the output. The password itself never goes
on the wire.

## Build

```bash
go build -o bin/probe ./tools/probe
```

## Run

The SIP password comes from an environment variable, not a flag, so it stays out of shell
history and `ps`:

```bash
read -s PROBE_SIP_PASSWORD && export PROBE_SIP_PASSWORD
```

```bash
./bin/probe -station <doorstation-ip>:5065 -local-ip <this-machine-lan-ip> -log docs/captures/session.log
```

Run it on a machine on the same LAN as the door station (later, the Proxmox host). Stop it
with Ctrl-C. On exit it un-registers (`Expires: 0`).

### Flags

| Flag | Default | Purpose |
| --- | --- | --- |
| `-station` | required | Door station `host:port` (5065) |
| `-local-ip` | required | Our LAN IP for bind, Via and Contact |
| `-port` | 5060 | Local SIP UDP port |
| `-ports` | `shared` | `shared`: one socket for all 4 identities. `separate`: ports `port..port+3` |
| `-users` | the 4 identities | Comma-separated, in button order |
| `-expires` | 300 | Requested REGISTER lifetime (refreshes at 60% of the granted lifetime) |
| `-answer` | off | Answer with 200 OK + SDP that copies the station's session attributes (needed for two-way audio) |
| `-decline` | off | Reject with 603 Decline |
| `-answer-after` | 3s | Ring time before answering or declining |
| `-bye-after` | 10s | After answering, send BYE after this long (0 = wait for the station) |
| `-bye-direct` | off | Send our BYE straight to the station's Contact (5060), skipping its Record-Route proxy (5065) |
| `-max-ring` | 120s | In ring-only mode, stop watching after this long |
| `-rtp-port` | 40000 | Port advertised in our SDP, with an RTP sink that counts packets |
| `-tone` | off | After answering, send a 440 Hz PCMU tone to the station from the RTP port (listen at the door) |
| `-isapi` | none | Door station ISAPI base URL (`http://192.0.2.204`). Password from `PROBE_ISAPI_PASSWORD`. Logs `callStatus` around answers and BYEs |
| `-isapi-user` | `admin` | ISAPI username |
| `-isapi-hangup` | off | Ring, then after `-answer-after` end the call with ISAPI `hangUp` (decision 0001, option C) |
| `-echo` | off | Send the station's audio straight back to it with our SSRC (hear yourself at the door; stop if it howls) |
| `-record` | none | Save the station's PCMU audio to a `.wav` file (git-ignored) to check the visitor direction |
| `-web` | none | Serve the WebRTC bridge test page on this address (needs `-answer`). Also accepts the door's H.264 video on `-rtp-port`+2 |
| `-web-tls` | off | Serve the page over HTTPS with a throwaway self-signed certificate, so a phone's browser allows the mic |
| `-log` | none | Also append everything to this file |

With neither `-answer` nor `-decline`, the probe only rings (100/180) and watches what the
station does.

## Bridge test: talk to the door from a browser (`-web`)

Proves decision 0001: the door's SIP audio and video relayed to a browser over WebRTC
(`internal/bridge`), and the browser's microphone played at the door. Nothing is
decoded or re-encoded.

On the machine running the probe (the mic works on `localhost` without HTTPS):

```bash
./bin/probe -station <doorstation-ip>:5065 -local-ip <this-machine-lan-ip> -answer -bye-after 0 -bye-direct -web 127.0.0.1:8080
```

From a phone on the same Wi-Fi (accept the certificate warning once):

```bash
./bin/probe -station <doorstation-ip>:5065 -local-ip <this-machine-lan-ip> -answer -bye-after 0 -bye-direct -web :8443 -web-tls
```

1. Open the URL the probe prints (it carries a one-run token), press **Connect** and
   allow the microphone. The status shows `Connected; waiting for a call`.
2. Press a doorbell button. The probe answers after `-answer-after` (3 s). Video and the
   visitor's voice appear in the page; speak and the visitor hears you.
3. End the call by pressing a button at the door (with `-bye-after 0`) or after
   `-bye-after`.

The page prints WebRTC's own figures every second: packets lost, the browser's audio and
video buffer (the main delay we add on the receiving side), resolution, frame rate, and
network round trip. The probe logs each door keyframe with the gap since the previous
one and the largest video packet seen.

Checked without the door (2026-11-07): a fake door (a SIP INVITE with the door's SDP,
then its recorded H.264 and audio replayed as RTP) played through the bridge in Chrome
at 1280×720, ~21–23 fps, no loss, audio buffer 40–83 ms, video buffer 5 ms. 1412-byte
video packets were split for WebRTC, and keyframes arrived every ~2.2–2.4 s. Media sent
before the call was answered was dropped. The microphone direction is covered by unit
tests only until the door test.

Safety rules in `-web` mode: media is relayed only during an answered call and only from
the door's IP; the browser's microphone goes only to the door's IP; door audio that
isn't PCMU is dropped; a new page replaces the old one only once it has connected. Plain
HTTP on a non-loopback address logs a warning, because the token can be sniffed.

## Capture checklist

Save one log per scenario in `docs/captures/` (git-ignored). Write the conclusions in
`docs/sip-findings.md`.

| # | Scenario | Command flags | Answers question |
| --- | --- | --- | --- |
| 1 | ✅ Start the probe and wait for the first refresh | (none) | Q1 realm, Expires, ports |
| 2 | ⏭️ Skipped: shared port works, so separate ports aren't needed | `-ports separate` | Q1 one port or four |
| 3 | ✅ Press each button 1 to 4, let the visitor cancel | (none) | Q2 INVITE shape and button mapping |
| 4 | ✅ Press once, touch nothing (station cancels at about 60 s) | `-max-ring 180s` | Q4 timeout behaviour |
| 5 | ✅ Press, answer, let us hang up: our BYE via the 5065 proxy is ignored | `-answer -bye-after 15s` | Q3 and Q6 |
| 5b | ✅ Same, but BYE goes directly to the station's 5060: 200 OK in 6 ms, media stops | `-answer -bye-after 15s -bye-direct` | Q6 |
| 6 | ✅ Station ends the call (at max intercom duration, 300 s) | `-answer -bye-after 0` | BYE from station |
| 7 | ✅ go2rtc two-way audio during an answered call: does **not** work (exclusive talk channel) | `-answer -bye-after 60s` | Q7. Audio goes over SIP (decision 0001) |
| 7b | ⚠️ Answer, play a tone to the door, record the visitor: recording works, tone **not heard** (the answer lacked the station's SDP attributes; fixed 2026-11-07) | `-answer -bye-after 20s -bye-direct -tone -record docs/captures/visitor.wav` | Both SIP audio directions work |
| 7c | Answer and echo the station's audio back: do you hear yourself? Rerun now that the answer copies the station's attributes | `-answer -bye-after 20s -bye-direct -echo` | Does the station play SIP audio from us at all? |
| 8 | ✅ Press during an answered call: the station sends BYE, media stops | `-answer -bye-after 0` | Q8 |
| 13 | Two-way audio on buttons 2, 3 and 4 (only button 1 was tested in the lab): press each, speak, hear yourself | `-answer -bye-after 20s -bye-direct -echo` | Decision 0001: SIP media works for every button |
| 14 | ✅ 2026-11-07: two-way audio and video between the door (button 1) and Chrome on the Mac through the bridge. Bridge: talk to the door from a browser, with video | `-answer -bye-after 0 -bye-direct -web 127.0.0.1:8080` | Decision 0001: two-way audio and video through `internal/bridge`; delay figures |
| 11 | ⏭️ Not needed since decision 0001 chose SIP media. Free the station with ISAPI hangUp, then talk via go2rtc | `-isapi http://192.0.2.204 -isapi-hangup` | Option C, route 1: does hangUp cancel the ring? What does the visitor hear? Does go2rtc talk work right after? |
| 12 | ⏭️ Not needed since decision 0001 chose SIP media. Free the station with SIP answer + immediate BYE, then talk via go2rtc | `-isapi http://192.0.2.204 -answer -bye-after 300ms -bye-direct` | Option C, route 2: same questions, so the two routes can be compared |
| 9 | ✅ Press, decline: the station ACKs the 603 (did it stop ringing?) | `-decline` | Does 603 work? |
| 10 | Reboot the door station while the probe runs | (none) | Reboot detection |

For scenarios 3 and 5, also try the ISAPI answer and hangup calls (Phase 0b) and note
whether the SIP dialog changes.

## Tests

```bash
go test -race ./tools/probe/
```

The integration tests run against a generic RFC 3261 fake station. They prove the probe's
own SIP mechanics (digest auth, answer/SDP/BYE, CANCEL), not the KV8413's behaviour.
