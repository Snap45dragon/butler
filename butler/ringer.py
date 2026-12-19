"""Makes the paired apps ring: the list of app phones (their push tokens, kept
in the data folder), and the ring / answered / missed messages sent to all of
them as the call changes. The apps decide how to show them
(docs/app-protocol.md).

Push tokens let anyone holding the sender's key reach the phone, so the file
is 0600 and logs show only a short hash."""

import asyncio
import hashlib
import json
import logging
import time
from datetime import UTC, datetime
from pathlib import Path
from typing import Protocol

from .files import write_private

log = logging.getLogger("butler.ringer")
MAX_PHONES = 20
TTL = 60  # a ring that arrives later than this is useless


class Sender(Protocol):
    async def send(self, token: str, data: dict[str, str], ttl: int) -> bool: ...  # False: forget the phone


class CallState(Protocol):
    def subscribe(self) -> asyncio.Queue: ...
    def unsubscribe(self, q: asyncio.Queue) -> None: ...


def short(token: str) -> str:
    return hashlib.sha256(token.encode()).hexdigest()[:8]


def check(kind: object, token: object, name: object, senders: dict) -> tuple[str, str, str]:
    if kind not in senders:
        raise ValueError(f"type must be one of: {', '.join(sorted(senders)) or 'none set up'}")
    if not isinstance(token, str) or not 0 < len(token) <= 4096:
        raise ValueError("expected a push token")
    if not isinstance(name, str) or not 0 < len(name.strip()) <= 40:
        raise ValueError("expected a name of up to 40 characters")
    return kind, token, name.strip()


def messages(old: dict, new: dict) -> list[dict[str, str]]:
    """What to tell the phones when the call state goes from old to new. The
    state queue may skip steps, so this compares calls, not single changes."""
    out = []
    ringing = new.get("callId") if new["status"] in ("ringing", "answered") else None
    if ringing and ringing != old.get("callId"):
        out.append({"type": "ring", "call": ringing, "button": str(new["button"])})
    if new["status"] == "answered" and old.get("status") != "answered":
        by = new.get("answeredName") or "another phone"
        out.append({"type": "answered", "call": new["callId"], "button": str(new["button"]), "by": by})
    last = new.get("last") or {}
    if new["status"] == "idle" and old.get("callId") and last.get("outcome") == "missed":
        out.append({"type": "missed", "call": old["callId"], "button": str(last["button"])})
    stamp = datetime.now(UTC).isoformat()
    door = {"door": str(new.get("door", "1")), "doorName": str(new.get("doorName", ""))}
    for m in out:  # the button's name, e.g. "First floor", from the state that has it
        named = new if new.get("callId") == m["call"] else last
        m["buttonName"] = str(named.get("buttonName") or f"Button {m['button']}")
    return [m | door | {"time": stamp} for m in out]


class Ringer:
    def __init__(self, data: Path, senders: dict[str, Sender]) -> None:
        data.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.file, self.senders = data / "apps.json", senders
        self.phones: list[dict] = json.loads(self.file.read_text()) if self.file.exists() else []

    def _save(self) -> None:
        write_private(self.file, json.dumps(self.phones, indent=1).encode())

    def add(self, kind: object, token: object, name: object) -> None:
        kind, token, name = check(kind, token, name, self.senders)
        others = [p for p in self.phones if p["token"] != token]
        if len(others) >= MAX_PHONES:
            raise ValueError(f"at most {MAX_PHONES} phones; remove one first")
        old = next((p for p in self.phones if p["token"] == token), {})
        added = old.get("added", int(time.time()))
        self.phones = [*others, {"type": kind, "token": token, "name": name, "added": added}]
        self._save()
        if old.get("name") != name:
            log.info("ringing on for %s (%s)", name, short(token))

    def remove(self, token: object) -> None:
        kept = [p for p in self.phones if p["token"] != token]
        if len(kept) != len(self.phones):
            self.phones = kept
            self._save()
            log.info("ringing off for %s", short(str(token)))

    async def send(self, data: dict[str, str]) -> None:
        await asyncio.gather(*(self._send_one(p, data) for p in list(self.phones)))

    async def _send_one(self, phone: dict, data: dict[str, str]) -> None:
        try:
            kept = await self.senders[phone["type"]].send(phone["token"], data, TTL)
        except Exception as e:  # one phone failing mustn't stop the others, nor the doorbell
            log.warning("%s to %s (%s) failed: %r", data["type"], phone["name"], short(phone["token"]), e)
            return
        if not kept:
            log.info("%s (%s) is no longer registered", phone["name"], short(phone["token"]))
            self.remove(phone["token"])

    async def watch(self, calls: CallState) -> None:
        """Rings the phones for one door's calls; run one per door."""
        q = calls.subscribe()
        try:
            old = await q.get()
            while True:
                new = await q.get()
                for data in messages(old, new):
                    log.info("sending %s to %d phone(s)", data["type"], len(self.phones))
                    await self.send(data)
                old = new
        finally:
            calls.unsubscribe(q)
