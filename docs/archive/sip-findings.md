# SIP findings: KV8413 (Phase 0a)

Status: **partial**. Session 5 (18:16) tested decline. Session 6 (18:43) tested go2rtc
during a call. Session 4 (18:12) covered a press during an answered call (Q8).
Sessions 2 and 3 (2026-10-25 18:02 and 18:09) covered answering and
both hang-up directions; see Q3 and Q6. Session 1 (2026-10-25) covered registration, ring-only presses of all
four buttons, the no-answer timeout, and a second press while ringing. Answer, decline,
second press during an answered call, and reboot are still open.

| | |
| --- | --- |
| Door station | `192.0.2.204`, SIP server on UDP 5065, `User-Agent: sipServer` (REGISTER replies), `HKVS/2.0` (INVITEs) |
| Probe host | `192.0.2.88:5060`, shared-port mode |
| Raw capture | `docs/captures/register.log` (local, git-ignored) |

## Station settings (as of 2026-10-25, after session 1)

Video Intercom → Call Parameters → Call Settings:
- Max. Intercom Duration **300 s**: the station ends an answered call after 5 min.
- Max. Message Duration 30 s.
- Max. Ring Duration **65 s** (the web UI allows more than the 60 s the manual mentions).
  Session 1 measured a 60 s timeout, so the setting was probably 60 s at the time.
- Calling Channel Settings: Self-Adaptive (Hik-Connect Personal/Team).

Video Intercom Network → **Registration Password: now set** (same value as
`PROBE_SIP_PASSWORD`). It was probably empty in session 1, which would explain why the
station never challenged us. **Session 2 result: still no challenge.** All four REGISTERs
got a plain `200 OK`. This password does not protect SIP registration in this mode; it is
probably used for linking indoor stations. Registration stays unauthenticated, so network
isolation (Phase 5) is the only protection.

## Q1. REGISTER behaviour

**Answered.**

- **No authentication.** The station replied `200 OK` to the first REGISTER of every
  identity, with no `401` challenge, so the SIP password was never used.
  Security impact: any device on the LAN can register as a button identity and receive its
  calls. Note this in the Phase 5 security review (a dedicated IoT VLAN or a firewall rule
  limiting 5065 to the server).
- **Granted lifetime is not stated.** The 200 OK has no `Expires` header and no Contact
  binding. Our code falls back to the requested 300 s and refreshes at 180 s. Every refresh
  was accepted. The real server lifetime is unknown, so keep refreshes well short of it.
- **The 200 OK carries an XML body:**
  `<regXML><version>V2.0.0</version><random>…</random></regXML>`.
  `random` is all zeros for buttons 2, 3 and 4, but has a real value for button 1, which
  stayed the same across refreshes. Meaning unknown; ignore it for now and record it in
  case it matters for ISAPI.
- **One shared source port works** for all four identities. Testing `-ports separate` is
  no longer needed.
- **Slow first replies:** the station took 110 to 720 ms to answer the first REGISTERs.
  Our 500 ms retransmission fired for buttons 1 and 4, and the station answered both copies
  with different To-tags. That is harmless; sipgo logs the second copy as an "Unhandled sip
  response".
- **Un-REGISTER (`Expires: 0`) is accepted** with a 200 OK that has no body.
- **No OPTIONS keep-alives** from the station in about 12 minutes.

## Q2. INVITE shape

**Answered.**

- **Request-URI:** `sip:<identity>@<our-ip>:5060`.
  **To:** `<sip:<identity>@192.0.2.204:5065>`.
  The button maps one-to-one onto the identity: button N is `1001011000N` (confirmed for
  all 4).
- **From:** `OUTDOOR STATION <sip:10010100000@192.0.2.204>`, i.e. the door station's own
  extension.
- **Contact:** `<sip:10010100000@192.0.2.204:5060>`. Port **5060**, not 5065.
  **Record-Route:** `<sip:192.0.2.204:5065;lr>`.
  There are two `Via` headers (5065, then 5060). So the device runs an internal SIP
  proxy/registrar on 5065 in front of its own intercom user agent on 5060.
  In-dialog requests (ACK, BYE) must go to the Record-Route (5065), not straight to the
  Contact. sipgo's dialog code should handle this, but scenario 5 must confirm it.
- **Other headers:**
  - `Call-ID` is a bare number.
  - `CSeq` is 20.
  - `Subject: This is a call for conversation`.
  - `Max-forwards` and `User-agent` use non-standard lowercase (parsed fine).
- **SDP offer:**
  - Audio: port 9654, codecs `98 G7221/16000, 115 OPUS/16000, 0 PCMU, 8 PCMA,
    103 G726-32, 104/100 MP4A-LATM, 18 G729`, `sendrecv`.
  - Video: port 9856, `96 H264/90000`, `profile-level-id=42801F;packetization-mode=1`,
    `sendrecv`.
  - The probe's answer picks PCMU and rejects video (port 0). Not yet sent to the device.
- **Hikvision-specific SDP attributes:** `a=doorFloor:1`, `a=responseType:0`,
  `a=doorType:2`, `a=isSpecialType:0`, `a=isConfirm:0`, `a=version:V2.0.0`, `a=lockNum:1`,
  `a=isCall:1`. `lockNum:1` probably counts the station's own lock relays, which the build
  plan does not use. Keep these in mind for ISAPI.

## Q3. Answer order

**Answered for SIP: `200 OK` alone establishes the call.** ISAPI answer is not needed for
the media to flow. Still to confirm by eye: does the station's screen and speaker switch to
"in call"?

Session 2 (capture `docs/captures/answer.log`):
- INVITE at 18:02:29.300, our 180, then our 200 OK + SDP at 18:02:32.303 (PCMU on port
  40000, video rejected with port 0).
- **ACK after 13 ms**, sent directly from the station's UA (`Via` 5060 only, no Route).
- **RTP started 300 ms after ACK:** from `192.0.2.204:9654` (its SDP audio port),
  payload type 0 (PCMU), about 25 packets/s, 332 bytes each (12-byte header + 320 bytes =
  **40 ms ptime**). Steady for the whole call.
- The station sent RTP even though we sent none, so no RTP keep-alive is needed.

## Q4. No-answer timeout

**Answered: about 60 s, then the station sends CANCEL.**

How the station works (from the tester): it has 4 buttons and no cancel key. With no call
active, a press starts a call. **While a call is active, pressing any button ends it.**

| Button | INVITE | CANCEL | Rang for | What ended it |
| --- | --- | --- | --- | --- |
| 1 | 14:46:01.468 | 14:46:35.495 | 34.0 s | another button press |
| 2 | 14:46:37.701 | 14:46:47.506 | 9.8 s | another button press |
| 3 | 14:46:51.935 | 14:47:09.548 | 17.6 s | another button press |
| 4 | 14:47:11.596 | 14:48:11.693 | **60.1 s** | station timeout |

The manual (`docs/kv8413-manual-notes.md`) shows the ring duration is configurable
(Video Intercom → Call Priority, documented range 15 to 60 s). 60 s is probably the current
setting. **Phase 1:** set the local fallback timer to *ring duration + 5 s*, so it only
fires if the station's CANCEL is lost. The build plan's flat 45 s would end calls the
station still considers ringing.

The two kinds of CANCEL look the same on the wire: same headers, and no `Reason` header.
The only way to tell a timeout from a visitor hanging up is how long the call rang
(about 60 s or more means timeout). Both should be recorded as "missed". The end reason
can say `visitor_hangup` or `timeout` based on the duration, and the UI should treat that
label as a best guess.

The CANCEL has no To-tag, so it cancels the INVITE transaction, not a dialog. sipgo
matched it correctly: it replied 200 OK to the CANCEL and 487 to the INVITE.

### Station never ACKs our 487
After every CANCEL we sent `487 Request Terminated`, and the station never sent the ACK
that RFC 3261 requires. sipgo kept retransmitting the 487 for 32 s (Timer H) and then gave
up. It is harmless but noisy, and it keeps a transaction alive.

A possible cause on our side: the 100/180 used one To-tag, while the 200-for-CANCEL and the
487 each carried a **different** new tag. sipgo's transaction layer builds those itself
instead of using the dialog's tag. RFC 3261 §8.2.6.2 says every response to a request must
use the same tag. A strict device might drop a 487 whose tag does not match the early
dialog.

**Phase 1 action:** make the CANCEL/487 path reuse the dialog's To-tag, either through
sipgo hooks or by sending the 487 ourselves. Then check whether the station starts sending
ACKs. If it still doesn't, cap the 487 retransmissions and move on.

## Q5. Multiple identities
Not yet tested. With one identity per button, a press only ever calls one identity, so
this may not matter.

## Q6. Ending an answered call

**Station hangs up: works.** At max intercom duration (300 s) the station sent a BYE at
18:07:31.855, 299.5 s after our 200 OK. RTP stopped right after. The BYE arrived through
the 5065 proxy (two Vias, plus a `Route` to 5065), CSeq 21.
The session 2 probe replied `481` only because it had already dropped the dialog after its
own BYE failed. Fixed: it now keeps watching after a failed BYE.

**We hang up: our BYE was silently ignored.** sipgo followed the Record-Route:
`BYE sip:10010100000@192.0.2.204:5060` with `Route: <sip:192.0.2.204:5065;lr>`, sent
to 5065. It was retransmitted 4 times over 5 s with **no response at all**, and RTP kept
flowing until the station's own 300 s limit.

**Direct BYE works (session 3, `docs/captures/bye-direct.log`).** We sent
`BYE sip:10010100000@192.0.2.204:5060` straight to `192.0.2.204:5060`, with no
`Route` header, CSeq 21, our dialog's From/To tags, and a Contact carrying our user.
- `200 OK` from `192.0.2.204:5060` (`User-Agent: HKVS/2.0`) **6 ms** later.
- RTP stopped right at the BYE: the last stats window covered about 4.7 s and ended at the
  BYE, and no packets came after.

So the 5065 proxy only relays traffic the station starts (INVITE, its own BYE). In-dialog
requests *we* send must go straight to the station's Contact, ignoring Record-Route. That
breaks RFC 3261 loose routing, and it is why sipgo's `dlg.Bye` fails.

Phase 1: send our BYE the probe's `sendDirectBye` way. Still watch for RTP to stop as
confirmation. Keep ISAPI hangup only as a fallback if the BYE gets no 200.

## Q7. go2rtc coexistence

**Answered: they conflict. Talk audio is exclusive.** Session 6,
`docs/captures/go2rtc-talk.log`. Tester's report: while the SIP call was answered,
two-way audio from Frigate/go2rtc **did not work**. After our BYE it worked again.

The RTP log shows the same thing from the SIP side:

| Window ending | Packets / 5 s |
| --- | --- |
| 18:44:13 (first 5 s after answer) | 49 |
| 18:44:18 to 18:45:02 (go2rtc talk attempted) | 1 to 3 |

Every earlier call sent a steady ~125 / 5 s. So once go2rtc tried to talk, the station
almost stopped sending SIP audio, and go2rtc's talk did not work either. The station has
one talk channel.

### Session 7: both SIP audio directions (2026-10-25 18:54, `docs/captures/tone.log`)

- **Station to us: works.** The tester spoke at the door and `visitor.wav` has clear audio.
  Station RTP was a steady ~126 packets / 5 s.
- **Us to station: no sound.** The probe sent 500 PCMU packets (40 ms, 440 Hz, PT 0,
  marker clear, random seq/SSRC, ts from 0) from `:40000` to the station's offered
  `192.0.2.204:9654`, which is exactly where the station's own RTP comes from. The
  tester heard nothing at the door.
  A Goertzel check of the recording found no sustained 440 Hz energy (ratio to neighbouring
  frequencies 0 to 6 per second; a playing tone would be in the hundreds). The door's echo
  cancellation could also hide it, but nobody heard it either.

Open hypotheses for the silent talk direction, cheapest test first:
1. **The station plays SIP audio, but something in our packets is off** (marker, timestamp
   or SSRC style). Test: `-echo` sends the station's own packets back with only the SSRC
   changed, so you should hear yourself. The probe also now logs the station's raw RTP
   header (`header_hex`) to compare, and sets the marker bit on the first tone packet as
   RFC 3551 expects.
2. **The station isn't playing SIP audio from us at all.** It might need Hikvision SDP
   attributes in our answer, a confirm step (`a=isConfirm`, `a=responseType` in its
   offer), or an ISAPI call. If echo is also silent, check the packets reach the station:
   `sudo tcpdump -ni en0 udp and host 192.0.2.204 and port 9654` on the Mac, or the
   station's own packet capture (manual p.58).
3. A volume or mute setting for SIP talk on the station.

### Session 8: echo test (2026-10-25 19:00 and 19:03, `docs/captures/echo.log`)

- **Not heard at the door.** The probe sent every station packet straight back with only
  the SSRC changed.
- **tcpdump on the Mac** (`udp and host 192.0.2.204 and port 9654`): every packet
  `192.0.2.204.9654 > 192.0.2.88.40000` (332 bytes) is answered by
  `192.0.2.88.40000 > 192.0.2.204.9654` (332 bytes) about 0.2 ms later, for the
  whole call. Our packets leave the Mac to the right address and port. The station kept
  sending at a steady ~25 packets/s, so it is not rejecting the stream either.
- **Station RTP header:** `80 00 23 83 01 9f e1 00 55 66 77 88` (and in a second call
  `80 00 25 6e 01 b4 01 80 55 66 77 88`). That is version 2, no marker, PT 0, random
  seq/ts, and a **fixed SSRC `0x55667788`** on every call (a hard-coded value).

Conclusion: **hypothesis 1 (our packet format) is ruled out.** The station got a valid
copy of its own stream and still played nothing. The station does not play the SIP
receive path after a plain `200 OK`.

**Leading hypothesis:** the speaker is enabled by the **ISAPI answer** command. The build
plan (section 5) already says "ISAPI answer command **and** SIP 200 OK (confirmed
necessary)". Next is Phase 0b: send ISAPI call-control during an answered SIP call with a
tone playing, and see whether the tone starts. See `docs/isapi-findings.md`.

Smaller hypotheses, if ISAPI does not fix it:
- The station plays only packets carrying its own SSRC `0x55667788` (a fixed value suggests
  a simple implementation). Cheap to test with an echo that keeps the SSRC.
- Rejecting the video stream (port 0) puts the station in a "monitor-only" mode. Test by
  accepting video and discarding it.
- The answer must carry Hikvision SDP attributes (`a=isConfirm`, `a=responseType`, …)
  like a real indoor station's.

Still unknown: did go2rtc **video** keep working during the call? It matters for the
call-screen video. Decision: `docs/decisions/0001-call-audio-path.md`.

### Resolution (2026-11-07): the answer must carry the Hikvision attributes

Answered by the `kv8413-sip-lab` tool with a listener at the door. The last of the
smaller hypotheses above was right:
- **The fix:** the station plays our RTP once our `200 OK` SDP copies every session-level
  `a=` attribute from its offer.
- **Ruled out:** keeping the station's SSRC, and accepting video. On their own, neither
  helps.
- **Not needed:** ISAPI, and an authenticated REGISTER (the plain probe-style one works).
- **Video:** accepting it also gives H.264 for the whole call.

Full results and the answer SDP are in `docs/kv8413-findings.md` §2.5.

## Q8. Second press during a call

**Answered.** A press while ringing ends the call with CANCEL (session 1). A press during an
answered call ends it with BYE (session 4, `docs/captures/press-answered.log`):
- Answer at 18:12:24.699. A button pressed about 7 s later produced a station BYE at
  18:12:31.936, through the 5065 proxy, CSeq 21 (same shape as the 300 s max-duration BYE).
- We replied 200 OK. RTP stopped: the last window held 40 packets = 1.6 s, ending at the BYE.
- No new INVITE followed. The press only hangs up.

The station's BYE carries no reason, so "visitor hung up" and "max intercom duration
reached" look the same on the wire. Tell them apart by call duration (about 300 s means the
limit).

This contradicts the build plan, which says "Duplicate presses within a few seconds map to
the same call". In fact a duplicate press **hangs up**. Consequences:
- A visitor who presses twice "to make sure" cancels their own call. Phones must stop
  ringing within about 2 s of the CANCEL, and the call shows as missed.
- No duplicate-INVITE merging is needed in Phase 1. Each INVITE is a new press.
- Possibly worth a sticker at the door ("press once"). That's a product decision, not code.

## Decline

**SIP side works; whether the station stops ringing is unconfirmed.** Session 5,
`docs/captures/decline.log`:
- INVITE (button 2) at 18:16:03.757. Our 180, then `603 Decline` at 18:16:06.760 with the
  same To-tag as the 180.
- The station **did** ACK, 12 ms later. Compare session 1, where it never ACKed our 487.
  That supports the To-tag theory there: those 487s had a different tag from the 180.
- **sipgo did not match the ACK to the INVITE transaction** and kept resending the 603
  (0.5, 1, 2, 4… s), with a fresh ACK each time. The station's 5065 proxy forwards the ACK
  with only the 5060 `Via` (same branch, but sent-by `:5060` instead of `:5065`), and RFC
  3261 §17.2.3 matching needs both branch and sent-by.

Phase 1 actions:
- Generate every final response (487, 603) with the dialog's To-tag. It's the dialog's
  603 that got ACKed.
- Match ACKs for non-2xx responses on branch + Call-ID + CSeq, ignoring sent-by, and end
  the INVITE server transaction on a match. Otherwise every decline or cancel retransmits
  for 32 s.

## Probe defects found and fixed in session 1
- On Ctrl-C, the sockets closed before the un-REGISTERs were sent, so only 1 of 4
  identities was removed. Fixed: sockets now close after the registrars finish, and a
  regression test drives `run()` with SIGINT.

## Decisions for Phase 1 so far
- One UDP socket for all four identities.
- Don't rely on digest auth (the station doesn't ask for it), but keep the code path in case
  firmware changes.
- Requested Expires 300 s, refresh at 60%. Treat any REGISTER failure as a "station
  offline" signal for health alerts.
- Map button from the Request-URI user (fall back to To).
- A CANCEL means missed: either the visitor hung up (a second press) or the station timed
  out (~65 s). Tell them apart only by ring duration.
- A station BYE on an answered call means the visitor pressed a button, or the call hit the
  300 s limit. Tell them apart by talk duration. Either way it is a normal end
  (`remote_hangup`).
- Expect CANCEL on no-answer. Fallback timer = the station's configured ring duration
  + 5 s (currently **70 s**), not the build plan's 45 s.
- The station ends answered calls after its "max intercom duration" (300 s now) with a BYE
  through 5065. Reply 200 and treat it as a normal end.
- SIP answer = `200 OK` + SDP. The ACK comes straight from 5060. RTP is PCMU, 40 ms
  packets, from the station's SDP port.
- Hang-up from our side: **BYE directly to the station's Contact (`:5060`), no Route
  header.** It gets a 200 in about 6 ms and media stops. Ignore Record-Route for requests we
  originate in a dialog.
