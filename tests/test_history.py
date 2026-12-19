import stat

from butler.calls import Calls
from butler.history import History


def test_keeps_the_newest_privately(tmp_path) -> None:
    history = History(tmp_path / "data", keep=3)
    for i in range(5):
        history.add("unlock", by=f"p{i}", ok=True)
    again = History(tmp_path / "data")
    assert [e["by"] for e in again.recent()] == ["p4", "p3", "p2"]
    assert [e["by"] for e in again.recent(limit=1)] == ["p4"]
    assert again.recent()[0]["type"] == "unlock" and again.recent()[0]["time"]
    assert stat.S_IMODE((tmp_path / "data" / "history.json").stat().st_mode) == 0o600


def test_a_damaged_file_starts_afresh(tmp_path) -> None:
    (tmp_path / "history.json").write_text("{nope")
    assert History(tmp_path).recent() == []


class FakeDoor:
    async def answer(self, call_id: str) -> None: ...


async def test_calls_are_recorded(tmp_path) -> None:
    calls = Calls("2", "Basement", ("Ground floor", "First floor"))
    calls.door, calls.history = FakeDoor(), History(tmp_path)
    calls.door_ringing("c1", 2)
    calls.door_ended("c1", 2, "no answer")
    calls.door_ringing("c2", 1)
    await calls.answer("h1", object(), "Alex")
    calls.door_ended("c2", 1, "hung up")
    assert calls.state["last"]["answeredName"] == "Alex"
    events = [{k: v for k, v in e.items() if k != "time"} for e in calls.history.recent()]
    assert events == [
        {
            "type": "call",
            "door": "Basement",
            "button": 1,
            "buttonName": "Ground floor",
            "outcome": "answered",
            "by": "Alex",
        },
        {"type": "call", "door": "Basement", "button": 2, "buttonName": "First floor", "outcome": "missed"},
    ]
