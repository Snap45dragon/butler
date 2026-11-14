# Butler: doorbell system

Standalone video doorbell for a Hikvision KV8413 villa door station: a Go service with
an embedded call page that becomes an installable web app (PWA) with push alerts in
Phase 2. The plan is `docs/build-plan.md`; the device reference is
`docs/kv8413-findings.md`.

## Layout

- `cmd/butler`: configuration and wiring.
- `internal/door`: the KV8413 over private SIP. Registers the button identities (no
  password), rings, answers with the door's session `a=` attributes copied (never
  `lockNum`), hangs up with a BYE sent directly to the door's `:5060`, carries RTP
  (door IP only, answered calls only).
- `internal/bridge`: WebRTC session per browser (pion). Relays PCMU and H.264 without
  transcoding; splits video packets over 1200 bytes; regroups the mic into 40 ms frames.
- `internal/call`: one call at a time; first answer wins; routes media to the holder.
- `internal/web`: call page (`static/`, plain JS, no build step), token → cookie login,
  Server-Sent Events for state, answer/hang-up API.
- `internal/isapi`: digest-auth ISAPI client, kept for the missed-visitor snapshot.

## Working agreements

- The developer is learning Go. Write idiomatic, well-commented Go, explain non-obvious
  choices briefly, prefer the standard library, keep packages small, and use
  `context.Context`, `errors.Is/As`, and table-driven tests.
- Don't guess device behaviour. Anything not in `docs/kv8413-findings.md` is tested at
  the door (or in the `kv8413-sip-lab` sibling project) before code relies on it.
- Verify library versions, APIs and licences before depending on them.
- Never log or commit secrets.
- Keep business logic in Go. The web app stays plain JS with no build step. A native
  Android app is deferred (`docs/android-app-plan.md`).
- Keep the door, notifier and unlocker behind interfaces so they can be faked in tests.
- The user asked not to use the ghl-ai or aw workflows for this project.

## Commands

- Run: `go run ./cmd/butler -door <door-ip>:5065 -local-ip <lan-ip>` (see README.md)
- Test: `go test -race ./...`
- Lint: `go vet ./...` and `gofmt -l .`

## Status

- Phase 0 (device discovery): done. Two-way audio and video through private SIP proven
  at the real door on 2026-11-07. Notes in `docs/archive/`; the probe is in git history
  at `eeee6e3`.
- Phase 1 (doorbell on the LAN): built; door test on 2026-11-07 passed on two devices
  (ring both, answer, two-way talk, video). Video was choppy with butler on Mac Wi-Fi:
  the door ignores keyframe requests (RTCP PLI/FIR, SIP INFO), so each lost packet
  freezes the picture until its next keyframe (every 2 s). Main cause found: the Mac's
  Wi-Fi delivers duplicate packets (23 in 90 s, 0 lost), and each one corrupted the
  bridge's renumbering, freezing video. Fixed, and confirmed at the door the same day:
  video smooth over the Mac's Wi-Fi. Added per-call loss logging (door
  side) and PLI/NACK logging (browser side) to locate the remaining loss.
- Phase 1 committed as `7349d52`. Decided 2026-11-07 to stay with Go (not rewrite in
  JavaScript/TypeScript).
- Phase 2 changed on 2026-11-14 from a native Android app to an installable web app
  with Web Push (`docs/phase-2-plan.md`). It needs a real certificate, because service
  workers refuse self-signed ones. The name is `butler.example.com` (Cloudflare
  DNS, A record to the LAN IP); the home internet is behind CGNAT, which is fine for
  DNS-01. butler runs on the Proxmox server (a Debian container), not the Mac:
  `docs/deploy.md` and `deploy/` (build.sh on the Mac, install.sh on the server, systemd
  units, lego deploy hook). Slice 2.1's butler side (`-tls-cert`/`-tls-key` with hot
  reload) is done.
- Dependencies verified: `github.com/emiago/sipgo` v1.6.0 (BSD-2-Clause),
  `github.com/pion/webrtc/v4` v4.2.25 (MIT), `github.com/icholy/digest` v1.1.0 (MIT).
