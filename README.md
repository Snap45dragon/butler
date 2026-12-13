# Butler

A video doorbell for a Hikvision KV8413 villa door station, without Hik-Connect, Home
Assistant or go2rtc. When someone presses a button at the door, every open call page
rings; anyone can answer, see the visitor, talk both ways, and unlock the Yale lock.

The door stays in its default private SIP mode; butler registers as its four "indoor
stations". How that works is in [docs/kv8413-findings.md](docs/kv8413-findings.md).

## Run

Python 3.12 or newer:

```bash
python3 -m venv .venv && .venv/bin/pip install -e '.[dev]'
```

```bash
.venv/bin/butler --door 192.0.2.204:5065 --local-ip <this-machine-lan-ip>
```

Open the link it prints, press **Start** and allow the microphone. Press a doorbell
button: the page rings; press **Answer** to talk, **Hang up** to end.

On a phone, the microphone needs HTTPS with a real certificate (`--tls-cert` and
`--tls-key`); see Deploy. Set `BUTLER_WEB_TOKEN` to keep the same link across restarts
(any long random string); the link in the log then shows `$BUTLER_WEB_TOKEN` instead.

| Option | Environment | Default | Purpose |
| --- | --- | --- | --- |
| `--door` | `BUTLER_DOOR` | required | The door's SIP server, `host:5065` |
| `--local-ip` | `BUTLER_LOCAL_IP` | required | This machine's LAN IP (the door sends calls and media here) |
| `--host` | `BUTLER_HOST` | the IP | The name in the printed link (the certificate's name) |
| `--sip-port` | | 5060 | Local SIP UDP port |
| `--media-port` | | 40000 | Local RTP port for audio; video uses +2 |
| `--listen` | | `127.0.0.1:8080` | Call page address |
| `--tls-cert`, `--tls-key` | | none | HTTPS certificate and key (PEM); a renewal is picked up within 30 s |
| `--trace` | | off | Log every raw SIP message |
| `--debug` | | off | Verbose logging |

## Unlock

The **Unlock** button opens the Yale lock over Bluetooth the way Home Assistant does: the
same `yalexs-ble` library, reaching the lock through the ESPHome Bluetooth proxy with
`bleak-esphome`. The button appears when all of these are set (in the environment, never
on the command line):

| Variable | Value |
| --- | --- |
| `BUTLER_PROXY_HOST` | The ESPHome Bluetooth proxy's address, e.g. `192.0.2.50` |
| `BUTLER_PROXY_KEY` | The proxy's API encryption key, if it has one |
| `BUTLER_LOCK_ADDRESS` | The lock's Bluetooth address, `AA:BB:CC:DD:EE:FF` |
| `BUTLER_LOCK_KEY` | The lock's offline key (32 hex characters) |
| `BUTLER_LOCK_SLOT` | The key's slot number |

Home Assistant keeps the lock's address, key and slot in
`config/.storage/core.config_entries`, in the `yalexs_ble` entry's `data`. The proxy's
key is `api_key` in its ESPHome secrets. The proxy's firmware config (M5Stack Atom Lite on
an Atom PoE base) is `deploy/esphome/basement-bluetooth-proxy.yaml`. Anyone with the page
link can unlock the door, so keep the link private; changing `BUTLER_WEB_TOKEN` revokes
every copy.

## Deploy

butler runs on the Proxmox server as a systemd service at
`https://butler.example.com/`, with a Let's Encrypt certificate that renews itself.
See [docs/deploy.md](docs/deploy.md) and the files in `deploy/`.

## Choppy video

The door sends a full video frame (a keyframe) only every 2 s and ignores requests for
one, so a single lost packet freezes or smears the picture until the next keyframe.
(Duplicated packets, common on Wi-Fi, are dropped and don't cause this.) At the end of
each call butler logs `call media from the door: ... video N (M lost ...)`: losses there
happened between the door and butler, so run butler on a wired connection. Lowering the
door's **I-frame interval** (web UI: Video/Audio → Video) from 50 to 25 halves the worst
freeze to 1 s, at some cost in bitrate.

## Develop

```bash
.venv/bin/pytest
```

```bash
.venv/bin/ruff check . && .venv/bin/ruff format --check .
```

| Module | What it does |
| --- | --- |
| `butler/sip.py` | SIP messages and the SDP answer the door needs |
| `butler/door.py` | Registration, calls and RTP with the door |
| `butler/calls.py` | The one call: first answer wins, media goes to the holder |
| `butler/bridge.py` | WebRTC to the browser (aiortc), without transcoding |
| `butler/web.py` | The call page, sign-in, live state and the answer/hang-up/unlock API |
| `butler/lock.py` | The Yale lock through the ESPHome Bluetooth proxy |
