# Butler: doorbell system

Standalone video doorbell for a Hikvision KV8413 villa door station: a Python (asyncio)
service, an Android app that rings like a call (Kotlin, in `android/`), and an Unlock
button for the Yale lock over Bluetooth. Start with `README.md`; the design is
`docs/architecture.md`, the device reference `docs/kv8413-findings.md`, and status and
next steps `docs/roadmap.md`, the app plan `docs/mobile-app-plan.md`.

## Working agreements

- Keep the code as simple and concise as possible: small modules, comments only for
  non-obvious choices, pytest with parametrize.
- Don't guess device behaviour. Anything not in `docs/kv8413-findings.md` is tested at
  the door before code relies on it, and the findings are updated.
- Verify library versions, APIs and licences before depending on them.
- Never log or commit secrets. All secrets live in `secrets.env` (git-ignored); see
  `docs/deploy.md`.
- Keep business logic in Python. Phones use the native Android app (Kotlin, Compose); the
  web app was removed (docs/mobile-app-plan.md). Keep the server's API
  platform-neutral (docs/app-protocol.md) so an iPhone app can follow.
- Keep the door, notifier and unlocker duck-typed (Protocols) so tests can fake them.
- Unlocking goes through the Yale lock only. Never send the door's `lockNum` or ISAPI door
  commands.
- Behaviour changes come with tests; doc changes go in the matching file under `docs/`.
- The owner asked not to use the ghl-ai or aw workflows for this project.

## Commands

- Set up: `python3 -m venv .venv && .venv/bin/pip install -e '.[dev]'`
- Run: `.venv/bin/butler --door <door-ip>:5065 --local-ip <lan-ip>` (see README.md)
- Test: `.venv/bin/pytest`
- Lint: `.venv/bin/ruff check . && .venv/bin/ruff format --check .`
- Package for the server: `deploy/build.sh` (see `docs/deploy.md`)
- Android app: `cd android && ./gradlew lintDebug testDebugUnitTest assembleDebug` (lint catches calls newer than minSdk) (see `android/README.md`)
- Signed APK for the phones: `android/build.sh` (key outside the repo; `docs/install-android.md`)

## Dependencies (verified 2026-12-12)

aiohttp 3.14 (Apache-2.0), aiortc 1.17 (BSD-3, with PyAV/FFmpeg), yalexs-ble 10.0
(Apache-2.0), bleak-esphome 4.1 (MIT), habluetooth 7.3 (Apache-2.0), cryptography 51 (Apache-2.0 or BSD-3), segno 1.6 (BSD), aioesphomeapi 46
(MIT). Server: Debian 13 with certbot and certbot-dns-cloudflare 4.0.0 (Apache-2.0).
Proxy: ESPHome 2026.11.
