import asyncio

import pytest

from butler import door
from butler.calls import AlreadyAnswered, Calls, NoCall, NotYours


class FakeDoor:
    def __init__(self, error: Exception | None = None) -> None:
        self.error, self.answered, self.hungup, self.talk = error, [], [], []
        self.release = asyncio.Event()
        self.release.set()

    async def answer(self, call_id: str) -> None:
        await self.release.wait()
        if self.error:
            raise self.error
        self.answered.append(call_id)

    async def hangup(self, call_id: str) -> None:
        self.hungup.append(call_id)

    def send_audio(self, frame: bytes) -> None:
        self.talk.append(frame)


class FakePeer:
    def __init__(self) -> None:
        self.audio, self.video = [], []

    def send_audio(self, pkt: bytes) -> None:
        self.audio.append(pkt)

    def send_video(self, pkt: bytes) -> None:
        self.video.append(pkt)


def ringing(d: FakeDoor | None = None) -> Calls:
    c = Calls()
    c.door = d or FakeDoor()
    c.door_ringing("c1", 2)
    return c


async def test_first_answer_wins() -> None:
    d = FakeDoor()
    d.release.clear()  # hold the door so both answers overlap
    c, a, b = ringing(d), FakePeer(), FakePeer()
    first = asyncio.create_task(c.answer("alice", a))
    await asyncio.sleep(0)
    with pytest.raises(AlreadyAnswered):
        await c.answer("bob", b)
    d.release.set()
    await first
    assert c.state["status"] == "answered" and c.state["answeredBy"] == "alice"

    c.door_audio(b"a")
    c.door_video(b"v")
    assert (a.audio, a.video, b.audio) == ([b"a"], [b"v"], [])
    c.talk("bob", b"x")
    c.talk("alice", b"y")
    assert d.talk == [b"y"]  # only the holder's microphone reaches the door


async def test_answer_needs_a_ringing_call() -> None:
    c = Calls()
    with pytest.raises(NoCall):
        await c.answer("alice", FakePeer())


@pytest.mark.parametrize(
    "error, want", [(door.NoCall(), NoCall), (door.NotRinging(), AlreadyAnswered), (TimeoutError(), TimeoutError)]
)
async def test_answer_errors(error: Exception, want: type) -> None:
    c = ringing(FakeDoor(error))
    with pytest.raises(want):
        await c.answer("alice", FakePeer())
    assert c.peer is None and c.state["status"] == "ringing"


async def test_hangup_and_end() -> None:
    c = ringing()
    q = c.subscribe()
    await c.answer("alice", FakePeer())
    with pytest.raises(NotYours):
        await c.hangup("bob")
    await c.hangup("alice")
    assert c.door.hungup == ["c1"]
    c.door_ended("c1", 2, "hangup")
    assert c.peer is None
    state = q.get_nowait()  # a slow reader gets only the latest state
    assert state["status"] == "idle" and state["last"]["outcome"] == "answered"
    assert state["last"]["answeredBy"] == "alice"


async def test_missed_call_and_peer_gone() -> None:
    c = ringing()
    c.door_ended("other", 1, "cancelled")  # a call we never saw ring
    assert c.state["status"] == "ringing"
    c.door_ended("c1", 2, "cancelled")
    assert c.state["last"]["outcome"] == "missed"

    c.door_ringing("c2", 1)
    await c.answer("alice", FakePeer())
    await c.peer_gone("bob")
    assert c.door.hungup == []
    await c.peer_gone("alice")  # the person talking left: hang up
    assert c.door.hungup == ["c2"]
