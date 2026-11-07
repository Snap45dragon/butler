# ISAPI findings: KV8413 (Phase 0b)

Status: **client ready, untested on the device.** `internal/isapi` (digest auth,
callStatus, callSignal) is tested against a fake station that enforces digest auth.
The probe uses it for scenarios 11 and 12 (`tools/probe/README.md`). Fill in from real responses. Do not record passwords. Use
`curl --digest -u admin` so curl prompts for the password instead of it going on the
command line.

Device: `192.0.2.204`, HTTP port 80 (check: Network → Network Service → HTTP(S)).

## Candidate endpoints (unverified)

These come from public Hikvision ISAPI documentation and community integrations for
Hikvision video intercoms, **not** from this device. Every one must be confirmed here
before code depends on it.

| Purpose | Method and path | Body |
| --- | --- | --- |
| Device info | `GET /ISAPI/System/deviceInfo` | none |
| Call status | `GET /ISAPI/VideoIntercom/callStatus?format=json` | none. Expected `{"CallStatus":{"status":"idle"\|"ring"\|"onCall"}}` |
| Call control | `PUT /ISAPI/VideoIntercom/callSignal?format=json` | `{"CallSignal":{"cmdType":"answer"}}`. Other cmdTypes: `reject`, `hangUp`, `cancel` |
| Snapshot | `GET /ISAPI/Streaming/channels/101/picture` | none |
| Event stream | `GET /ISAPI/Event/notification/alertStream` | none (long-lived multipart) |

The device's own **Protocol Testing** page (Maintenance → Protocol Testing) can send
these from the browser and show the raw response. Use it if curl is awkward.

## Results

### Q-0 (decision 0001, option C). ISAPI hangUp while ringing
Test: scenario 11. Does the station send a SIP CANCEL, and how fast? What does
`callStatus` say before and after? What does the visitor see and hear? Does go2rtc talk
work straight after?

### Q-A. Does ISAPI answer make the station play our SIP audio? (no longer needed, option C)
Test: probe running with `-answer -tone -bye-after 60s -bye-direct`. While the tone is
being sent, check `callStatus`, send `answer`, and check `callStatus` again. Is the beep
heard after the answer?

### Q-B. ISAPI answer while ringing, with no SIP answer
Test: probe in ring-only mode. While ringing, send `answer`. What SIP messages follow
(BYE? CANCEL? nothing)? What does `callStatus` say?

### Q-C. Hangup and reject over ISAPI
- Does `hangUp` during an answered call produce a SIP BYE from the station?
- Does `reject` while ringing produce a CANCEL?

### Q-D. Snapshot and device info
Response codes, content types, and how fast the snapshot is.
