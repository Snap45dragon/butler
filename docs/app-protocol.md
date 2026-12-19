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

## Doors

butler can answer several door stations (e.g. ground floor and basement), each with its
own lock. Each has an `id` (`"1"`, `"2"`, …; stable) and a `name` (e.g. `Basement`);
`/api/connect` lists them. Requests name a door with `"door": "<id>"`; without it they're
for door `"1"`.

## Call state: `GET /api/events?doors=all`

Server-Sent Events. Each `data:` line is one door's full state as JSON; a `: keep-alive`
comment comes every 10 s; treat 20 s of silence as a broken stream and reconnect (a
Wi-Fi handover can break it without an error). The first events are each door's current state. Every stream
carries every door (`?doors=all` is accepted from older apps and changes nothing).

| Field | When | Meaning |
| --- | --- | --- |
| `door`, `doorName` | always | which door this state is for: its id and name |
| `status` | always | `idle`, `ringing` or `answered` |
| `since` | always | ISO 8601 time of the last change |
| `callId`, `button` | ringing, answered | the door's call and the button pressed (1–4) |
| `buttonName` | ringing, answered | what that button is for, e.g. `First floor` (`BUTLER_BUTTONS`), else `Button 2` |
| `answeredBy` | answered | the handle of the connection that answered |
| `answeredName` | answered, if it gave one | the name that connection gave in `/api/connect` |
| `last` | after a call | `{button, buttonName, outcome: answered or missed, reason, ended, answeredBy?, answeredName?}` |
| `lock` | during a call, with a lock | `{status, lock?, door?}`: `status` is `connecting`, `connected`, `retrying`, `unlocking` or `unlocked`; `lock` and `door` are yalexs-ble's `LockStatus` and `DoorStatus` names (`LOCKED`, `UNLOCKED`, `CLOSED`, `OPENED`, …) |

## The call

1. `POST /api/connect {"offer": {"type": "offer", "sdp": "…"}, "name": "Alex's phone"}`
   (the name is optional, up to 40 characters) with a complete offer
   (all ICE candidates in it; no trickle). The offer sends audio (the microphone,
   muted until this connection holds the call) and receives audio and video. Butler
   answers with `{"clientId", "handle", "unlock": bool, "doors": [{"id", "name", "unlock":
   bool, "buttons": n, "buttonNames": [...]}], "answer": {"type": "answer", "sdp"}}` (`unlock` alone is door
   `"1"`'s; `buttons` is how many call buttons the door has, `buttonNames` what each is for, button
   1 first). Top-level `unlock` is door `"1"`'s, kept for apps before 0.3.0. `clientId` is secret and proves this connection's later requests; `handle`
   is public (it shows up as `answeredBy`). Connect while idle, so answering is instant.
   At most 8 connections; `503` beyond.
2. `POST /api/answer {"clientId", "door"}`: `204` answered. `409` if nobody is ringing
   there, someone else answered, this connection already holds another door's call (one
   call at a time), or its media isn't flowing yet (retry for a few seconds); `404` for an
   unknown door; `502` if the door didn't respond.
3. `POST /api/hangup {"clientId", "door"}`: `204`; `403` if another connection holds the
   call. Without `door`, it hangs up the call this connection holds. On a door that is
   still ringing, it ends the visit for every phone (butler answers and hangs up at once;
   the others get `answered`): the app does this after unlocking from the ringing screen.
4. `POST /api/unlock {"clientId", "door"}`: `204` unlocked; `404` if that door has no
   lock (or doesn't exist); `502` if the lock didn't respond. It works at any time, with or without a call (any connected
   phone can open the door), and is recorded in the history.

Media: the door's PCMU audio and H.264 video, relayed without transcoding. When the
connection drops, connect again. If it held the call, butler hangs up.

## The visitor's photo: `GET /api/picture?door=<id>&call=<callId>`

When a door rings and it has a camera login, butler takes one photo from the door's
camera. Once it has it, that door's state gains `"picture": "<callId>"`; then this returns
the JPEG (`image/jpeg`). `404` for another visit, an unknown door, or no photo. The
ringing screen shows it so people can see who is there before answering.

## History: `GET /api/history`

`{"events": [...]}`, newest first, at most 100 of the last 300 kept (in `history.json` in
the data folder, so it needs `--data`; without it the list is empty). Each event has
`type` and `time` (ISO 8601):

- `{"type": "call", "door", "button", "buttonName", "outcome": "answered" or "missed", "by"?}`: `by` is
  the answering phone's name, or `a phone`.
- `{"type": "unlock", "door", "by", "ok": bool}`: who tried to unlock and whether it worked.

`door` is the door's name; entries from before several doors have none.

## Ringing

- `POST /api/phones {"type": "fcm", "token": "<FCM registration token>", "name":
  "Alex's phone"}` registers or renames this phone; send it again whenever the push
  token changes: `204`, `400` for a bad type, token or name (up to 40 characters), `404` if
  butler has no Firebase key (`BUTLER_FCM_ACCOUNT`). At most 20 phones. `DELETE
  /api/phones {"token"}` removes it (`204`). A phone Firebase reports as gone is removed
  on its own.
- Butler sends high-priority data messages (no notification part) that expire after
  60 s. All values are strings; every message has `type`, `call` (the call id), `door`
  and `doorName` (which door), and `time` (ISO 8601):

| `type` | Extra fields | The app |
| --- | --- | --- |
| `ring` | `button`, `buttonName` | rings like an incoming call: ringtone, Answer and Decline, full screen when locked |
| `answered` | `button`, `buttonName`, `by` (the answering phone's name, or `another phone`) | stops ringing; shows "Answered by …" quietly |
| `missed` | `button`, `buttonName` | stops ringing; shows "Missed visitor" |

An app stops ringing on its own about 70 s after `ring`, in case a message is lost. Each
phone can turn ringing off per door and per button (e.g. only button 2 at the basement); that
choice stays on the phone, which ignores the messages it doesn't follow (butler still
sends them all).
