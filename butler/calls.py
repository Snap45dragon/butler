"""The state of one door's call, and who holds it. Each door station has its own.

The first person to answer wins; the door's audio and video then go to that
person's phone only, and only their microphone reaches the door.
"""

import asyncio
import logging
from datetime import UTC, datetime
from typing import Protocol

from .door import NoCall as DoorNoCall
from .door import NotAnswered, NotRinging

log = logging.getLogger("butler.calls")


class History(Protocol):
    def add(self, kind: str, **fields: object) -> None: ...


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
    buttons: int  # how many call buttons it has

    async def answer(self, call_id: str) -> None: ...
    async def hangup(self, call_id: str) -> None: ...
    def send_audio(self, frame: bytes) -> None: ...


class Lock(Protocol):
    def prepare(self) -> None: ...  # connect in the background
    def release(self) -> None: ...  # disconnect


class Camera(Protocol):
    async def picture(self) -> bytes: ...  # one JPEG


class Peer(Protocol):
    def send_audio(self, pkt: bytes) -> None: ...
    def send_video(self, pkt: bytes) -> None: ...


class Nobody:
    """The peer for a call answered only to end it: its media goes nowhere."""

    def send_audio(self, pkt: bytes) -> None: ...
    def send_video(self, pkt: bytes) -> None: ...


def now() -> str:
    return datetime.now(UTC).isoformat()


class Calls:
    """Implements door.Handler. Everything runs on the event loop, so no locks."""

    def __init__(self, id: str = "1", name: str = "Front door", buttons: tuple[str, ...] = ()) -> None:
        self.id, self.name, self.buttons = id, name, buttons  # the door's, from doors.DoorSettings
        self.door: Door | None = None  # set once the door exists: each needs the other
        self.lock: Lock | None = None  # connected while a call rings or is answered
        self.state: dict = {"status": "idle", "since": now()}
        self.holder = ""  # the page handle holding the call
        self.peer: Peer | None = None  # set while answering too
        self.answering = False
        self.subs: set[asyncio.Queue] = set()
        self.history: History | None = None  # set when there is a data folder
        self.camera: Camera | None = None  # a photo of the visitor when they ring
        self.picture: tuple[str, bytes] | None = None  # (call id, JPEG): the latest visitor's
        self.tasks: set[asyncio.Task] = set()

    def subscribe(self) -> asyncio.Queue:
        """A queue holding the latest state; a slow reader only misses
        intermediate states. Pass it to unsubscribe when done."""
        q: asyncio.Queue = asyncio.Queue(maxsize=1)
        q.put_nowait(self.view())
        self.subs.add(q)
        return q

    def unsubscribe(self, q: asyncio.Queue) -> None:
        self.subs.discard(q)

    def button_name(self, button: int) -> str:
        """What people call the button, e.g. "First floor"; "Button 2" without a name."""
        return self.buttons[button - 1] if 0 < button <= len(self.buttons) else f"Button {button}"

    def view(self) -> dict:
        """The state as published: tagged with the door, as several doors share a stream."""
        return {**self.state, "door": self.id, "doorName": self.name}

    def _publish(self) -> None:
        view = self.view()
        for q in self.subs:
            if q.full():
                q.get_nowait()
            q.put_nowait(view)

    # door.Handler

    def door_ringing(self, call_id: str, button: int) -> None:
        self.state = {
            "status": "ringing",
            "callId": call_id,
            "button": button,
            "buttonName": self.button_name(button),
            "since": now(),
            "last": self.state.get("last"),
        }
        if self.lock:
            self.lock.prepare()  # so Unlock only has to send the command
        if self.camera:
            task = asyncio.get_running_loop().create_task(self._take_picture(call_id))
            self.tasks.add(task)  # held so it isn't garbage collected
            task.add_done_callback(self.tasks.discard)
        self._publish()

    async def _take_picture(self, call_id: str) -> None:
        """The visitor's photo, for the ringing screens; the state says when it's ready."""
        try:
            jpeg = await self.camera.picture()
        except Exception as e:  # network, auth or camera trouble: the call goes on without it
            log.warning("%s: no photo of the visitor: %s", self.name, e or type(e).__name__)
            return
        self.picture = (call_id, jpeg)
        if self.state.get("callId") == call_id:
            self.state = {**self.state, "picture": call_id}
            self._publish()

    def door_ended(self, call_id: str, button: int, reason: str) -> None:
        if call_id != self.state.get("callId"):
            return  # a call we never saw ring
        answered = self.state["status"] == "answered"
        outcome = "answered" if answered else "missed"
        last = {
            "button": button,
            "buttonName": self.button_name(button),
            "outcome": outcome,
            "reason": reason,
            "ended": now(),
        }
        if answered:
            last["answeredBy"] = self.state["answeredBy"]
            if name := self.state.get("answeredName"):
                last["answeredName"] = name
        if self.history:
            by = {"by": last.get("answeredName", "a phone")} if answered else {}
            self.history.add(
                "call", door=self.name, button=button, buttonName=last["buttonName"], outcome=outcome, **by
            )
        self.state = {"status": "idle", "since": now(), "last": last}
        self.holder, self.peer = "", None
        if self.lock:
            self.lock.release()
        log.info("%s: call ended: button %d, %s (%s)", self.name, button, last["outcome"], reason)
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

    # the apps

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
        log.info("%s: answered by %s", self.name, client)
        self._publish()

    async def hangup(self, client: str, name: str = "") -> None:
        """Ends the call this client holds. A ringing call ends for every phone (e.g.
        after unlocking from the ringing screen): the door can't be told to stop
        ringing (findings §7), so it is answered and hung up at once."""
        if self.state["status"] == "ringing":
            await self.answer(client, Nobody(), name)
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
