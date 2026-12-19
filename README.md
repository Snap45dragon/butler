# Butler

A self-hosted video doorbell for a **Hikvision DS-KV8413** villa door station, without
Hik-Connect, Home Assistant or go2rtc. When someone presses a button at the door, every
open call page rings; anyone can answer, see the visitor, talk both ways, and unlock the
Yale lock.

- **No mode change on the door.** It stays in its default private SIP mode; butler
  registers as its four "indoor stations" and answers with the door's own SDP attributes,
  which is what makes two-way audio work ([how](docs/kv8413-findings.md)).
- **No transcoding.** The door's PCMU audio and H.264 video are relayed to the browser over
  WebRTC as they are.
- **No app store.** The call page is a plain web page, becoming an installable web app
  (PWA) with push alerts.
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
| [docs/web-push-plan.md](docs/web-push-plan.md) | Plan and platform research for the installable app and push alerts |

## Run locally

Python 3.12 or newer:

```bash
python3 -m venv .venv && .venv/bin/pip install -e '.[dev]'
```

```bash
.venv/bin/butler --door <door-ip>:5065 --local-ip <this-machine-lan-ip>
```

Open the link it prints and allow the microphone; the page connects by itself. Press a
doorbell button: the page rings; press **Answer** to talk, **Hang up** to end. On an
Android phone, **Install Butler on this phone** (or Chrome's menu → *Install app*) adds
it to the home screen; the sign-in lasts 400 days and renews each time it opens. Only one copy of
butler may run at a time: the door rings whichever registered last.

On a phone, the microphone needs HTTPS with a real certificate (`--tls-cert` and
`--tls-key`); see [deploy](docs/deploy.md). Set `BUTLER_WEB_TOKEN` to keep the same link
across restarts (any long random string); the link in the log then shows
`$BUTLER_WEB_TOKEN` instead. Anyone with the link can unlock the door, so keep it
private; changing the token revokes every copy.

| Option | Environment | Default | Purpose |
| --- | --- | --- | --- |
| `--door` | `BUTLER_DOOR` | required | The door's SIP server, `host:5065` |
| `--local-ip` | `BUTLER_LOCAL_IP` | required | This machine's LAN IP (the door sends calls and media here) |
| `--host` | `BUTLER_HOST` | the IP | The name in the printed link (the certificate's name) |
| `--sip-port` | | 5060 | Local SIP UDP port |
| `--media-port` | | 40000 | Local RTP port for audio; video uses +2 |
| `--listen` | | `127.0.0.1:8080` | Call page address |
| `--tls-cert`, `--tls-key` | | none | HTTPS certificate and key (PEM); a renewal is picked up within 30 s |
| `--data` | `BUTLER_DATA` | none | Folder for doorbell alerts on phones: butler's push key and the phones list (made owner-only). Without it, alerts are off |
| `--trace` | | off | Log every raw SIP message |
| `--debug` | | off | Verbose logging |
| | `BUTLER_WEB_TOKEN` | random | The secret in the page link |
| | `BUTLER_PROXY_HOST`, `BUTLER_PROXY_KEY`, `BUTLER_LOCK_ADDRESS`, `BUTLER_LOCK_KEY`, `BUTLER_LOCK_SLOT` | unset | The Unlock button ([yale-lock.md](docs/yale-lock.md)); environment only, never flags |

## Layout

| Path | What |
| --- | --- |
| `butler/` | The service: `sip.py`, `door.py`, `calls.py`, `bridge.py`, `web.py`, `lock.py`, `try_lock.py` (a lock check), `__main__.py`, and the page in `static/` |
| `tests/` | pytest suite (the door, browser and lock are faked) |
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
