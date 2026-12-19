import asyncio
import json

import pytest
from aiohttp.test_utils import TestClient, TestServer

from butler.calls import Calls
from butler.web import Server

TOKEN = "t" * 32
BEARER = {"Authorization": f"Bearer {TOKEN}"}


class FakeSession:
    def __init__(self, on_talk: object) -> None:
        self.connected, self.done = asyncio.Event(), asyncio.Event()
        self.connected.set()
        self.video: list[bytes] = []

    async def answer(self, sdp: str) -> str:
        return "v=0 answer"

    def send_audio(self, pkt: bytes) -> None: ...
    def send_video(self, pkt: bytes) -> None:
        self.video.append(pkt)

    async def close(self) -> None:
        self.done.set()


class FakeLock:
    def __init__(self, fail: bool = False) -> None:
        self.fail, self.unlocks = fail, 0

    async def unlock(self) -> None:
        if self.fail:
            raise TimeoutError()
        self.unlocks += 1

    def prepare(self) -> None: ...
    def release(self) -> None: ...


class FakeDoor:
    buttons = 4

    def __init__(self) -> None:
        self.hungup: list[str] = []

    async def answer(self, call_id: str) -> None: ...

    async def hangup(self, call_id: str) -> None:
        self.hungup.append(call_id)

    def send_audio(self, frame: bytes) -> None: ...


def paired(server: Server) -> TestClient:
    client = TestClient(TestServer(server.app), headers=BEARER)  # every request carries the token
    client.butler = server
    return client


async def client_for(lock: object | None = None, ringer: object | None = None) -> tuple[TestClient, Calls]:
    calls = Calls()
    calls.door, calls.lock = FakeDoor(), lock
    client = paired(Server([calls], TOKEN, FakeSession, ringer))
    await client.start_server()
    return client, calls


@pytest.fixture
async def signed_in():
    client, calls = await client_for(FakeLock())
    yield client, calls
    await client.close()


async def connect(client: TestClient) -> dict:
    res = await client.post("/api/connect", json={"offer": {"type": "offer", "sdp": "v=0"}})
    assert res.status == 200
    return await res.json()


async def test_the_api_needs_the_token() -> None:
    client = TestClient(TestServer(Server([Calls()], TOKEN, FakeSession).app))
    await client.start_server()
    for path in ("/", "/api/events", "/api/history", "/sw.js", "/manifest.webmanifest"):
        assert (await client.get(path)).status in (401, 404), path  # the web app is gone
    assert (await client.get("/api/events")).status == 401
    assert (await client.get("/api/history", cookies={"butler": TOKEN})).status == 401  # no cookie sign-in
    res = await client.get("/api/history", headers=BEARER)
    assert res.status == 200 and "frame-ancestors 'none'" in res.headers["Content-Security-Policy"]
    await client.close()


@pytest.mark.parametrize("auth, status", [(f"Bearer {TOKEN}", 200), ("Bearer wrong", 401), (f"Basic {TOKEN}", 401)])
async def test_apps_use_a_bearer_token(auth: str, status: int) -> None:
    client = TestClient(TestServer(Server([Calls()], TOKEN, FakeSession).app))
    await client.start_server()
    offer = {"offer": {"type": "offer", "sdp": "v=0"}}
    assert (await client.post("/api/connect", json=offer, headers={"Authorization": auth})).status == status
    await client.close()


async def test_answer_and_unlock(signed_in) -> None:
    client, calls = signed_in
    page = await connect(client)
    assert page["answer"] == {"type": "answer", "sdp": "v=0 answer"} and page["doors"][0]["unlock"] is True

    assert (await client.post("/api/answer", json={"clientId": page["clientId"]})).status == 409
    calls.door_ringing("c1", 1)
    assert (await client.post("/api/answer", json={"clientId": page["clientId"]})).status == 204
    assert calls.state["answeredBy"] == page["handle"]
    assert (await client.post("/api/answer", json={"clientId": "nope"})).status == 404

    assert (await client.post("/api/unlock", json={"clientId": page["clientId"]})).status == 204
    assert (await client.post("/api/unlock", json={"clientId": "nope"})).status == 404


async def test_events_stream_the_state(signed_in) -> None:
    client, calls = signed_in
    res = await client.get("/api/events")
    first = json.loads((await res.content.readline()).decode()[len("data: ") :])
    assert first["status"] == "idle"
    await res.content.readline()
    calls.door_ringing("c1", 3)
    ringing = json.loads((await res.content.readline()).decode()[len("data: ") :])
    assert (ringing["status"], ringing["button"]) == ("ringing", 3)
    res.close()


async def test_a_quiet_stream_checks_in_every_10_seconds(signed_in, monkeypatch: pytest.MonkeyPatch) -> None:
    # Each check-in makes the phone reply, so after a Wi-Fi handover the network learns at
    # once which access point it is on, and a broken stream shows within 20 s.
    import butler.web

    assert butler.web.KEEPALIVE == 10
    monkeypatch.setattr(butler.web, "KEEPALIVE", 0.05)
    client, _ = signed_in
    res = await client.get("/api/events")
    await res.content.readline()  # the door's state
    await res.content.readline()
    assert await asyncio.wait_for(res.content.readline(), 1) == b": keep-alive\n"
    res.close()


@pytest.mark.parametrize("lock, status", [(None, 404), (FakeLock(fail=True), 502)])
async def test_unlock_failures(lock: object, status: int) -> None:
    client, _ = await client_for(lock)
    page = await connect(client)
    assert page["doors"][0]["unlock"] is (lock is not None)
    assert (await client.post("/api/unlock", json={"clientId": page["clientId"]})).status == status
    await client.close()


def test_short_token_is_refused() -> None:
    with pytest.raises(ValueError):
        Server([Calls()], "short")


async def test_ringing_needs_setting_up(signed_in) -> None:
    client, _ = signed_in
    phone = {"type": "fcm", "token": "t1", "name": "Alex"}
    assert (await client.post("/api/phones", json=phone)).status == 404


async def test_registering_phones_and_answering_by_name(tmp_path) -> None:
    from test_ringer import FakeSender

    from butler.ringer import Ringer

    ringer = Ringer(tmp_path, {"fcm": FakeSender()})
    client, calls = await client_for(ringer=ringer)
    phone = {"type": "fcm", "token": "t1", "name": "Alex"}
    assert (await client.post("/api/phones", json={**phone, "type": "apns"})).status == 400
    assert (await client.post("/api/phones", json=phone)).status == 204
    assert [p["name"] for p in ringer.phones] == ["Alex"]

    offer = {"type": "offer", "sdp": "v=0"}
    assert (await client.post("/api/connect", json={"offer": offer, "name": 5})).status == 400
    page = await (await client.post("/api/connect", json={"offer": offer, "name": "Alex"})).json()
    calls.door_ringing("c1", 1)
    assert (await client.post("/api/answer", json={"clientId": page["clientId"]})).status == 204
    assert calls.state["answeredName"] == "Alex"

    assert (await client.request("DELETE", "/api/phones", json={"token": "t1"})).status == 204
    assert ringer.phones == []
    await client.close()


async def test_unlocks_are_in_the_history(tmp_path) -> None:
    from butler.history import History

    history = History(tmp_path)
    calls = Calls("2", "Basement")
    calls.lock = FakeLock()
    client = paired(Server([calls], TOKEN, FakeSession, history=history))
    await client.start_server()
    assert (await (await client.get("/api/history")).json()) == {"events": []}
    offer = {"type": "offer", "sdp": "v=0"}
    page = await (await client.post("/api/connect", json={"offer": offer, "name": "Alex"})).json()
    assert (await client.post("/api/unlock", json={"clientId": page["clientId"]})).status == 204
    events = (await (await client.get("/api/history")).json())["events"]
    assert [(e["type"], e["door"], e["by"], e["ok"]) for e in events] == [("unlock", "Basement", "Alex", True)]
    await client.close()


async def two_doors() -> tuple[TestClient, Calls, Calls]:
    floors = ("Ground floor", "First floor", "Second floor", "Third floor")
    ground, basement = Calls("1", "Ground floor", floors), Calls("2", "Basement", floors)
    ground.door, basement.door = FakeDoor(), FakeDoor()
    ground.lock, basement.lock = FakeLock(), FakeLock()
    client = paired(Server([ground, basement], TOKEN, FakeSession))
    await client.start_server()
    return client, ground, basement


FLOORS = ["Ground floor", "First floor", "Second floor", "Third floor"]


async def test_the_app_names_the_door() -> None:
    client, ground, basement = await two_doors()
    page = await connect(client)
    assert page["doors"] == [
        {"id": "1", "name": "Ground floor", "unlock": True, "buttons": 4, "buttonNames": FLOORS},
        {"id": "2", "name": "Basement", "unlock": True, "buttons": 4, "buttonNames": FLOORS},
    ]
    me = {"clientId": page["clientId"]}
    basement.door_ringing("c1", 1)
    assert (await client.post("/api/answer", json=me)).status == 409  # no door: the first, idle
    assert (await client.post("/api/answer", json={**me, "door": "9"})).status == 404
    assert (await client.post("/api/answer", json={**me, "door": "2"})).status == 204
    assert basement.holder == page["handle"] and ground.holder == ""

    # One call at a time: the media goes to one door.
    ground.door_ringing("c2", 3)
    assert (await client.post("/api/answer", json={**me, "door": "1"})).status == 409

    assert (await client.post("/api/unlock", json={**me, "door": "2"})).status == 204
    assert (basement.lock.unlocks, ground.lock.unlocks) == (1, 0)
    assert (await client.post("/api/hangup", json=me)).status == 204  # the call it holds
    assert basement.door.hungup == ["c1"]
    await client.close()


async def test_the_app_streams_every_door() -> None:
    client, _, basement = await two_doors()

    async def state(res: object) -> dict:
        line = (await res.content.readline()).decode()
        await res.content.readline()
        return json.loads(line[len("data: ") :])

    app = await client.get("/api/events?doors=all")  # older apps ask for all; every stream has all now
    assert {(await state(app))["door"] for _ in range(2)} == {"1", "2"}
    basement.door_ringing("c1", 2)
    ringing = await state(app)
    assert (ringing["door"], ringing["doorName"], ringing["status"]) == ("2", "Basement", "ringing")
    app.close()
    await client.close()


async def test_unlocking_from_the_ringing_screen_ends_the_call_for_everyone() -> None:
    client, _, basement = await two_doors()
    alex = await connect(client)
    basement.door_ringing("c1", 2)
    me = {"clientId": alex["clientId"], "door": "2"}
    assert (await client.post("/api/unlock", json=me)).status == 204
    assert (await client.post("/api/hangup", json=me)).status == 204
    assert basement.door.hungup == ["c1"] and basement.state["answeredBy"] == alex["handle"]
    await client.close()


async def test_the_visitors_photo() -> None:
    client, _, basement = await two_doors()
    basement.picture = ("c1", b"\xff\xd8jpeg")
    res = await client.get("/api/picture", params={"door": "2", "call": "c1"})
    assert res.status == 200 and res.content_type == "image/jpeg" and await res.read() == b"\xff\xd8jpeg"
    for params in ({"door": "2", "call": "old"}, {"door": "1", "call": "c1"}, {"door": "9", "call": "c1"}):
        assert (await client.get("/api/picture", params=params)).status == 404
    assert (
        await client.get("/api/picture", params={"door": "2", "call": "c1"}, headers={"Authorization": ""})
    ).status == 401
    await client.close()
