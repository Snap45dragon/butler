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


async def test_hanging_up_a_ringing_call_ends_it_for_everyone() -> None:
    d = FakeDoor()
    c = ringing(d)
    await c.hangup("alice", "Alex")  # unlocked from the ringing screen
    assert (d.answered, d.hungup) == (["c1"], ["c1"])
    assert c.state["answeredName"] == "Alex" and c.peer is not None
    c.door_video(b"v")  # goes nowhere
    c.door_ended("c1", 2, "hangup")
    assert c.state["last"]["outcome"] == "answered"


class FakeCamera:
    def __init__(self, error: Exception | None = None) -> None:
        self.error = error

    async def picture(self) -> bytes:
        if self.error:
            raise self.error
        return b"jpeg"


async def test_the_visitors_photo_is_taken_when_they_ring() -> None:
    c = Calls()
    c.door, c.camera = FakeDoor(), FakeCamera()
    q = c.subscribe()
    c.door_ringing("c1", 2)
    await asyncio.gather(*c.tasks)
    assert c.picture == ("c1", b"jpeg")
    q.get_nowait()
    assert c.state["picture"] == "c1"  # the apps fetch it now


async def test_no_photo_and_the_call_goes_on() -> None:
    c = Calls()
    c.door, c.camera = FakeDoor(), FakeCamera(TimeoutError())
    c.door_ringing("c1", 2)
    await asyncio.gather(*c.tasks)
    assert c.picture is None and "picture" not in c.state and c.state["status"] == "ringing"


def test_buttons_carry_their_names() -> None:
    c = Calls("1", "Ground floor", ("Ground floor", "First floor"))
    c.door_ringing("c1", 2)
    assert c.view()["buttonName"] == "First floor"
    c.door_ended("c1", 2, "cancelled")
    assert c.view()["last"]["buttonName"] == "First floor"
    c.door_ringing("c2", 4)  # a button without a name
    assert c.view()["buttonName"] == "Button 4"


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


class FakeLock:
    def __init__(self) -> None:
        self.prepared = self.released = 0

    def prepare(self) -> None:
        self.prepared += 1

    def release(self) -> None:
        self.released += 1


@pytest.mark.parametrize("answered", [True, False])
async def test_lock_connects_while_ringing_and_disconnects_at_the_end(answered: bool) -> None:
    c = Calls()
    c.door, c.lock = FakeDoor(), (lock := FakeLock())
    c.door_ringing("c1", 2)
    assert (lock.prepared, lock.released) == (1, 0)
    if answered:
        await c.answer("alice", FakePeer())
    c.door_ended("c1", 2, "BYE")
    assert (lock.prepared, lock.released) == (1, 1)


async def test_lock_state_shows_only_during_a_call() -> None:
    c = ringing()
    q = c.subscribe()
    c.lock_changed({"status": "connecting"})
    assert c.state["lock"] == {"status": "connecting"} and q.get_nowait()["lock"] == {"status": "connecting"}
    await c.answer("alice", FakePeer())
    assert c.state["lock"] == {"status": "connecting"}  # kept when answered
    c.door_ended("c1", 2, "BYE")
    c.lock_changed({"status": "unlocked"})  # late news from the lock
    assert "lock" not in c.state
