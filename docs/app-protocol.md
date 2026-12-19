# App protocol

What a phone app (Android now, iPhone later) and butler say to each other. Platform
details stay in the apps; butler only sends data. The plan behind it is
[mobile-app-plan.md](mobile-app-plan.md).

## Pairing

On the server (the code holds the token, so it is printed, never logged):

```bash
set -a; . /etc/butler/secrets.env; /opt/butler/bin/python -m butler.pair
```

The QR code holds `butler://pair?host=<name[:port]>&token=<token>`. The app keeps both
(encrypted at rest) and talks to `https://<host>`. Every request carries:

```
Authorization: Bearer <token>
```

A wrong or missing token gets `401`. Anyone holding the token can answer the door and
unlock it.

## Call state: `GET /api/events`

Server-Sent Events. Each `data:` line is the full state as JSON; a `: keep-alive`
comment comes every 25 s. The first event is the current state.

| Field | When | Meaning |
| --- | --- | --- |
| `status` | always | `idle`, `ringing` or `answered` |
| `since` | always | ISO 8601 time of the last change |
| `callId`, `button` | ringing, answered | the door's call and the button pressed (1–4) |
| `answeredBy` | answered | the handle of the connection that answered |
| `answeredName` | answered, if it gave one | the name that connection gave in `/api/connect` |
| `last` | after a call | `{button, outcome: answered or missed, reason, ended, answeredBy?}` |
| `lock` | during a call, with a lock | `{status, lock?, door?}`: `status` is `connecting`, `connected`, `retrying`, `unlocking` or `unlocked`; `lock` and `door` are yalexs-ble's `LockStatus` and `DoorStatus` names (`LOCKED`, `UNLOCKED`, `CLOSED`, `OPENED`, …) |

## The call

1. `POST /api/connect {"offer": {"type": "offer", "sdp": "…"}, "name": "Alex's phone"}`
   (the name is optional, up to 40 characters) with a complete offer
   (all ICE candidates in it; no trickle). The offer sends audio (the microphone,
   muted until this connection holds the call) and receives audio and video. Butler
   answers with `{"clientId", "handle", "unlock": bool, "answer": {"type": "answer",
   "sdp"}}`. `clientId` is secret and proves this connection's later requests; `handle`
   is public (it shows up as `answeredBy`). Connect while idle, so answering is instant.
   At most 8 connections; `503` beyond.
2. `POST /api/answer {"clientId"}`: `204` answered. `409` if nobody is ringing, someone
   else answered, or this connection's media isn't flowing yet (retry for a few
   seconds); `502` if the door didn't respond.
3. `POST /api/hangup {"clientId"}`: `204`; `403` if another connection holds the call.
4. `POST /api/unlock {"clientId"}`: `204` unlocked; `404` if no lock is set up; `502` if
   the lock didn't respond.

Media: the door's PCMU audio and H.264 video, relayed without transcoding. When the
connection drops, connect again. If it held the call, butler hangs up.

## Ringing

- `POST /api/phones {"type": "fcm", "token": "<FCM registration token>", "name":
  "Alex's phone"}` registers or renames this phone; send it again whenever the push
  token changes: `204`, `400` for a bad type, token or name (up to 40 characters), `404` if
  butler has no Firebase key (`BUTLER_FCM_ACCOUNT`). At most 20 phones. `DELETE
  /api/phones {"token"}` removes it (`204`). A phone Firebase reports as gone is removed
  on its own.
- Butler sends high-priority data messages (no notification part) that expire after
  60 s. All values are strings; every message has `type`, `call` (the call id) and
  `time` (ISO 8601):

| `type` | Extra fields | The app |
| --- | --- | --- |
| `ring` | `button` | rings like an incoming call: ringtone, Answer and Decline, full screen when locked |
| `answered` | `by` (the answering phone's name, or `another phone`) | stops ringing; shows "Answered by …" quietly |
| `missed` | `button` | stops ringing; shows "Missed visitor" |

An app stops ringing on its own about 70 s after `ring`, in case a message is lost.
