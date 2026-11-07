# Butler: doorbell system

Standalone video-doorbell system for a Hikvision KV8413 door station: Go backend,
TypeScript web UI, thin Kotlin Android app. The full brief lives in
`docs/build-plan.md`. Build it phase by phase (section 15) and do not start a phase
until the previous one's acceptance criteria are verified.

## Working agreements

- The developer is learning Go. Write idiomatic, well-commented Go, explain non-obvious
  choices briefly, prefer the standard library, keep packages small, and use
  `context.Context`, `errors.Is/As`, and table-driven tests.
- Do not guess device behaviour. Where the SIP, ISAPI, ESPHome or Yale protocol is not
  verified by a captured trace or source reading, say so and put it behind an interface
  with a TODO linking to `/docs`.
- Verify library versions, APIs and licences before depending on them (`sipgo`, protobuf,
  Noise, SQLite driver, Firebase Admin).
- Build in phases. Finish and verify each phase's acceptance criteria before moving on.
  Ask for the Phase 0 captures when needed rather than inventing them.
- Never log or commit secrets. Redact SIP digest responses.
- Keep Android code minimal and in a single module. Keep business logic in Go.
- Keep the Unlocker, Notifier and DoorStation (SIP+ISAPI) behind interfaces so they can be
  faked in tests.

## Commands

- Test: `go test -race ./...`
- Lint: `go vet ./...` and `gofmt -l .`

## Status

- Phase 0a SIP probe: done for signalling (`docs/sip-findings.md`).
- Call media (`docs/decisions/0001-call-audio-path.md`): **decided 2026-11-07, Option B
  in private SIP mode.** The Go service answers with the station's session `a=`
  attributes copied (never `lockNum`) and bridges SIP audio (PCMU) and video (H.264) to
  the phone over WebRTC. No go2rtc or ISAPI talk during calls. The probe's answer SDP
  copies the attributes too.
- Phase 0b: `internal/isapi` client built (call status and call signal). Scenarios 11
  and 12 are no longer needed; scenario 13 checks two-way audio on buttons 2 to 4.
- Dependencies verified: `github.com/emiago/sipgo` v1.6.0 (BSD-2-Clause),
  `github.com/icholy/digest` v1.1.0 (MIT), `github.com/pion/webrtc/v4` v4.2.25 (MIT;
  pinned one release behind the newest, which was 10 days old).
- `internal/bridge`: WebRTC relay of the door's SIP media (no transcoding). Tested with an
  in-process pion "browser", and in Chrome by replaying the door's recorded RTP.
  **Proven at the real door on 2026-11-07** (probe scenario 14, `-web`): two-way audio
  and video in Chrome. The door's video packets are up to 1400 bytes; keyframe every 2 s.
- The user asked not to use the ghl-ai or aw workflows for this project.
