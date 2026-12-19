# Butler

A self-hosted video doorbell for a **Hikvision DS-KV8413** villa door station, without
Hik-Connect, Home Assistant or go2rtc. When someone presses a button at the door, the
family's phones ring like a call in the Butler Android app; anyone can answer, see the
visitor, talk both ways, and unlock the Yale lock.

- **No mode change on the door.** It stays in its default private SIP mode; butler
  registers as its four "indoor stations" and answers with the door's own SDP attributes,
  which is what makes two-way audio work ([how](docs/kv8413-findings.md)).
- **No transcoding.** The door's PCMU audio and H.264 video are relayed to the phone over
  WebRTC as they are.
- **No app store.** The Android app (`android/`) is installed from an APK and paired by QR
  code; it rings through Firebase. Its API ([app-protocol.md](docs/app-protocol.md)) is
  platform-neutral, so an iPhone app can follow.
- **Unlock** goes to the Yale lock over Bluetooth through an ESPHome proxy, the way Home
  Assistant does it. The door's own relay is never used.

## Documentation

| Doc | What's in it |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | Modules, call rules, media handling, security rules |
| [docs/kv8413-findings.md](docs/kv8413-findings.md) | How the KV8413 behaves: SIP modes, quirks, two-way audio, ISAPI, integration options |
| [docs/decisions/0001-call-audio-path.md](docs/decisions/0001-call-audio-path.md) | Why calls use the door's SIP media and not go2rtc or ISAPI |
| [docs/secrets.md](docs/secrets.md) | The one `secrets.env` file: what's in it, how to create, change and push it |
| [docs/deploy.md](docs/deploy.md) | Running it in a Proxmox container with a Let's Encrypt certificate, and where secrets live |
| [docs/yale-lock.md](docs/yale-lock.md) | The Bluetooth proxy hardware and firmware, and getting the lock's offline key |
| [docs/roadmap.md](docs/roadmap.md) | Phases, status and what's left |
| [docs/install-android.md](docs/install-android.md) | Installing and pairing the app on each phone |
| [docs/app-protocol.md](docs/app-protocol.md) | The API between butler and the apps |
| [docs/mobile-app-plan.md](docs/mobile-app-plan.md) | The app's plan |
| [docs/web-push-plan.md](docs/web-push-plan.md) | The replaced web app's research (history) |

## Run locally

Python 3.12 or newer:

```bash
python3 -m venv .venv && .venv/bin/pip install -e '.[dev]'
```

```bash
.venv/bin/butler --door <door-ip>:5065 --local-ip <this-machine-lan-ip>
```

It needs `BUTLER_WEB_TOKEN`, the secret the apps pair with (`openssl rand -hex 16`).
Pair a phone's app by showing it the QR code from `python -m butler.pair`
([install-android.md](docs/install-android.md)). The app needs HTTPS with a real
certificate (`--tls-cert` and `--tls-key`); see [deploy](docs/deploy.md). Anyone paired
can unlock the door; changing the token unpairs every phone. Only one copy of butler may
run at a time: the door rings whichever registered last.

| Option | Environment | Default | Purpose |
| --- | --- | --- | --- |
| `--door` | `BUTLER_DOOR` | required | The door's SIP server, `host:5065` |
| `--local-ip` | `BUTLER_LOCAL_IP` | required | This machine's LAN IP (the door sends calls and media here) |
| `--sip-port` | | 5060 | Local SIP UDP port |
| `--media-port` | | 40000 | Local RTP port for audio; video uses +2 |
| `--listen` | | `127.0.0.1:8080` | The apps' API address |
| `--tls-cert`, `--tls-key` | | none | HTTPS certificate and key (PEM); a renewal is picked up within 30 s |
| `--data` | `BUTLER_DATA` | none | Folder for the ringing phones and the history (made owner-only). Without it, phones don't ring and there's no history |
| `--trace` | | off | Log every raw SIP message |
| `--debug` | | off | Verbose logging |
| | `BUTLER_WEB_TOKEN` | required | The secret the apps pair with, 16 characters or more |
| | `BUTLER_HOST` | | The server's name in the pairing code (the certificate's name) |
| | `BUTLER_FCM_ACCOUNT` | unset | Firebase key that rings the app ([deploy.md](docs/deploy.md)) |
| | `BUTLER_PROXY_HOST`, `BUTLER_PROXY_KEY`, `BUTLER_LOCK_ADDRESS`, `BUTLER_LOCK_KEY`, `BUTLER_LOCK_SLOT` | unset | The Unlock button ([yale-lock.md](docs/yale-lock.md)); environment only, never flags |

## Layout

| Path | What |
| --- | --- |
| `butler/` | The service: `sip.py`, `door.py`, `calls.py`, `bridge.py`, `web.py`, `lock.py`, `try_lock.py` (a lock check), `ringer.py` and `fcm.py` (ringing), `history.py`, `pair.py`, `__main__.py` |
| `android/` | The Android app (Kotlin, Compose); [android/README.md](android/README.md) |
| `tests/` | pytest suite (the door, the phone's WebRTC and the lock are faked) |
| `deploy/` | Build and install scripts, the systemd unit, the certbot hook, the secrets tooling |
| `deploy/esphome/` | The Bluetooth proxy's ESPHome config and flash script |
| `docs/` | The documents above |

## Develop

```bash
.venv/bin/pytest
```

```bash
.venv/bin/ruff check . && .venv/bin/ruff format --check .
```

## Licence

MIT; see [LICENSE](LICENSE).
