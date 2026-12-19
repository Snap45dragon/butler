import asyncio
import contextlib
import stat

import pytest

from butler.calls import Calls
from butler.ringer import MAX_PHONES, Ringer, messages


class FakeSender:
    def __init__(self, gone: set[str] = frozenset(), fail: set[str] = frozenset()) -> None:
        self.gone, self.fail, self.sent = gone, fail, []

    async def send(self, token: str, data: dict[str, str], ttl: int) -> bool:
        if token in self.fail:
            raise TimeoutError()
        self.sent.append((token, data))
        return token not in self.gone


IDLE = {"status": "idle"}
RINGING = {"status": "ringing", "callId": "c1", "button": 2}
ANSWERED = {**RINGING, "status": "answered", "answeredBy": "h1", "answeredName": "Alex"}
MISSED = {"status": "idle", "last": {"button": 2, "outcome": "missed"}}
ENDED = {"status": "idle", "last": {"button": 2, "outcome": "answered"}}


@pytest.mark.parametrize(
    "old, new, types",
    [
        (IDLE, RINGING, ["ring"]),
        (RINGING, {**RINGING, "lock": {"status": "connected"}}, []),
        (RINGING, ANSWERED, ["answered"]),
        (IDLE, ANSWERED, ["ring", "answered"]),  # the queue skipped the ringing state
        (RINGING, MISSED, ["missed"]),
        (ANSWERED, ENDED, []),
        (IDLE, MISSED, []),
    ],
)
def test_messages(old: dict, new: dict, types: list[str]) -> None:
    out = messages(old, new)
    assert [m["type"] for m in out] == types
    assert all(m["call"] == "c1" and m["time"] and all(isinstance(v, str) for v in m.values()) for m in out)


def test_answered_names_the_phone() -> None:
    assert messages(RINGING, ANSWERED)[0]["by"] == "Alex"
    assert messages(RINGING, ANSWERED)[0]["button"] == "2"  # phones that don't follow it skip it
    assert messages(IDLE, {**RINGING, "buttonName": "First floor"})[0]["buttonName"] == "First floor"
    assert (
        messages(RINGING, {**MISSED, "last": {**MISSED["last"], "buttonName": "First floor"}})[0]["buttonName"]
        == "First floor"
    )
    assert messages(IDLE, RINGING)[0]["buttonName"] == "Button 2"  # from a state without names
    assert messages(RINGING, {**ANSWERED, "answeredName": ""})[0]["by"] == "another phone"
    assert messages(IDLE, RINGING)[0]["button"] == "2"
    ring = messages(IDLE, {**RINGING, "door": "2", "doorName": "Basement"})[0]
    assert (ring["door"], ring["doorName"]) == ("2", "Basement")


def test_phones_persist_privately_and_rename(tmp_path) -> None:
    ringer = Ringer(tmp_path / "data", {"fcm": FakeSender()})
    ringer.add("fcm", "t1", " Alex ")
    ringer.add("fcm", "t1", "Sam")
    again = Ringer(tmp_path / "data", {"fcm": FakeSender()})
    assert [(p["type"], p["token"], p["name"]) for p in again.phones] == [("fcm", "t1", "Sam")]
    assert stat.S_IMODE((tmp_path / "data" / "apps.json").stat().st_mode) == 0o600
    again.remove("t1")
    assert again.phones == []


@pytest.mark.parametrize(
    "kind, token, name",
    [("apns", "t", "A"), ("fcm", "", "A"), ("fcm", 5, "A"), ("fcm", "t", " "), ("fcm", "t", "x" * 41)],
)
def test_bad_registrations(tmp_path, kind: object, token: object, name: object) -> None:
    with pytest.raises(ValueError):
        Ringer(tmp_path, {"fcm": FakeSender()}).add(kind, token, name)


def test_at_most_max_phones(tmp_path) -> None:
    ringer = Ringer(tmp_path, {"fcm": FakeSender()})
    for i in range(MAX_PHONES):
        ringer.add("fcm", f"t{i}", "A")
    with pytest.raises(ValueError):
        ringer.add("fcm", "one more", "A")


async def test_a_call_rings_every_phone(tmp_path) -> None:
    sender = FakeSender(gone={"old"}, fail={"broken"})
    ringer, calls = Ringer(tmp_path, {"fcm": sender}), Calls()
    for token in ("a", "b", "old", "broken"):
        ringer.add("fcm", token, token)
    task = asyncio.create_task(ringer.watch(calls))
    await asyncio.sleep(0)
    calls.door_ringing("c1", 3)
    for _ in range(5):
        await asyncio.sleep(0)
    calls.door_ended("c1", 3, "no answer")
    for _ in range(5):
        await asyncio.sleep(0)
    task.cancel()
    with contextlib.suppress(asyncio.CancelledError):
        await task
    assert [(t, d["type"]) for t, d in sender.sent] == [
        ("a", "ring"),
        ("b", "ring"),
        ("old", "ring"),
        ("a", "missed"),
        ("b", "missed"),
    ]
    assert [p["token"] for p in ringer.phones] == ["a", "b", "broken"]  # a forgotten phone is removed
    assert not calls.subs
