# Butler

A video doorbell for a Hikvision KV8413 villa door station, without Hik-Connect, Home
Assistant or go2rtc. When someone presses a button at the door, every open call page
rings; anyone can answer, see the visitor and talk both ways.

The door stays in its default private SIP mode; butler registers as its four "indoor
stations". How that works is in [docs/kv8413-findings.md](docs/kv8413-findings.md).

## Run

```bash
go run ./cmd/butler -door 192.0.2.204:5065 -local-ip <this-machine-lan-ip>
```

Open the link it prints, press **Start** and allow the microphone. Press a doorbell
button: the page rings; press **Answer** to talk, **Hang up** to end.

On a phone, the microphone needs HTTPS. For development, `-tls` serves a self-signed
certificate; accept the browser's warning once per start:

```bash
go run ./cmd/butler -door 192.0.2.204:5065 -local-ip <this-machine-lan-ip> -listen :8443 -tls
```

Set `BUTLER_WEB_TOKEN` to keep the same link across restarts (any long random string);
the link in the log then shows `$BUTLER_WEB_TOKEN` instead of the token.

| Flag | Default | Purpose |
| --- | --- | --- |
| `-door` | required | The door's SIP server, `host:5065` |
| `-local-ip` | required | This machine's LAN IP (the door sends calls and media here) |
| `-sip-port` | 5060 | Local SIP UDP port |
| `-media-port` | 40000 | Local RTP port for audio; video uses +2 |
| `-listen` | `127.0.0.1:8080` | Call page address |
| `-tls-cert`, `-tls-key` | none | HTTPS with a real certificate and its key (PEM files); a renewal is picked up within 30 s |
| `-tls` | off | HTTPS with a self-signed certificate (development) |
| `-trace` | off | Log every raw SIP message |
| `-debug` | off | Verbose logging |

## Deploy

butler runs on the Proxmox server as a systemd service at
`https://butler.example.com/`, with a Let's Encrypt certificate that renews itself.
That real certificate is what lets phones install the page as an app and get
notifications. See [docs/deploy.md](docs/deploy.md) and the files in `deploy/`.

## Choppy video

The door sends a full video frame (a keyframe) only every 2 s and ignores requests for
one, so a single lost packet freezes or smears the picture until the next keyframe.
(Duplicated packets, common on Wi-Fi, are dropped and don't cause this.) At
the end of each call butler logs what it saw:

- `call media from the door ... video_lost=N`: packets lost between the door and butler.
  Run butler on a wired connection (the Proxmox host) rather than laptop Wi-Fi.
- `browser lost video frames`: the browser reported broken video. If the door side shows
  no loss, the loss is on the phone's Wi-Fi.

Lowering the door's **I-frame interval** (web UI: Video/Audio → Video) from 50 to 25
halves the worst freeze to 1 s, at some cost in bitrate.

## Develop

```bash
go test -race ./...
go vet ./...
```

The plan and phases are in [docs/build-plan.md](docs/build-plan.md).
