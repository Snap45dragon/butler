# Mobile app plan: an Android app that rings like a call

Replaces the web app (Phase 2 in the [roadmap](roadmap.md)). Decided 2026-12-19: phones
use a native Android app, written in Kotlin; the web app, Web Push and the browser
sign-in are removed once the app works. An iPhone app may follow later, so the server
side is platform-neutral ([app-protocol.md](app-protocol.md)).

Why native: a web notification plays one sound from a category Android won't let us
set, so it can't ring like a call (tested on a phone 2026-12-14; research in
[web-push-plan.md](web-push-plan.md)).

## 1. Goal

When a visitor presses a button, every paired phone rings like a WhatsApp call, even
locked with the app closed:

- A call-style notification ("Someone is at the door · Button 2") with **Answer** and
  **Decline**. Locked phones show a full-screen incoming-call screen.
- The phone's ringtone, at ring volume, looping. Silent and vibrate mode behave as for a
  normal call; there is no alarm bypass.
- It stops on every phone when one answers ("Answered by Alex"), and after the door gives
  up (about 65 s: "Missed visitor at 15:02"). Decline silences only that phone.
- Answer opens the in-app call: the visitor's video, two-way audio, Hang up, Unlock and
  the lock's state.

**Done when:** at the real door, two or three locked phones ring within ~5 s, one
answers and talks, the others stop and show who answered, and an unanswered press shows
a missed visitor.

## 2. Design

- **Push: Firebase Cloud Messaging (FCM)**, high-priority data messages, which wake a
  dozing phone. Butler sends them with `butler/fcm.py` (the HTTP v1 API, an OAuth token
  signed from a service-account key with `cryptography`; no Firebase SDK on the server).
  The service-account key is a secret, kept base64-encoded in `secrets.env`
  (`BUTLER_FCM_ACCOUNT`). A free Firebase project is needed (set up once:
  [deploy.md](deploy.md), "Ringing the Android app").
  - Rejected: the app holding its own connection to butler (battery, killed by phone
    makers, home only).
- **Butler sends data, not notifications**: `ring`, `answered`, `missed`. Each app
  decides how to show them; when to ring and when to stop stays in Python.
- **One phones list with a type per phone** (`fcm` now, `apns` for iPhones later), with
  one sender per type behind a Protocol.
- **Pairing by QR code** instead of the browser link. Butler prints a QR code (`segno`)
  holding its address and the token; the app scans it with Google's code scanner (no
  camera permission) and keeps the token in Android's encrypted storage. Requests carry
  `Authorization: Bearer <token>`. With no browser, the cookie and the `X-Butler`
  header go. Per-phone tokens wait until there is a reason.
- **The call is native WebRTC** (Stream's `webrtc-android`, Apache-2.0), on the API
  butler already has: `/api/connect` (offer and answer, no trickle ICE), `/api/answer`,
  `/api/hangup`, `/api/unlock`, `/api/events` (Server-Sent Events). The server's call
  logic doesn't change. Native rather than a web page in the app, because Apple's
  CallKit and a web page fight over the iPhone's audio session, and a native call gets
  proper call audio (earpiece, speaker, Bluetooth, the screen off at the ear).

## 3. The Android app (`android/`)

- Kotlin, Jetpack Compose, Android 8 (API 26) and newer, targeting the latest API.
- Libraries: AndroidX, Compose, Firebase Messaging, `stream-webrtc-android`,
  `play-services-code-scanner`. Versions are pinned in the Gradle version catalog.
- Screens: pairing (scan, name the phone), home (status, last missed visitor), incoming
  call, in call.
- Ringing:
  - A "Doorbell calls" notification category: high importance and silent. The app plays
    the phone's ringtone itself from a short foreground service, with ringtone audio
    attributes and audio focus, so it follows the ring volume and silent mode. (The
    notification's own sound, tried first, came out at varying volume.)
  - `Notification.CallStyle.forIncomingCall` with Answer and Decline, a full-screen
    intent for the locked screen, and the ring looping until answered,
    declined, or stopped by `answered` / `missed` (with a 70 s timeout in case one is lost).
  - Android 14+ may need "full-screen notifications" allowed for the app in settings,
    since it isn't from the Play Store.
- Permissions: notifications, microphone, full-screen notifications. The setup guide
  covers battery set to Unrestricted (Xiaomi, Samsung autostart).
- Builds: `android/build.sh` makes a signed APK; the signing key stays outside the
  repo, with the other secrets. The Firebase app configuration (`google-services.json`)
  is also kept out of the public repo.

## 4. Order of work

| # | Step | Check |
| --- | --- | --- |
| M0 | This plan; project rules updated (native app, no web app) | — |
| M1 | Server: QR pairing, the token header for apps, [app-protocol.md](app-protocol.md). The web page keeps working | Tests |
| M2 | Android: pairing, and the native call screen while the app is open (answer, talk, video, unlock, lock line) | A real door call answered in the app |
| M3 | Firebase and ringing: `fcm.py`, phone registration, the call-style notification, Answer and Decline, stopping on `answered` and `missed` | At the door: two locked phones ring like a call, one answers, the other stops |
| M4 | Remove the web app and Web Push; signed APK build; install and setup guide (built 2026-12-19: `android/build.sh`, [install-android.md](install-android.md)) | Installed on every family phone |
| Later | Android's Telecom integration (Bluetooth headsets and cars see a call); the iPhone app (CallKit, PushKit through APNs, a paid Apple developer account) | — |

## 5. Libraries (checked 2026-12-19)

| Library | Version | Licence | Use |
| --- | --- | --- | --- |
| `io.getstream:stream-webrtc-android` | 1.3.10 (2025-09) | Apache-2.0 | WebRTC |
| Firebase BOM | 35.3.0 | Apache-2.0 SDK, Google terms for the service | Push |
| `play-services-code-scanner` | 16.1.0 | Google terms | Pairing QR |
| Compose BOM | 2026.12.00 | Apache-2.0 | UI |
| `segno` (server) | 1.6.6 | BSD | Pairing QR in the log |
