# Phase 2 plan: doorbell alerts with an installable web app

Status: **draft, 2026-11-14.** Builds on Phase 1 (commit `7349d52`). This replaces the
native Android app plan, which is kept as a fallback in
[android-app-plan.md](android-app-plan.md). Platform rules were checked on 2026-11-14
(Chrome 157 on Android); the sources are at the end. Lines marked *(to test)* are
inferred from documentation or Chromium source and are checked on a real phone in the
slice that needs them.

## 1. Goal

When a visitor presses a button, every family phone gets a doorbell notification within
seconds, even when it is locked and the browser is closed. Tapping it opens butler's
call page, installed as an app on the home screen, with a big **Answer** button. The
other phones' notifications change to "Answered by …". If nobody answers, they show a
missed visitor.

This is "good enough" by design. A notification sounds once (we repeat it while the door
rings); it doesn't ring like a phone call. If that proves too easy to miss, the native
app plan is the next step.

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

## 3. The prerequisite: a real certificate

Chrome refuses a service worker on any page with a certificate error, even after
clicking through. Without a service worker there is no push and no install. Phase 1's
self-signed certificate therefore can't work for this phase. Options, best first:

1. **A real hostname with a Let's Encrypt certificate (default).**
   - A name you control, for example `butler.<your-domain>`, points at butler's LAN IP.
     It can be a public A record to the private IP, or a record only in your router's
     DNS.
   - The certificate comes from Let's Encrypt's DNS-01 check. That needs an API token for
     your DNS provider, and butler never has to be reachable from the internet.
   - **Renewal must be automatic**: certificates last 90 days now, 64 from February 2027,
     and 45 from February 2028.
   - The router may block public names that resolve to private IPs (DNS rebinding
     protection). OpenWrt and Fritz!Box need a one-line exception, or use a router-only
     record.
   - A phone using "Private DNS" with a custom provider skips the router.
   - The hostname appears in public certificate logs, so pick a dull one.
2. **Our own certificate authority, installed on each phone.** It works in Chrome, but
   every phone needs a screen lock and the install steps, and Android then shows "network
   may be monitored". Poor for elders.
3. **Chrome's "Insecure origins treated as secure" flag** for `http://<lan-ip>`. Set by
   hand per phone, and fragile. Only for trying things out on one phone.

Butler's host needs a fixed **LAN** address (a DHCP reservation on the router), because
the name points at it. A static public IP is not needed: the home connection is behind
CGNAT, and nothing in this phase connects in from the internet. The DNS-01 check is a
TXT record at Cloudflare, and pushes go out from butler to the push services.

## 4. butler (Go)

### 4.1 Certificate files and a data directory

- New flags:
  - `-tls-cert` and `-tls-key`: the Let's Encrypt files. butler reloads them when they
    change, so renewals need no restart.
  - `-tls` (self-signed) stays for development.
- Renewal is outside butler: the `lego` command (v5.6.0, MIT) with DNS-01 on a systemd
  timer (decision D3).
- New flag `-data` (mode 0700): the VAPID key and the push subscriptions. Every file
  holding a secret is mode 0600.

### 4.2 `internal/push` (Web Push, standard library only)

- RFC 8291 message encryption:
  - `crypto/ecdh` for the P-256 key agreement, `crypto/hkdf` for the keys, and AES-128-GCM
    for the content.
  - One record per message, with a fresh key and salt each time.
- RFC 8292 VAPID:
  - An ES256 JWT signed with `crypto/ecdsa`.
  - The signature is the raw 64-byte r‖s, not ASN.1.
  - `aud` is the push endpoint's origin and `exp` is under 24 h.
- About 200 lines, small enough to read and good Go practice. `webpush-go` (MIT) was
  last tagged in January 2025, so we don't depend on it.
- Responses:
  - 201: sent.
  - 404 or 410: the subscription is gone; delete it.
  - 429: log it, and honour `Retry-After` outside a ring.
  - 413: a bug (over 4096 bytes).
- **Tests:**
  - The worked example in RFC 8291 Appendix A, byte for byte.
  - A JWT check.
  - A fake push service (`httptest`).
- Subscription endpoints are secret URLs. Store them 0600 and log only a short hash.

### 4.3 Subscriptions

- A small JSON file in `-data`, rewritten atomically. A handful of phones doesn't need
  SQLite yet. Each record holds the endpoint, its keys, the phone's name, when it was
  added, and its last success.
- API (behind the existing login cookie and `X-Butler` header):
  - `GET /api/push/key` returns the VAPID public key.
  - `POST /api/push/subscribe {subscription, name}` adds a phone.
  - `POST /api/push/unsubscribe` removes one.
  - `POST /api/push/test` sends this phone a test alert.

### 4.4 Alerts

A goroutine follows `call.Manager.Subscribe()`:

| When | Push | Notification (tag `door`) |
| --- | --- | --- |
| A new call rings | `ring`, Urgency high, TTL 30 s, Topic `door` | "Someone is at the door", "Button 2 · 15:02". Action: Answer |
| Still ringing, every 10 s (up to the door's 65 s) | `ring` again | Same, `renotify` so it sounds again (D4) |
| Answered | `answered`, Urgency high | "Answered by Mum's phone", silent |
| Missed | `missed` | "Missed visitor at 15:02 (button 2)" |

- No push when an answered call ends. The "Answered by" notification already replaced
  the ringing one.
- Messages go out in parallel, with a 5 s timeout each.
- For "Answered by …", the page sends the phone's name when it connects (asked once at
  setup). Phase 1 showed a random handle.

## 5. The web app

- **Manifest** (`manifest.webmanifest`):
  - Name "Butler", display `standalone`, start URL `/`.
  - 192 px and 512 px PNG icons and a monochrome badge.
- **Service worker** (`sw.js`):
  - `push` shows the notification from the payload. `notificationclick` focuses the open
    window or opens `/`.
  - It caches a small offline page: away from home, the call page can't load, so the
    page says "You're not at home" with the last alert.
- **Page changes:**
  - **Turn on doorbell alerts:** asks for notification permission and the phone's name,
    subscribes, and sends a test alert. Status shows "Alerts on".
  - **One-tap Answer:** if the page hasn't started yet (opened from a notification),
    Answer does start, connect and answer in one tap. Phase 1 needed Start first.
  - The page still asks for the microphone before playing the door's audio.
- **Login:** the shared token link, as in Phase 1. The cookie is `SameSite=Strict`. That
  should be sent when a notification opens the installed app *(to test)*; if not, use
  `Lax`. Per-phone tokens wait until there is a reason.
- **CSP:** unchanged (`default-src 'self'`), which already allows the worker and the
  manifest.

## 6. Order of work

| # | Slice | Check |
| --- | --- | --- |
| 2.1 | Certificate: hostname, DNS record, `lego` DNS-01, `-tls-cert`/`-tls-key` with reload | A phone opens `https://butler.<domain>:8443` with no warning; a call still works |
| 2.2 | Web app shell: manifest, icons, service worker, offline page, one-tap Answer | Installs on the home screen; opening it and answering a ring works |
| 2.3 | `internal/push`, VAPID key, subscriptions, "Turn on alerts", test alert | RFC 8291 test vector passes; a test alert reaches a locked phone with Chrome closed; latency noted |
| 2.4 | Doorbell alerts: ring, repeat, answered, missed; a tap opens the ringing call | At the door: two or three phones, locked, closed; alerts within ~5 s; one answers; others show "Answered by …"; unanswered press shows missed |
| 2.5 | Phone setup guide (done once per phone, by you): install, alerts on, Pop on screen, ringtone, Do Not Disturb, Chrome battery "Unrestricted" (per brand) | Followed on each family phone |
| Later | Missed-visitor snapshot (ISAPI picture as the notification image, after a read-only door check), call history | |

**Progress (2026-11-14), slice 2.1:**
- Done:
  - butler serves `-tls-cert`/`-tls-key` and reloads them on renewal, with tests and a
    local check.
  - butler runs on the Proxmox server, not the Mac. [deploy.md](deploy.md) and
    `deploy/` cover the container, systemd units (butler on port 443, sandboxed; a
    daily `lego` timer), the deploy hook and the build and install scripts.
    example.com's DNS is at Cloudflare, with no CAA record, and the router passes
    private answers.
- Waiting on you: the container and its reserved address, the Cloudflare DNS record and
  token, then the first `lego run` on the server.

Slice 2.2 can start with the Chrome flag on one phone, before the certificate exists.
Slices 2.3 and 2.4 need the real certificate.

## 7. What I need from you

- **A domain you control**, and which company runs its DNS (Cloudflare, Route 53, …).
  The certificate check needs an API token that can edit that zone's DNS only. Keep it
  outside git.
- **Your router's make and model**, for the DNS rebinding exception or a local DNS
  record.
- **A fixed LAN address for butler's host** (DHCP reservation). CGNAT and no public IP
  are fine for this phase.
- **The phones:** which are Android (maker, model, version) and whether any are iPhones.

## 8. Decisions (proposed defaults)

| # | Question | Default | Why |
| --- | --- | --- | --- |
| D1 | Certificate | Let's Encrypt via DNS-01 on your domain | The only option that works on every phone with no per-phone steps |
| D2 | Where the name resolves | Public A record to the LAN IP, plus a router exception if needed | Works on every phone, including ones with Private DNS. A router-only record hides the IP but breaks with custom Private DNS |
| D3 | Renewal | `lego` command on a timer; butler reloads the files | Keeps ACME and DNS provider code out of butler. It can move inside later |
| D4 | Re-alert while ringing | Every 10 s until answered or the door gives up | One notification sound is easy to miss |
| D5 | Alerts away from home | Yes; tapping shows "You're not at home" | Push reaches the phone anywhere. Answering from away is Phase 4 |

## 9. Risks to watch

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

## 10. Sources (checked 2026-11-14)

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
- Go: `github.com/go-acme/lego/v5` v5.6.0 (MIT); `github.com/SherClockHolmes/webpush-go`
  v1.4.0 (MIT, not used); standard library `crypto/ecdh`, `crypto/hkdf`, `crypto/ecdsa`
