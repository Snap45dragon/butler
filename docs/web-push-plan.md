# Web Push plan: doorbell alerts with an installable web app

> **Replaced 2026-12-19** by the Android app ([mobile-app-plan.md](mobile-app-plan.md)):
> on a phone, a web notification played one quiet default sound and Android ignored the
> ringtone chosen for it. Kept for the research.

Phase 2 of the [roadmap](roadmap.md). Phones use the installable web app; there is no
native app. Platform rules were checked on 2026-11-14 (Chrome 157 on Android); the
sources are at the end. Lines marked *(to test)* are inferred from documentation or
Chromium source and are checked on a real phone in the slice that needs them.

## 1. Goal

When a visitor presses a button, every phone in the household gets a doorbell notification within
seconds, even when it is locked and the browser is closed. Tapping it opens butler's
call page, installed as an app on the home screen, with a big **Answer** button. The
other phones' notifications change to "Answered by …". If nobody answers, they show a
missed visitor.

This is "good enough" by design. A notification sounds once (we repeat it while the door
rings); it doesn't ring like a phone call. The setup makes it loud (section 2), and
repeating it while the door rings makes it hard to miss.

**Done when:** at the real door, two or three Android phones (locked, browser closed) show
the doorbell notification within ~5 s of a press. Tapping one opens the app; Answer
works. The others change to "Answered by …". An unanswered press shows a missed visitor.

## 2. What we're relying on

- **Web Push needs no Firebase project.**
  - butler signs its own messages with a VAPID key it generates (RFC 8292).
  - It encrypts each message for each phone (RFC 8291). The push service can't read the
    contents, so names are fine to include.
  - On Android, Chrome's push service is Google's FCM, through Play services. Chrome
    doesn't need to be running.
- **High urgency wakes a dozing phone.** We send `Urgency: high`, a short `TTL`, and a
  `Topic`, so a stale ring is replaced rather than delivered late. The exact mapping from
  the `Urgency` header to FCM's high priority isn't documented *(to test)*.
- **Every push must show a notification.** Chrome demands `userVisibleOnly: true`. A push
  without a notification spends a small budget; after that, Chrome shows its own "This
  site has been updated in the background". So every message we send shows something.
- **What Chrome on Android does with notification options:**

  | Option | Works? | Use |
  | --- | --- | --- |
  | `tag` + `renotify` | Yes | Replace and re-alert |
  | `silent` | Yes | "Answered by …" |
  | `actions` | Yes, at most 2 | |
  | `image` | Yes | The snapshot, later |
  | `badge` | Yes | |
  | `requireInteraction` | No | |
  | `vibrate` | No (Android 8+) | |
  | Custom sounds | No | |

- **Sound and pop-up come from Android's notification settings.** An installed app's
  "General" notification channel starts at default importance: a sound, but no pop-up
  banner. The setup turns on **Pop on screen**, picks a loud ringtone, and lets it
  through Do Not Disturb, once per phone.
- **The installed app helps:**
  - A notification tap opens the installed app window.
  - Sound can play without a tap.
  - Installed apps are exempt from Chrome's automatic removal of notification
    permission.
- **iPhones** get push only for home-screen web apps (iOS 16.4+): default sound, no
  re-alert, no image, and the microphone is asked for again each session. Supported,
  but second-class.

## 3. The prerequisite: a real certificate (done)

Chrome refuses a service worker on any page with a certificate error, even after
clicking through, and without one there is no push and no install. So butler has a real
Let's Encrypt certificate for a name on your own domain, a public A record pointing at
its LAN address, issued with DNS-01 through Cloudflare and renewed by certbot
([deploy.md](deploy.md)). Nothing connects in from the internet, so CGNAT is fine.

Rejected alternatives: our own certificate authority on each phone (needs a screen lock
and install steps, and Android then shows "network may be monitored"), and Chrome's
"Insecure origins treated as secure" flag (per phone, fragile; only for trying things on
one phone before the certificate existed).

Things that can still stop the name resolving: router DNS-rebinding protection and a phone's Private DNS set to a
custom provider. The name is in public certificate logs.

## 4. butler

### 4.1 A data directory

- `--tls-cert`/`--tls-key` with hot reload are done; renewal is Debian's certbot
  (decision D3).
- New option `--data` (mode 0700): the VAPID key and the push subscriptions. Every file
  holding a secret is mode 0600.

### 4.2 `butler/push.py` (Web Push)

- RFC 8291 message encryption:
  - The `cryptography` package (already installed with aiortc): ECDH on P-256 for the
    key agreement, HKDF for the keys, and AES-128-GCM for the content.
  - One record per message, with a fresh key and salt each time.
- RFC 8292 VAPID:
  - An ES256 JWT signed with ECDSA from `cryptography`.
  - The signature is the raw 64-byte r‖s, not ASN.1.
  - `aud` is the push endpoint's origin and `exp` is under 24 h.
- Sent with aiohttp. Written ourselves (`push.py`, about 110 lines) rather than using
  `pywebpush`, which is synchronous and adds `requests`, `py-vapid` and `http-ece`.
- Responses:
  - 201: sent.
  - 404 or 410: the subscription is gone; delete it.
  - 429: log it, and honour `Retry-After` outside a ring.
  - 413: a bug (over 4096 bytes).
- **Tests:**
  - The worked example in RFC 8291 Appendix A, byte for byte.
  - A JWT check.
  - A fake push service (aiohttp's test server).
- Subscription endpoints are secret URLs. Store them 0600 and log only a short hash.

### 4.3 Subscriptions

- `phones.json` in `--data` (`phones.py`), rewritten atomically. A handful of phones doesn't need
  SQLite yet. Each record holds the endpoint, its keys, the phone's name, when it was
  added, and its last success.
- API (behind the existing login cookie and `X-Butler` header):
  - `GET /api/push/key` returns the VAPID public key.
  - `POST /api/push/subscribe {subscription, name}` adds a phone.
  - `POST /api/push/unsubscribe` removes one.
  - `POST /api/push/test` sends this phone a test alert.

### 4.4 Alerts

A task follows `Calls.subscribe()`:

| When | Push | Notification (tag `door`) |
| --- | --- | --- |
| A new call rings | `ring`, Urgency high, TTL 30 s, Topic `door` | "Someone is at the door", "Button 2 · 15:02". Action: Answer |
| Still ringing, every 10 s (up to the door's 65 s) | `ring` again | Same, `renotify` so it sounds again (D4) |
| Answered | `answered`, Urgency high | "Answered by Alex's phone", silent |
| Missed | `missed` | "Missed visitor at 15:02 (button 2)" |

- No push when an answered call ends. The "Answered by" notification already replaced
  the ringing one.
- Messages go out in parallel, with a 5 s timeout each.
- For "Answered by …", the page sends the phone's name when it connects (asked once at
  setup). Phase 1 showed a random handle.

## 5. The web app

- **Manifest** (`manifest.webmanifest`, built in 2.2):
  - Name "Butler", display `standalone`, start URL `/`.
  - 192 px and 512 px PNG icons (drawn from `static/icon.svg`; the 512 px one is also
    the maskable icon), and a 96 px white-on-transparent badge for the status bar.
- **Service worker** (`sw.js`):
  - Built in 2.2: it caches a small offline page ("You're not at home"), used when
    butler can't be reached. It never caches the call page or the API.
  - Built in 2.3: `push` shows the notification butler describes (title, body, tag,
    `renotify`, `silent`); `notificationclick` focuses the open window or opens `/`.
    Still to do: the offline page showing the last alert.
- **Page changes:**
  - **Turn on doorbell alerts:** asks for notification permission and the phone's name,
    subscribes, and sends a test alert. Status shows "Alerts on".
  - **One-tap Answer (built in 2.2):** the page connects as soon as it opens; Answer
    waits for the connection if needed, so one tap answers. The Start button is gone.
    The ring tone needs the first tap only if Chrome holds the sound.
  - The page still asks for the microphone before playing the door's audio.
- **Login:** the shared token link, as in Phase 1. The cookie lasts 400 days (Chrome's
  maximum) and renews on every visit, so an installed app stays signed in. It is
  `SameSite=Lax`: tested 2026-12-14, an installed app opened from the home screen didn't
  get a `Strict` cookie and showed the sign-in error. Cross-site POSTs still fail on the
  `X-Butler` header check. Per-phone tokens wait until there is a reason.
- **CSP:** unchanged (`default-src 'self'`), which already allows the worker and the
  manifest.

## 6. Order of work

| # | Slice | Check |
| --- | --- | --- |
| 2.1 | Certificate: hostname, DNS record, certbot DNS-01, `--tls-cert`/`--tls-key` with reload (**done**; a phone check at the door is still to do) | A phone opens `https://butler.example.com/` with no warning; a call still works |
| 2.2 | Web app shell: manifest, icons, service worker, offline page, one-tap Answer (**built**; checked in desktop Chrome, a phone install is still to do) | Installs on the home screen; opening it and answering a ring works |
| 2.3 | `butler/push.py`, VAPID key, subscriptions, "Turn on alerts", test alert (**built**; RFC 8291 vector passes; the phone check is still to do) | RFC 8291 test vector passes; a test alert reaches a locked phone with Chrome closed; latency noted |
| 2.4 | Doorbell alerts: ring, repeat, answered, missed; a tap opens the ringing call | At the door: two or three phones, locked, closed; alerts within ~5 s; one answers; others show "Answered by …"; unanswered press shows missed |
| 2.5 | Phone setup guide (done once per phone, by you): install, alerts on, Pop on screen, ringtone, Do Not Disturb, Chrome battery "Unrestricted" (per brand) | Followed on each family phone |
| Later | Missed-visitor snapshot (ISAPI picture as the notification image, after a read-only door check), call history | |

## 7. Decisions

| # | Question | Default | Why |
| --- | --- | --- | --- |
| D1 | Certificate (decided) | Let's Encrypt via DNS-01 on your domain | The only option that works on every phone with no per-phone steps |
| D2 | Where the name resolves (decided) | Public A record to the LAN IP | Works on every phone, including ones with Private DNS. A router-only record hides the IP but breaks with custom Private DNS |
| D3 | Renewal (decided) | Debian's certbot on its timer; butler reloads the files | Keeps ACME and DNS provider code out of butler |
| D4 | Re-alert while ringing | Every 10 s until answered or the door gives up | One notification sound is easy to miss |
| D5 | Alerts away from home | Yes; tapping shows "You're not at home" | Push reaches the phone anywhere. Answering from away is Phase 4 |

## 8. Risks to watch

- **Phone makers' battery savers** can delay or drop pushes if Chrome is restricted
  (Xiaomi, Samsung, OnePlus are the worst). The setup sets Chrome's battery mode to
  Unrestricted.
- **Notifications are quiet by default** (no pop-up). The setup fixes the channel per
  phone. A Chrome or Android update could reset it; the test alert shows it.
- **Urgency to FCM priority** isn't documented; slice 2.3 measures delivery on a locked
  phone.
- **DNS rebinding protection or Private DNS** can stop the name from resolving at home.
  Slice 2.1 checks this on every phone.
- **Chrome's Local Network Access rules** gate requests from public to private addresses.
  The page and everything it calls are on the same origin, so local-to-local requests
  aren't affected. Keep it that way.
- **Android 17's local network permission** may later apply to Chrome itself *(to watch)*.

## 9. Sources (checked 2026-11-14)

- Service worker certificate rule: Chromium
  `content/browser/service_worker/service_worker_loader_helpers.cc`; installability:
  `components/webapps/browser/installable/installable_evaluator.cc`
- Push and `userVisibleOnly`: Chromium `push_messaging_service_impl.cc`,
  `push_messaging_notification_manager.cc`
- Notification options on Android: Chromium `notification_platform_bridge_android.cc`,
  `NotificationSettingsBridge.java`, `WebApkServiceImplWrapper.java`; MDN compatibility data
- FCM priority: https://firebase.google.com/docs/cloud-messaging/customize-messages/setting-message-priority
- Autoplay: https://developer.chrome.com/blog/autoplay
- Notification permission auto-revocation: https://blog.google/chromium/automatic-notification-permission/
- iOS web push: https://webkit.org/blog/13878, https://webkit.org/blog/16535
- Let's Encrypt challenge types and rate limits: https://letsencrypt.org/docs/challenge-types/,
  https://letsencrypt.org/docs/rate-limits/
- Chrome Local Network Access: shipped in Chrome 142 (October 2025), permission split in
  Chrome 145
- Web Push: RFC 8030 (protocol), RFC 8291 (encryption), RFC 8292 (VAPID)
- certbot and certbot-dns-cloudflare 4.0.0 (Debian 13), Apache-2.0
