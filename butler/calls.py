"""The state of the door's one call, and who holds it.

The first person to answer wins; the door's audio and video then go to that
person's browser only, and only their microphone reaches the door.
"""

import asyncio
import logging
from datetime import UTC, datetime
from typing import Protocol

from .door import NoCall as DoorNoCall
from .door import NotAnswered, NotRinging

log = logging.getLogger("butler.calls")


class NoCall(Exception):
    def __str__(self) -> str:
        return "no call is ringing"


class AlreadyAnswered(Exception):
    def __str__(self) -> str:
        return "the call was already answered"


class NotYours(Exception):
    def __str__(self) -> str:
        return "the call is held by someone else"


class Door(Protocol):
    async def answer(self, call_id: str) -> None: ...
    async def hangup(self, call_id: str) -> None: ...
    def send_audio(self, frame: bytes) -> None: ...


class Lock(Protocol):
    def prepare(self) -> None: ...  # connect in the background
    def release(self) -> None: ...  # disconnect


class Peer(Protocol):
    def send_audio(self, pkt: bytes) -> None: ...
    def send_video(self, pkt: bytes) -> None: ...


def now() -> str:
    return datetime.now(UTC).isoformat()


class Calls:
    """Implements door.Handler. Everything runs on the event loop, so no locks."""

    def __init__(self) -> None:
        self.door: Door | None = None  # set once the door exists: each needs the other
        self.lock: Lock | None = None  # connected while a call rings or is answered
        self.state: dict = {"status": "idle", "since": now()}
        self.holder = ""  # the page handle holding the call
        self.peer: Peer | None = None  # set while answering too
        self.answering = False
        self.subs: set[asyncio.Queue] = set()

    def subscribe(self) -> asyncio.Queue:
        """A queue holding the latest state; a slow reader only misses
        intermediate states. Pass it to unsubscribe when done."""
        q: asyncio.Queue = asyncio.Queue(maxsize=1)
        q.put_nowait(self.state)
        self.subs.add(q)
        return q

    def unsubscribe(self, q: asyncio.Queue) -> None:
        self.subs.discard(q)

    def _publish(self) -> None:
        for q in self.subs:
            if q.full():
                q.get_nowait()
            q.put_nowait(self.state)

    # door.Handler

    def door_ringing(self, call_id: str, button: int) -> None:
        self.state = {
            "status": "ringing",
            "callId": call_id,
            "button": button,
            "since": now(),
            "last": self.state.get("last"),
        }
        if self.lock:
            self.lock.prepare()  # so Unlock only has to send the command
        self._publish()

    def door_ended(self, call_id: str, button: int, reason: str) -> None:
        if call_id != self.state.get("callId"):
            return  # a call we never saw ring
        answered = self.state["status"] == "answered"
        last = {"button": button, "outcome": "answered" if answered else "missed", "reason": reason, "ended": now()}
        if answered:
            last["answeredBy"] = self.state["answeredBy"]
        self.state = {"status": "idle", "since": now(), "last": last}
        self.holder, self.peer = "", None
        if self.lock:
            self.lock.release()
        log.info("call ended: button %d, %s (%s)", button, last["outcome"], reason)
        self._publish()

    def lock_changed(self, status: dict | None) -> None:
        """The lock's state while a call is on; see lock.Lock.status."""
        if self.state["status"] == "idle":
            return  # late news after the call ended
        self.state = {k: v for k, v in self.state.items() if k != "lock"} | ({"lock": status} if status else {})
        self._publish()

    def door_audio(self, pkt: bytes) -> None:
        if self.peer:
            self.peer.send_audio(pkt)

    def door_video(self, pkt: bytes) -> None:
        if self.peer:
            self.peer.send_video(pkt)

    # the call page

    async def answer(self, client: str, peer: Peer, name: str = "") -> None:
        if self.state["status"] == "answered" or self.answering:
            raise AlreadyAnswered()
        if self.state["status"] != "ringing":
            raise NoCall()
        call_id = self.state["callId"]
        # The peer is set first: the door's media starts with our 200 OK.
        self.answering, self.holder, self.peer = True, client, peer
        try:
            await asyncio.wait_for(self.door.answer(call_id), 40)
        except BaseException as e:
            if self.holder == client:
                self.holder, self.peer = "", None
            if isinstance(e, DoorNoCall):
                raise NoCall() from e  # the visitor gave up just as we answered
            if isinstance(e, NotRinging):
                raise AlreadyAnswered() from e
            raise
        finally:
            self.answering = False
        if self.state.get("callId") != call_id or self.state["status"] != "ringing":
            raise NoCall()
        self.state = {**self.state, "status": "answered", "answeredBy": client, "since": now()}
        if name:
            self.state["answeredName"] = name
        log.info("answered by %s", client)
        self._publish()

    async def hangup(self, client: str) -> None:
        if self.state["status"] != "answered":
            raise NoCall()
        if self.holder != client:
            raise NotYours()
        try:
            await asyncio.wait_for(self.door.hangup(self.state["callId"]), 10)
        except (DoorNoCall, NotAnswered) as e:
            raise NoCall() from e  # the call ended at the door meanwhile

    def talk(self, client: str, frame: bytes) -> None:
        if self.state["status"] == "answered" and self.holder == client:
            self.door.send_audio(frame)

    async def peer_gone(self, client: str) -> None:
        """Hangs up if client held the call, rather than leaving the visitor
        talking to nobody until the door's 300 s limit."""
        if self.state["status"] == "answered" and self.holder == client:
            log.warning("the person talking disconnected; hanging up")
            try:
                await self.hangup(client)
            except (NoCall, TimeoutError) as e:
                log.error("hang-up after disconnect failed: %s", e)
