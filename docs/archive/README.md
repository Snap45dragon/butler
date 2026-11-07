# Archive: Phase 0 working notes

How the KV8413's behaviour was worked out, session by session (October and November
2026). Kept for the evidence; the current reference is
[`../kv8413-findings.md`](../kv8413-findings.md) and the decision is
[`../decisions/0001-call-audio-path.md`](../decisions/0001-call-audio-path.md).

| File | What it is |
| --- | --- |
| `sip-findings.md` | Raw SIP findings per probe session (registration, call lifecycle, BYE routing, one-way audio) |
| `isapi-findings.md` | ISAPI endpoints considered for call control (no longer needed for calls) |
| `kv8413-manual-notes.md` | Notes from the door's manual (settings, call timers) |
| `research/` | Research that led to the two-way-audio fix |

The tools that produced these, `tools/probe` (Go) and `deploy/sip-test` (Asterisk +
Linphone), were removed on 2026-11-07 and are in git history at commit `eeee6e3`. The
TypeScript lab that found the two-way-audio fix lives in the sibling `kv8413-sip-lab`
project. Paths inside these notes refer to that old layout.
