# Native Android app plan (deferred)

> **Deferred (2026-11-14).** Phase 2 is now an installable web app with Web Push
> ([phase-2-plan.md](phase-2-plan.md)). This plan is kept for when a single notification
> sound proves too easy to miss and phones need to ring like a real call.

Status: **draft, 2026-11-07.** Builds on Phase 1 (commit `7349d52`). Versions and
platform rules were checked on 2026-11-07; the sources are at the end. Lines marked
*(to test)* are inferred from documentation or source code and are checked on a real
phone in the slice that needs them.

## 1. Goal

A visitor presses a button and every family phone rings like a phone call, even when
locked with the app swiped away. Anyone can answer with one tap and see and talk to the
visitor. The other phones stop ringing. If nobody answers, every phone shows a missed
call with a photo of the visitor.

**Done when:** at the real door, three phones (locked, app killed) ring within ~2 s, one
answers and talks, the other two stop within ~2 s, and an unanswered press shows a
missed call with a snapshot.

## 2. How one ring flows

```
door ──INVITE──▶ butler ──FCM high-priority data──▶ phone (app may be killed)
                   │                                  │ FirebaseMessagingService
                   │                                  ▼
                   │                         RingService (foreground, type phoneCall)
                   │                           ├─ core-telecom addCall (incoming)
                   │                           ├─ CallStyle notification + full-screen intent
                   │                           ├─ ringtone, looped until answered or stopped
                   │◀──────── SSE (LAN) ───────┘  hears "answered elsewhere" / "ended" at once
                   │
   Answer tap ──▶ CallActivity over the lock screen: WebView of the call page,
                  which connects WebRTC and answers by itself (Phase 1 code)
```

1. The door rings butler (Phase 1). butler sends every paired phone an FCM data message:
   `{type: ring, callId, button, expiresAt}`, priority high, TTL 30 s.
2. The phone checks the message is high priority and not expired, then starts
   `RingService` as a foreground service of type `phoneCall`. A high-priority FCM message
   is allowed to start one from the background; it has only a few seconds to do so.
3. `RingService` adds an incoming call with Jetpack **core-telecom**, posts a CallStyle
   notification with a full-screen intent within 5 s, and loops the ringtone. Telecom
   shows no UI and plays no ringtone for our kind of app: we do both.
4. While ringing, the service also opens the call page's Server-Sent Events stream on the
   LAN. That tells it within a second when someone else answers or the visitor leaves.
   If the stream can't connect in ~2 s, the phone isn't at home: see decision D3.
5. **Answer:** the tap opens `CallActivity` over the lock screen. It loads the call page
   in a WebView with the phone's sign-in cookie; the page connects WebRTC and calls
   `/api/answer` by itself. If another phone won, the page shows who did and the app
   ends its call.
6. **Answered elsewhere:** SSE (or butler's `answered` FCM message as a backup) stops the
   ringing and briefly shows "Answered on another phone".
7. **Missed:** butler's `ended` message (outcome `missed`) stops the ringing and the app
   shows a missed-call notification with the snapshot, fetched from butler.

Every high-priority message ends in a visible notification (ringing, "answered on another
phone", missed call). FCM downgrades apps whose high-priority messages don't, and a
downgraded message can't start the ring service.

## 3. butler (Go)

### 3.1 Data directory and a stable certificate

- New flag `-data` (for example `/var/lib/butler`, mode 0700): the database, the TLS key
  and certificate, snapshots.
- The TLS key is generated once and kept. The certificate (IP address of the LAN host)
  can be re-issued with the same key. The app pins the **SHA-256 of the public key**, so
  re-issuing doesn't break pairing. Phase 1 makes a new key at every start; that ends.

### 3.2 `internal/store` (SQLite)

- `modernc.org/sqlite` v1.62.0: pure Go, so butler stays a single static binary (check
  the licence when adding it).
- Tables: `devices` (id, name, token hash, FCM token, created, last seen, revoked) and
  `calls` (door call id, button, rang, answered, ended, outcome, answered by, end reason,
  snapshot file). Schema changes are numbered SQL files embedded in the binary.
- No "people" table: a phone's name ("Mum's phone") is enough. All phones ring for every
  button (decision D4).

### 3.3 Phones, pairing and sign-in

- Each phone has its own random token, stored only as a SHA-256 hash, and can be revoked
  on its own. "Answered by" shows the phone's name.
- `BUTLER_WEB_TOKEN` becomes the **setup token**: it opens `/admin` (and still the call
  page from a browser).
- `/admin`: list phones, rename, revoke, and **Add a phone**. That makes a one-time
  pairing code (10 minutes, single use, kept in memory) and shows a QR code holding
  butler's address, the code, and the key fingerprint.
- The app scans it, checks the fingerprint, and calls `POST /api/pair {code, name}`, which
  returns the phone's token.
- App APIs (`Authorization: Bearer`): `POST /api/device/push {fcmToken}`,
  `GET /api/calls/{id}/snapshot`, `GET /api/calls` (history).
- QR image: a small Go library (`rsc.io/qr`, BSD, or `skip2/go-qrcode`, MIT). Choose
  when adding it.

### 3.4 `internal/notify` (FCM)

- Direct calls to FCM's HTTP v1 API, about 100 lines, rather than the Firebase Admin SDK
  (which pulls in ~55 modules). Use `golang.org/x/oauth2` v0.37.0 (BSD) with
  `google.CredentialsFromJSONWithType(..., google.ServiceAccount, firebase.messaging scope)`.
- The service-account key file's path comes from `BUTLER_FCM_KEY_FILE` (mode 0600,
  never in git or logs). The project id is read from the key.
- A goroutine follows `call.Manager.Subscribe()`:
  - a new ringing call: `ring` to every phone;
  - answered: `answered` to every phone except the answerer;
  - ended: `ended` with the outcome.
- Messages go out in parallel, with a 5 s timeout each.
- Retry `UNAVAILABLE` and `INTERNAL` only inside the ring window. `UNREGISTERED` clears
  that phone's FCM token. Log the phone's id, never its token.
- Payloads carry no names or pictures (FCM goes through Google): only type, call id,
  button and expiry.
- Tests use a fake FCM server (`httptest`).

### 3.5 Snapshots and missed calls

- First a read-only check at the door: `GET /ISAPI/Streaming/channels/101/picture`
  returns a JPEG, including while the door is ringing. Today the findings list it as
  "reported" only. The ISAPI password comes in with `read -s`.
- On ring: fetch the snapshot (3 s timeout) into `data/snapshots/<call>.jpg`. Keep 30
  days.
- Call history: the last 50 calls, on the call page and in the app.

### 3.6 Call page changes (for the app)

- **App mode:** when the app is detected, the page answers by itself. There is no Start
  button, because the app allows media to play without a tap. The page tells the app
  when the call ends, through an `androidx.webkit` message listener that is restricted
  to butler's address.
- **Ask for the microphone before playing the door's audio.** Chromium routes call
  audio only for sound that starts after the microphone opens. Phase 1 already does
  this; keep it that way.
- **Check H.264 before answering.** `RTCRtpReceiver.getCapabilities('video')` shows
  whether this WebView can play the door's video. If it can't, the page says so plainly
  instead of showing a black picture.

## 4. The Android app

### 4.1 Shape

- **Where:** `android/` in this repo, one module, Kotlin, package `home.butler` (D5).
- **Screens:** plain Activities (Views), not Compose. Three simple screens around a
  WebView don't need Compose's runtime.
  1. *Setup:* scan the QR code, then a checklist of permissions (notifications,
     full-screen calls, microphone, battery "unrestricted", the maker's autostart
     setting), then a "Test ring" button.
  2. *Call:* the call page full screen, over the lock screen.
  3. *Status:* "Ready, this phone will ring", or what is wrong (not paired, a permission
     taken away, no push token).
- **Android versions:**
  - **minSdk 29** (Android 10, D6): the first version with a documented way to read the
    server's certificate in the WebView. Lower it only if a family phone is older.
  - **targetSdk 36** (Android 16). Targeting 37 (Android 17, stable since June 2026)
    would add a "Nearby devices" permission just to reach butler on the LAN, plus
    stricter rules for background audio. Move to 37 later, deliberately.
  - **compileSdk 37.**

### 4.2 Toolchain and libraries

| Item | Version | Notes |
| --- | --- | --- |
| Android Studio | Rabbit 2 (2026.2.2 Patch 1) | Brings the JDK and SDK |
| Android Gradle Plugin | 9.5.1 | Kotlin is built in; needs Gradle ≥ 9.6 and JDK 17 |
| Gradle | 9.8.2 | |
| Kotlin | 2.4.21 | |
| `androidx.core:core-telecom` | 1.1.0 (2026-11-04) | Incoming calls; disconnect causes `REMOTE` and `MISSED` (it doesn't accept "answered elsewhere") |
| Firebase BoM | 35.1.0 (firebase-messaging 26.0.1) | Plus the google-services plugin 4.5.0 |
| `androidx.webkit` | 1.18.0 | Page-to-app messages restricted to one address |
| `play-services-code-scanner` | 16.1.0 | No camera permission. Needs Google Play services, which FCM needs anyway |
| `androidx.datastore` with Android Keystore | current stable | Token storage; EncryptedSharedPreferences is deprecated |

### 4.3 Parts

- **`ButlerMessagingService`** (FCM):
  - Handles `ring`, `answered` and `ended`.
  - Sends a new FCM token to butler (`onNewToken`).
- **`RingService`** (foreground service, type `phoneCall`):
  - Adds the call with core-telecom.
  - Posts the CallStyle notification. The ringtone channel loops until answered or
    stopped *(to test: `FLAG_INSISTENT` or a looping `Ringtone`)*.
  - Watches SSE, with a 70 s fallback timeout.
  - Ends the call as `REMOTE` (answered elsewhere, door hung up) or `MISSED`.
- **`CallActivity`:**
  - Shown over the lock screen with `setShowWhenLocked` and `setTurnScreenOn`. Video
    and talking work without unlocking.
  - WebView settings:
    - Media plays without a tap: `setMediaPlaybackRequiresUserGesture(false)`.
    - The microphone is granted in `onPermissionRequest`, only for butler's address.
    - It signs in by setting the cookie (`CookieManager`), never by putting the token
      in a URL.
  - After the Answer tap, it starts a foreground service that is allowed to use the
    microphone. Android 14+ forbids starting one from the background, and on Android 17
    it keeps sound playing if the screen turns off.
  - **Speaker by default**, like a video call. It uses core-telecom's
    `requestEndpointChange`, with `AudioManager.setCommunicationDevice` as the fallback
    *(to test: Telecom and the WebView's own audio handling together)*.
- **Pinned TLS everywhere** (WebView, SSE, the app's own requests):
  - Only a certificate whose public key matches the QR fingerprint is accepted.
  - In the WebView this check happens in `onReceivedSslError`, using
    `getX509Certificate()` (API 29+). WebView remembers the decision for butler's
    address until the app restarts.
  - Network security config can't do this: it only trusts certificates built into the
    app.
  - No `addJavascriptInterface`.
- **Token storage:**
  - The token is encrypted with an Android Keystore AES-GCM key and stored in app-only
    storage, excluded from backups.
  - If it can't be read (say, after moving to a new phone), the app asks to pair again.
- **Permissions:**
  - `RECORD_AUDIO`, and `MODIFY_AUDIO_SETTINGS`. Without the latter, the WebView never
    switches the phone into call audio.
  - `POST_NOTIFICATIONS`, `USE_FULL_SCREEN_INTENT` and `MANAGE_OWN_CALLS`.
  - `FOREGROUND_SERVICE`, `FOREGROUND_SERVICE_PHONE_CALL` and
    `FOREGROUND_SERVICE_MICROPHONE`.
  - The battery optimisation exemption. Optional: `BLUETOOTH_CONNECT` for headsets.
- **Tests:** JVM unit tests for the pure parts: message parsing, expiry, fingerprint
  matching. Platform behaviour is checked on the real phones in each slice.

## 5. Order of work

Each slice is small and ends with a check.

| # | Slice | Check |
| --- | --- | --- |
| 2.1 | butler: `-data`, stable TLS key, store, phones and pairing API, `/admin` with QR | Pair a browser through `/admin`, revoke it; tests |
| 2.2 | App shell and call page: QR pairing, pinned WebView, app mode, H.264 check, speaker | On the family's phones, open the app during a ring: answer, talk, video. This removes the biggest unknowns (WebView WebRTC with the door's H.264, audio routing) before the ringing work starts |
| 2.3 | butler: FCM client, fan-out, push-token API | Fake-FCM tests, then one real message to one phone |
| 2.4 | App ringing: FCM → ring service → full-screen call; Answer opens the call page; stopped by SSE or FCM | Locked phone, app swiped away: rings within ~2 s; stops within ~2 s when answered elsewhere |
| 2.5 | Snapshot, missed calls, history | Door snapshot check; a missed call shows the photo |
| 2.6 | Setup for elders: permission checklist, battery steps per brand, Test ring. Then the Phase 2 door test | Three phones, locked, app killed |

## 6. What I need from you

- **Android Studio** (Rabbit 2) on this Mac. Nothing Android or Java is installed yet; it
  brings the JDK and SDK.
- **A Firebase project** (free Spark plan; FCM costs nothing):
  - Add an Android app with the package name.
  - Download `google-services.json`. It isn't secret, but keep it out of public repos.
  - Create a service-account key for butler. This one is secret: keep it outside git,
    for example `~/.config/butler/fcm.json`, mode 0600.
- **The phones:** maker, model and Android version of each. This decides the minimum
  Android version, the battery steps, and whether any phone is old enough to lack H.264
  in its WebView.
- **Answers to the decisions below**, or a nod to the defaults.

## 7. Decisions (proposed defaults)

| # | Question | Default | Why |
| --- | --- | --- | --- |
| D1 | How to wake phones | FCM high priority | The only thing that reliably wakes a locked, dozing phone. ntfy/UnifiedPush or a home-made always-on connection need a permanent background service, which Xiaomi, Samsung and OnePlus kill. FCM needs internet at butler and Google Play services on the phones |
| D2 | How to install the app | Sideloaded APK signed with our own key | Play limits full-screen calls, battery exemptions and certificate overrides. Sideloaded, we can ask for all three |
| D3 | Ring away from home? | No. Show "Someone is at the door (button N)" and the missed call later | Phase 2 answers only on the home network. Remote answering is Phase 4 |
| D4 | Who rings | Every phone for every button | Simplest. Add per-button choices only if needed |
| D5 | Package name | `home.butler` | Anything stable works for a sideloaded app |
| D6 | Oldest Android | 10 (minSdk 29) | Documented certificate check in the WebView. Lower only if a family phone needs it |

## 8. Risks to watch

- **Phone makers' battery savers** (Xiaomi, Samsung, OnePlus are the worst): the setup
  checklist, the Test ring button, and the per-brand steps from dontkillmyapp.com. A
  force-stopped app gets no FCM until it is opened again.
- **H.264 in the WebView:**
  - Up to WebView 149, video works only with a hardware H.264 decoder.
  - From WebView 150 (June 2026) there is a software fallback, but not on 32-bit-only
    phones.
  - The page's capability check gives a clear message. Slice 2.2 tests the real phones.
- **Telecom and the WebView both handle call audio** *(to test)*. If they clash, keep
  Telecom for ringing only and route audio with `setCommunicationDevice`.
- **Full-screen calls for sideloaded apps:** granted by default on Android 14+ as far as
  we can tell. Checked at setup with `canUseFullScreenIntent()`, with a link to the
  setting if not.
- **A mobile call already in progress:** the doorbell still rings, but answering may fail
  if the other call can't be held. Test on a real phone.
- **FCM latency:** Google publishes no figure. We measure it in slice 2.3.
- **FCM's new Android API** (`android_v2`) is in early access. Stay on
  `android.priority=high` and look again when it's generally available.
- **targetSdk 37 later** means the local-network ("Nearby devices") permission, which
  the WebView also depends on.

## 9. Sources (checked 2026-11-07)

- core-telecom releases: https://developer.android.com/jetpack/androidx/releases/core;
  API: https://developer.android.com/reference/kotlin/androidx/core/telecom/CallControlScope;
  guide: https://developer.android.com/develop/connectivity/telecom/voip-app/telecom;
  sample: https://github.com/android/platform-samples/tree/main/samples/connectivity/telecom
- Full-screen intent limits: https://developer.android.com/about/versions/14/behavior-changes-14#fsi-permission,
  https://source.android.com/docs/core/permissions/fsi-limits
- FCM priority: https://firebase.google.com/docs/cloud-messaging/android/message-priority;
  background starts: https://developer.android.com/develop/background-work/services/fgs/restrictions-bg-start;
  service types: https://developer.android.com/develop/background-work/services/fgs/service-types
- FCM HTTP v1: https://firebase.google.com/docs/reference/fcm/rest/v1/projects.messages;
  errors: https://firebase.google.com/docs/reference/fcm/rest/v1/ErrorCode;
  pricing: https://firebase.google.com/pricing
- Firebase Android releases: https://firebase.google.com/support/release-notes/android
- App standby: https://developer.android.com/topic/performance/appstandby; battery
  savers: https://dontkillmyapp.com
- Local network permission (targetSdk 37): https://developer.android.com/privacy-and-security/local-network-permission;
  background audio on Android 17: https://developer.android.com/about/versions/17/changes/bg-audio
- Network security config: https://developer.android.com/privacy-and-security/security-config
- Code scanner: https://developers.google.com/ml-kit/vision/barcode-scanning/code-scanner
- security-crypto deprecation: https://developer.android.com/jetpack/androidx/releases/security
- WebView H.264 history: Chromium milestones on chromiumdash; software decoding on
  Android on by default from M150; crbug 420989249 (fixed in M138)
